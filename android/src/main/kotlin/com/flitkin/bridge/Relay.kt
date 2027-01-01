package com.flitkin.bridge

import android.app.Service
import android.content.Intent
import android.net.*
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.os.PowerManager
import android.os.SystemClock.elapsedRealtime
import java.io.*
import java.net.*
import java.util.concurrent.Semaphore
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import kotlin.concurrent.thread
import kotlinx.coroutines.Job

internal data class WifiLink(
    val network: Network?, val local: InetAddress, val ipv6: List<Inet6Address>,
    val missingIPv6: Ipv6Failure? = null, val hotspot: Hotspot? = null, val prefix: Int? = hotspot?.prefix,
    val ipv6DefaultRoute: Boolean = ipv6.isNotEmpty(),
    val ipv6Routes: Set<RouteInfo> = emptySet()
) {
    init {
        require(if (hotspot == null) network != null
            else network == null && hotspot.ip == local && ipv6.isEmpty())
    }
    val v6 get() = ipv6.firstOrNull()

    fun reorderedListeners(next: WifiLink, bound: Set<Inet6Address>): List<Inet6Address>? {
        if (network == null || bound.isEmpty() ||
            copy(ipv6 = next.ipv6, ipv6DefaultRoute = next.ipv6DefaultRoute, ipv6Routes = next.ipv6Routes) != next ||
            ipv6.toSet() != next.ipv6.toSet()) return null
        return next.ipv6.filter { it in bound }
    }
}

internal fun preserveWifiForTransfer(link: WifiLink?, station: WifiLink?) =
    link?.network != null && link.network == station?.network && link.local == station?.local &&
        transferInProgress()

class Relay : Service() {
    companion object {
        const val PORT = 27481
    }

    private var tails: TailLinks? = null
    private var clips: ClipSync? = null
    private val cm by lazy { getSystemService(ConnectivityManager::class.java) }
    private val changed = Object()
    private var link: WifiLink? = null
    private var station: WifiLink? = null
    private var hotspot: Hotspot? = null
    private var hotspots: HotspotMonitor? = null
    private var session: Session? = null
    private var sendingNotifications: Job? = null
    private var started = false
    private var watchingWifi = false
    private var watchingVpn = false
    private lateinit var mode: RunMode
    @Volatile private var closing = false
    @androidx.annotation.StringRes private var errorId: Int? = null
    private var source = 0
    private val permits = Semaphore(32)

    private val networkThread = HandlerThread("flitkin-wifi")
    private lateinit var networkHandler: Handler

    private var asleepAt: Long? = null
    private var vpnActive: Boolean? = null

    private fun refreshWifi(trigger: LanStage) {
        val saved = station ?: return
        val network = saved.network ?: return
        if (closing || hotspot != null || asleepAt != null) return
        val properties = runCatching { cm.getLinkProperties(network) }.getOrNull() ?: return
        if (properties.linkAddresses.none { it.address == saved.local && it.prefixLength == saved.prefix } ||
            saved.ipv6.isNotEmpty() && (!saved.ipv6DefaultRoute || !hasIPv6DefaultRoute(properties))) {
            wifiEvents.update(network, properties, trigger)
        }
    }

    private val health = object : Runnable {
        override fun run() {
            networkHandler.removeCallbacks(this)
            if (closing || asleepAt != null || !Bridge.state.value.enabled ||
                !getSystemService(PowerManager::class.java).isInteractive) return
            refreshWifi(LanStage.HEALTH)
            val rebindCandidate = synchronized(changed) {
                val current = session
                if (closing || current == null || !current.idle || !current.needsNetworkRebind()) null
                else current to current.wifi.network
            }
            if (rebindCandidate != null) {
                val (current, wifiNet) = rebindCandidate
                if (wifiNet != null && !transferInProgress() && probeLanNetwork(wifiNet) == null) {
                    synchronized(changed) {
                        if (!closing && session === current && current.idle && !transferInProgress()) {
                            Diagnostics.info(LogEvent.NETWORK_CHANGE)
                            pause()
                            changed.notifyAll()
                            networkHandler.postDelayed(this, 60_000L)
                            return
                        }
                    }
                }
            }
            synchronized(changed) {
                if (closing) return
                val current = session
                if (current == null) {
                    if (link != null) changed.notifyAll()
                } else current.checkListeners()
            }
            networkHandler.postDelayed(this, 60_000L)
        }
    }

    private fun screenChanged(on: Boolean) {
        val now = elapsedRealtime()
        networkHandler.post {
            if (closing) return@post
            if (!on) {
                networkHandler.removeCallbacks(health)
                if (asleepAt == null) asleepAt = now
                hotspots?.screen(false)
                synchronized(changed) { session?.sleep() }
            } else {
                val slept = asleepAt?.let { now - it } ?: 0
                asleepAt = null
                hotspots?.screen(true)
                resumeLAN(slept)
                health.run()
            }
        }
    }

