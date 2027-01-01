package com.flitkin.bridge

import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.RouteInfo
import android.os.Build
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import java.io.IOException
import java.net.DatagramSocket
import java.net.Inet6Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Socket

internal data class WifiRoute(
    val source: Inet6Address? = null,
    val error: String? = null,
    @param:androidx.annotation.StringRes val reason: Int = R.string.address_not_ready
)

internal sealed interface Ipv6Failure {
    val message: String

    data class Unavailable(val interfaces: Int, val route: WifiRoute, val flags: String) : Ipv6Failure {
        override val message get() = qty(R.plurals.ipv6_interfaces, interfaces, route.error ?: tr(route.reason),
            flags.ifEmpty { tr(R.string.none) })
    }

    data class Bind(val count: Int, val errno: String?) : Ipv6Failure {
        override val message get() = qty(R.plurals.ipv6_bind_failed, count, errno ?: tr(R.string.address_not_ready))
    }

    data object NoDefaultRoute : Ipv6Failure {
        override val message get() = tr(R.string.ipv6_no_default_route)
    }
}

internal fun hasIPv6DefaultRoute(properties: LinkProperties): Boolean =
    properties.routes.any { it.isDefaultRoute && it.destination.address is Inet6Address }

internal fun LinkProperties.specificIPv6Routes() = routes.filterTo(mutableSetOf()) {
    !it.isDefaultRoute && it.destination.address is Inet6Address &&
        (Build.VERSION.SDK_INT < 33 || it.type == RouteInfo.RTN_UNICAST)
}

// A missing default does not invalidate on-link peers or more specific routes.
internal fun BridgeState.missingIPv6Route(peer: InetAddress): Boolean =
    ipv6Failure == Ipv6Failure.NoDefaultRoute && peer is Inet6Address &&
        boundV6.any { nearbyIPv6(it, peer) } &&
        boundV6.none { it.address.copyOf(8).contentEquals(peer.address.copyOf(8)) } &&
        ipv6Routes.none { it.matches(peer) }

internal inline fun Socket.bindLanSource(local: InetAddress, selectNetwork: (Socket) -> Unit): Exception? =
    bindLanSource(local, {}, selectNetwork)

internal inline fun Socket.bindLanSource(local: InetAddress, selected: (Exception?) -> Unit,
                                         selectNetwork: (Socket) -> Unit): Exception? {
    val failure = selectLanNetwork { selectNetwork(this) }
    selected(failure)
    bind(InetSocketAddress(local, 0))
    return failure
}

private val processNetworkLock = Any()

internal fun Throwable.isVpnRestriction(): Boolean =
    this is SecurityException || boundedCauses().any {
        if (it is ErrnoException) {
            val name = OsConstants.errnoName(it.errno)
            name == "EPERM" || name == "EACCES"
        } else {
            val text = it.message ?: return@any false
            "EPERM" in text || "EACCES" in text
        }
    }

@Suppress("DEPRECATION")
internal fun ConnectivityManager.activeVpnState(): Boolean? = runCatching {
    allNetworks.any { getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }
}.getOrNull()

internal fun vpnNetworkRequest(): NetworkRequest = NetworkRequest.Builder()
    .removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
    .addTransportType(NetworkCapabilities.TRANSPORT_VPN)
    .build()

internal fun probeLanNetwork(network: Network): Exception? = try {
    DatagramSocket(null).use { selectLanNetwork { network.bindSocket(it) } }
} catch (e: IOException) {
    e
} catch (e: SecurityException) {
    e
}

internal data class LanListenerScope(val networkBound: Boolean, val selectionFailure: Exception?)

// Stamp listening sockets with the Wi-Fi netId so SYN-ACKs and accepted streams bypass a bypassable VPN.
internal inline fun <T> withLanServerScope(
    cm: ConnectivityManager?,
    network: Network?,
    probe: (Network) -> Exception? = ::probeLanNetwork,
    bindNetwork: (Network?) -> Boolean = { runCatching { cm?.bindProcessToNetwork(it) == true }.getOrDefault(false) },
    currentNetwork: () -> Network? = { runCatching { cm?.boundNetworkForProcess }.getOrNull() },
    block: () -> T
): Pair<T, LanListenerScope> {
    if (cm == null || network == null) {
        return block() to LanListenerScope(networkBound = false, selectionFailure = null)
    }
    val failure = probe(network)
    if (failure != null) {
        return block() to LanListenerScope(networkBound = false, selectionFailure = failure)
    }
    return synchronized(processNetworkLock) {
        val previous = currentNetwork()
        val bound = bindNetwork(network)
        try {
            val result = try {
                block()
            } catch (e: IOException) {
                if (bound && e.isVpnRestriction()) {
                    bindNetwork(previous)
                    return@synchronized block() to LanListenerScope(networkBound = false, selectionFailure = e)
                }
                throw e
            } catch (e: SecurityException) {
                if (bound) {
                    bindNetwork(previous)
                    return@synchronized block() to LanListenerScope(networkBound = false, selectionFailure = e)
                }
                throw e
            }
            result to LanListenerScope(networkBound = bound, selectionFailure = null)
        } finally {
            if (bound) bindNetwork(previous)
        }
    }
}

private inline fun selectLanNetwork(select: () -> Unit): Exception? = try {
    select()
    null
} catch (e: IOException) {
    e
} catch (e: SecurityException) {
    e
}

internal inline fun DatagramSocket.bindLanDiscovery(
    local: InetAddress, port: Int = 0, selected: (Exception?) -> Unit = {},
    selectNetwork: (DatagramSocket) -> Unit
) {
    val failure = selectLanNetwork { selectNetwork(this) }
    selected(failure)
    val wildcard = port != 0 && failure == null
    bind(if (wildcard) InetSocketAddress("0.0.0.0", port) else InetSocketAddress(local, port))
}

internal fun socketReason(error: Throwable): String {
    val errno = error.boundedCauses().filterIsInstance<ErrnoException>().firstOrNull()
    return errno?.let { OsConstants.errnoName(it.errno) } ?: error.javaClass.simpleName
}

internal fun wifiRoute(network: Network): WifiRoute {
    return try {
        val fd = Os.socket(OsConstants.AF_INET6, OsConstants.SOCK_DGRAM, OsConstants.IPPROTO_UDP)
        try {
            network.bindSocket(fd)
            val destination = InetAddress.getByAddress(byteArrayOf(
                0x20, 1, 0x0d, 0xb8.toByte(), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1))
            Os.connect(fd, destination, 9)
            val ip = (Os.getsockname(fd) as? InetSocketAddress)?.address
            if (ip is Inet6Address && globalIPv6(ip)) WifiRoute(source = ip)
            else WifiRoute(reason = R.string.no_global_address)
        } finally {
            Os.close(fd)
        }
    } catch (e: ErrnoException) {
        WifiRoute(error = socketReason(e))
    } catch (e: IOException) {
        WifiRoute(error = socketReason(e))
    } catch (e: SecurityException) {
        WifiRoute(reason = R.string.permissions_limited)
    }
}
