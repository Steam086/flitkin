package com.flitkin.bridge

import android.bluetooth.le.ScanSettings
import java.net.InetAddress
import java.net.Inet6Address
import java.net.InetSocketAddress
import java.util.UUID
import java.nio.ByteBuffer
import java.util.Base64
import org.junit.Assert.*
import org.junit.Test

class NearbyTicketTest {
    @Test fun recoveryExcludesOnlineAndIneligiblePeers() {
        val state = BridgeState(Phase.ONLINE, "192.168.1.2", online = setOf("control"), tailOnline = setOf("tail"))
        val peers = listOf("missing", "control", "ready", "only", "tail", "mobile").map { pin ->
            when (pin) {
                "only" -> Computer(pin, pin, route = TailRoute("100.64.0.7", RouteMode.TAIL))
                "tail" -> Computer(pin, pin, route = TailRoute("100.64.0.8"))
                "mobile" -> Computer(pin, pin, phoneAddress = "192.168.1.5")
                else -> Computer(pin, pin)
            }
        }
        assertEquals(listOf("missing"), recoveryPins(state, peers, setOf("ready")))
    }

    @Test fun discoveryCoversStaggeredStartsWithOnlyOneFastScan() = kotlinx.coroutines.runBlocking {
        assertEquals(ScanSettings.SCAN_MODE_LOW_LATENCY, RecoveryScan.FAST.mode)
        assertEquals(ScanSettings.SCAN_MODE_LOW_POWER, RecoveryScan.QUIET.mode)
        for (offset in listOf(-90_000L, -20_000L, 0L, 10_000L, 40_000L, 95_000L, 130_000L)) {
            var time = 0L
            val scans = mutableListOf<RecoveryScan>()
            val found = recoveryRounds(false, RecoveryStarts(), { time }, { time += it }) { scan, duration ->
                scans += scan
                assertEquals(if (scan == RecoveryScan.FAST) 500L else 8_500L, time)
                assertEquals(if (scan == RecoveryScan.FAST) 8_000L else 112_000L, duration)
                val overlaps = time < offset + 120_000L && time + duration > offset
                time += duration
                scan.takeIf { overlaps }
            }
            assertEquals(when {
                offset < 8_500L -> RecoveryScan.FAST
                offset < 120_500L -> RecoveryScan.QUIET
                else -> null
            }, found)
            assertEquals(if (found == RecoveryScan.FAST) 1 else 2, scans.size)
        }
    }

    @Test fun rapidRestartsShareBudgetWithoutExtendingTheDeadline() = kotlinx.coroutines.runBlocking {
        val starts = RecoveryStarts()
        var time = 0L
        repeat(4) {
            val first = recoveryRounds(true, starts, { time }, { time += it }) { scan, _ -> scan }
            assertEquals(RecoveryScan.FAST, first)
        }
        assertEquals(0L, time)
        var paused = 0
        val found = recoveryRounds<Unit>(true, starts, { time }, { time += it }, { paused++ }) { _, duration ->
            time += duration
            null
        }
        assertNull(found)
        assertEquals(1, paused)
        assertEquals(120_000L, time)
    }

    @Test fun leavingForegroundCancelsBeforeLowPowerScan() = kotlinx.coroutines.runBlocking {
        var attempts = 0
        try {
            recoveryRounds<Unit>(false, RecoveryStarts(), { 0L }, {}) { _, _ ->
                attempts++
                throw kotlinx.coroutines.CancellationException()
            }
            fail("cancellation swallowed")
        } catch (_: kotlinx.coroutines.CancellationException) {
            assertEquals(1, attempts)
        }
    }

    private fun qr(host: String, port: Int = 40000, expires: Long = 1120): String {
        val ip = InetAddress.getByName(host).address
        val b = ByteBuffer.allocate(63 + ip.size)
            .putInt(0x464b5231).put(ByteArray(32) { 42 }).putLong(expires)
            .put(ByteArray(16) { 1 }).put(ip.size.toByte()).put(ip).putShort(port.toShort())
        return "FKR1|" + Base64.getUrlEncoder().withoutPadding().encodeToString(b.array())
    }

