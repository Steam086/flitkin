package com.flitkin.bridge

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.SystemClock
import androidx.core.content.edit
import java.io.Closeable
import java.io.IOException
import java.net.*
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import kotlin.concurrent.thread
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.collectLatest

private const val MAX_MDNS_PHONE_PROOFS = 32

internal fun announcementPeers(peers: List<Computer>) =
    peers.filter { it.mobile && it.lanAllowed }.take(MAX_MDNS_PHONE_PROOFS)

internal fun signDiscovery(key: ByteArray, label: String, vararg parts: ByteArray): ByteArray {
    val mac = Mac.getInstance("HmacSHA256")
    mac.init(SecretKeySpec(key, "HmacSHA256"))
    mac.update(label.encodeToByteArray())
    parts.forEach { mac.update(it) }
    return mac.doFinal()
}

internal fun findKey(query: ByteArray, keys: Collection<ByteArray>): ByteArray? {
    if (query.size != 52 || !query.copyOf(4).contentEquals("FK3?".encodeToByteArray())) return null
    val nonce = query.copyOfRange(4, 20)
    val tag = query.copyOfRange(20, 52)
    return keys.firstOrNull { MessageDigest.isEqual(signDiscovery(it, "FlitKin/3/find", nonce), tag) }
}

internal fun addressReply(key: ByteArray, query: ByteArray, local: InetAddress, v6: Inet6Address?): ByteArray {
    val body = local.address + (v6?.address ?: ByteArray(16))
    return body + signDiscovery(key, "FlitKin/3/here", query.copyOfRange(4, 20), body)
}

internal class DiscoveryBudget {
    private var window = 0L
    private var modern = 0

    fun accept(size: Int, now: Long): Boolean {
        if (now - window >= 1000) {
            window = now
            modern = 0
        }
        return when (size) {
            52, NOTICE_SIZE -> ++modern <= 32
            else -> false
        }
    }
}

internal class DiscoveryListener : Closeable {
    private var closed = false
    private var worker: Thread? = null
    private var socket: DatagramSocket? = null

    @Synchronized fun ensure(read: (DatagramSocket) -> Unit) {
        if (closed || worker?.isAlive == true) return
        worker = thread(name = "flitkin-find") {
            try {
                DatagramSocket(null).use { current ->
                    synchronized(this) {
                        if (closed) return@thread
                        socket = current
                    }
                    read(current)
                }
            } catch (e: IOException) {
                Diagnostics.discovery(LanStage.UDP_OPEN, e)
            } catch (e: SecurityException) {
                Diagnostics.discovery(LanStage.UDP_OPEN, e)
            } finally {
                synchronized(this) { socket = null }
            }
        }
    }

    @Synchronized override fun close() {
        closed = true
        socket?.close()
    }
}

