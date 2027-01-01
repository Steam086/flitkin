package com.flitkin.bridge

import java.net.Inet4Address
import java.net.InetAddress
import java.nio.ByteBuffer
import java.util.UUID

// FKP1 prefix plus one or both IPv4 (7) and IPv6 (19) endpoints.
private val pairBeaconSize = (56 + 7)..(56 + 7 + 19)

internal val pairService = UUID(0x464b500100000000L, 0)
internal val pairField = UUID.fromString("464b5001-0000-0000-0000-000000000001")

internal class PairBeacon(val challenge: ByteArray, val expires: Long) {
    fun checkTime(now: Long = System.currentTimeMillis() / 1000) {
        if (expires !in now + 1..now + 150) throw PairFailure(PairProblem.EXPIRED)
    }
}

internal fun parsePairBeacon(service: UUID, bytes: ByteArray, now: Long): List<LocalEndpoint> {
    require(bytes.size in pairBeaconSize)
    val b = ByteBuffer.wrap(bytes)
    require(b.int == 0x464b5031)
    val id = ByteArray(28).also { b.get(it) }
    val uuid = ByteBuffer.allocate(16).putInt(0x464b5001).put(id, 0, 12)
    require(UUID(uuid.getLong(0), uuid.getLong(8)) == service)
    val expires = b.long
    val beacon = PairBeacon(ByteArray(16).also { b.get(it) }, expires)
    beacon.checkTime(now)
    val results = mutableListOf<LocalEndpoint>()
    while (b.hasRemaining()) {
        val size = b.get().toInt()
        require((size == 4 || size == 16) && b.remaining() >= size + 2)
        val ip = InetAddress.getByAddress(ByteArray(size).also { b.get(it) })
        val port = b.short.toInt() and 0xffff
        require(ip.address.size == size && port >= 1024 && results.none { it.ip.address.size == size })
        require(if (ip is Inet4Address) ip.isSiteLocalAddress else globalIPv6(ip))
        results.add(LocalEndpoint(id.toHexString(), ip, port, beacon))
    }
    return results
}
