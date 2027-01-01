package com.flitkin.bridge

import android.content.Context
import androidx.core.content.edit
import java.net.InetAddress
import java.security.SecureRandom
import java.util.Base64
import java.util.concurrent.atomic.AtomicReference
import kotlin.concurrent.thread
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

internal fun String.takeUtf16(limit: Int) = take(limit).let {
    if (it.lastOrNull()?.isHighSurrogate() == true) it.dropLast(1) else it
}

internal data class Computer(val pin: String, val name: String, val phoneAddress: String? = null,
                             val route: TailRoute? = null, val tailHint: String? = null,
                             val expires: Long = 0, val folderPalette: FolderPalette = FolderPalette.SLATE,
                             val deviceIcon: DeviceIcon = DeviceIcon.DEFAULT, val clipSync: Int = 0) {
    val permanent get() = expires == 0L
    val expired get() = !permanent && expires <= System.currentTimeMillis()
    val lanAllowed get() = !expired && route?.mode != RouteMode.TAIL
    val mobile get() = phoneAddress != null
    val icon get() = deviceIcon.resolve(mobile)
}

internal data class VerifiedLAN(val address: String, val previous: String?, val method: String,
                                val at: Long, val elapsedMillis: Long?)

internal object Computers {
    val sessions = Sessions()
    private val keyState = MutableStateFlow<Map<String, ByteArray>>(emptyMap())
    val discoveryKeys = keyState.asStateFlow()
    @Volatile var keys: Map<String, ByteArray> = emptyMap()
        private set
    private val observations = MutableStateFlow<Map<String, VerifiedLAN>>(emptyMap())
    val verifiedLAN = observations.asStateFlow()
    private val entries = MutableStateFlow<List<Computer>>(emptyList())
    val all = entries.asStateFlow()
    private val pending = AtomicReference<PairProbe?>()
    @Volatile private var disabledRoutes = emptySet<String>()
    private var loaded = false
    private fun prefs(app: Context) = app.getSharedPreferences("computers", Context.MODE_PRIVATE)

    @Synchronized fun load(app: Context) {
        if (loaded) return
        refresh(app)
        loaded = true
        Diagnostics.info(LogEvent.DEVICES)
        val context = app.applicationContext
        CoroutineScope(Dispatchers.IO).launch {
            runCatching { PreviewCache.prepare(context.cacheDir) }.onFailure { Diagnostics.warn(LogEvent.TRAY_CLEAN, it) }
            runCatching { FolderParts.expire(context) }.onFailure { Diagnostics.warn(LogEvent.TRAY_CLEAN, it) }
            runCatching { FolderShares.reconcile(context) }.onFailure { Diagnostics.warn(LogEvent.SHARE_LOAD, it) }
            all.collectLatest { peers ->
                val first = peers.filterNot { it.permanent }.minByOrNull { it.expires } ?: return@collectLatest
                while (!first.expired) delay((first.expires - System.currentTimeMillis()).coerceIn(1L, 60_000L))
                changePeer(context, first.pin) {
                    if (first in all.value && first.expired) {
                        runCatching { remove(context, first.pin) }.onFailure {
                            Diagnostics.error(LogEvent.REVOKE, it)
                            synchronized(sessions) {
                                revoke(first.pin)
                                keys = keys - first.pin
                                keyState.value = keys
                                observations.value = observations.value - first.pin
                                entries.value = all.value - first
                            }
                        }
                    }
                }
            }
        }
    }

    private fun routeMode(p: android.content.SharedPreferences, pin: String): RouteMode? {
        val key = "mode.$pin"
        if (!p.contains(key)) return RouteMode.AUTO
        val name = try { p.getString(key, null) } catch (_: ClassCastException) { return null }
        return RouteMode.entries.firstOrNull { it.name == name }
    }

