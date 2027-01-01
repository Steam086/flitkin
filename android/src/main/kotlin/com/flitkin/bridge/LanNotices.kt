package com.flitkin.bridge

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.SystemClock
import androidx.annotation.RequiresApi
import java.io.Closeable
import java.net.*
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first

internal const val NOTICE_SIZE = 79
private const val FIND_PORT = 27483
internal const val TRANSFER_NOTICE = 6
private val magic = "FK5!".encodeToByteArray()

internal fun mobileNotice(key: ByteArray, ip: InetAddress, now: Long, nonce: ByteArray): ByteArray {
    require((ip is Inet4Address && ip.isSiteLocalAddress || globalIPv6(ip)) && nonce.size == 12 && key.size == 32)
    val packet = ByteBuffer.allocate(47).put(magic).put(if (ip is Inet4Address) 1 else 5).putLong(now).put(nonce)
    if (ip is Inet4Address) packet.put(ip.address).put(ByteArray(10)).putShort((-1).toShort())
    else packet.putInt(0)
    val body = packet.put(ip.address).putShort(Relay.PORT.toShort()).array()
    return body + signDiscovery(key, "FlitKin/5/notice", body)
}

internal fun validNotice(data: ByteArray, key: ByteArray, mobile: Boolean, source: InetAddress, now: Long, transfer: Boolean = false): Boolean {
    if (transfer && mobile) return false
    val role = if (transfer) TRANSFER_NOTICE else if (mobile) 1 else 2
    if (data.size != NOTICE_SIZE || key.size != 32 || source !is Inet4Address || !source.isSiteLocalAddress ||
        !data.copyOf(4).contentEquals(magic) || data[4].toInt() != role) return false
    val buf = ByteBuffer.wrap(data)
    if (buf.getLong(5) !in (now - 120)..(now + 120) || !source.address.contentEquals(data.copyOfRange(25, 29)) ||
        !source.address.contentEquals(data.copyOfRange(41, 45)) || (29..38).any { data[it].toInt() != 0 } ||
        buf.getShort(39).toInt() != -1 || buf.getShort(45).toInt() != (if (mobile) Relay.PORT else FIND_PORT)) return false
    return MessageDigest.isEqual(data.copyOfRange(47, 79), signDiscovery(key, "FlitKin/5/notice", data.copyOf(47)))
}

internal fun mobileProof(key: ByteArray, ticket: String) =
    Base64.getUrlEncoder().withoutPadding().encode(signDiscovery(key, "FlitKin/5/mobile", ticket.encodeToByteArray()).copyOf(16))

internal fun validMobileService(attributes: Map<String, ByteArray>, key: ByteArray, ip: InetAddress): Boolean {
    val ticket = attributes["fk1"]?.decodeToString() ?: return false
    if (ticket.length != 64) return false
    val raw = runCatching { Base64.getUrlDecoder().decode(ticket) }.getOrNull() ?: return false
    if (raw.size != 48 || !ip.address.contentEquals(raw.copyOfRange(12, 16))) return false
    val proof = mobileProof(key, ticket)
    return attributes.any { (k, value) -> k.startsWith("p") && MessageDigest.isEqual(proof, value) }
}

internal data class LanCandidate(val ip: InetAddress, val method: String)

internal class LanScanBudget {
    private val started = mutableMapOf<Boolean, Long>()
    fun begin(mobile: Boolean, now: Long, idle: Boolean): Boolean {
        val interval = if (idle) 60_000L else 15_000L
        if (now - (started[mobile] ?: -60_000L) < interval) return false
        started[mobile] = now
        return true
    }

    fun reset() = started.clear()
}

internal fun missingDesktops(peers: List<Computer>, online: Set<String>) =
    peers.filter { it.lanAllowed && !it.mobile && it.pin !in online }.map { it.pin }.toSet()

