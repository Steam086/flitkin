package com.flitkin.bridge

import java.io.IOException
import java.net.Inet6Address
import java.net.InetAddress
import java.net.NetworkInterface

private const val TEMPORARY = 0x01
private const val DAD_FAILED = 0x08
private const val DEPRECATED = 0x20
private const val TENTATIVE = 0x40

internal fun readyAddress(flags: Int) = flags and (DAD_FAILED or TENTATIVE) == 0

internal fun wlanAddresses(local: InetAddress): List<InetAddress> = try {
    NetworkInterface.getByName("wlan0")?.inetAddresses?.toList()?.takeIf { local in it }.orEmpty()
} catch (e: IOException) {
    Diagnostics.discovery(LanStage.INTERFACE, e)
    emptyList()
} catch (e: SecurityException) {
    Diagnostics.discovery(LanStage.INTERFACE, e)
    emptyList()
}

internal fun globalIPv6(ip: InetAddress) =
    ip is Inet6Address && (ip.address[0].toInt() and 0xe0) == 0x20

internal fun wifiIPv6(
    local: InetAddress, reported: Map<InetAddress, Int>, snapshot: List<InetAddress>,
    routeSource: Inet6Address? = null
): List<Inet6Address> {
    val onWifi = snapshot.takeIf { local in it }.orEmpty()
    return (reported.keys + onWifi + listOfNotNull(routeSource)).filterIsInstance<Inet6Address>()
        .filter {
            val flags = reported[it] ?: 0
            globalIPv6(it) && flags and DAD_FAILED == 0 &&
                (flags and TENTATIVE == 0 || it in onWifi || it == routeSource)
        }
        .map { InetAddress.getByAddress(it.address) as Inet6Address }
        .sortedWith(compareBy<Inet6Address>(
            { (reported[it] ?: 0) and DEPRECATED },
            { (reported[it] ?: 0) and TENTATIVE },
            { reported[it]?.and(TEMPORARY) ?: 1 },
            { it.hostAddress }
        ))
}

internal fun enrollmentIPv6(connected: InetAddress, bound: Collection<Inet6Address>): Inet6Address? {
    val first = bound.firstOrNull() ?: return null
    if (connected != first) return first
    return bound.firstOrNull { it != first && it.address.copyOf(8).contentEquals(first.address.copyOf(8)) } ?: first
}

internal fun <T> bindAvailable(
    addresses: List<Inet6Address>, failed: (IOException) -> Unit = {},
    release: (T) -> Unit = {}, bind: (Inet6Address) -> T
): Map<Inet6Address, T> {
    val bound = linkedMapOf<Inet6Address, T>()
    try {
        for (address in addresses) {
            if (address in bound) continue
            try {
                bound[address] = bind(address)
            } catch (error: IOException) {
                failed(error)
            }
        }
    } catch (failure: Throwable) {
        bound.values.forEach(release)
        throw failure
    }
    return bound
}