internal class Discovery(
    private val context: Context, private val link: WifiLink, private val power: PowerPolicy
) : Closeable {
    val notices = LanNotices(context, link, power)
    private val nsd = context.getSystemService(NsdManager::class.java)
    private val prefs = context.getSharedPreferences("discovery", Context.MODE_PRIVATE)
    private val encoder = Base64.getUrlEncoder().withoutPadding()
    private val key = prefs.getString("key", null)?.let { Base64.getUrlDecoder().decode(it) }
        ?: ByteArray(32).also {
            SecureRandom().nextBytes(it)
            prefs.edit { putString("key", encoder.encodeToString(it)) }
        }
    private val local = link.local
    private val ticket = ticket()
    @Volatile private var closed = false
    @Volatile var udpNetworkRestricted = false
        private set
    private var announcement: Job? = null
    private val queries = DiscoveryListener()
    val prefix get() = link.prefix

    private fun ticket(): String {
        val body = ByteBuffer.allocate(32).put(ByteArray(12).also(SecureRandom()::nextBytes))
            .put(local.address).put(link.v6?.address ?: ByteArray(16)).array()
        return encoder.encodeToString(body + signDiscovery(key, "FlitKin/1", body).copyOf(16))
    }

    fun start() {
        notices.start()
        if (link.network != null && Build.VERSION.SDK_INT >= 34 && nsd != null) {
            announcement = CoroutineScope(Dispatchers.IO).launch {
                Computers.discoveryKeys.collectLatest { keys ->
                    if (keys.isEmpty()) return@collectLatest
                    val info = NsdServiceInfo().apply {
                        serviceType = "_flitkin._tcp."
                        serviceName = "FK-" + ticket.take(12)
                        network = link.network
                        port = Relay.PORT
                        setAttribute("fk1", ticket)
                        announcementPeers(Computers.all.value)
                            .forEachIndexed { index, p ->
                                keys[p.pin]?.let { setAttribute("p$index", mobileProof(it, ticket).decodeToString()) }
                            }
                    }
                    Announcement(nsd).use { listener ->
                        runCatching { nsd.registerService(info, NsdManager.PROTOCOL_DNS_SD, listener) }
                            .onFailure { Diagnostics.discovery(LanStage.MDNS_REGISTER, it) }
                        awaitCancellation()
                    }
                }
            }
        }
        checkListener()
    }

    fun checkListener() {
        if (!closed && prefix != null) queries.ensure(::answer)
    }

    private fun answer(socket: DatagramSocket) {
        var stage = LanStage.UDP_OPEN
        try {
            if (closed) return
            val lan = prefix ?: return
            stage = LanStage.UDP_SELECT
            socket.bindLanDiscovery(local, 27483, { failure ->
                udpNetworkRestricted = failure != null
                if (failure != null) Diagnostics.discovery(stage, failure)
                stage = LanStage.UDP_BIND
            }) { link.network?.bindSocket(it) }
            val buf = ByteArray(NOTICE_SIZE + 1)
            val ask = DatagramPacket(buf, buf.size)
            fun reply(data: ByteArray) {
                try {
                    socket.send(DatagramPacket(data, data.size, ask.address, ask.port))
                } catch (e: IOException) {
                    if (!closed) Diagnostics.discovery(LanStage.UDP_REPLY, e)
                }
            }
            val replies = mutableMapOf<ByteArray, Long>()
            val budget = DiscoveryBudget()
            while (!closed) {
                ask.length = buf.size
                stage = LanStage.UDP_RECEIVE
                socket.receive(ask)
                val now = SystemClock.elapsedRealtime()
                if (closed || !sameSubnet(local, ask.address, lan) || !ask.address.isSiteLocalAddress ||
                    ask.port == 0) continue
                if (link.hotspot?.allows(ask.address) == false || !budget.accept(ask.length, now)) continue
                val query = buf.copyOf(ask.length)
                if (ask.length == NOTICE_SIZE) {
                    notices.receive(query, ask.address)
                    continue
                }
                val keys = Computers.keys.values
                val peer = findKey(query, keys) ?: continue
                if (now - (replies[peer] ?: -500L) < 500) continue
                replies.keys.retainAll(keys.toSet())
                replies[peer] = now
                reply(addressReply(peer, query, local, link.v6))
            }
        } catch (e: IOException) {
            if (!closed) Diagnostics.discovery(stage, e)
        } catch (e: SecurityException) { Diagnostics.discovery(stage, e) }
    }

    internal class Announcement(private val manager: NsdManager) : NsdManager.RegistrationListener, Closeable {
        private var closed = false
        private var registered = false
        @Synchronized override fun onServiceRegistered(info: NsdServiceInfo) {
            registered = true
            if (closed) close()
        }
        override fun onRegistrationFailed(info: NsdServiceInfo, code: Int) {
            Diagnostics.note(LogEvent.DISCOVERY, LanStage.MDNS_REGISTER, "mdns_failed", systemCode = code)
        }
        override fun onServiceUnregistered(info: NsdServiceInfo) = Unit
        override fun onUnregistrationFailed(info: NsdServiceInfo, code: Int) {
            Diagnostics.note(LogEvent.DISCOVERY, LanStage.MDNS_UNREGISTER, "mdns_failed", systemCode = code)
        }
        @Synchronized override fun close() {
            closed = true
            if (registered) {
                registered = false
                runCatching { manager.unregisterService(this) }
                    .onFailure { Diagnostics.discovery(LanStage.MDNS_UNREGISTER, it) }
            }
        }
    }

    override fun close() {
        closed = true
        notices.close()
        queries.close()
        announcement?.cancel()
    }
}

internal fun sameSubnet(local: InetAddress, peer: InetAddress, bits: Int?): Boolean {
    if (bits == null || bits !in 1..32 || local !is Inet4Address || peer !is Inet4Address) return false
    val diff = ByteBuffer.wrap(local.address).int xor ByteBuffer.wrap(peer.address).int
    return (diff ushr (32 - bits)) == 0
}
