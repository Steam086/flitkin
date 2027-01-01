package com.flitkin.bridge

import android.content.Context
import android.os.SystemClock
import java.io.*
import java.net.*
import java.security.MessageDigest
import java.security.SecureRandom
import javax.net.ssl.*
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.map

internal fun phoneChannel(plain: Socket, tls: SSLContext, remote: InetAddress, pin: String, kind: Int): SSLSocket {
    plain.connect(InetSocketAddress(remote, Relay.PORT), 4000)
    val socket = tls.socketFactory.createSocket(plain, remote.hostAddress, Relay.PORT, true) as SSLSocket
    socket.enabledProtocols = arrayOf("TLSv1.3")
    socket.soTimeout = 6000
    socket.tcpNoDelay = true
    socket.enableData()
    socket.startHandshake()
    check(pinOf(socket.session.peerCertificates.first().encoded) == pin)
    socket.openData(kind, mobile = true)
    return socket
}

internal fun phoneQuery(key: ByteArray, nonce: ByteArray): ByteArray =
    "FK3?".encodeToByteArray() + nonce + signDiscovery(key, "FlitKin/3/find", nonce)

internal fun validPhoneReply(key: ByteArray, query: ByteArray, reply: ByteArray, source: InetAddress): Boolean {
    if (reply.size != 52 || !source.address.contentEquals(reply.copyOf(4))) return false
    val mac = signDiscovery(key, "FlitKin/3/here", query.copyOfRange(4, 20), reply.copyOf(20))
    return MessageDigest.isEqual(mac, reply.copyOfRange(20, 52))
}

