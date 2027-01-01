package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.SystemClock
import java.io.*
import java.net.*
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.drop
import kotlinx.coroutines.flow.map

private const val TAIL_PORT = 27484
internal const val TAIL_PROBE = 0
internal const val TAIL_UPLOAD = 1
internal const val TAIL_STANDBY = 2
internal const val TAIL_BROWSE = 3
internal const val TAIL_WAKE_TIMEOUT_MS = 1_500L
internal const val TAIL_FRESH_MS = 25_000L

internal class TailConnectionFailure(@param:androidx.annotation.StringRes val reason: Int) : IllegalStateException() {
    override val message get() = tr(reason)
}

internal fun Throwable?.identityFailure() = generateSequence(this) { it.cause }.take(8).any {
    it is java.security.cert.CertificateException || it is javax.net.ssl.SSLPeerUnverifiedException
}

internal fun SSLSocket.verifyDesktop(pin: String, beforePin: () -> Unit = {}) {
    enabledProtocols = arrayOf("TLSv1.3")
    soTimeout = 10000
    tcpNoDelay = true
    enableData()
    startHandshake()
    checkDataProtocol()
    beforePin()
    if (pinOf(session.peerCertificates.first().encoded) != pin)
        throw javax.net.ssl.SSLPeerUnverifiedException("Unexpected peer")
}

internal data class TailNetwork(val network: Network, val needsCellularConsent: Boolean) {
    fun allows(route: TailRoute) = !needsCellularConsent || route.cellular

    fun standby(peer: Computer) = peer.permanent && !peer.mobile &&
        peer.route?.let { it.enabled && it.receive && allows(it) } == true
}

internal data class TailBinding(val pin: String, val route: TailRoute, val network: Network) {
    fun valid(peer: Computer?, path: TailNetwork?) = peer?.pin == pin && peer.permanent && !peer.mobile &&
        peer.route == route && path?.network == network && path.allows(route)
}

internal fun tailNetwork(net: Network, caps: NetworkCapabilities?): TailNetwork? {
    if (caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) != true) return null
    val wifi = caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
    val mobile = caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR)
    return TailNetwork(net, !allowedNetwork(true, wifi, mobile, false))
}

internal class TailNetworks {
    private var current: Network? = null
    var path: TailNetwork? = null
        private set

    fun available(network: Network?): Boolean {
        if (current == network) return false
        current = network
        return update(null)
    }

    fun lost(network: Network) = current == network && available(null)
    fun capabilities(network: Network, caps: NetworkCapabilities?) =
        current == network && update(tailNetwork(network, caps))

    private fun update(next: TailNetwork?): Boolean {
        if (next == path) return false
        path = next
        return true
    }
}

internal fun TailNetwork?.requireAllowed(route: TailRoute): TailNetwork {
    if (this == null) throw TailConnectionFailure(R.string.check_vpn)
    if (!allows(route)) throw TailConnectionFailure(R.string.tail_mobile_blocked)
    return this
}

private fun tailSocket(app: Context, pin: String, route: TailRoute, plain: Socket, op: Int,
                       target: Network? = null, streaming: Boolean = false,
                       networkInfo: ((NetworkCapabilities?) -> Unit)? = null,
                       block: (SSLSocket) -> Unit) {
    require(tailHost(route.host)) { tr(R.string.tail_address_required) }
    val cm = app.getSystemService(ConnectivityManager::class.java)
    val net = cm.activeNetwork ?: throw TailConnectionFailure(R.string.no_network)
    check(target == null || net == target)
    tailNetwork(net, cm.getNetworkCapabilities(net)).requireAllowed(route)
    val candidates = net.tailAddresses(route.host)
    val ip = candidates.firstOrNull() ?: throw TailConnectionFailure(R.string.no_tail_address)
    net.bindSocket(plain)
    plain.connect(InetSocketAddress(ip, TAIL_PORT), 5000)
    val tls = Identity.create(app, pin)
    (tls.socketFactory.createSocket(plain, ip.hostAddress, TAIL_PORT, true) as SSLSocket).use { socket ->
        socket.verifyDesktop(pin)
        check(cm.activeNetwork == net)
        tailNetwork(net, cm.getNetworkCapabilities(net)).requireAllowed(route)
        check(Computers.sessions.attach(socket, pin) {
            Computers.all.value.any { it.pin == pin && it.permanent && !it.mobile && (op == TAIL_PROBE || it.route == route) }
        })
        try {
            networkInfo?.invoke(cm.getNetworkCapabilities(net))
            socket.openData(op, streaming = streaming)
            block(socket)
        } finally { Computers.sessions.detach(socket) }
    }
}

