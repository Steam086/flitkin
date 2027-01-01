package com.flitkin.bridge

import java.net.Inet6Address
import java.net.InetAddress
import java.nio.ByteBuffer
import java.util.UUID
import org.junit.Assert.*
import org.junit.Test

class PairBeaconTest {
    private val id = "0123456789abcdef0123456789abcdefe719739a92c5f6da68213e3c"
    private val service = UUID.fromString("464b5001-0123-4567-89ab-cdef01234567")
    private val v4 = InetAddress.getByName("192.168.1.8")
    private val v6 = InetAddress.getByName("2001:db8:13::1")
    private val local = InetAddress.getByName("2001:db8:10::5") as Inet6Address
    private val state = BridgeState(ip4 = "192.168.1.2", boundV6 = listOf(local))

    private fun packet(vararg ips: InetAddress): ByteArray {
        val b = ByteBuffer.allocate(128).putInt(0x464b5031).put(id.hexToByteArray()).putLong(1120)
            .put(ByteArray(16) { 42 })
        ips.forEachIndexed { i, ip ->
            b.put(ip.address.size.toByte()).put(ip.address).putShort((54321 + i).toShort())
        }
        return b.array().copyOf(b.position())
    }

    @Test fun strictRecordAndIndependentNamespace() {
        val data = packet(v4, v6)
        val row = parsePairBeacon(service, data, 1000)
        assertEquals(listOf(v4, v6), row.map { it.ip })
        assertEquals(listOf(54321, 54322), row.map { it.port })
        assertTrue(row.all { it.id == id })
        assertArrayEquals(ByteArray(16) { 42 }, row.first().beacon?.challenge)
        for (bad in listOf(data.copyOf(81), data.copyOf(83), packet(v4, v4),
            packet(InetAddress.getByName("100.64.1.2")), packet(InetAddress.getByName("fe80::2")),
            data.clone().apply { this[0]++ }, data.clone().apply { this[56] = 17 },
            data.clone().apply { this[61] = 0 })) {
            assertThrows(IllegalArgumentException::class.java) { parsePairBeacon(service, bad, 1000) }
        }
        for (other in listOf(nearbyService, pairService, UUID.randomUUID())) {
            assertThrows(IllegalArgumentException::class.java) { parsePairBeacon(other, data, 1000) }
        }
        for (time in listOf(969L, 1120L)) {
            assertThrows(PairFailure::class.java) { parsePairBeacon(service, data, time) }
        }
        assertThrows(IllegalArgumentException::class.java) { NearbyTicket.decrypt(ByteArray(32), service, data, 1000) }
    }

    @Test fun crossCampusOnlyWithBluetoothHint() {
        val ble = parsePairBeacon(service, packet(v6), 1000).single().beacon!!
        assertFalse(state.acceptsLocalPair(v6, 24))
        assertFalse(sameIPv6Site(local, v6, qr = true))
        assertTrue(state.acceptsLocalPair(v6, 24, ble))
        for (literal in listOf("2001:db8:14::1", "fe80::1", "192.168.2.8", "192.168.1.2")) {
            assertFalse(state.acceptsLocalPair(InetAddress.getByName(literal), 24, ble))
        }
        val unrelated = InetAddress.getByName("2001:db8:17::1") as Inet6Address
        assertEquals(local, state.copy(boundV6 = listOf(unrelated, local)).pairSource(v6, false, ble))
    }

    @Test fun mergedRowHasOneClaimAndFallsBackToOrdinaryLan() {
        val endpoints = parsePairBeacon(service, packet(v4, v6), 1000)
        val list = LocalPairList()
        val typed = LocalEndpoint(id, v4, 54321)
        list.observe(typed, 0, "mdns")
        list.observe(typed, 0)
        endpoints.forEach { list.observe(it, 0) }
        val row = list.snapshot(0, 1000).single()
        assertEquals(endpoints, row)
        val selected = row.first().copy(alternate = row.last())
        assertThrows(IllegalArgumentException::class.java) { ManualJoin.nearby(selected, "") }
        val target = ManualJoin.nearby(selected, "012345")
        val race = PairRace(PairDial(target))
        assertTrue(race.dual)
        var claims = 0
        race.run { dial, claim ->
            if (dial === race.first) throw PairFailure(PairProblem.UNREACHABLE)
            assertEquals(v6, dial.target.ip)
            assertEquals("012345", (dial.target as ManualJoin).code)
            if (claim()) claims++
        }
        assertEquals(1, claims)
        val pin = "a".repeat(64)
        val online = state.withControls(setOf(pin)).pairedStatuses(listOf(Computer(pin, "Desk")), emptySet())
        assertTrue(nearbyCandidates(list.snapshot(0, 1000), online).isEmpty())
        assertEquals(listOf(typed), list.snapshot(1000, 1120).single())
    }
}