    private fun resumeLAN(slept: Long, focused: Boolean = false) = synchronized(changed) {
        if (closing || asleepAt != null || !Bridge.state.value.enabled) return@synchronized
        if (session == null && link != null) changed.notifyAll()
        session?.resume(slept, focused)
    }

    private fun wifiLink(network: Network, properties: LinkProperties): WifiLink? {
        if (properties.interfaceName != "wlan0") return null
        val addresses = properties.linkAddresses.associate { it.address to it.flags }
        val local = addresses.entries.firstOrNull { (ip, flags) ->
            ip is Inet4Address && ip.isSiteLocalAddress && readyAddress(flags)
        }?.key ?: return null
        val prefix = properties.linkAddresses.first { it.address == local }.prefixLength
        val snapshot = wlanAddresses(local)
        val candidates = wifiIPv6(local, addresses, snapshot)
        val defaultRoute = hasIPv6DefaultRoute(properties)
        if (candidates.isNotEmpty()) {
            val v6Route = defaultRoute || wifiRoute(network).source != null
            return WifiLink(network, local, candidates, prefix = prefix, ipv6DefaultRoute = v6Route,
                ipv6Routes = if (v6Route) emptySet() else properties.specificIPv6Routes())
        }

        val route = wifiRoute(network)
        val routed = wifiIPv6(local, addresses, snapshot, route.source)
        if (routed.isNotEmpty()) {
            return WifiLink(network, local, routed, prefix = prefix,
                ipv6DefaultRoute = defaultRoute || route.source != null)
        }
        val flags = addresses.filterKeys(::globalIPv6).values.joinToString { "0x" + it.toString(16) }
        val missing = Ipv6Failure.Unavailable(snapshot.count(::globalIPv6), route, flags)
        return WifiLink(network, local, emptyList(), missing, prefix = prefix, ipv6DefaultRoute = false)
    }

    private val wifiEvents = object : ConnectivityManager.NetworkCallback() {
        override fun onLost(network: Network) = change(network, null)

        override fun onLinkPropertiesChanged(network: Network, properties: LinkProperties) =
            update(network, properties, LanStage.NETWORK)

        fun update(network: Network, properties: LinkProperties, trigger: LanStage) {
            val next = wifiLink(network, properties)
            change(network, next, trigger)
            if (next == null || synchronized(changed) { closing || station !== next }) return
            for (delay in listOf(2000L, 8000L, 30000L)) {
                networkHandler.postDelayed({
                    if (synchronized(changed) { closing || link !== next ||
                            session?.hasIPv6 == true && (next.ipv6DefaultRoute || asleepAt != null) })
                        return@postDelayed
                    val current = try { cm.getLinkProperties(network) }
                    catch (e: SecurityException) { Diagnostics.denied(LogEvent.LAN_DENIED, e); null } ?: return@postDelayed
                    val updated = wifiLink(network, current) ?: return@postDelayed
                    if (updated.local != next.local || updated.ipv6.isEmpty()) return@postDelayed
                    synchronized(changed) {
                        if (closing || link !== next) return@postDelayed
                        if (updated != next) change(network, updated, LanStage.RECHECK)
                        else if (session?.hasIPv6 == false && session?.idle == true && !transferInProgress()) {
                            pause()
                            changed.notifyAll()
                        }
                    }
                }, delay)
            }
        }
    }

    private fun change(network: Network, next: WifiLink?, trigger: LanStage = LanStage.NETWORK) = synchronized(changed) {
        if (closing || next == station || (next == null && station?.network != network)) return@synchronized
        Diagnostics.wifi(station, next, trigger)
        station = next
        hotspots?.requestCheck()
        selectLink()
    }