internal suspend fun probeTail(app: Context, pin: String, route: TailRoute, expected: Computer? = null): TailTest {
    val peer = Computers.all.value.single { it.pin == pin && it.permanent && !it.mobile }
    check(expected == null || peer == expected && peer.route == route)
    val start = System.nanoTime()
    var network = R.string.vpn
    lateinit var result: TailTest
    tailSetup(app, route) { net, plain, recheck ->
        check(Computers.all.value.contains(peer))
        tailSocket(app, pin, route, plain, TAIL_PROBE, net, networkInfo = { caps ->
            recheck()
            check(Computers.all.value.contains(peer))
            network = when {
                caps == null -> R.string.vpn
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> R.string.vpn_mobile
                caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> R.string.vpn_wifi
                caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> R.string.vpn_ethernet
                else -> R.string.vpn
            }
        }) { socket ->
            val input = DataInputStream(socket.inputStream)
            val elapsed = (System.nanoTime() - start) / 1_000_000
            val details = requestDetails(input, socket.outputStream, route)
            recheck()
            Computers.sessions.requireActive(socket)
            check(Computers.all.value.contains(peer))
            result = TailTest(network, socket.inetAddress.hostAddress.orEmpty(), elapsed, details)
        }
    }
    return result
}

internal fun interface TailSender {
    fun send(peer: Computer, plain: Socket)
    fun browse(call: FolderCall, plain: Socket) { throw IOException("Browsing unavailable") }
}

internal class TailStandby(private val pin: String, mode: RouteMode) {
    private val automatic = mode == RouteMode.AUTO
    private var paused = automatic
    private var idle: Socket? = null
    val wake = Channel<Unit>(Channel.CONFLATED)

    suspend fun watch(states: Flow<BridgeState>) {
        if (!automatic) return
        states.map { pin in it.online }.distinctUntilChanged().collectLatest { online ->
            delay(1000)
            setPaused(online)
            if (online) Outbox.watchStandby(pin)
        }
    }

    private fun setPaused(online: Boolean) {
        val cancel = synchronized(this) {
            if (paused == online) return
            paused = online
            idle.also { idle = null }
        }
        cancel?.closeQuietly()
        wake.trySend(Unit)
    }

    @Synchronized fun open(): Socket? {
        if (paused) return null
        return Socket().also { idle = it }
    }

    @Synchronized fun detach(socket: Socket): Boolean {
        if (idle !== socket) return false
        idle = null
        return true
    }
}

