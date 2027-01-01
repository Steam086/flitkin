package com.flitkin.bridge

import android.Manifest
import android.annotation.SuppressLint
import android.bluetooth.*
import android.bluetooth.le.*
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.os.ParcelUuid
import android.os.SystemClock
import java.util.UUID
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel

internal const val BLE_ENABLED = "nearby_ble"
internal val nearbyPermissions = arrayOf(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT)
internal fun Context.bleAllowed() = nearbyPermissions.all { checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED }

private data class Beacon(val device: BluetoothDevice, val service: UUID)

@SuppressLint("MissingPermission")
@Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
private suspend fun <T> Context.readBeacon(
    beacon: Beacon, fields: Set<UUID>, reply: ((T) -> ByteArray?)? = null,
    decode: (UUID, ByteArray) -> T?
): T? {
    val result = CompletableDeferred<T?>()
    val mtu = CompletableDeferred<Int>()
    val written = CompletableDeferred<Boolean>()
    val service = beacon.service
    val callback = object : BluetoothGattCallback() {
        override fun onConnectionStateChange(gatt: BluetoothGatt, status: Int, state: Int) {
            if (status != BluetoothGatt.GATT_SUCCESS || state == BluetoothProfile.STATE_DISCONNECTED) {
                result.complete(null)
                mtu.complete(0)
                written.complete(false)
            } else if (state == BluetoothProfile.STATE_CONNECTED &&
                !runCatching { gatt.discoverServices() }.getOrDefault(false)) result.complete(null)
        }

        override fun onMtuChanged(gatt: BluetoothGatt, size: Int, status: Int) {
            mtu.complete(if (status == BluetoothGatt.GATT_SUCCESS) size else 0)
        }

        override fun onCharacteristicWrite(gatt: BluetoothGatt, field: BluetoothGattCharacteristic, status: Int) {
            written.complete(status == BluetoothGatt.GATT_SUCCESS)
        }

        override fun onServicesDiscovered(gatt: BluetoothGatt, status: Int) {
            val started = runCatching {
                val field = gatt.getService(service)?.characteristics?.firstOrNull { it.uuid in fields }
                status == BluetoothGatt.GATT_SUCCESS && field != null && gatt.readCharacteristic(field)
            }.getOrDefault(false)
            if (!started) result.complete(null)
        }

        override fun onCharacteristicRead(gatt: BluetoothGatt, field: BluetoothGattCharacteristic, bytes: ByteArray, status: Int) {
            val ticket = runCatching {
                check(status == BluetoothGatt.GATT_SUCCESS && field.service.uuid == service)
                check(field.uuid in fields)
                decode(field.uuid, bytes)
            }.getOrNull()
            result.complete(ticket)
        }

        override fun onCharacteristicRead(gatt: BluetoothGatt, field: BluetoothGattCharacteristic, status: Int) {
            onCharacteristicRead(gatt, field, field.value ?: byteArrayOf(), status)
        }
    }
    val gatt = beacon.device.connectGatt(this, false, callback, BluetoothDevice.TRANSPORT_LE) ?: return null
    return try {
        val ticket = withTimeoutOrNull(4500) { result.await() } ?: return null
        if (reply != null) try {
            val field = gatt.getService(service)?.getCharacteristic(nearbyReplyID(service))
            if (field != null && field.properties and BluetoothGattCharacteristic.PROPERTY_WRITE != 0) {
                val ok = withTimeoutOrNull(1200) {
                    if (!mtu.isCompleted && !gatt.requestMtu(128)) return@withTimeoutOrNull false
                    val size = mtu.await()
                    if (size < NEARBY_REPLY_SIZE + 3) return@withTimeoutOrNull false
                    val data = withContext(Dispatchers.IO) { reply(ticket) } ?: return@withTimeoutOrNull false
                    val type = BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT
                    val sent = if (Build.VERSION.SDK_INT >= 33) {
                        gatt.writeCharacteristic(field, data, type) == BluetoothStatusCodes.SUCCESS
                    } else {
                        field.writeType = type
                        field.value = data
                        gatt.writeCharacteristic(field)
                    }
                    sent && written.await()
                }
                Diagnostics.bleReturn(ok == true)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Diagnostics.bleReturn(false, e)
        }
        ticket
    } finally {
        result.cancel()
        runCatching { gatt.disconnect() }
        runCatching { gatt.close() }
    }
}

internal suspend fun <T> consumeUntilTimeout(
    seen: Channel<T>,
    duration: Long?,
    onScanStop: () -> Unit,
    wait: suspend (Long) -> Unit = { delay(it) },
    consume: suspend (T) -> Boolean
) {
    val expired = AtomicBoolean(false)
    fun stop() {
        if (expired.compareAndSet(false, true)) onScanStop()
    }
    if (duration != null && duration <= 0L) {
        stop()
        seen.close()
        return
    }
    coroutineScope {
        val timer = duration?.let { limit ->
            launch {
                wait(limit)
                stop()
                seen.close()
            }
        }
        try {
            for (item in seen) {
                currentCoroutineContext().ensureActive()
                if (expired.get()) break
                if (consume(item)) break
            }
        } finally {
            timer?.cancel()
        }
    }
}

@SuppressLint("MissingPermission")
private suspend fun Context.scanBeacons(
    prefix: UUID, mode: Int, attempts: Int, scanDuration: Long? = null, consume: suspend (Beacon) -> Boolean
) {
    if (!bleAllowed()) throw NearbyError(msg(R.string.allow_nearby))
    val scanner = getSystemService(BluetoothManager::class.java)?.adapter?.bluetoothLeScanner
        ?: throw NearbyError(msg(R.string.bluetooth_unavailable))
    val seen = Channel<Beacon>(8)
    val callback = object : ScanCallback() {
        override fun onScanFailed(errorCode: Int) {
            seen.close(NearbyError(msg(R.string.bluetooth_failed)))
        }
        override fun onScanResult(callbackType: Int, result: ScanResult) {
            for (item in result.scanRecord?.serviceUuids.orEmpty()) {
                val id = item.uuid
                if (id.mostSignificantBits and nearbyMask.mostSignificantBits == prefix.mostSignificantBits)
                    seen.trySend(Beacon(result.device, id))
            }
        }
    }
    val filter = ScanFilter.Builder().setServiceUuid(ParcelUuid(prefix), ParcelUuid(nearbyMask)).build()
    val settings = ScanSettings.Builder().setScanMode(mode).setReportDelay(0).build()
    val stopped = AtomicBoolean(false)
    fun stopScanner() {
        if (stopped.compareAndSet(false, true)) runCatching { scanner.stopScan(callback) }
    }
    try {
        scanner.startScan(listOf(filter), settings, callback)
        val attempted = mutableMapOf<UUID, Long>()
        var remaining = attempts
        consumeUntilTimeout(seen, scanDuration, ::stopScanner) { beacon ->
            val now = SystemClock.elapsedRealtime()
            val interval = if (mode == ScanSettings.SCAN_MODE_LOW_LATENCY) 3000L else 15_000L
            if (now - (attempted[beacon.service] ?: -interval) < interval) return@consumeUntilTimeout false
            attempted[beacon.service] = now
            consume(beacon) || --remaining == 0
        }
    } finally {
        seen.cancel()
        stopScanner()
    }
}

internal suspend fun Context.findNearby(pins: List<String>, scan: RecoveryScan, duration: Long): NearbyTicket? {
    val task = Diagnostics.begin(LogEvent.SCAN, stage = if (scan == RecoveryScan.FAST) LanStage.FAST else LanStage.QUIET)
    return try {
        val ticket = scanTicket(pins, scan, duration)
        task?.finish(stage = if (ticket == null) LanStage.NO_TICKET else LanStage.TICKET)
        ticket
    } catch (e: Exception) {
        task?.finish(e)
        throw e
    }
}

private suspend fun Context.scanTicket(pins: List<String>, scan: RecoveryScan, duration: Long): NearbyTicket? {
    val keys = Computers.keys.filterKeys { it in pins }
    if (keys.isEmpty()) throw NearbyError(msg(R.string.legacy_scan))
    if (duration <= 0L) return null
    var ticket: NearbyTicket? = null
    scanBeacons(nearbyService, scan.mode, 6, scanDuration = duration) { beacon ->
        val service = beacon.service
        val records = keys.entries.associateBy { nearbyCharacteristic(it.value, service) }
        ticket = readBeacon<NearbyTicket>(beacon, records.keys, reply = { t ->
            val key = keys[t.pin]
            val state = Bridge.state.value
            if (key == null || t.expires <= System.currentTimeMillis() / 1000 ||
                !Computers.allowed(t.pin, CALLBACK, 0) || Computers.keys[t.pin]?.contentEquals(key) != true ||
                t.pin in state.online) null
            else t.returnPacket(key, service, dials(state, t).map { it.local })
        }) { id, bytes ->
            val record = records.getValue(id)
            NearbyTicket.decrypt(record.value, service, bytes, System.currentTimeMillis() / 1000)
                .takeIf { it.pin == record.key }
        }
        ticket != null
    }
    return ticket
}

internal suspend fun Context.findPairBeacons(found: (List<LocalEndpoint>) -> Unit) {
    scanBeacons(pairService, ScanSettings.SCAN_MODE_BALANCED, 32) { beacon ->
        readBeacon(beacon, setOf(pairField)) { _, bytes ->
            parsePairBeacon(beacon.service, bytes, System.currentTimeMillis() / 1000)
        }?.let(found)
        false
    }
}