    private fun refresh(app: Context) {
        val p = prefs(app)
        val disabled = mutableSetOf<String>()
        val rawPeers = p.all.filterKeys { it.startsWith("peer.") }.mapNotNull { (key, value) ->
            val pin = key.removePrefix("peer.")
            val mode = routeMode(p, pin)
            if (mode == null) {
                disabled.add(pin)
                return@mapNotNull null
            }
            Triple(pin, value as String, mode)
        }.sortedWith(compareBy({ it.second }, { it.first }))
        val edit = p.edit()
        var generated = false
        val palettes = LinkedHashMap<String, FolderPalette>(rawPeers.size)
        for ((pin, _) in rawPeers) {
            FolderPalette.find(p.getString("folderColor.$pin", null))?.let { palettes[pin] = it }
        }
        for ((pin, _) in rawPeers) {
            if (pin !in palettes) {
                val assigned = FolderPalette.nextDefault(palettes.values)
                palettes[pin] = assigned
                edit.putString("folderColor.$pin", assigned.id)
                generated = true
            }
        }
        val peers = rawPeers.map { (pin, name, mode) ->
            val hint = p.getString("hint.$pin", null)
            Computer(pin, name, p.getString("phone.$pin", null),
                p.getString("tail.$pin", null)?.let { host ->
                    TailRoute(host, mode,
                        p.getBoolean("cell.$pin", false), p.getBoolean("remote.$pin", false),
                        automatic = host.isEmpty()).resolve(hint)
                }, hint,
                expires = p.getLong("expires.$pin", 0),
                folderPalette = palettes.getValue(pin),
                deviceIcon = DeviceIcon.fromId(p.getString("icon.$pin", null)),
                clipSync = p.getInt("clip.$pin", 0) and 31)
        }
        val next = peers.filter { it.lanAllowed }.associate { peer ->
            val field = "find.${peer.pin}"
            val key = p.getString(field, null)?.let { Base64.getDecoder().decode(it) }
                ?: ByteArray(32).also {
                    generated = true
                    SecureRandom().nextBytes(it)
                    edit.putString(field, Base64.getEncoder().encodeToString(it))
                }
            peer.pin to (keys[peer.pin]?.takeIf { it.contentEquals(key) } ?: key)
        }
        if (generated) check(edit.commit())
        observations.value = observations.value.filterKeys { next[it] != null && next[it] === keys[it] }
        disabledRoutes = disabled
        keys = next
        entries.value = peers
        QuickDevices.changed(app.applicationContext, peers)
        keyState.value = next
    }

    @Synchronized fun learnLAN(app: Context, socket: java.io.Closeable, pin: String, address: InetAddress,
                               method: String = HistoryValue.INBOUND.stored, started: Long? = null) {
        if (!address.isSiteLocalAddress && !globalIPv6(address)) return
        sessions.authorizedPeer(socket, pin) {
            if (keys[pin] == null) return@authorizedPeer
            val ip = address.hostAddress ?: return@authorizedPeer
            val cached = prefs(app).getString("lan.$pin", null)
            if (address is java.net.Inet4Address && cached != ip)
                prefs(app).edit { putString("lan.$pin", ip) }
            if (globalIPv6(address) && prefs(app).getString("lan6.$pin", null) != ip)
                prefs(app).edit { putString("lan6.$pin", ip) }
            val last = observations.value[pin]
            if (last?.address != ip) {
                val previous = (last?.address ?: cached)?.takeIf { it != ip }
                observations.value = observations.value + (pin to VerifiedLAN(ip, previous, method,
                    System.currentTimeMillis(), started?.let { android.os.SystemClock.elapsedRealtime() - it }))
            }
        }
    }

    @Synchronized fun lastLAN(app: Context, pin: String): InetAddress? {
        val peer = all.value.firstOrNull { it.pin == pin && it.lanAllowed } ?: return null
        val ip = prefs(app).getString("lan.$pin", null) ?: peer.phoneAddress ?: return null
        if (!android.net.InetAddresses.isNumericAddress(ip)) return null
        return android.net.InetAddresses.parseNumericAddress(ip)
    }

    @Synchronized fun lastDesktopIPv6(app: Context, pin: String): InetAddress? {
        if (all.value.none { it.pin == pin && it.lanAllowed && !it.mobile }) return null
        val address = prefs(app).getString("lan6.$pin", null) ?: return null
        if (!android.net.InetAddresses.isNumericAddress(address)) return null
        return android.net.InetAddresses.parseNumericAddress(address).takeIf(::globalIPv6)
    }