internal suspend fun retryDesktopNotices(
    target: InetAddress?, listeners: List<Inet6Address>, previous: InetAddress?, hasIPv4: Boolean,
    wait: suspend (Long) -> Unit = { delay(it) },
    fast: Boolean = previous != null,
    send: (Inet6Address?) -> Boolean
) {
    val sources = listeners.filter { target != null && lanSource(it, target, null) }.distinct().take(2)
    if (sources.isEmpty() && !hasIPv4) return
    var index = if (previous == null || previous == sources.firstOrNull()) 1 else 0
    val pauses = if (!fast) longArrayOf(4_000L, 6_000L, 16_000L)
        else longArrayOf(1_000L, 2_000L, 4_000L, 8_000L, 15_000L)
    var round = 0
    while (true) {
        wait(pauses.getOrNull(round) ?: 60_000L)
        if (!send(sources.getOrNull(index) ?: sources.firstOrNull())) return
        index = 1 - index
        round++
    }
}

internal class LanNotices(private val app: Context, private val link: WifiLink,
                          private val power: PowerPolicy,
                          createTransfers: (CoroutineScope) -> TransferDiscovery = { TransferDiscovery(app, it) },
                          private val wait: suspend (Long) -> Unit = { delay(it) }) : Closeable {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    @Volatile private var interactive = power.interactive
    private var lastResume = -10_000L
    private var lastCheck = -3_000L
    private data class Hint(val candidate: LanCandidate, val at: Long, val offlineOnly: Boolean)
    private class Window(val key: ByteArray, val mobile: Boolean) {
        var nextAt = 0L
        var sent: InetAddress? = null
        var latest: Hint? = null
        var timer: Job? = null
    }
    private val windows = mutableMapOf<String, Window>()
    @Volatile var onMobile: ((String, InetAddress) -> Unit)? = null
    private val scans = mutableMapOf<Boolean, Job>()
    private val probes = ConcurrentHashMap<String, Job>()
    private val manual = ConcurrentHashMap<String, Job>()
    private val budget = LanScanBudget()
    private val transfers = createTransfers(scope)
    private val broadcastBudget = BroadcastBudget()
    private val manualBudget = BroadcastBudget(3_000L)
    private fun nearby(ip: InetAddress) = scope.isActive && ip.isSiteLocalAddress &&
        lanSource(link.local, ip, link.prefix) && link.hotspot?.allows(ip) != false

    fun start() {
        transfers.start()
        scope.launch {
            Computers.discoveryKeys.collect { keys ->
                synchronized(this@LanNotices) {
                    val current = Computers.keys
                    windows.entries.removeIf { (pin, window) ->
                        if (current[pin] === window.key) false else {
                            window.timer?.cancel()
                            true
                        }
                    }
                }
                for (pin in probes.keys) if (pin !in keys) probes.remove(pin)?.cancel()
                for (pin in manual.keys) if (pin !in keys) manual.remove(pin)?.cancel()
                for ((pin, key) in keys) {
                    announce(pin, key)
                }
                if (keys.isNotEmpty()) {
                    if (interactive || power.enhanced) browse()
                    if (interactive) transfers.trigger(BleTrigger.START)
                } else synchronized(this@LanNotices) {
                    scans.values.forEach { it.cancel() }
                    scans.clear()
                    budget.reset()
                    transfers.stop()
                }
            }
        }
    }

    @Synchronized fun sleep() {
        interactive = false
        manual.values.forEach { it.cancel() }
        transfers.sleep()
        if (power.enhanced) return
        Outbox.sleepStandby(scope, power)
        probes.values.forEach { it.cancel() }
        scans.values.forEach { it.cancel() }
        scans.clear()
    }

    fun connected(pin: String) {
        manual.remove(pin)?.cancel()
        probes.remove(pin)?.cancel()
        transfers.connected(pin)
        if (missingDesktops(Computers.all.value, Bridge.state.value.online + pin).isEmpty()) {
            synchronized(this) { scans.remove(false)?.cancel() }
        }
    }

    fun checkStale() {
        if (interactive && scope.isActive) Outbox.checkStale(scope, power) { pin ->
            scope.launch { recover(setOf(pin)) }
        }
    }

    fun disconnected(pin: String, previous: InetAddress) {
        schedule(pin, Computers.keys[pin] ?: return, previous)
        if (interactive) transfers.trigger(BleTrigger.DISCONNECTED, pin)
    }

    private fun desktopIPv6(pin: String): InetAddress? {
        if (link.ipv6.isEmpty()) return null
        val target = Computers.lastDesktopIPv6(app, pin) ?: return null
        return target.takeUnless { Bridge.state.value.missingIPv6Route(it) }
    }

    private fun schedule(pin: String, key: ByteArray, previous: InetAddress?, fast: Boolean = previous != null) {
        if (!scope.isActive || !interactive && !power.enhanced || pin in Bridge.state.value.online) return
        val job = scope.launch(start = CoroutineStart.LAZY) {
            val v6 = desktopIPv6(pin)
            val v4 = Computers.lastLAN(app, pin)?.takeIf { it is Inet4Address && nearby(it) }
            val broadcast = if (interactive) discoveryBroadcast(link) else null
            val canBrowse = fast && interactive && Build.VERSION.SDK_INT >= 34 && link.network != null
            var attempt = 0
            retryDesktopNotices(v6, link.ipv6, previous, v4 != null || broadcast != null || canBrowse, wait = wait, fast = fast) { source ->
                if (!isActive || !interactive && !power.enhanced ||
                    pin in Bridge.state.value.online || Computers.keys[pin] !== key ||
                    Computers.all.value.none { it.pin == pin && !it.mobile && it.lanAllowed }) return@retryDesktopNotices false
                val target6 = source?.let { local ->
                    desktopIPv6(pin)?.takeIf { lanSource(local, it, null) }
                }
                val target4 = Computers.lastLAN(app, pin)?.takeIf { it is Inet4Address && nearby(it) }
                if (source != null && target6 != null) notify(pin, key, target6, source)
                if (target4 != null) notify(pin, key, target4)
                attempt++
                val wide = if (fast) 2 else 1
                if (attempt == wide && interactive && broadcast != null &&
                    broadcastBudget.take(pin, SystemClock.elapsedRealtime())) {
                    notify(pin, key, broadcast, broadcast = true)
                }
                if (fast && attempt == 3 && interactive)
                    browse(desktopsOnly = true)
                target6 != null || target4 != null || attempt < (if (canBrowse) 3 else wide)
            }
        }
        probes.put(pin, job)?.cancel()
        job.invokeOnCompletion { probes.remove(pin, job) }
        job.start()
    }

    @Synchronized fun resume(slept: Long, focused: Boolean = false) {
        val now = SystemClock.elapsedRealtime()
        val waking = !interactive
        interactive = true
        if (!scope.isActive) return
        if (waking) {
            Outbox.wakeStandby(scope, power, ::recoverLost)
            transfers.wake()
        } else if (focused) {
            transfers.sync()
        }
        val check = (focused || slept >= 60_000L) && now - lastCheck >= 3_000L
        val announce = waking || now - lastResume >= if (focused) 3_000L else 10_000L
        if (!check && !announce) return
        if (check) lastCheck = now
        if (announce) lastResume = now
        scope.launch {
            if (announce) {
                val missing = missingDesktops(Computers.all.value, Bridge.state.value.online)
                if (missing.isNotEmpty()) launch { recover(missing, fast = waking) }
            }
            if (check) Outbox.checkStandby(scope, power, ::recoverLost)
        }
    }

    private fun recoverLost(pin: String) {
        scope.launch {
            withTimeoutOrNull(1000) { Bridge.state.first { pin !in it.online } }
            if (pin !in Bridge.state.value.online) {
                recover(setOf(pin), fast = true)
                if (interactive) transfers.trigger(BleTrigger.DISCONNECTED, pin)
            }
        }
    }

    @Synchronized fun retry(pin: String) {
        val key = Computers.keys[pin] ?: return
        if (!interactive || !scope.isActive || manual[pin]?.isActive == true ||
            Computers.all.value.none { it.pin == pin && !it.mobile && it.lanAllowed }) return
        val job = scope.launch(start = CoroutineStart.LAZY) {
            for ((round, pause) in longArrayOf(0L, 1_000L, 2_000L, 4_000L, 8_000L).withIndex()) {
                if (pause != 0L) wait(pause)
                if (!isActive || !interactive || Computers.keys[pin] !== key || pin in Outbox.ready.value ||
                    Computers.all.value.none { it.pin == pin && !it.mobile && it.lanAllowed }) break
                notifyCached(pin, key)
                if (round == 0 || round == 2) {
                    val wide = discoveryBroadcast(link)
                    if (wide != null && manualBudget.take(pin, SystemClock.elapsedRealtime()))
                        notify(pin, key, wide, broadcast = true)
                    browse(desktopsOnly = true)
                }
            }
        }
        manual[pin] = job
        job.invokeOnCompletion { manual.remove(pin, job) }
        job.start()
        transfers.trigger(BleTrigger.MANUAL, pin)
    }

    fun routeRestored() {
        val check: Boolean
        synchronized(this) {
            if (!scope.isActive || !interactive && !power.enhanced) return
            check = interactive
        }
        scope.launch {
            val missing = missingDesktops(Computers.all.value, Bridge.state.value.online)
            for (pin in missing) {
                val key = Computers.keys[pin] ?: continue
                announce(pin, key, fast = true)
            }
            if (check && missing.isNotEmpty()) transfers.trigger(BleTrigger.NETWORK)
            if (check) Outbox.checkStandby(scope, power, ::recoverLost)
        }
    }

    private suspend fun recover(pins: Set<String>, fast: Boolean = false) {
        if (!interactive || !scope.isActive) return
        for (pin in pins) {
            val key = Computers.keys[pin] ?: continue
            announce(pin, key, fast)
        }
        if (fast) return
        delay(350)
        if (scope.isActive && interactive &&
            missingDesktops(Computers.all.value, Bridge.state.value.online).any { it in pins }) {
            browse(desktopsOnly = true)
        }
    }

    private fun announce(pin: String, key: ByteArray, fast: Boolean = false) {
        if (!interactive && !power.enhanced) return
        notifyCached(pin, key)
        if (Computers.all.value.any { it.pin == pin && !it.mobile && it.lanAllowed })
            schedule(pin, key, previous = null, fast = fast)
    }

    private fun notifyCached(pin: String, key: ByteArray) {
        val v6 = desktopIPv6(pin)
        val source = v6?.let { peer -> link.ipv6.firstOrNull { lanSource(it, peer, null) } }
        if (v6 != null && source != null) notify(pin, key, v6, source)
        Computers.lastLAN(app, pin)?.let { notify(pin, key, it) }
    }

    private fun notify(pin: String, key: ByteArray, target: InetAddress, local: InetAddress = link.local, broadcast: Boolean = false) {
        if (!scope.isActive || !lanSource(local, target, link.prefix) ||
            (if (broadcast) !interactive || discoveryBroadcast(link) != target else link.hotspot?.allows(target) == false) ||
            Computers.keys[pin] !== key) return
        runCatching {
            val packet = mobileNotice(key, local, System.currentTimeMillis() / 1000, ByteArray(12).also(SecureRandom()::nextBytes))
            DatagramSocket(null).use { socket ->
                if (broadcast) socket.broadcast = true
                socket.bindLanDiscovery(local) { link.network?.bindSocket(it) }
                if (scope.isActive && (!broadcast || interactive) && Computers.keys[pin] === key)
                    socket.send(DatagramPacket(packet, packet.size, target, FIND_PORT))
            }
        }.onFailure { if (scope.isActive) Diagnostics.discovery(LanStage.UDP_NOTIFY, it) }
    }

    fun receive(data: ByteArray, source: InetAddress, fromBonjour: Boolean = false) {
        if (!nearby(source)) return
        val transfer = !fromBonjour && data.getOrNull(4)?.toInt() == TRANSFER_NOTICE
        for (p in Computers.all.value) {
            val key = Computers.keys[p.pin] ?: continue
            if (p.lanAllowed && (!transfer || p.permanent) &&
                validNotice(data, key, p.mobile, source, System.currentTimeMillis() / 1000, transfer)) {
                if (transfer && interactive) transfers.trigger(BleTrigger.TRANSFER, p.pin, ByteBuffer.wrap(data).getLong(13))
                accept(p, key, source, HistoryValue.ANNOUNCEMENT.stored, offlineOnly = fromBonjour)
                return
            }
        }
    }

    @Synchronized private fun accept(peer: Computer, key: ByteArray, source: InetAddress, method: String,
                                     offlineOnly: Boolean = false) {
        val pin = peer.pin
        if (!nearby(source) || Computers.keys[pin] !== key || !peer.lanAllowed ||
            offlineOnly && pin in Bridge.state.value.online) return
        val window = windows[pin]?.takeIf { it.key === key && it.mobile == peer.mobile }
            ?: Window(key, peer.mobile).also { windows.put(pin, it)?.timer?.cancel() }
        val now = SystemClock.elapsedRealtime()
        if (now < window.nextAt && source == window.sent) return
        window.latest = Hint(LanCandidate(source, method), now, offlineOnly)
        if (now >= window.nextAt) {
            window.timer?.cancel()
            deliver(pin, window)
        } else if (window.timer == null) {
            val deadline = window.nextAt
            window.timer = scope.launch {
                wait(deadline - SystemClock.elapsedRealtime())
                synchronized(this@LanNotices) {
                    if (isActive && windows[pin] === window) deliver(pin, window)
                }
            }
        }
    }

    private fun current(pin: String, window: Window, hint: Hint) =
        Computers.keys[pin] === window.key && nearby(hint.candidate.ip) &&
            SystemClock.elapsedRealtime() - hint.at < 60_000L &&
            (!hint.offlineOnly || pin !in Bridge.state.value.online) &&
            Computers.all.value.any { it.pin == pin && it.mobile == window.mobile && it.lanAllowed }

    private fun deliver(pin: String, window: Window) {
        window.timer = null
        val hint = window.latest ?: return
        if (!current(pin, window, hint)) {
            window.latest = null
            return
        }
        val source = hint.candidate.ip
        window.sent = source
        window.nextAt = SystemClock.elapsedRealtime() + 3_000L
        if (window.mobile) onMobile?.invoke(pin, source)
        else {
            window.latest = null
            scope.launch { if (current(pin, window, hint)) notify(pin, window.key, source) }
        }
    }

    @Synchronized fun take(pin: String, key: ByteArray): LanCandidate? {
        val window = windows[pin]?.takeIf { it.mobile && it.key === key } ?: return null
        val hint = window.latest ?: return null
        window.latest = null
        window.timer?.cancel()
        window.timer = null
        return hint.candidate.takeIf { current(pin, window, hint) }
    }

    @Synchronized fun browse(phonesOnly: Boolean = false, idle: Boolean = false, desktopsOnly: Boolean = false) {
        val network = link.network ?: return
        if (Build.VERSION.SDK_INT < 34 || !scope.isActive || desktopsOnly && !interactive) return
        val nsd = app.getSystemService(NsdManager::class.java) ?: return
        val now = SystemClock.elapsedRealtime()
        for (mobile in listOf(false, true)) {
            if (phonesOnly && !mobile || desktopsOnly && mobile || scans[mobile]?.isActive == true) continue
            if (!mobile && missingDesktops(Computers.all.value, Bridge.state.value.online).isEmpty()) continue
            if (Computers.all.value.none { it.lanAllowed && it.mobile == mobile } || !budget.begin(mobile, now, idle)) continue
            scans[mobile] = scope.launch {
                val type = if (mobile) "_flitkin._tcp." else "_flitkin._udp."
                LanBrowser(nsd, network, app.mainExecutor) { info ->
                    launch { resolved(info, mobile) }
                }.use { browser ->
                    runCatching { browser.start(type) }
                        .onFailure { Diagnostics.discovery(LanStage.MDNS_BROWSE, it) }
                        .onSuccess { delay(if (mobile) 8_000L else 5_000L) }
                }
            }
        }
    }

    @RequiresApi(34)
    private fun resolved(info: NsdServiceInfo, mobile: Boolean) {
        if (info.network != link.network || info.port != (if (mobile) Relay.PORT else FIND_PORT)) return
        val ip = info.hostAddresses.firstOrNull { nearby(it) } ?: return
        if (!mobile) {
            val value = info.attributes["fk5"] ?: return
            val packet = runCatching { Base64.getUrlDecoder().decode(value) }.getOrNull() ?: return
            if (packet.size == NOTICE_SIZE && packet[4].toInt() == 2) receive(packet, ip, fromBonjour = true)
            return
        }
        for (peer in Computers.all.value) {
            val key = Computers.keys[peer.pin] ?: continue
            if (peer.mobile && peer.lanAllowed && validMobileService(info.attributes, key, ip)) {
                accept(peer, key, ip, "Bonjour / mDNS")
                return
            }
        }
    }

    @Synchronized override fun close() {
        transfers.close()
        scope.cancel()
        onMobile = null
        windows.clear()
    }
}

