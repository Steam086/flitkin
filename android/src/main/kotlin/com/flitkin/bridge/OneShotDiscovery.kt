package com.flitkin.bridge

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.SystemClock
import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.net.*
import java.nio.ByteBuffer
import java.security.SecureRandom
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel

private const val PORT = 27486
private const val SIZE = 42
private const val SERVICE = "_flitkin-oneshot._tcp."
private val instance = Regex("FT-([a-f0-9]{16})-([46])")
private val query = "FT1?".encodeToByteArray()
private val reply = "FT1!".encodeToByteArray()

internal data class ShotHint(val id: String, val endpoint: InetSocketAddress, val expires: Long)

internal fun shotQuery(nonce: ByteArray): ByteArray {
    require(nonce.size == 16)
    return ByteBuffer.allocate(SIZE).put(query).put(nonce).array()
}

internal fun shotReply(ask: ByteArray, hint: ShotHint): ByteArray? {
    if (ask.size != SIZE || !ask.copyOfRange(0, 4).contentEquals(query) || (20 until SIZE).any { ask[it] != 0.toByte() })
        return null
    return ByteBuffer.allocate(SIZE).put(reply).put(ask, 4, 16).put(hint.id.hexToByteArray())
        .putShort(hint.endpoint.port.toShort()).put(hint.endpoint.address.address).putLong(hint.expires).array()
}

internal fun shotHint(bytes: ByteArray, nonce: ByteArray, source: InetAddress, now: Long): ShotHint? {
    if (bytes.size != SIZE || source !is Inet4Address || !source.isSiteLocalAddress ||
        !bytes.copyOfRange(0, 4).contentEquals(reply) || !bytes.copyOfRange(4, 20).contentEquals(nonce) ||
        !bytes.copyOfRange(30, 34).contentEquals(source.address)) return null
    val buffer = ByteBuffer.wrap(bytes)
    val port = buffer.getShort(28).toInt() and 65535
    val expires = buffer.getLong(34)
    if (port < 1024 || expires <= now) return null
    return ShotHint(bytes.toHexString(20, 28), InetSocketAddress(source, port), expires)
}

internal class ShotLan(val state: BridgeState, private val prefix: Int) {
    val addresses = listOfNotNull(pairAddress(state.ip4), state.boundV6.firstOrNull()?.takeIf { state.hotspot == null })
    fun accepts(ip: InetAddress) = state.acceptsLocalPair(ip, prefix)
}

internal fun Context.shotLan(state: BridgeState): ShotLan? = localPairPrefix(state)?.let { ShotLan(state, it) }

private fun CoroutineScope.discovery(stage: LanStage, block: suspend () -> Unit) = launch(Dispatchers.IO) {
    try { block() } catch (e: CancellationException) { throw e }
    catch (e: Exception) { Diagnostics.discovery(stage, e) }
}

private suspend fun ShotLan.udp(hint: ShotHint?, emit: (ShotHint) -> Unit = {}) {
    val local = addresses.first()
    val broadcast = state.hotspot?.broadcast() ?: InetAddress.getByName("255.255.255.255")
    DatagramSocket(null).use { socket ->
        state.wifiNetwork?.bindSocket(socket)
        socket.broadcast = true
        socket.bind(if (hint != null) InetSocketAddress(PORT) else InetSocketAddress(local, 0))
        socket.soTimeout = 250
        val data = ByteArray(SIZE + 1)
        val packet = DatagramPacket(data, data.size)
        val random = SecureRandom()
        val nonce = ByteArray(16)
        while (currentCoroutineContext().isActive) {
            if (hint == null) {
                random.nextBytes(nonce)
                socket.send(DatagramPacket(shotQuery(nonce), SIZE, broadcast, PORT))
            }
            val until = SystemClock.elapsedRealtime() + 3000
            var budget = 96
            while (budget-- > 0 && SystemClock.elapsedRealtime() < until) {
                currentCoroutineContext().ensureActive()
                packet.length = data.size
                try { socket.receive(packet) } catch (_: SocketTimeoutException) { continue }
                currentCoroutineContext().ensureActive()
                if (packet.length != SIZE || !accepts(packet.address)) continue
                if (hint != null) {
                    if (shotNow() >= hint.expires) return
                    val response = shotReply(data.copyOf(SIZE), hint) ?: continue
                    socket.send(DatagramPacket(response, SIZE, packet.socketAddress))
                } else if (packet.port == PORT) {
                    shotHint(data.copyOf(SIZE), nonce, packet.address, shotNow())?.let(emit)
                }
            }
            delay((until - SystemClock.elapsedRealtime()).coerceAtLeast(0))
        }
    }
}

