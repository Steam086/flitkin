package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.net.nsd.NsdManager
import android.os.Build
import android.os.SystemClock
import java.io.IOException
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.net.SocketTimeoutException
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel

private const val PAIR_PORT = 27485
private const val PAIR_SIZE = 54
private val instance = Regex("FK-([a-f0-9]{56})-([46])")

internal fun matchesLocalID(id: String, pin: String): Boolean {
    if (id.length != 56) return false
    val input = "FlitKin/pair/1|${id.take(32)}|$pin".encodeToByteArray()
    return id.drop(32) == MessageDigest.getInstance("SHA-256").digest(input).toHexString(0, 12)
}

internal data class LocalEndpoint(
    val id: String, val ip: InetAddress, val port: Int, val beacon: PairBeacon? = null,
    val alternate: LocalEndpoint? = null, val pairAgain: Boolean = false
) {
    val label get() = tr(R.string.computer_id, id.take(6).uppercase())
    val family get() = if (ip is Inet6Address) "IPv6" else "IPv4"
}

internal fun udpPairHint(bytes: ByteArray, nonce: ByteArray, source: InetAddress): LocalEndpoint? {
    if (bytes.size != PAIR_SIZE || source !is Inet4Address || !source.isSiteLocalAddress ||
        !bytes.copyOfRange(0, 4).contentEquals("FP1!".encodeToByteArray()) ||
        !bytes.copyOfRange(4, 20).contentEquals(nonce) ||
        !bytes.copyOfRange(50, 54).contentEquals(source.address)) return null
    val port = ByteBuffer.wrap(bytes, 48, 2).short.toInt() and 0xffff
    if (port < 1024) return null
    return LocalEndpoint(bytes.toHexString(20, 48), source, port)
}

internal fun BridgeState.acceptsLocalPair(ip: InetAddress, prefix: Int?, beacon: PairBeacon? = null): Boolean {
    if (hotspot != null) return hotspot.allows(ip)
    if (ip is Inet6Address) return ip !in boundV6 && boundV6.any {
        if (beacon != null) nearbyIPv6(it, ip) else sameIPv6Site(it, ip, qr = false)
    }
    if (ip !is Inet4Address || ip4.isEmpty() || prefix == null || prefix !in 1..30) return false
    val local = InetAddress.getByName(ip4)
    val hostMask = -1 ushr prefix
    val host = ByteBuffer.wrap(ip.address).int and hostMask
    return host != 0 && host != hostMask && lanSource(local, ip, prefix)
}

internal val PeerStatus.canPairAgain get() = !online && !peer.mobile && peer.lanAllowed

internal fun nearbyCandidates(rows: List<List<LocalEndpoint>>, peers: List<PeerStatus>): List<List<LocalEndpoint>> =
    rows.mapNotNull { row ->
        val known = peers.firstOrNull { matchesLocalID(row.first().id, it.peer.pin) }
        when {
            known == null -> row
            known.canPairAgain -> row.map { it.copy(pairAgain = true) }
            else -> null
        }
    }

internal class LocalPairList {
    private val udp = linkedMapOf<LocalEndpoint, Long>()
    private val services = mutableMapOf<String, LocalEndpoint>()
    private val bluetooth = mutableMapOf<Pair<String, String>, Pair<LocalEndpoint, Long>>()

    fun observe(endpoint: LocalEndpoint, now: Long, service: String? = null) {
        if (endpoint.port !in 1024..65535 || endpoint.id.length != 56) return
        if (endpoint.beacon != null) {
            // Expired GATT hints must not widen the scope of mDNS discovery.
            val key = endpoint.id to endpoint.family
            if (bluetooth.size < 64 || key in bluetooth) bluetooth[key] = endpoint to now
        } else if (service != null) {
            if (services.size < 32 || service in services) services[service] = endpoint
        } else if (udp.size < 32 || endpoint in udp) udp[endpoint] = now
    }

    fun lost(service: String) { services.remove(service) }

    fun snapshot(now: Long, seconds: Long = System.currentTimeMillis() / 1000): List<List<LocalEndpoint>> {
        udp.entries.removeAll { now - it.value >= 10_000 }
        bluetooth.values.removeAll { (endpoint, seen) ->
            now - seen >= 32_000 || checkNotNull(endpoint.beacon).expires <= seconds
        }
        return (bluetooth.values.map { it.first } + udp.keys + services.values)
            .distinctBy { it.id to it.family }.groupBy { it.id }.values.take(32)
            .map { row -> row.sortedBy { it.family } }
    }
}

