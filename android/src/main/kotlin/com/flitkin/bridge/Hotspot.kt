package com.flitkin.bridge

import android.content.Context
import android.content.SharedPreferences
import android.net.ConnectivityManager
import android.net.TetheringInterface
import android.net.TetheringManager
import android.os.Build
import android.os.Handler
import androidx.annotation.RequiresApi
import java.io.Closeable
import java.net.Inet4Address
import java.net.InetAddress
import java.net.NetworkInterface
import java.nio.ByteBuffer

internal const val HOTSPOT_PREF = "prefer_hotspot"

internal data class Hotspot(val name: String, val ip: Inet4Address, val prefix: Int) {
    fun allows(peer: InetAddress) = peer is Inet4Address && peer != ip && peer.isSiteLocalAddress &&
        sameSubnet(ip, peer, prefix) && hostAddress(peer, prefix)

    fun broadcast(): InetAddress {
        val hostMask = -1 ushr prefix
        val address = ByteBuffer.wrap(ip.address).int or hostMask
        return InetAddress.getByAddress(ByteBuffer.allocate(4).putInt(address).array())
    }

    fun current(): Boolean = runCatching {
        NetworkInterface.getByName(name)?.interfaceAddresses?.any {
            it.address == ip && it.networkPrefixLength.toInt() == prefix
        } == true
    }.getOrDefault(false)
}

private val apName = Regex("(?:ap|softap|swlan|wlan|wifi|ap_br_(?:wlan|ap))\\d+")

private fun hostAddress(address: Inet4Address, prefix: Int): Boolean {
    val hostMask = -1 ushr prefix
    val host = ByteBuffer.wrap(address.address).int and hostMask
    return host != 0 && host != hostMask
}

internal fun hotspotCandidate(name: String, address: InetAddress, prefix: Int,
                              tethered: Set<String>?, upstream: Set<String>): Hotspot? {
    if (address !is Inet4Address || !address.isSiteLocalAddress || prefix !in 8..30) return null
    if (tethered != null) {
        if (name !in tethered) return null
    } else if (name in upstream || !apName.matches(name)) return null
    if (!hostAddress(address, prefix)) return null
    return Hotspot(name, address, prefix)
}

internal class HotspotSchedule {
    private var misses = 0

    fun reset() { misses = 0 }

    fun next(enabled: Boolean, tethered: Set<String>?, found: Boolean, interactive: Boolean = true): Long? {
        if (!interactive && !found && tethered.isNullOrEmpty()) return null
        if (!enabled || tethered?.isEmpty() == true || found) {
            reset()
            return if (enabled && found) 10_000L else null
        }
        val initial = if (tethered == null) 10_000L else 2_000L
        val delay = (initial shl misses).coerceAtMost(60_000L)
        misses = (misses + 1).coerceAtMost(5)
        return delay
    }
}

internal class HotspotMonitor(private val app: Context, private val handler: Handler,
                              private var interactive: Boolean, private val changed: (Hotspot?) -> Unit) : Closeable {
    private val cm = app.getSystemService(ConnectivityManager::class.java)
    private var tethered: Set<String>? = null
    private var registration: Closeable? = null
    @Volatile private var closed = false
    private val schedule = HotspotSchedule()
    private val scan = Runnable { refresh() }
    private val recheck = Runnable {
        schedule.reset()
        refresh()
    }
    private val preference = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
        if (key == HOTSPOT_PREF) requestCheck()
    }

    fun screen(on: Boolean) {
        if (interactive == on || closed) return
        interactive = on
        if (on) requestCheck()
        else if (tethered.isNullOrEmpty() && !tracking) handler.removeCallbacks(scan)
    }

    private var tracking = false

    fun requestCheck() {
        handler.removeCallbacks(recheck)
        handler.post(recheck)
    }

    fun start() {
        app.startup.registerOnSharedPreferenceChangeListener(preference)
        if (Build.VERSION.SDK_INT >= 36) {
            registration = runCatching { watchTethering() }.getOrNull()
        }
        requestCheck()
    }

    @RequiresApi(36)
    private fun watchTethering(): Closeable {
        val manager = app.getSystemService(TetheringManager::class.java)
        val callback = object : TetheringManager.TetheringEventCallback {
            override fun onTetheredInterfacesChanged(interfaces: Set<TetheringInterface>) {
                tethered = interfaces.filter { it.type == TetheringManager.TETHERING_WIFI }
                    .map { it.getInterface() }.toSet()
                schedule.reset()
                refresh()
            }
        }
        manager.registerTetheringEventCallback({ handler.post(it) }, callback)
        return Closeable { manager.unregisterTetheringEventCallback(callback) }
    }

    @Suppress("DEPRECATION")
    private fun detect(): Hotspot? {
        val names = tethered
        if (names?.isEmpty() == true || names == null && registration != null) return null
        val upstream = if (names == null) cm.allNetworks.mapNotNull {
            cm.getLinkProperties(it)?.interfaceName
        }.toSet() else emptySet()
        for (adapter in NetworkInterface.getNetworkInterfaces()?.toList().orEmpty()) {
            if (names != null && adapter.name !in names) continue
            if (names == null && !apName.matches(adapter.name)) continue
            for (entry in adapter.interfaceAddresses) {
                val candidate = hotspotCandidate(adapter.name, entry.address, entry.networkPrefixLength.toInt(),
                    names, upstream)
                if (candidate != null) return candidate
            }
        }
        return null
    }

    private fun refresh() {
        if (closed) return
        handler.removeCallbacks(scan)
        val enabled = app.startup.getBoolean(HOTSPOT_PREF, true)
        val ap = if (enabled) runCatching { detect() }.getOrNull() else null
        tracking = ap != null
        changed(ap)
        schedule.next(enabled, tethered, tracking, interactive)?.let { handler.postDelayed(scan, it) }
    }

    override fun close() {
        closed = true
        handler.removeCallbacks(recheck)
        app.startup.unregisterOnSharedPreferenceChangeListener(preference)
        handler.removeCallbacks(scan)
        runCatching { registration?.close() }
    }
}