    // Wait for the provider before taking either monitor.
    private fun changePeer(app: Context, pin: String, change: () -> Unit) = sessions.withPeerCommit(pin) {
        synchronized(this) {
            checkNotNull(routeMode(prefs(app), pin))
            change()
        }
    }

    fun learnTail(app: Context, socket: java.io.Closeable, pin: String, host: String) = changePeer(app, pin) {
        sessions.authorizedPeer(socket, pin) {
            val peer = all.value.firstOrNull { it.pin == pin && !it.mobile && it.permanent }
                ?: throw java.io.IOException("Pairing revoked")
            if (peer.tailHint != host) {
                if (!prefs(app).edit().putString("hint.$pin", host).commit())
                    throw java.io.IOException("Cannot store Tailscale address")
                refresh(app)
            }
        }
    }

    fun configure(app: Context, pin: String, name: String, route: TailRoute?, permanent: Boolean,
                  folderPalette: FolderPalette = all.value.first { it.pin == pin }.folderPalette,
                  deviceIcon: DeviceIcon? = null, clipSync: Int? = null, expected: Computer? = null,
                  verifiedHint: String? = null) = changePeer(app, pin) {
        val old = all.value.first { it.pin == pin }
        check(expected == null || old == expected)
        require(!old.expired && (permanent || route == null))
        require(route == null || (!old.mobile && (route.automatic || tailHost(route.host))))
        synchronized(sessions) {
            val edit = prefs(app).edit()
            if (permanent != old.permanent) setTrust(app, edit, pin, permanent)
            if (permanent && old.permanent && clipSync != null) edit.putInt("clip.$pin", clipSync and 31)
            if (deviceIcon != null) edit.putString("icon.$pin", deviceIcon.id)
            if (old.route != null && route == null) edit.remove("hint.$pin")
            if (verifiedHint != null) {
                require(old.permanent && !old.mobile && route?.automatic == true && route.host == verifiedHint &&
                    tailLiteral(verifiedHint) != null)
                edit.putString("hint.$pin", verifiedHint)
            }
            edit.putString("folderColor.$pin", folderPalette.id)
            check(edit.putString("peer.$pin", name)
                .putString("tail.$pin", route?.storedHost).putString("mode.$pin", route?.mode?.name)
                .putBoolean("cell.$pin", route?.cellular == true)
                .putBoolean("remote.$pin", route?.receive == true).commit())
            refresh(app)
            val changedLAN = permanent != old.permanent || old.lanAllowed != (route?.mode != RouteMode.TAIL)
            if (changedLAN) revoke(pin)
            if (permanent != old.permanent && !permanent) FolderShares.reconcile(app)
        }
    }

    private fun setTrust(app: Context, edit: android.content.SharedPreferences.Editor, pin: String, permanent: Boolean) {
        FolderPlaces.forget(edit, pin)
        if (permanent) edit.remove("expires.$pin")
        else {
            FolderMemory(prefs(app)).forget(edit, pin)
            FolderShares.forget(app, edit, pin)
            edit.putLong("expires.$pin", System.currentTimeMillis() + 86_400_000L)
                .remove("clip.$pin").remove("hint.$pin").remove("tail.$pin").remove("mode.$pin")
                .remove("cell.$pin").remove("remote.$pin")
        }
    }

    fun saveTailPair(app: Context, pin: String, name: String, route: TailRoute, discovery: ByteArray,
                     recheck: () -> Unit) = changePeer(app, pin) {
        require(discovery.size == 32 && route.mode == RouteMode.AUTO && !route.receive)
        require(if (route.automatic) tailLiteral(route.host) != null else route.host.endsWith(".ts.net") && tailHost(route.host))
        check(all.value.none { it.pin == pin })
        synchronized(sessions) {
            val edit = prefs(app).edit().putString("peer.$pin", name)
                .putString("find.$pin", Base64.getEncoder().encodeToString(discovery))
                .putString("hint.$pin", route.host.takeIf { route.automatic }).putString("tail.$pin", route.storedHost)
                .putString("mode.$pin", route.mode.name).putBoolean("cell.$pin", route.cellular)
                .putBoolean("remote.$pin", false).remove("expires.$pin").remove("phone.$pin")
            recheck()
            FolderPlaces.forget(edit, pin)
            check(edit.commit())
            refresh(app)
        }
    }