internal class TailStandbySession(
    private val socket: Socket,
    private val input: DataInputStream,
    private val output: DataOutputStream,
    private val screenReports: Boolean,
    private val pin: String,
    private val scope: CoroutineScope,
    private val now: () -> Long = { SystemClock.elapsedRealtime() },
    private val wakeTimeoutMs: Long = TAIL_WAKE_TIMEOUT_MS,
    private val freshMs: Long = TAIL_FRESH_MS,
    private val onPoll: () -> Unit = { ClipSync.current?.onTailPoll(pin) }
) {
    private val writeLock = Any()
    @Volatile var asleep: Boolean = false
        private set
    @Volatile var wakeFailed: Boolean = false
        private set
    internal val probing get() = synchronized(writeLock) { pendingWake != null }
    private var claimed = false
    private var lastActivityAt = now()
    private var pendingWake: CompletableDeferred<Boolean>? = null

    fun start(initiallyIdle: Boolean) {
        if (screenReports && initiallyIdle) enterSleep()
        else runCatching { socket.soTimeout = 75_000 }
    }

    fun onIdleChanged(idle: Boolean) {
        if (!screenReports) return
        if (idle) enterSleep() else wake(force = false)
    }

    fun checkLiveness() {
        if (!screenReports) return
        wake(force = false)
    }

    private fun enterSleep() {
        val cancel: CompletableDeferred<Boolean>?
        synchronized(writeLock) {
            if (claimed || asleep || socket.isClosed) return
            asleep = true
            cancel = pendingWake
            pendingWake = null
        }
        cancel?.complete(false)
        runCatching { socket.soTimeout = 0 }
        scope.launch {
            try {
                synchronized(writeLock) {
                    if (claimed || !asleep || socket.isClosed) return@launch
                    Computers.sessions.requireActive(socket)
                    output.standby(SCREEN, Outbox.SCREEN_SLEEP)
                }
            } catch (_: IOException) {
                socket.closeQuietly()
            }
        }
    }

    private fun wake(force: Boolean) {
        val pong: CompletableDeferred<Boolean>
        synchronized(writeLock) {
            if (claimed || socket.isClosed || pendingWake != null) return
            if (!asleep && !force && now() - lastActivityAt < freshMs) return
            asleep = false
            pong = CompletableDeferred()
            pendingWake = pong
        }
        runCatching { socket.soTimeout = 75_000 }
        scope.launch {
            launch {
                try {
                    synchronized(writeLock) {
                        if (claimed || pendingWake !== pong || socket.isClosed) return@launch
                        Computers.sessions.requireActive(socket)
                        output.standby(SCREEN, Outbox.SCREEN_ACTIVE)
                    }
                } catch (_: IOException) {
                    pong.complete(false)
                }
            }
            val alive = withTimeoutOrNull(wakeTimeoutMs) { pong.await() } == true
            val stale = synchronized(writeLock) {
                if (pendingWake === pong) pendingWake = null
                !alive && !claimed && !asleep
            }
            if (stale) {
                wakeFailed = true
                socket.closeQuietly()
            }
        }
    }

    fun awaitOffer(): Int {
        while (true) {
            val frame = try {
                input.standbyFrame()
            } catch (e: SocketTimeoutException) {
                if (screenReports && asleep) {
                    runCatching { socket.soTimeout = 0 }
                    continue
                }
                throw e
            }
            when (frame.type) {
                PING -> {
                    val notifyPoll: Boolean
                    synchronized(writeLock) {
                        if (claimed) return -1
                        lastActivityAt = now()
                        notifyPoll = !asleep
                        output.standby(PONG)
                    }
                    if (notifyPoll) onPoll()
                }
                SCREEN_ACK -> {
                    if (!screenReports || frame.code != Outbox.SCREEN_ACTIVE) return finish(-1)
                    val pong = synchronized(writeLock) {
                        lastActivityAt = now()
                        pendingWake.also { pendingWake = null }
                    }
                    pong?.complete(true)
                }
                OFFER -> return finish(frame.code)
                else -> return finish(-1)
            }
        }
    }

    private fun finish(op: Int): Int {
        val pong = synchronized(writeLock) {
            claimed = true
            pendingWake.also { pendingWake = null }
        }
        pong?.complete(op == 1 || op == BROWSE_OFFER)
        return op
    }
}

