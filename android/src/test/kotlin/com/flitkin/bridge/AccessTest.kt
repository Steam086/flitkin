package com.flitkin.bridge

import java.io.Closeable
import java.io.IOException
import java.net.InetAddress
import org.junit.Assert.*
import org.junit.Test

class AccessTest {
    private val mac = Computer("old", "Mac")
    private val pc = Computer("new", "PC")

    @Test fun temporaryPhoneMayStandByButCannotAttachAfterExpiry() {
        val phone = pc.copy(phoneAddress = "192.168.1.9", expires = Long.MAX_VALUE)
        assertFalse(permitted(phone, false, FOLDER_CHANNEL, 0))
        assertFalse(permitted(phone, false, TAIL_STANDBY, 0, wake = true))
        val sessions = Sessions()
        for (kind in listOf(TAIL_UPLOAD, TAIL_STANDBY)) {
            assertTrue(permitted(phone, false, kind, 0))
            val expired = phone.copy(expires = 1)
            val socket = Closeable {}
            assertFalse(sessions.attach(socket, phone.pin) { permitted(expired, false, kind, 0) })
            assertThrows(IOException::class.java) { sessions.requireActive(socket) }
        }
    }

    @Test fun temporaryAndRevokedPeersHaveNoPersistentRights() {
        for (kind in 0..17) {
            assertFalse(permitted(null, false, kind, 0))
            assertEquals(kind == 0, permitted(null, true, kind, 0))
            assertEquals(kind in listOf(0, 1, 2, 3, 5, 6, 8, 9), permitted(pc, false, kind, 0))
            assertFalse(permitted(null, true, kind, 40000))
            assertFalse(permitted(pc, true, kind, 40000))
            assertFalse(permitted(mac, false, kind, 40000))
        }
        assertFalse(permitted(pc.copy(phoneAddress = "192.168.1.5"), false, 9, 0))
        val expected = InetAddress.getByName("10.1.2.3")
        val other = InetAddress.getByName("10.1.2.4")
        Computers.probing(pc.pin, expected, Long.MAX_VALUE) { probe ->
            assertTrue(Computers.acceptsLAN(expected))
            assertFalse(Computers.acceptsLAN(other))
            assertTrue(Computers.allowed(pc.pin, 0, 0, expected))
            assertFalse(Computers.allowed(pc.pin, 0, 0, other))
            assertFalse(Computers.allowed(pc.pin, 1, 0, expected))
            assertFalse(Computers.allowed(pc.pin, 2, 0, expected))
            Computers.observeProbe(pc.pin, other)
            Computers.observeProbe(mac.pin, expected)
            assertFalse(probe.observed)
            Computers.observeProbe(pc.pin, expected)
            assertTrue(probe.observed)
        }
        assertFalse(Computers.allowed(pc.pin, 0, 0, expected))
        assertFalse(Computers.acceptsLAN(expected))
        Computers.probing(pc.pin, expected, Long.MAX_VALUE) { assertFalse(it.observed) }
        Computers.probing(pc.pin, expected, 0L) { probe ->
            Computers.observeProbe(pc.pin, expected)
            assertFalse(probe.observed)
            assertFalse(Computers.trusted(pc.pin))
            assertFalse(Computers.acceptsLAN(expected))
            assertFalse(Computers.allowed(pc.pin, 0, 0, expected))
        }
    }

    @Test fun lanScopeMatchesStationAndCampusRecovery() {
        fun ip(s: String) = InetAddress.getByName(s)
        val home = ip("192.168.2.10")
        assertTrue(lanSource(home, ip("192.168.2.12"), 24))
        for (bad in listOf(home, ip("192.168.3.12"), ip("100.64.0.1"), ip("2001:db8::2"))) {
            assertFalse(lanSource(home, bad, 24))
        }
        assertFalse(lanSource(home, ip("192.168.2.12"), null))
        val campus = ip("2001:db8:c::1")
        assertTrue(lanSource(campus, ip("2001:db8:f::2"), null))
        assertFalse(lanSource(campus, ip("2001:db8:10::2"), 24))
        assertFalse(lanSource(campus, ip("fe80::2"), 24))
        assertFalse(lanSource(campus, home, 24))
    }