    private val pendingVpnChange = Runnable { handleVpnChange() }
    private val vpnEvents = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) = scheduleVpnCheck()
        override fun onLost(network: Network) = scheduleVpnCheck()
        override fun onCapabilitiesChanged(network: Network, capabilities: NetworkCapabilities) = scheduleVpnCheck()
    }

    private fun scheduleVpnCheck() {
        if (closing || !::networkHandler.isInitialized) return
        networkHandler.removeCallbacks(pendingVpnChange)
        networkHandler.postDelayed(pendingVpnChange, 400L)
    }

    private fun recordVpnState() {
        val active = cm.activeVpnState() ?: return
        if (active == vpnActive) return
        vpnActive = active
        Diagnostics.note(LogEvent.SERVICE_NETWORK, LanStage.VPN, if (active) "vpn_active" else "vpn_inactive",
            level = LogLevel.INFO)
    }

    private fun handleVpnChange() {
        if (closing) return
        recordVpnState()
        val saved = synchronized(changed) { if (closing || hotspot != null) null else station }
        val network = saved?.network
        if (network != null) {
            val props = try { cm.getLinkProperties(network) }
            catch (e: SecurityException) { Diagnostics.denied(LogEvent.LAN_DENIED, e); null }
            if (props != null) {
                val updated = wifiLink(network, props)
                if (updated != null && updated != saved) {
                    change(network, updated, LanStage.VPN)
                    return
                }
            }
        }
        val current = synchronized(changed) { if (closing) null else session } ?: return
        val wifiNet = current.wifi.network
        if (wifiNet != null && current.needsNetworkRebind() && probeLanNetwork(wifiNet) == null) {
            synchronized(changed) {
                if (!closing && session === current && current.idle && !transferInProgress()) {
                    Diagnostics.info(LogEvent.NETWORK_CHANGE)
                    pause()
                    changed.notifyAll()
                    return
                }
            }
        }
        current.routeRestored()
    }

    private val pendingAddressChange = Runnable { synchronized(changed) { selectLink() } }

    private fun selectLink() {
        networkHandler.removeCallbacks(pendingAddressChange)
        val previous = link
        val next = hotspot?.let { WifiLink(null, it.ip, emptyList(), hotspot = it) } ?: station
        if (closing || next == previous) return
        if (previous != null && next != null && session?.updateInPlace(previous, next) == true) {
            link = next
            return
        }
        if (next != null && preserveWifiForTransfer(link, station)) {
            if (next.hotspot != null) return
            if (session?.validOn(next) == true) {
                networkHandler.postDelayed(pendingAddressChange, 2000)
                return
            }
        }
        Bridge.checkIdle()
        Diagnostics.info(if (next == null) LogEvent.LAN_LOST else LogEvent.NETWORK_CHANGE)
        link = next
        pause()
        changed.notifyAll()
    }

    private fun pause() {
        val old = session
        session = null
        old?.close()
        if (!closing) Bridge.updateSession { it.disconnected(link != null) }
    }

    override fun onBind(intent: Intent): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (started) return restartPolicy()
        val requested = Bridge.state.value
        mode = if (requested.phase == Phase.STARTING) requested.mode else preferredMode
        val allowed = if (mode == RunMode.TEMPORARY) intent != null && requested.phase == Phase.STARTING
            else startup.getBoolean("enabled", false)
        if (!allowed || !lanAllowed()) {
            Diagnostics.denied(if (allowed) LogEvent.LAN_DENIED else LogEvent.SERVICE_START)
            stopSelf()
            return START_NOT_STICKY
        }
        source = when (intent?.action) {
            "boot" -> 1
            "upgrade" -> 2
            else -> if (intent == null) 3 else 0
        }
        try {
            startForeground(BRIDGE_NOTIFICATION_ID, bridgeNotification(mode))
            sendingNotifications = watchSends()
            started = true
            FolderShares.service(intent?.action != "send")
            Bridge.started(mode, startup.getBoolean(MAINTAIN_PHONES, false))
            networkThread.start()
            networkHandler = Handler(networkThread.looper)
            if (!getSystemService(PowerManager::class.java).isInteractive) asleepAt = elapsedRealtime()
            clips = ClipSync(applicationContext).also { it.start() }
            val remote = TailLinks(this, PowerPolicy(this, mode, ::screenChanged))
            tails = remote
            remote.start()
            val monitor = HotspotMonitor(this, networkHandler, asleepAt == null) { ap ->
                synchronized(changed) {
                    hotspot = ap
                    selectLink()
                }
            }
            hotspots = monitor
            monitor.start()
            if (asleepAt == null) networkHandler.postDelayed(health, 60_000L)
            Bridge.onResumeCheck = {
                monitor.requestCheck()
                networkHandler.post {
                    if (closing) return@post
                    if (asleepAt != null && getSystemService(PowerManager::class.java).isInteractive) {
                        asleepAt = null
                        hotspots?.screen(true)
                    }
                    refreshWifi(LanStage.RESUME)
                    resumeLAN(0, focused = true)
                    if (asleepAt == null && !networkHandler.hasCallbacks(health)) health.run()
                }
            }
            Bridge.onRetryInbox = { pin ->
                val (owner, controls) = synchronized(changed) { session to session?.heartbeats(pin).orEmpty() }
                networkHandler.post {
                    if (closing || owner == null || pin in Outbox.ready.value || pin in Outbox.folderPeers.value ||
                        Outbox.state.value?.activeBatchId != null) return@post
                    refreshWifi(LanStage.MANUAL)
                    synchronized(changed) {
                        if (session !== owner) return@post
                        owner.retry(pin)
                    }
                    controls.forEach { it.closeQuietly() }
                }
            }
            cm.registerNetworkCallback(NetworkRequest.Builder()
                .addTransportType(NetworkCapabilities.TRANSPORT_WIFI).build(), wifiEvents, networkHandler)
            watchingWifi = true
            networkHandler.post { if (!closing) recordVpnState() }
            runCatching {
                cm.registerNetworkCallback(vpnNetworkRequest(), vpnEvents, networkHandler)
                watchingVpn = true
            }.onFailure { Diagnostics.warn(LogEvent.SERVICE_NETWORK, it) }
            Diagnostics.note(LogEvent.SERVICE_NETWORK, LanStage.NETWORK, "completed", level = LogLevel.INFO)
        } catch (e: RuntimeException) {
            Diagnostics.error(LogEvent.SERVICE_START, e)
            errorId = R.string.service_failed
            stopSelf()
            return START_NOT_STICKY
        }
        thread(name = "flitkin-server") { serve() }
        return restartPolicy()
    }

    private fun restartPolicy() = if (mode == RunMode.TEMPORARY) START_NOT_STICKY else START_STICKY

    override fun onDestroy() {
        synchronized(changed) {
            closing = true
            pause()
            changed.notifyAll()
        }
        FolderShares.service(false)
        sendingNotifications?.cancel()
        Outbox.cancel()
        clips?.close()
        tails?.close()
        Bridge.onResumeCheck = null
        Bridge.onRetryInbox = null
        hotspots?.close()
        if (watchingWifi) runCatching { cm.unregisterNetworkCallback(wifiEvents) }
            .onFailure { Diagnostics.warn(LogEvent.SERVICE_STOP, it) }
        if (watchingVpn) runCatching { cm.unregisterNetworkCallback(vpnEvents) }
            .onFailure { Diagnostics.warn(LogEvent.SERVICE_STOP, it) }
        if (::networkHandler.isInitialized) {
            networkHandler.removeCallbacks(health)
            networkHandler.removeCallbacks(pendingVpnChange)
            networkHandler.removeCallbacks(pendingAddressChange)
        }
        networkThread.quitSafely()
        val stopReason = when {
            errorId != null -> "service_failed"
            else -> Bridge.stopReason ?: "service_unavailable"
        }
        Bridge.stopped(errorId)
        Diagnostics.note(LogEvent.SERVICE_STOP, LanStage.EXIT, stopReason,
            level = when (stopReason) {
                "service_failed" -> LogLevel.ERROR
                "service_unavailable" -> LogLevel.WARN
                else -> LogLevel.INFO
            })
        super.onDestroy()
    }

    private fun serve() {
        val context by lazy { Identity.create(this) }
        try {
            var failures = 0
            while (true) {
                val active = synchronized(changed) {
                    while (!closing && link == null) changed.wait()
                    if (closing) return
                    Session(checkNotNull(link)).also { session = it }
                }
                var failure: IOException? = null
                try {
                    active.listen(context)
                } catch (e: IOException) {
                    failure = e
                } finally {
                    synchronized(changed) {
                        if (session === active) {
                            pause()
                            if (!closing && link != null) {
                                if (failures == 0) Diagnostics.warn(LogEvent.SERVER, failure)
                                val delay = retryMillis(failures++)
                                Diagnostics.note(LogEvent.SERVICE_NETWORK, LanStage.LISTEN, "retry", failure,
                                    timeoutMs = delay.toInt())
                                Bridge.updateSession { it.copy(errorId = R.string.listen_retry) }
                                changed.wait(delay)
                            }
                        } else failures = 0
                    }
                }
            }
        } catch (e: Exception) {
            synchronized(changed) {
                if (closing) return
                Diagnostics.error(LogEvent.SERVER, e)
                errorId = R.string.restart_connection
                stopSelf()
            }
        }
    }

    private inner class Session(val wifi: WifiLink) {
        val power = PowerPolicy(this@Relay, mode)
        private val controls = Controls()
        private val clients = mutableSetOf<SSLSocket>()
        private var listener: SSLServerSocket? = null
        private var phones: PhoneLinks? = null
        private var discovery: Discovery? = null
        private var boundV6 = emptyMap<Inet6Address, SSLServerSocket>()
        @Volatile private var listenersBound = false
        val hasIPv6 get() = boundV6.isNotEmpty()
        val idle get() = clients.isEmpty()
        private val local = wifi.local

        fun needsNetworkRebind() = wifi.network != null &&
            (!listenersBound || discovery?.udpNetworkRestricted == true)

        fun routeRestored() = discovery?.notices?.routeRestored()

        fun updateInPlace(previous: WifiLink, next: WifiLink): Boolean {
            val listeners = previous.reorderedListeners(next, boundV6.keys) ?: return false
            val routeChanged = previous.ipv6DefaultRoute != next.ipv6DefaultRoute
            report {
                it.copy(
                    boundV6 = listeners, ipv6Routes = next.ipv6Routes,
                    ipv6Failure = if (next.ipv6DefaultRoute) null else Ipv6Failure.NoDefaultRoute
                )
            }
            val restored = if (routeChanged) next.ipv6DefaultRoute else next.ipv6Routes.any { it !in previous.ipv6Routes }
            if (restored) discovery?.notices?.routeRestored()
            return true
        }

        fun validOn(next: WifiLink) = clients.all { it.localAddress == next.local || it.localAddress in next.ipv6 }
        fun checkListeners() {
            val tcp = listener ?: return
            if (tcp.isClosed || !tcp.isBound || tcp.inetAddress != local ||
                boundV6.values.any { it.isClosed || !it.isBound }) {
                if (idle && !transferInProgress()) {
                    pause()
                    changed.notifyAll()
                }
                return
            }
            discovery?.checkListener()
            if (!transferInProgress()) discovery?.notices?.checkStale()
        }

        fun heartbeats(pin: String) = controls.heartbeats(pin)
        fun retry(pin: String) = discovery?.notices?.retry(pin)
        fun sleep() = discovery?.notices?.sleep()
        fun resume(slept: Long, focused: Boolean) = discovery?.notices?.resume(slept, focused)

        fun close() {
            power.stop()
            phones?.close()
            discovery?.close()
            listener?.closeQuietly()
            boundV6.values.forEach { it.closeQuietly() }
            val sockets = clients.toList()
            sockets.forEach(Computers.sessions::detach)
            if (sockets.isNotEmpty()) thread(name = "flitkin-close") { sockets.forEach { it.closeQuietly() } }
        }

        private fun report(change: (BridgeState) -> BridgeState) = synchronized(changed) {
            if (session === this) Bridge.updateSession(change)
        }

        fun listen(context: SSLContext) {
            val factory = context.serverSocketFactory
            val identity = if (wifi.hotspot == null) wifiMac(local) else null
            if (synchronized(changed) { session !== this }) return
            var failure: String? = null
            val (sockets, scope) = withLanServerScope(cm, wifi.network) {
                val v4 = factory.createServerSocket() as SSLServerSocket
                try {
                    v4.bindOn(local)
                    val v6 = bindAvailable(wifi.ipv6, { failure = socketReason(it) },
                        release = { it.closeQuietly() }) { address ->
                        val socket = factory.createServerSocket() as SSLServerSocket
                        try {
                            socket.apply { bindOn(address) }
                        } catch (e: Throwable) {
                            socket.closeQuietly()
                            throw e
                        }
                    }
                    v4 to v6
                } catch (e: Throwable) {
                    v4.closeQuietly()
                    throw e
                }
            }
            val (v4, v6Map) = sockets
            listenersBound = scope.networkBound
            scope.selectionFailure?.let { Diagnostics.discovery(LanStage.SELECT, it) }
            v4.use {
                try {
                    synchronized(changed) {
                        if (session !== this) return
                        listener = v4
                        boundV6 = v6Map
                        val active = wifi.copy(ipv6 = boundV6.keys.toList())
                        val live = Discovery(this@Relay, active, power)
                        discovery = live
                        val mobile = PhoneLinks(this@Relay, active, { live.prefix }, live.notices, power, ::receive)
                        phones = mobile
                        report { it.copy(phase = Phase.LISTENING, ip4 = local.hostAddress.orEmpty(),
                            boundV6 = active.ipv6, wifiNetwork = active.network, wifiMac = identity, errorId = null,
                            hotspot = active.hotspot, ipv6Routes = active.ipv6Routes,
                            ipv6Failure = when {
                                active.hotspot != null -> null
                                !hasIPv6 -> wifi.missingIPv6 ?: Ipv6Failure.Bind(wifi.ipv6.size, failure)
                                !wifi.ipv6DefaultRoute -> Ipv6Failure.NoDefaultRoute
                                else -> null
                            }) }
                        mobile.start(Bridge.state.value.maintainPhones)
                        live.start()
                        Diagnostics.info(LogEvent.SERVICE_READY)
                    }
                    for (v6 in boundV6.values) thread(name = "flitkin-v6") {
                        try { accept(v6) }
                        catch (e: IOException) {
                            if (!v6.isClosed) Diagnostics.warn(LogEvent.SERVER, e)
                            v4.closeQuietly()
                        }
                        catch (e: SecurityException) {
                            Diagnostics.denied(LogEvent.LAN_DENIED, e)
                            v4.closeQuietly()
                        }
                    }
                    accept(v4)
                } finally {
                    v6Map.values.forEach { it.closeQuietly() }
                }
            }
        }

        private fun SSLServerSocket.bindOn(address: InetAddress) {
            reuseAddress = true
            configureRelayTLS()
            val family = if (address is Inet6Address) 6 else 4
            try {
                bind(InetSocketAddress(address, PORT), 16)
            } catch (e: Exception) {
                Diagnostics.listener(family, e)
                throw e
            }
            Diagnostics.listener(family)
        }

        private fun accept(server: SSLServerSocket) {
            while (true) {
                val client = server.accept() as SSLSocket
                val ipv6 = client.localAddress is Inet6Address
                val rejected = synchronized(changed) {
                    when {
                        session !== this -> LanStage.NETWORK
                        !lanSource(client.localAddress, client.inetAddress, wifi.prefix) ||
                            wifi.hotspot?.allows(client.inetAddress) == false -> LanStage.SCOPE
                        !Computers.acceptsLAN(client.inetAddress) -> LanStage.POLICY
                        !permits.tryAcquire() || !clients.add(client) -> LanStage.CAPACITY
                        else -> null
                    }
                }
                if (rejected != null) {
                    Diagnostics.inbound(ipv6, rejected,
                        if (rejected == LanStage.NETWORK) LogStatus.CANCELLED else LogStatus.DENIED)
                    client.closeQuietly()
                    continue
                }
                thread(name = "flitkin-session") {
                    var stage: LanStage? = LanStage.TLS
                    try {
                        client.use { socket -> handle(socket) { stage = it } }
                    } catch (e: IOException) {
                        if (synchronized(changed) { session === this && !closing }) {
                            val failedAt = stage
                            if (failedAt != null) Diagnostics.inbound(ipv6, failedAt, LogStatus.FAILED, e)
                            else if (e !is EOFException) Diagnostics.inbound(ipv6, LanStage.SESSION, LogStatus.WARNING, e)
                        }
                    } catch (e: SecurityException) {
                        Diagnostics.denied(LogEvent.LAN_DENIED, e)
                    } finally {
                        Computers.sessions.detach(client)
                        synchronized(changed) { clients.remove(client) }
                        permits.release()
                    }
                }
            }
        }

        private fun currentWifiAddress(address: InetAddress): Boolean {
            if (address != local && address !in boundV6) return false
            wifi.hotspot?.let { return it.current() }
            val network = wifi.network ?: return false
            val owner = try { NetworkInterface.getByInetAddress(address) } catch (_: SocketException) { null }
            if (owner != null) return owner.name == "wlan0"
            if (address !is Inet6Address) return false
            val props = cm.getLinkProperties(network) ?: return false
            return props.interfaceName == "wlan0" && props.linkAddresses.any { it.address == local } &&
                wifiRoute(network).source == address
        }

        private fun handle(socket: SSLSocket, stage: (LanStage?) -> Unit) {
            socket.tcpNoDelay = true
            socket.soTimeout = 6000
            socket.enableData()
            socket.startHandshake()
            stage(LanStage.HELLO)
            val input = DataInputStream(socket.inputStream)
            val output = DataOutputStream(socket.outputStream)
            val ipv6 = socket.localAddress is Inet6Address
            val request = socket.receiveOpen()
            val kind = request.code
            stage(LanStage.AUTHORIZE)
            val pin = pinOf(socket.session.peerCertificates.first().encoded)
            if (!Computers.sessions.attach(socket, pin) {
                    Computers.allowed(pin, kind, 0, socket.inetAddress, request.wake)
                }) {
                socket.rejectOpen()
                Diagnostics.inbound(ipv6, LanStage.AUTHORIZE, LogStatus.DENIED)
                return
            }
            stage(LanStage.NETWORK)
            val live = synchronized(changed) { if (session === this) discovery else null } ?: return
            if (!currentWifiAddress(socket.localAddress)) {
                Diagnostics.inbound(ipv6, LanStage.NETWORK, LogStatus.DENIED)
                return
            }
            stage(null)
            val mobile = Computers.all.value.any { it.pin == pin && it.mobile }
            if (request.wake && power.enhanced) return socket.rejectOpen()
            val caps = allowedCaps(kind, mobile, inbound = true)
            if (kind == TAIL_HINT) {
                if (request.selectCaps(caps) == null) return socket.rejectOpen()
                val host = readTailHint(input)
                Computers.learnTail(this@Relay, socket, pin, host)
                return socket.acceptOpen(request, caps)
            }
            socket.acceptOpen(request, caps)
            if (kind == CONTROL || kind == TAIL_UPLOAD || kind == ENROLL || kind == TAIL_STANDBY || kind == CALLBACK)
                Computers.learnLAN(this@Relay, socket, pin, socket.inetAddress)
            if (kind == CONTROL || kind == CALLBACK) report { state ->
                if (pin in state.online) state else state.copy(lanResponses = state.lanResponses + (pin to elapsedRealtime()))
            }
            when (kind) {
                0, CALLBACK -> {
                    if (kind == 0) Computers.sessions.authorized(socket) {
                        Computers.observeProbe(pin, socket.inetAddress)
                    }
                    val missing = kind == CALLBACK && synchronized(changed) {
                        session === this && pin !in controls.online
                    }
                    if (kind == CALLBACK) stage(LanStage.CALLBACK)
                    output.write(if (missing) local.address + 1.toByte() else local.address)
                    if (kind == CALLBACK) {
                        stage(null)
                        Diagnostics.inbound(ipv6, LanStage.CALLBACK, LogStatus.OK)
                    }
                }
                ClipWire.CHANNEL -> clips?.serve(socket, pin, inbound = true)
                FOLDER_CHANNEL -> serveFolder(this@Relay, socket, input, output, pin, power, false)
                CONTROL -> control(socket, input, output, live, pin)
                TAIL_UPLOAD -> {
                    socket.soTimeout = 30000
                    val sender = Computers.all.value.firstOrNull { it.pin == pin } ?: return
                    receive(socket, input, output, sender)
                }
                TAIL_STANDBY -> {
                    val quiet = request.wake || !power.enhanced
                    val track = mobile || quiet
                    val source = socket.localAddress
                    if (track) synchronized(changed) {
                        if (session !== this) return
                        if (mobile) phones?.hint(pin, socket.inetAddress)
                        else live.notices.connected(pin)
                        controls.renew(socket, pin)
                        report { it.withControls(controls.online) }
                    }
                    try {
                        Outbox.listen(this@Relay, socket, pin, input, output, power, mobile, quiet,
                            wakeCheck = request.wake,
                            screenReports = request.wake && socket.screenWire()) { call ->
                            receiveFile(socket, input, output, call.peer, power,
                                if (wifi.hotspot != null) HistoryValue.HOTSPOT.stored else HistoryValue.LAN.stored, ::report, call)
                        }
                    } finally {
                        if (track) synchronized(changed) {
                            power.disconnect(socket)
                            controls.disconnect(socket)
                            report { it.withControls(controls.online) }
                            if (session === this && !mobile && pin !in controls.online) {
                                live.notices.disconnected(pin, source)
                            }
                        }
                    }
                }
                ENROLL -> {
                    val key = Computers.sessions.authorized(socket) { Computers.keys[pin] } ?: return
                    output.write(key)
                    output.write(enrollmentIPv6(socket.localAddress, boundV6.keys)?.address ?: ByteArray(16))
                }
            }
            output.flush()
        }

        private fun control(socket: SSLSocket, input: DataInputStream, output: DataOutputStream, live: Discovery, pin: String) {
            val source = socket.localAddress
            var announced = false
            var initial = true
            socket.soTimeout = 95000
            try {
                do {
                    val flags = synchronized(changed) {
                        if (session !== this) return
                        Computers.sessions.authorized(socket) {
                            if (!announced && (power.enhanced || !initial)) {
                                controls.renew(socket, pin, heartbeat = true)
                                live.notices.connected(pin)
                                report { it.withControls(controls.online) }
                                announced = true
                                Diagnostics.info(LogEvent.LAN)
                            }
                            val flags = power.renew(socket, report = true)
                            val hints = if (Computers.allowed(pin, TAIL_HINT, 0)) STATE_TAIL_HINTS else 0
                            inboxState(flags, power.passive, power.interactive) or hints
                        }
                    }
                    output.status(flags, local.address)
                    if (initial) Diagnostics.inbound(source is Inet6Address, LanStage.CONTROL, LogStatus.OK)
                    initial = false
                } while (input.standbyFrame().type == PING)
            } finally {
                synchronized(changed) {
                    power.disconnect(socket)
                    controls.disconnect(socket)
                    if (session === this) {
                        val remaining = controls.online
                        report { it.withControls(remaining) }
                        if (announced && power.enhanced && pin !in remaining)
                            live.notices.disconnected(pin, source)
                    }
                }
            }
        }

        private fun receive(socket: SSLSocket, input: DataInputStream, output: DataOutputStream, sender: Computer,
                            pull: FolderCall? = null): Boolean {
            val work = Bridge.beginWork() ?: return false
            return work.use { receiveFile(socket, input, output, sender, power,
                if (wifi.hotspot != null) HistoryValue.HOTSPOT.stored else HistoryValue.LAN.stored, ::report, pull) }
        }
    }

    internal fun updateRemote(change: (BridgeState) -> BridgeState) =
        Bridge.updateSession { if (closing) it else change(it) }

    internal fun remoteReceive(socket: SSLSocket, input: DataInputStream, output: DataOutputStream,
                               sender: Computer, power: PowerPolicy) {
        val work = Bridge.beginWork() ?: return
        work.use { receiveFile(socket, input, output, sender, power, "Tailscale", ::updateRemote) }
    }

    internal fun receiveFile(socket: SSLSocket, input: DataInputStream, output: DataOutputStream, sender: Computer,
                            power: PowerPolicy, via: String, report: ((BridgeState) -> BridgeState) -> Unit,
                            pull: FolderCall? = null): Boolean {
        Outbox.hideFinished()
        val transfer = sender.pin to via
        var published = false
        val session = pull?.inboxBatch ?: InboxBatch().apply { feedback = InboxProgress(sender.name, app = this@Relay, pin = sender.pin) }
        var failure: Exception? = null
        var receivedCount = 0
        var receivedBytes = 0L
        var latest: TransferRecord? = null
        val history = HistoryBuffer(this)
        power.duringTransfer {
            val task = Diagnostics.begin(LogEvent.RECEIVE, peer = sender.pin)
            report { it.copy(receiving = it.receiving + 1, receipt = null, incoming = it.incoming + transfer) }
            var declined = false
            var stage = LanStage.PAYLOAD
            try {
                do {
                    published = false
                    stage = LanStage.PAYLOAD
                    socket.soTimeout = 45_000
                    Inbox.receive(this@Relay, socket, sender, input, output, power, pull, session,
                        onSaved = { uri, name, size, digest, elapsed, batchId ->
                            val file = TransferRecord(uri, name, sender.name, size, System.currentTimeMillis(),
                                elapsedMillis = elapsed, devicePin = sender.pin, route = via, batchId = batchId,
                                downloadKey = pull?.downloadKey,
                                digest = android.util.Base64.encodeToString(digest, android.util.Base64.NO_WRAP))
                            latest = file
                            pull?.onDownloaded?.invoke(file)
                            session.feedback?.saved(file)
                            receivedBytes += size
                            receivedCount++
                            history.add(file)
                        }) { publish ->
                        stage = LanStage.PUBLISH
                        Computers.sessions.publish(socket, sender.pin) {
                            check(!sender.expired)
                            pull?.requireActive()
                            publish()
                        }
                        published = true
                        stage = LanStage.RECEIPT
                    }
                } while (session.previous != null)
            } catch (e: OfferDeclined) {
                declined = true
                stage = LanStage.APPROVAL
                failure = e
                output.writeByte(e.code)
                output.flush()
            } catch (e: Exception) {
                failure = e
                if (!published && !session.query) {
                    if (pull != null && (pull.onDownloaded != null || e is DownloadSpace || e is SafInboxError || e is SecurityException)) {
                        try { output.writeByte(0) } catch (lost: IOException) { e.addSuppressed(lost) }
                        throw e
                    }
                    output.writeByte(0)
                }
            } finally {
                val approvalFailure = if (declined) failure?.cause else null
                val reason = when {
                    approvalFailure is ProtocolException -> "approval_protocol"
                    approvalFailure != null -> "approval_disconnected"
                    declined -> "declined"
                    failure == null -> "completed"
                    published || session.query -> "receipt_failed"
                    failure is SocketTimeoutException -> "receive_timeout"
                    else -> "transfer_failed"
                }
                task?.finish(approvalFailure ?: failure, count = receivedCount, bytes = receivedBytes,
                    stage = if (session.query) LanStage.QUERY else stage, reason = reason,
                    published = if (session.query || (failure as? SafInboxError)?.publishing == true) null else published,
                    timeoutMs = if (failure is SocketTimeoutException) 45_000 else 0)
                history.flush()
                val notice = session.feedback?.finish(failure)
                val inApp = notice?.let(inboxFeedback::finish) == true
                if (inApp) clearReceiving(checkNotNull(notice))
                if (!inApp && (notice != null || pull != null && pull.onDownloaded == null)) try {
                    if (notice?.problem != null && latest == null) notifyReceiveFailure(notice)
                    else latest?.let { file ->
                        notifyReceived(file, notice?.saved ?: receivedCount, notice?.done ?: receivedBytes, notice)
                    }
                } catch (e: RuntimeException) {
                    Diagnostics.warn(LogEvent.NOTIFICATION, e)
                }
                report {
                    val result = it.received(published)
                    result.copy(incoming = it.incoming - transfer, count = it.count + receivedCount,
                        receipt = if (declined || session.query || pull?.onDownloaded != null) null else result.receipt)
                }
            }
        }
        return published
    }
}

internal fun Closeable.closeQuietly() {
    try { close() } catch (_: IOException) { }
}

internal fun SSLServerSocket.configureRelayTLS() {
    needClientAuth = true
    enabledProtocols = arrayOf("TLSv1.3")
}