internal class TailLinks(private val app: Relay, private val power: PowerPolicy) : Closeable, TailSender {
    private val cm = app.getSystemService(ConnectivityManager::class.java)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val workers = mutableMapOf<String, Worker>()
    private val sockets = mutableMapOf<Socket, TailBinding>()
    private val authenticated = mutableMapOf<Socket, SSLSocket>()
    private val networks = TailNetworks()
    private var registered = false
    private val changes = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) = synchronized(this@TailLinks) {
            if (networks.available(network)) refresh()
        }
        override fun onLost(network: Network) = synchronized(this@TailLinks) {
            if (networks.lost(network)) refresh()
        }
        override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) = synchronized(this@TailLinks) {
            if (networks.capabilities(network, caps)) refresh()
        }
    }

    @Synchronized fun start() {
        cm.registerDefaultNetworkCallback(changes)
        registered = true
        cm.activeNetwork?.let {
            networks.available(it)
            networks.capabilities(it, cm.getNetworkCapabilities(it))
        }
        Outbox.attach(this)
        ClipSync.current?.let { clips ->
            clips.outbound(scope, combine(Computers.all, Bridge.state) { peers, state ->
                peers.filter { it.pin in state.tailOnline && it.pin !in state.online && it.route?.receive == true }
            }) { peer ->
                Socket().use { plain ->
                    connect(peer, plain, ClipWire.CHANNEL) { socket ->
                        clips.serve(socket, peer.pin, inbound = false, tail = true)
                    }
                }
            }
        }
        scope.launch {
            try {
                Identity.create(app)
            } catch (e: Exception) {
                Diagnostics.error(LogEvent.IDENTITY, e)
                app.updateRemote { it.copy(errorId = R.string.read_identity_failed) }
                return@launch
            }
            Computers.all.collect { refresh() }
        }
    }

    @Synchronized private fun refresh() {
        if (!scope.isActive) return
        val peers = Computers.all.value.associateBy { it.pin }
        val active = networks.path
        val invalid = sockets.filterValues { !it.valid(peers[it.pin], active) }.keys.toList()
        if (invalid.isNotEmpty()) {
            invalid.forEach {
                sockets.remove(it)
                authenticated.remove(it)?.let(Computers.sessions::detach)
            }
            kotlin.concurrent.thread(name = "flitkin-tail-close") { invalid.forEach { it.closeQuietly() } }
        }
        val desired = peers.filterValues { active?.standby(it) == true }
        for ((pin, worker) in workers.toMap()) {
            if (worker.peer.route != desired[pin]?.route || worker.network != active?.network) {
                workers.remove(pin)
                worker.stop()
            }
        }
        if (active != null) for ((pin, peer) in desired) {
            workers.getOrPut(pin) { Worker(peer, active.network) }
        }
        app.updateRemote { it.copy(tailConfigured = peers.values.any { p -> p.route?.enabled == true }) }
    }

    private fun connect(peer: Computer, plain: Socket, op: Int, expected: Network? = null,
                        streaming: Boolean = false, block: (SSLSocket) -> Unit) {
        val route = checkNotNull(peer.route)
        val network = synchronized(this) {
            check(scope.isActive && route.enabled)
            if (cm.activeNetwork == null) throw TailConnectionFailure(R.string.no_network)
            val active = networks.path.requireAllowed(route)
            check(expected == null || expected == active.network)
            val binding = TailBinding(peer.pin, route, active.network)
            check(binding.valid(Computers.all.value.firstOrNull { it.pin == peer.pin }, active))
            sockets[plain] = binding
            active.network
        }
        try {
            check(!plain.isClosed)
            tailSocket(app, peer.pin, route, plain, op, network, streaming) { socket ->
                synchronized(this) {
                    val current = Computers.all.value.firstOrNull { it.pin == peer.pin }
                    check(scope.isActive && sockets[plain]?.valid(current, networks.path) == true)
                    authenticated[plain] = socket
                }
                block(socket)
            }
        } finally {
            synchronized(this) {
                authenticated.remove(plain)
                sockets.remove(plain)
            }
        }
    }

    override fun send(peer: Computer, plain: Socket) = connect(peer, plain, TAIL_UPLOAD) {
        Outbox.remoteConnected(app, this, plain, it, peer.pin, power)
    }

    override fun browse(call: FolderCall, plain: Socket) = connect(call.peer, plain, TAIL_BROWSE, streaming = call.streaming) { socket ->
        val input = DataInputStream(socket.inputStream)
        val output = DataOutputStream(socket.outputStream)
        call.exchange(socket, "Tailscale", input, output, power) {
            app.receiveFile(socket, input, output, call.peer, power, "Tailscale", app::updateRemote, it)
        }
    }

    private inner class Worker(val peer: Computer, val network: Network) {
        val standby = TailStandby(peer.pin, checkNotNull(peer.route).mode)
        @Volatile private var activeSession: TailStandbySession? = null
        private val job = scope.launch {
            launch { standby.watch(Bridge.state) }
            launch {
                power.idle.drop(1).collect { idle ->
                    activeSession?.onIdleChanged(idle)
                }
            }
            var failures = 0
            var connected = false
            while (isActive) {
                val plain = standby.open()
                if (plain == null) {
                    failures = 0
                    standby.wake.receive()
                    continue
                }
                var offered = false
                var wakeFailed = false
                var readyAt: Long? = null
                try {
                    plain.use {
                        connect(peer, plain, TAIL_STANDBY, network) { socket ->
                            val input = DataInputStream(socket.inputStream)
                            val output = DataOutputStream(socket.outputStream)
                            val session = TailStandbySession(
                                socket, input, output,
                                screenReports = socket.screenWire(),
                                pin = peer.pin, scope = this
                            )
                            activeSession = session
                            session.start(power.idle.value)
                            mark(true)
                            if (!connected) Diagnostics.info(LogEvent.TAIL)
                            connected = true
                            readyAt = SystemClock.elapsedRealtime()
                            val op = try {
                                session.awaitOffer()
                            } finally {
                                activeSession = null
                                wakeFailed = session.wakeFailed
                            }
                            if (op == -1 && connected && isActive && failures == 0) {
                                Diagnostics.warn(LogEvent.TAIL_LOST, java.io.EOFException())
                            }
                            if (op == -1) connected = false
                            if (op != -1 && isActive && standby.detach(plain)) {
                                socket.soTimeout = 45000
                                if (op == BROWSE_OFFER) serveFolder(app, socket, input, output, peer.pin, power, true, plain)
                                else app.remoteReceive(socket, input, output, Computers.all.value.first { it.pin == peer.pin }, power)
                                offered = true
                            }
                        }
                    }
                } catch (e: Exception) {
                    connected = false
                    if (isActive && failures == 0) {
                        Diagnostics.warn(if (readyAt == null) LogEvent.TAIL_RETRY else LogEvent.TAIL_LOST, e)
                    }
                } finally {
                    activeSession = null
                    standby.detach(plain)
                    mark(false)
                }
                if (offered || wakeFailed || readyAt?.let { SystemClock.elapsedRealtime() - it >= 30_000L } == true) failures = 0
                if (!offered && !wakeFailed) StandbyRetry.TAIL.await(failures++, standby.wake, power.idle, power.unlocked)
            }
        }
        private fun mark(online: Boolean) = synchronized(this@TailLinks) {
            if (workers[peer.pin] === this) app.updateRemote {
                it.copy(tailOnline = if (online) it.tailOnline + peer.pin else it.tailOnline - peer.pin)
            }
        }
        fun stop() {
            job.cancel()
            app.updateRemote { it.copy(tailOnline = it.tailOnline - peer.pin) }
        }
    }

    override fun close() {
        Outbox.detach(this)
        val pending = synchronized(this) {
            scope.cancel()
            workers.clear()
            authenticated.values.forEach(Computers.sessions::detach)
            sockets.keys.toList()
        }
        if (pending.isNotEmpty()) kotlin.concurrent.thread(name = "flitkin-tail-close") {
            pending.forEach { it.closeQuietly() }
        }
        try {
            if (registered) {
                registered = false
                cm.unregisterNetworkCallback(changes)
            }
        } catch (_: IllegalArgumentException) {
        } finally {
            power.stop()
        }
    }
}