    @Test fun tailOnlyDeniesAllLanOperationsAndProbes() {
        for (peer in listOf(mac, pc)) {
            val only = peer.copy(route = TailRoute("100.64.0.2", RouteMode.TAIL))
            for (kind in 0..255) for (port in listOf(0, 40000)) {
                assertFalse(permitted(only, false, kind, port))
                assertFalse(permitted(only, true, kind, port))
            }
        }
    }

    @Test fun revokeClosesOnlyThatComputersSocketsAndBlocksLatePublish() {
        val sessions = Sessions()
        val closed = mutableListOf<Int>()
        val all = List(4) { i -> Closeable { closed.add(i) } }
        val peers = listOf(mac, pc, pc, Computer("two", "PC"))
        val controls = Controls()
        for ((i, socket) in all.withIndex()) {
            val peer = peers[i]
            assertTrue(sessions.attach(socket, peer.pin) { permitted(peer, false, if (i == 2) 2 else 1, 0) })
            if (i != 2) controls.renew(socket, peer.pin)
        }
        assertEquals(setOf("old", "new", "two"), controls.online)
        sessions.revoke(pc.pin).forEach { it.close(); controls.disconnect(it) }
        assertEquals(listOf(1, 2), closed)
        assertThrows(IOException::class.java) { sessions.authorized(all[2]) { fail() } }
        assertTrue(sessions.authorized(all[0]) { true })
        assertTrue(sessions.authorized(all[3]) { true })
        assertEquals(setOf("old", "two"), controls.online)
        val other = Closeable {}
        controls.renew(other, mac.pin)
        controls.disconnect(all[0])
        assertTrue(mac.pin in controls.online)
        controls.disconnect(other)
        assertEquals(setOf("two"), controls.online)
        assertEquals(Phase.ONLINE, BridgeState().withControls(controls.online).phase)
        controls.disconnect(all[3])
        assertEquals(Phase.LISTENING, BridgeState().withControls(controls.online).phase)
    }

    @Test fun reconnectTargetsOnlyTheSelectedHeartbeatSnapshot() {
        val controls = Controls()
        val closed = mutableListOf<Int>()
        val sockets = List(4) { i -> Closeable { closed.add(i) } }
        controls.renew(sockets[0], "mac", heartbeat = true)
        controls.renew(sockets[1], "other", heartbeat = true)
        controls.renew(sockets[2], "mac")
        val captured = controls.heartbeats("mac")
        controls.disconnect(sockets[0])
        controls.renew(sockets[3], "mac", heartbeat = true)
        captured.forEach { it.close() }
        assertEquals(listOf(0), closed)
        assertEquals(listOf(sockets[3]), controls.heartbeats("mac"))
        assertEquals(setOf("mac", "other"), controls.online)
    }

    @Test fun discoveryIsScopedToOneComputer() {
        val a = ByteArray(32) { it.toByte() }
        val b = ByteArray(32) { 2 }
        val nonce = ByteArray(16) { it.toByte() }
        val query = "FK3?".encodeToByteArray() + nonce + signDiscovery(a, "FlitKin/3/find", nonce)
        assertSame(a, findKey(query, listOf(b, a)))
        assertNull(findKey(query, listOf(b)))
        val reply = addressReply(a, query, InetAddress.getByName("192.168.2.1"), null)
        assertEquals(52, reply.size)
        assertArrayEquals(signDiscovery(a, "FlitKin/3/here", nonce, reply.copyOf(20)), reply.copyOfRange(20, 52))
        query[6]++
        assertNull(findKey(query, listOf(a)))
    }
}