internal suspend fun ShotLan.advertise(app: Context, ready: ShotStage.Ready) = coroutineScope {
    for (ep in ready.qr.endpoints) {
        val hint = ShotHint(ready.id, ep, ready.qr.expires)
        if (ep.address is Inet4Address) discovery(LanStage.UDP_PAIR) { udp(hint) }
        val label = "FT-${hint.id}-" + if (ep.address is Inet6Address) "6" else "4"
        val wifi = state.wifiNetwork
        if (Build.VERSION.SDK_INT >= 34 && wifi != null) discovery(LanStage.MDNS_REGISTER) {
            val manager = app.getSystemService(NsdManager::class.java)
            val info = NsdServiceInfo().apply {
                serviceType = SERVICE
                serviceName = label
                network = wifi
                port = ep.port
                hostAddresses = listOf(ep.address)
                setAttribute("v", "1")
                setAttribute("exp", hint.expires.toString())
            }
            Discovery.Announcement(manager).use {
                manager.registerService(info, NsdManager.PROTOCOL_DNS_SD, it)
                awaitCancellation()
            }
        }
        discovery(LanStage.MDNS_REGISTER) { announceRecords(label, hint) }
    }
}

private fun mdnsRecords(label: String, hint: ShotHint, ttl: Int): ByteArray {
    fun fields(vararg values: String) = values.fold(byteArrayOf()) { bytes, text ->
        val raw = text.encodeToByteArray()
        bytes + raw.size.toByte() + raw
    }
    val service = fields("_flitkin-oneshot", "_tcp", "local") + 0.toByte()
    val name = fields(label) + service
    val host = fields(label, "local") + 0.toByte()
    val result = ByteArrayOutputStream()
    DataOutputStream(result).use { out ->
        out.write("000084000000000400000000".hexToByteArray())
        fun record(key: ByteArray, type: Int, body: ByteArray) {
            out.write(key)
            out.writeShort(type)
            out.writeShort(1)
            out.writeInt(ttl)
            out.writeShort(body.size)
            out.write(body)
        }
        record(service, 12, name)
        record(name, 33, ByteBuffer.allocate(6).putInt(0).putShort(hint.endpoint.port.toShort()).array() + host)
        record(name, 16, fields("v=1", "exp=${hint.expires}"))
        record(host, if (hint.endpoint.address is Inet4Address) 1 else 28, hint.endpoint.address.address)
    }
    return result.toByteArray()
}

private suspend fun ShotLan.announceRecords(label: String, hint: ShotHint) {
    val ip = hint.endpoint.address
    val iface = NetworkInterface.getByInetAddress(ip) ?: return
    val group = if (ip is Inet4Address) InetAddress.getByName("224.0.0.251")
        else Inet6Address.getByAddress(null, InetAddress.getByName("ff02::fb").address, iface)
    MulticastSocket(null).use { socket ->
        state.wifiNetwork?.bindSocket(socket)
        socket.reuseAddress = true
        socket.bind(InetSocketAddress(ip, 5353))
        socket.networkInterface = iface
        socket.timeToLive = 255
        fun send(bytes: ByteArray) = socket.send(DatagramPacket(bytes, bytes.size, group, 5353))
        val answer = mdnsRecords(label, hint, 10)
        try {
            while (currentCoroutineContext().isActive && shotNow() < hint.expires) {
                send(answer)
                delay(3000)
            }
        } finally { send(mdnsRecords(label, hint, 0)) }
    }
}

internal suspend fun ShotLan.browse(app: Context, update: (List<List<ShotHint>>) -> Unit) = coroutineScope {
    val replies = Channel<ShotHint>(32)
    val udp = linkedMapOf<String, ShotHint>()
    val services = linkedMapOf<String, ShotHint>()
    discovery(LanStage.UDP_PAIR) { udp(null) { replies.trySend(it) } }
    val wifi = state.wifiNetwork
    val manager = app.getSystemService(NsdManager::class.java)
    val browser = if (Build.VERSION.SDK_INT >= 34 && wifi != null && manager != null) {
        LanBrowser(manager, wifi, app.mainExecutor, prefix = "FT-", lost = { services.remove(it.serviceName) }) { info ->
            val (id, family) = instance.matchEntire(info.serviceName)?.destructured ?: return@LanBrowser
            val expires = info.attributes["exp"]?.decodeToString()?.toLongOrNull() ?: return@LanBrowser
            if (expires <= shotNow() || info.port !in 1024..65535 || info.network != wifi ||
                info.attributes["v"]?.decodeToString() != "1") return@LanBrowser
            val ip = info.hostAddresses.firstOrNull { (it is Inet6Address) == (family == "6") && accepts(it) }
                ?: return@LanBrowser
            services[info.serviceName] = ShotHint(id, InetSocketAddress(ip, info.port), expires)
        }
    } else null
    try {
        if (Build.VERSION.SDK_INT >= 34) runCatching { browser?.start(SERVICE) }
            .onFailure { Diagnostics.discovery(LanStage.MDNS_BROWSE, it) }
        while (isActive) {
            val now = shotNow()
            udp.values.removeAll { it.expires <= now }
            services.values.removeAll { it.expires <= now }
            for (i in 1..32) {
                val hint = replies.tryReceive().getOrNull() ?: break
                if (hint.expires > now && (udp.size < 32 || hint.id in udp))
                    udp[hint.id] = hint.copy(expires = minOf(now + 10, hint.expires))
            }
            update((udp.values + services.values).distinctBy { it.id to (it.endpoint.address is Inet6Address) }
                .groupBy { it.id }.values.take(32).map { row -> row.sortedBy { it.endpoint.address.address.size } })
            delay(250)
        }
    } finally {
        if (Build.VERSION.SDK_INT >= 34) browser?.close()
        replies.cancel()
    }
}