@RequiresApi(34)
internal class LanBrowser(private val manager: NsdManager, private val network: android.net.Network,
                         private val executor: java.util.concurrent.Executor,
                         private val prefix: String = "FK-",
                         private val lost: (NsdServiceInfo) -> Unit = {},
                         private val result: (NsdServiceInfo) -> Unit
) : NsdManager.DiscoveryListener, Closeable {
    private var closed = false
    private val callbacks = mutableSetOf<NsdManager.ServiceInfoCallback>()
    private var budget = 32
    fun start(type: String) = manager.discoverServices(type, NsdManager.PROTOCOL_DNS_SD, network, executor, this)
    override fun onDiscoveryStarted(type: String) = Unit
    override fun onStartDiscoveryFailed(type: String, error: Int) {
        Diagnostics.note(LogEvent.DISCOVERY, LanStage.MDNS_BROWSE, "mdns_failed", systemCode = error)
    }
    override fun onDiscoveryStopped(type: String) = Unit
    override fun onStopDiscoveryFailed(type: String, error: Int) {
        Diagnostics.note(LogEvent.DISCOVERY, LanStage.MDNS_BROWSE, "mdns_failed", systemCode = error)
    }
    @Synchronized override fun onServiceLost(info: NsdServiceInfo) {
        if (!closed && info.network == network) lost(info)
    }

    @Synchronized override fun onServiceFound(info: NsdServiceInfo) {
        if (closed || info.network != network || !info.serviceName.startsWith(prefix) ||
            callbacks.size >= 12 || budget-- <= 0) return
        val cb = object : NsdManager.ServiceInfoCallback {
            override fun onServiceUpdated(info: NsdServiceInfo) {
                if (finish(this)) result(info)
            }
            override fun onServiceInfoCallbackRegistrationFailed(error: Int) {
                Diagnostics.note(LogEvent.DISCOVERY, LanStage.MDNS_RESOLVE, "mdns_failed", systemCode = error)
                finish(this)
            }
            override fun onServiceInfoCallbackUnregistered() = Unit
            override fun onServiceLost() { finish(this) }
        }
        callbacks.add(cb)
        runCatching { manager.registerServiceInfoCallback(info, executor, cb) }.onFailure {
            callbacks.remove(cb)
            Diagnostics.discovery(LanStage.MDNS_RESOLVE, it)
        }
    }

    @Synchronized private fun finish(cb: NsdManager.ServiceInfoCallback): Boolean {
        if (!callbacks.remove(cb)) return false
        runCatching { manager.unregisterServiceInfoCallback(cb) }
            .onFailure { Diagnostics.discovery(LanStage.MDNS_UNREGISTER, it) }
        return !closed
    }

    @Synchronized override fun close() {
        closed = true
        runCatching { manager.stopServiceDiscovery(this) }.onFailure { Diagnostics.discovery(LanStage.MDNS_BROWSE, it) }
        callbacks.toList().forEach { finish(it) }
    }
}