    @Test fun shortLivedLanTargetsOnly() {
        val good = qr("192.168.1.22")
        val ticket = NearbyTicket.qr(good, 1000)
        assertEquals("2a".repeat(32), ticket.pin)
        assertEquals(40000, ticket.endpoints.single().port)
        assertArrayEquals("FKR1".encodeToByteArray() + ByteArray(16) { 1 }, ticket.hello)
        for (code in listOf(qr("127.0.0.1"), qr("100.64.0.1"), qr("8.8.8.8"), qr("::1"),
            qr("fd7a:115c:a1e0::1"), qr("10.0.0.2", 80), qr("10.0.0.2", expires = 1151),
            good.replace("FKR1", "FK3"), good.repeat(4))) {
            assertThrows(IllegalArgumentException::class.java) { NearbyTicket.qr(code, 1000) }
        }
        assertThrows(IllegalArgumentException::class.java) { NearbyTicket.qr(good, 1120) }
    }

    @Test fun retryUsesBothBoundSourcesWithinScopeAndKeepsAllPrimaryTargets() {
        val v4 = InetAddress.getByName("192.168.1.5")
        val stable = InetAddress.getByName("2001:db8:10::1") as Inet6Address
        val temporary = InetAddress.getByName("2001:db8:10::2") as Inet6Address
        val other = InetAddress.getByName("2001:db8:20::1") as Inet6Address
        val state = BridgeState(Phase.LISTENING, v4.hostAddress!!, listOf(stable, temporary, other))
        val endpoints = listOf("192.168.1.6", "2001:db8:13::1", "2001:db8:13::2", "2001:db8:14::1",
            "192.168.1.5", "192.168.2.3", "2001:db8:10::1", "2001:db8:13::1")
        fun paths(ips: List<String>) = nearbyDials(state, NearbyTicket("pin", 1120, ByteArray(20),
            ips.map { InetSocketAddress(InetAddress.getByName(it), 45678) }), v4, 24)
        val choices = paths(endpoints)
        assertEquals(listOf(v4, stable, stable, temporary, temporary), choices.map { it.local })
        assertEquals(choices[1].remote, choices[3].remote)
        assertEquals(choices[2].remote, choices[4].remote)
        val full = paths((1..8).map { "2001:db8:12::$it" })
        assertEquals(8, full.size)
        assertEquals(8, full.distinctBy { it.remote }.size)
        val service = UUID.fromString("464b4201-0123-4567-89ab-0123456789ab")
        assertEquals("464b4202-0123-4567-89ab-0123456789ab", nearbyReplyID(service).toString())
        val ticket = NearbyTicket.qr(qr("2001:db8:13::1"), 1000)
        val key = ByteArray(32) { 7 }
        assertNull(ticket.returnPacket(key, service, listOf(InetAddress.getByName("127.0.0.1"))))
        val first = ticket.returnPacket(key, service, choices.map { it.local })!!
        val second = ticket.returnPacket(key, service, choices.map { it.local })!!
        assertEquals(80, first.size)
        assertFalse(first.contentEquals(second))
        assertArrayEquals(first.copyOf(16), second.copyOf(16))
    }

    @Test fun campusScopeOnlyForPairedDesktops() {
        val ip = NearbyTicket.qr(qr("2001:db8:10:2::4"), 1000).endpoints.single().address
        val peer = InetAddress.getByName("2001:db8:13:5::1")
        assertTrue(nearbyIPv6(ip, peer))
        assertFalse(sameIPv6Site(ip, peer, qr = true))
        assertFalse(nearbyIPv6(ip, InetAddress.getByName("2001:db8:14::1")))
        val computer = Computer("test", "Mac")
        assertFalse(permitted(computer.copy(phoneAddress = "10.0.0.2"), false, CALLBACK, 0))
        assertFalse(permitted(computer.copy(route = TailRoute("100.64.0.1", RouteMode.TAIL)), false, CALLBACK, 0))
        assertTrue(permitted(computer.copy(route = TailRoute("100.64.0.1")), false, CALLBACK, 0))
    }
}