internal class PhoneLinks(private val app: Context, private val link: WifiLink,
    private val prefix: () -> Int?, private val notices: LanNotices, private val power: PowerPolicy, private val receive: (SSLSocket, DataInputStream, DataOutputStream, Computer, FolderCall?) -> Boolean
) : Closeable {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val workers = mutableMapOf<String, Worker>()
    private val local = link.local
    private val routes = java.util.concurrent.ConcurrentHashMap<String, InetAddress>()

    fun start(maintain: Boolean) {
        notices.onMobile = ::hint
        Outbox.attach(this)
        ClipSync.current?.let { clips ->
            clips.outbound(scope, Computers.all.map { peers ->
                peers.filter { it.mobile && it.lanAllowed && it.clipSync and 15 != 0 && Identity.fingerprint() < it.pin }
            }) { peer ->
                Socket().use { plain ->
                    dial(peer, checkNotNull(Computers.keys[peer.pin]), plain, ClipWire.CHANNEL) {
                        clips.serve(it, peer.pin, inbound = false)
                    }
                }
            }
        }
        if (!maintain) return
        scope.launch { Computers.all.collect { update(it.filter(Computer::mobile)) } }
    }

    @Synchronized private fun update(peers: List<Computer>) {
        if (!scope.isActive) return
        val pins = peers.map { it.pin }.toSet()
        for (pin in workers.keys - pins) workers.remove(pin)?.close()
        for (peer in peers) {
            val worker = workers.getOrPut(peer.pin) { Worker(peer) }
            if (worker.peer.phoneAddress != peer.phoneAddress) {
                worker.hints.trySend(InetAddress.getByName(peer.phoneAddress))
            }
        }
    }

    @Synchronized fun hint(pin: String, remote: InetAddress) {
        workers[pin]?.hints?.trySend(remote)
    }

    @Synchronized override fun close() {
        notices.onMobile = null
        scope.cancel()
        Outbox.detach(this)
        workers.values.forEach { it.close() }
        workers.clear()
    }

    private fun nearby(remote: InetAddress) = remote != local && remote.isSiteLocalAddress &&
        sameSubnet(local, remote, prefix()) && link.hotspot?.allows(remote) != false

    private fun allowed(pin: String, key: ByteArray, kind: Int) =
        scope.isActive && Computers.keys[pin]?.contentEquals(key) == true &&
            Computers.all.value.any { it.pin == pin && it.mobile && permitted(it, false, kind, 0) }

    private fun discover(pin: String, key: ByteArray, standby: Boolean = false): LanCandidate? {
        notices.take(pin, key)?.let { return it }
        val result = try {
            queryPhone(pin, key, standby)
        } catch (e: IOException) {
            if (scope.isActive) Diagnostics.discovery(LanStage.UDP_PHONE, e)
            null
        }
        if (result != null) return result
        notices.take(pin, key)?.let { return it }
        if (standby) notices.browse(phonesOnly = true, idle = power.idle.value)
        return null
    }

    private fun queryPhone(pin: String, key: ByteArray, standby: Boolean): LanCandidate? {
        val query = phoneQuery(key, ByteArray(16).also(SecureRandom()::nextBytes))
        DatagramSocket(null).use { udp ->
            link.network?.bindSocket(udp)
            udp.broadcast = true
            udp.bind(InetSocketAddress(local, 0))
            val cached = Computers.lastLAN(app, pin)?.takeIf(::nearby)
            val start = SystemClock.elapsedRealtime()
            var broadcastAt = start
            if (cached != null && !standby) {
                try {
                    udp.send(DatagramPacket(query, query.size, cached, 27483))
                    broadcastAt += 100
                } catch (e: IOException) {
                    if (scope.isActive) Diagnostics.warn(LogEvent.LAN_RETRY, e)
                }
            }
            val packet = DatagramPacket(ByteArray(53), 53)
            var sent = false
            while (scope.isActive) {
                notices.take(pin, key)?.let { return it }
                val now = SystemClock.elapsedRealtime()
                val left = start + 1400 - now
                if (left <= 0) return null
                if (!sent && now >= broadcastAt) {
                    if (!standby) notices.browse(phonesOnly = true)
                    val target = link.hotspot?.broadcast() ?: InetAddress.getByName("255.255.255.255")
                    udp.send(DatagramPacket(query, query.size, target, 27483))
                    sent = true
                }
                udp.soTimeout = when {
                    !sent -> broadcastAt - now
                    standby -> left
                    else -> minOf(left, 100L)
                }.toInt()
                packet.length = 53
                try { udp.receive(packet) } catch (_: SocketTimeoutException) { continue }
                if (packet.length == 52 && nearby(packet.address) &&
                    validPhoneReply(key, query, packet.data.copyOf(52), packet.address))
                    return LanCandidate(packet.address, if (sent) HistoryValue.BROADCAST.stored else HistoryValue.UNICAST.stored)
            }
            return null
        }
    }

    fun sendOnce(peer: Computer, key: ByteArray, plain: Socket) = dial(peer, key, plain, TAIL_UPLOAD) {
        Outbox.phoneReady(app, this, plain, it, peer.pin, power)
    }

    fun browse(call: FolderCall, plain: Socket) {
        val peer = call.peer
        dial(peer, checkNotNull(Computers.keys[peer.pin]), plain, FOLDER_CHANNEL) { socket ->
            val input = DataInputStream(socket.inputStream)
            val output = DataOutputStream(socket.outputStream)
            call.exchange(socket, Bridge.state.value.localRoute, input, output, power) {
                receive(socket, input, output, peer, it)
            }
        }
    }

    private fun dial(peer: Computer, key: ByteArray, plain: Socket, kind: Int, use: (SSLSocket) -> Unit) {
        val pin = peer.pin
        check(allowed(pin, key, kind))
        val started = SystemClock.elapsedRealtime()
        val found = notices.take(pin, key) ?: routes.remove(pin)?.let { LanCandidate(it, HistoryValue.CACHE.stored) } ?: discover(pin, key)
        val remote = found?.ip ?: Computers.lastLAN(app, pin) ?: InetAddress.getByName(checkNotNull(peer.phoneAddress))
        check(nearby(remote) && scope.isActive && !plain.isClosed)
        val tls = Identity.create(app, pin)
        link.network?.bindSocket(plain)
        plain.bind(InetSocketAddress(local, 0))
        phoneChannel(plain, tls, remote, pin, kind).use { socket ->
            check(Computers.sessions.attach(socket, pin) { allowed(pin, key, kind) })
            try {
                if (kind != ClipWire.CHANNEL) {
                    Computers.learnLAN(app, socket, pin, remote, found?.method ?: HistoryValue.CACHE.stored, started)
                    routes[pin] = remote
                }
                use(socket)
            } finally { Computers.sessions.detach(socket) }
        }
    }

    private inner class Worker(val peer: Computer) : Closeable {
        val hints = Channel<InetAddress>(Channel.CONFLATED)
        @Volatile private var current: Socket? = null
        @Volatile private var channel: SSLSocket? = null
        private val job = scope.launch {
            var address = Computers.lastLAN(app, peer.pin) ?: InetAddress.getByName(peer.phoneAddress)
            var method = HistoryValue.CACHE.stored
            var failures = 0
            var connected = false
            val tls by lazy { Identity.create(app, peer.pin) }
            while (isActive) {
                var offered = false
                var readyAt: Long? = null
                val started = SystemClock.elapsedRealtime()
                try {
                    val key = Computers.keys[peer.pin] ?: return@launch
                    check(allowed(peer.pin, key, TAIL_STANDBY))
                    if (failures > 0 || !nearby(address)) {
                        val found = discover(peer.pin, key, standby = true)
                        if (found != null) { address = found.ip; method = found.method }
                    }
                    check(nearby(address))
                    Socket().use { plain ->
                        current = plain
                        ensureActive()
                        link.network?.bindSocket(plain)
                        plain.bind(InetSocketAddress(local, 0))
                        phoneChannel(plain, tls, address, peer.pin, TAIL_STANDBY).use { socket ->
                            channel = socket
                            check(Computers.sessions.attach(socket, peer.pin) { isActive && allowed(peer.pin, key, TAIL_STANDBY) })
                            try {
                                val input = DataInputStream(socket.inputStream)
                                val output = DataOutputStream(socket.outputStream)
                                Computers.learnLAN(app, socket, peer.pin, address, method, started)
                                if (!connected) Diagnostics.info(LogEvent.LAN)
                                connected = true
                                readyAt = SystemClock.elapsedRealtime()
                                routes[peer.pin] = address
                                socket.soTimeout = 75000
                                check(awaitOffer(input, output))
                                socket.soTimeout = 45000
                                val sender = Computers.all.value.firstOrNull { it.pin == peer.pin } ?: return@launch
                                receive(socket, input, output, sender, null)
                                offered = true
                            } finally { Computers.sessions.detach(socket) }
                        }
                    }
                } catch (e: CancellationException) { throw e }
                  catch (e: Exception) {
                      connected = false
                      if (isActive && failures == 0)
                          Diagnostics.warn(if (readyAt == null) LogEvent.LAN_RETRY else LogEvent.LAN_LOST, e)
                  }
                finally { channel = null; current = null }
                if (offered || readyAt?.let { SystemClock.elapsedRealtime() - it >= 30_000L } == true) failures = 0
                if (offered) continue
                if (readyAt != null) routes.remove(peer.pin, address)
                val hint = StandbyRetry.PHONE.await(failures++, hints, power.idle)
                if (hint != null && nearby(hint)) {
                    address = hint
                    method = Computers.keys[peer.pin]?.let { notices.take(peer.pin, it) }
                        ?.takeIf { it.ip == hint }?.method ?: HistoryValue.INBOUND.stored
                    failures = 0
                }
            }
        }

        override fun close() {
            job.cancel()
            channel?.let(Computers.sessions::detach)
            current?.closeQuietly()
        }
    }
}

internal fun awaitOffer(input: DataInputStream, output: DataOutputStream): Boolean = nextOffer(input, output) == TAIL_UPLOAD

internal fun nextOffer(input: DataInputStream, output: DataOutputStream): Int {
    while (true) {
        val frame = input.standbyFrame()
        when (frame.type) {
            PING -> output.standby(PONG)
            OFFER -> return frame.code
            else -> return -1
        }
    }
}