private suspend fun BridgeState.queryPairUDP(stage: (LanStage) -> Unit, emit: (LocalEndpoint) -> Unit) {
    val random = SecureRandom()
    val local = InetAddress.getByName(ip4)
    val broadcast = hotspot?.broadcast() ?: InetAddress.getByName("255.255.255.255")
    DatagramSocket(null).use { socket ->
        stage(LanStage.UDP_PAIR_BIND)
        socket.broadcast = true
        socket.bindLanDiscovery(local, selected = { failure ->
            if (failure != null) Diagnostics.discovery(LanStage.UDP_PAIR_SELECT, failure)
        }) { wifiNetwork?.bindSocket(it) }
        socket.soTimeout = 300
        val ask = ByteArray(PAIR_SIZE)
        "FP1?".encodeToByteArray().copyInto(ask)
        val nonce = ByteArray(16)
        val data = ByteArray(PAIR_SIZE + 1)
        val reply = DatagramPacket(data, data.size)
        while (currentCoroutineContext().isActive) {
            random.nextBytes(nonce)
            nonce.copyInto(ask, 4)
            currentCoroutineContext().ensureActive()
            stage(LanStage.UDP_PAIR_SEND)
            socket.send(DatagramPacket(ask, ask.size, broadcast, PAIR_PORT))
            stage(LanStage.UDP_PAIR_RECEIVE)
            val until = SystemClock.elapsedRealtime() + 1200
            var remaining = 64
            while (remaining > 0 && SystemClock.elapsedRealtime() < until) {
                currentCoroutineContext().ensureActive()
                reply.length = data.size
                try { socket.receive(reply) } catch (_: SocketTimeoutException) { continue }
                remaining--
                if (reply.port != PAIR_PORT || reply.length != PAIR_SIZE) continue
                udpPairHint(data.copyOf(PAIR_SIZE), nonce, reply.address)?.let(emit)
            }
            delay((until + 1800 - SystemClock.elapsedRealtime()).coerceAtLeast(0))
        }
    }
}

internal fun Context.localPairPrefix(state: BridgeState): Int? {
    if (!state.enabled || state.ip4.isEmpty()) return null
    return state.hotspot?.prefix ?: state.wifiNetwork?.let {
        runCatching { getSystemService(ConnectivityManager::class.java).wifiPrefix(it, state.ip4) }.getOrNull()
    }
}

internal suspend fun Context.findLocalPairs(
    state: BridgeState, prefix: Int?, useBle: Boolean, note: (Int) -> Unit, update: (List<List<LocalEndpoint>>) -> Unit
) =
    coroutineScope {
        val network = state.wifiNetwork
        val list = LocalPairList()
        val udp = Channel<LocalEndpoint>(32)
        val job = if (prefix == null) null else launch(Dispatchers.IO) {
            var stage = LanStage.UDP_OPEN
            try { state.queryPairUDP({ stage = it }) { udp.trySend(it) } }
            catch (e: IOException) { Diagnostics.discovery(stage, e) }
            catch (e: SecurityException) { Diagnostics.discovery(stage, e) }
        }
        if (useBle) launch {
            note(if (prefix == null) R.string.search_bluetooth else R.string.search_both)
            try {
                findPairBeacons { endpoints ->
                    // Without a LAN these sightings are display-only. A new network starts a fresh list.
                    val usable = endpoints.filter { prefix == null || state.acceptsLocalPair(it.ip, prefix, it.beacon) }
                    if (usable.isEmpty()) note(R.string.ble_no_lan)
                    for (ep in usable) list.observe(ep, SystemClock.elapsedRealtime())
                }
                note(if (prefix == null) R.string.ble_search_ended else R.string.ble_search_done)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.BLE, e)
                note(if (prefix == null) R.string.ble_check_settings else R.string.ble_unavailable)
            }
        }
        val nsd = if (prefix == null) null else getSystemService(NsdManager::class.java)
        val browser = if (Build.VERSION.SDK_INT >= 34 && network != null && nsd != null) {
            LanBrowser(nsd, network, mainExecutor, lost = { list.lost(it.serviceName) }) { info ->
                val match = instance.matchEntire(info.serviceName) ?: return@LanBrowser
                if (info.network != network || info.attributes["v"]?.decodeToString() != "1") return@LanBrowser
                val ip = info.hostAddresses.firstOrNull {
                    (it is Inet6Address) == (match.groupValues[2] == "6") && state.acceptsLocalPair(it, prefix)
                } ?: return@LanBrowser
                list.observe(LocalEndpoint(match.groupValues[1], ip, info.port), SystemClock.elapsedRealtime(), info.serviceName)
            }
        } else null
        try {
            if (Build.VERSION.SDK_INT >= 34) runCatching { browser?.start("_flitkin-pair._tcp.") }
                .onFailure { Diagnostics.discovery(LanStage.MDNS_BROWSE, it) }
            while (isActive) {
                val now = SystemClock.elapsedRealtime()
                for (i in 1..32) {
                    val entry = udp.tryReceive().getOrNull() ?: break
                    if (state.acceptsLocalPair(entry.ip, prefix)) list.observe(entry, now)
                }
                update(list.snapshot(now))
                delay(250)
            }
        } finally {
            if (Build.VERSION.SDK_INT >= 34) browser?.close()
            job?.cancel()
            udp.cancel()
        }
    }