    fun savePair(app: Context, pin: String, model: String, wasPaired: Boolean,
                 address: InetAddress, key: ByteArray?, permanent: Boolean) = changePeer(app, pin) {
        val existing = all.value.find { it.pin == pin }
        check((existing != null) == wasPaired)
        check(existing == null || existing.lanAllowed && existing.mobile == (key != null))
        val edit = prefs(app).edit().putString("peer.$pin", existing?.name ?: model)
        edit.remove("lan.$pin").remove("lan6.$pin").remove("find.$pin")
        if (address is java.net.Inet4Address && address.isSiteLocalAddress)
            edit.putString("lan.$pin", address.hostAddress)
        if (key != null) {
            check(key.size == 32)
            edit.putString("phone.$pin", checkNotNull(address.hostAddress))
                .putString("find.$pin", Base64.getEncoder().encodeToString(key))
        }
        synchronized(sessions) {
            setTrust(app, edit, pin, permanent)
            check(edit.commit())
            refresh(app)
            if (existing != null) revoke(pin)
            if (!permanent && existing?.permanent == true) FolderShares.reconcile(app)
        }
    }

    private fun revoke(pin: String) {
        Incoming.clear(pin); SavedReceipts.clear(pin)
        val sockets = sessions.revoke(pin)
        Diagnostics.info(LogEvent.REVOKE)
        if (sockets.isNotEmpty()) thread(name = "flitkin-revoke") {
            sockets.forEach { it.closeQuietly() }
        }
    }

    fun remove(app: Context, pin: String) = changePeer(app, pin) {
        synchronized(sessions) {
            val edit = prefs(app).edit().remove("peer.$pin").remove("icon.$pin").remove("expires.$pin").remove("find.$pin").remove("lan.$pin").remove("lan6.$pin").remove("phone.$pin")
                .remove("clip.$pin").remove("hint.$pin").remove("tail.$pin").remove("mode.$pin").remove("cell.$pin").remove("remote.$pin").remove("folderColor.$pin")
            FolderMemory(prefs(app)).forget(edit, pin)
            FolderPlaces.forget(edit, pin)
            FolderShares.forget(app, edit, pin)
            check(edit.commit())
            refresh(app)
            revoke(pin)
            FolderShares.reconcile(app)
        }
    }

    private fun activeProbe() = pending.get()?.takeIf {
        it.pin !in disabledRoutes && it.expires > System.currentTimeMillis() / 1000
    }

    fun allowed(pin: String, kind: Int, port: Int, source: InetAddress? = null, wake: Boolean = false) =
        permitted(all.value.find { it.pin == pin }, activeProbe()?.matches(pin, source) == true, kind, port, wake)

    fun trusted(pin: String) = all.value.any { it.pin == pin && it.lanAllowed } || activeProbe()?.pin == pin
    fun acceptsLAN(source: InetAddress) = all.value.any { it.lanAllowed } || activeProbe()?.source == source

    fun observeProbe(pin: String, source: InetAddress) {
        activeProbe()?.takeIf { it.matches(pin, source) }?.observe()
    }

    fun <T> probing(pin: String, source: InetAddress, expires: Long, block: (PairProbe) -> T): T {
        val probe = PairProbe(pin, source, expires)
        check(pending.compareAndSet(null, probe))
        try { return block(probe) } finally { pending.set(null) }
    }
}

internal class PairProbe(val pin: String, val source: InetAddress, val expires: Long) {
    @Volatile var observed = false
        private set
    fun matches(pin: String, source: InetAddress?) = this.pin == pin && this.source == source
    fun observe() { observed = true }
}
