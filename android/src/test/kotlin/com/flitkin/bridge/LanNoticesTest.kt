package com.flitkin.bridge

import java.net.InetAddress
import java.net.Inet6Address
import java.util.Base64
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test

class LanNoticesTest {
    private val key = ByteArray(32) { 3 }
    private val ip = InetAddress.getByName("192.168.2.9")
    private val at = 1700000000L

    @Test fun signedTransferHintIsDistinctFromOrdinaryDiscovery() {
        val data = Base64.getUrlDecoder().decode("Rks1IQYAAAAAZVPxAAABAgMEBQYHCAkKC8CoAgkAAAAAAAAAAAAA___AqAIJa1s0xdUzyqHpSGU4mDjt9gX5cqysHQSbESgtH4wvpu0s4g")
        assertTrue(validNotice(data, key, false, ip, at, transfer = true))
        assertFalse(validNotice(data, key, false, ip, at))
        assertFalse(validNotice(data, key, true, ip, at, transfer = true))
        assertFalse(validNotice(data, key, false, ip, at + 121, transfer = true))
        assertFalse(validNotice(data, key, false, InetAddress.getByName("192.168.2.10"), at, transfer = true))
        data[4] = 2
        assertFalse(validNotice(data, key, false, ip, at))
    }

    @Test fun lostDesktopGetsBoundedBurstFromAlternatingLocalSources() = runBlocking {
        val desktop = InetAddress.getByName("2001:db8:e::9")
        val previous = InetAddress.getByName("2001:db8:f::1") as Inet6Address
        val alternate = InetAddress.getByName("2001:db8:f::2") as Inet6Address
        val far = InetAddress.getByName("2001:db8:10::1") as Inet6Address
        val attempts = mutableListOf<Pair<Long, Inet6Address>>()
        var now = 0L
        retryDesktopNotices(desktop, listOf(previous, far, alternate, alternate), previous, false, { now += it }) {
            attempts.add(now to checkNotNull(it))
            attempts.size < 6
        }
        assertEquals(listOf(1000L to alternate, 3000L to previous, 7000L to alternate,
            15000L to previous, 30000L to alternate, 90000L to previous), attempts)
        retryDesktopNotices(desktop, listOf(far), previous, false, { fail("outside LAN") }) { error("outside LAN") }
        retryDesktopNotices(ip, listOf(previous), previous, false, { fail("IPv4 target") }) { error("IPv4 target") }
    }

    @Test fun lostDesktopStopsProbingWhenAuthorizationOrConnectionChanges() = runBlocking {
        val desktop = InetAddress.getByName("2001:db8:e::9")
        val local = InetAddress.getByName("2001:db8:e::1") as Inet6Address
        var waits = 0
        var sent = 0
        retryDesktopNotices(desktop, listOf(local), ip, false, { waits++ }) {
            if (waits > 1) return@retryDesktopNotices false
            sent++
            true
        }
        assertEquals(2, waits)
        assertEquals(1, sent)
    }

    @Test fun newWifiSessionRecoversWhenTheInitialNoticeAndBroadcastAreLost() = runBlocking {
        val desktop = InetAddress.getByName("2001:db8:c:1::9")
        val stable = InetAddress.getByName("2001:db8:f:2::1") as Inet6Address
        val alternate = InetAddress.getByName("2001:db8:f:2::2") as Inet6Address
        val far = InetAddress.getByName("2001:db8:10::1") as Inet6Address
        var now = 0L
        val attempts = mutableListOf<Pair<Long, Inet6Address?>>()
        retryDesktopNotices(desktop, listOf(far, stable, stable, alternate), null, false, { now += it }) {
            attempts.add(now to it)
            attempts.size < 5
        }
        assertEquals(listOf(4000L to alternate, 10000L to stable, 26000L to alternate,
            86000L to stable, 146000L to alternate), attempts)
        now = 0
        retryDesktopNotices(null, emptyList(), null, true, { now += it }) {
            assertNull(it)
            false
        }
        assertEquals(4000L, now)
    }

    @Test fun wakeWithNoPriorStreamUsesTheFastBurstThenBacksOff() = runBlocking {
        val attempts = mutableListOf<Long>()
        var now = 0L
        retryDesktopNotices(null, emptyList(), null, true, { now += it }, fast = true) {
            attempts.add(now)
            attempts.size < 6
        }
        assertEquals(listOf(1000L, 3000L, 7000L, 15000L, 30000L, 90000L), attempts)
    }

    @Test fun sleepingPhoneRetriesShareOneScanAndLeaveDesktopDiscoveryAvailable() {
        val budget = LanScanBudget()
        assertTrue(budget.begin(mobile = true, now = 0, idle = true))
        assertTrue(budget.begin(mobile = false, now = 0, idle = false))
        repeat(100) { assertFalse(budget.begin(mobile = true, now = 15_000L + it, idle = true)) }
        assertFalse(budget.begin(mobile = true, now = 59_999, idle = true))
        assertTrue(budget.begin(mobile = true, now = 60_000, idle = true))
        assertFalse(budget.begin(mobile = true, now = 74_999, idle = false))
        assertTrue(budget.begin(mobile = true, now = 75_000, idle = false))
        budget.reset()
        assertTrue(budget.begin(mobile = true, now = 75_001, idle = true))
    }

    @Test fun discoveryWorkIsBoundedPerSecond() {
        val budget = DiscoveryBudget()
        repeat(64) { assertFalse(budget.accept(53, 0)) }
        assertFalse(budget.accept(48, 0))
        repeat(16) {
            assertTrue(budget.accept(52, 999))
            assertTrue(budget.accept(NOTICE_SIZE, 999))
        }
        assertFalse(budget.accept(52, 999))
        assertFalse(budget.accept(NOTICE_SIZE, 999))
        assertTrue(budget.accept(NOTICE_SIZE, 1000))
    }

    @Test fun wakeOnlyLooksForMissingAuthorizedDesktops() {
        val peer = Computer("pc", "computer")
        val peers = listOf(peer, peer.copy(pin = "phone", phoneAddress = "192.168.1.9"),
            peer.copy(pin = "expired", expires = 1), peer.copy(pin = "online"),
            peer.copy(pin = "remote", route = TailRoute("100.64.0.8", RouteMode.TAIL)))
        assertEquals(setOf("pc"), missingDesktops(peers, setOf("online")))
        assertTrue(missingDesktops(peers, setOf("online", "pc")).isEmpty())
    }

    @Test fun goWireFormatIPv6() {
        val source = InetAddress.getByName("2001:db8:c::2")
        val packet = mobileNotice(key, source, at, ByteArray(12) { it.toByte() })
        assertEquals("Rks1IQUAAAAAZVPxAAABAgMEBQYHCAkKCwAAAAAgAQ24AAwAAAAAAAAAAAACa1miABtvzrKIglS9Y10FP9G5hNSZcb6njB4RHy2r0cJL1A",
            Base64.getUrlEncoder().withoutPadding().encodeToString(packet))
        assertFalse(validNotice(packet, key, true, ip, at))
        assertThrows(IllegalArgumentException::class.java) {
            mobileNotice(key, InetAddress.getByName("fe80::2"), at, ByteArray(12))
        }
    }

    @Test fun goWireFormat() {
        val packet = mobileNotice(key, ip, at, ByteArray(12) { it.toByte() })
        assertEquals("Rks1IQEAAAAAZVPxAAABAgMEBQYHCAkKC8CoAgkAAAAAAAAAAAAA___AqAIJa1mh_imZwHmEPvBPoJuWgeRTsSGynikuWS9BRo8ZxU6BbQ",
            Base64.getUrlEncoder().withoutPadding().encodeToString(packet))
        assertTrue(validNotice(packet, key, true, ip, at))
        assertFalse(validNotice(packet, key, false, ip, at))
        assertFalse(validNotice(packet, key, true, ip, at + 121))
        assertFalse(validNotice(packet, key, true, InetAddress.getByName("192.168.2.10"), at))
        val desktop = Base64.getUrlDecoder().decode("Rks1IQIAAAAAZVPxAAABAgMEBQYHCAkKC8CoAgkAAAAAAAAAAAAA___AqAIJa1ulA_99D0ungxOWHWgW99VYDpYeWKBGAg3_bjAP_v5cYw")
        assertTrue(validNotice(desktop, key, false, ip, at))
        assertFalse(validNotice(desktop, ByteArray(32), false, ip, at))
        desktop[47]++
        assertFalse(validNotice(desktop, key, false, ip, at))
    }

    @Test fun requireOperationReplyBeforeLearningPhoneRoute() {
        for (kind in listOf(TAIL_UPLOAD, TAIL_STANDBY, TAIL_BROWSE)) {
            val caps = CAP_BATCH or requiredCaps(kind)
            val offer = ControlFrame(OPEN, kind, caps, caps)
            for (reply in listOf(byteArrayOf(), byteArrayOf(1), ControlFrame(ERROR, 1).encode(),
                ControlFrame(READY).encode(), ControlFrame(READY, caps = CAP_MEDIA).encode())) {
                assertThrows(java.io.IOException::class.java) { offer.reply(reply.inputStream()) }
            }
            val input = (ControlFrame(READY, caps = caps).encode() + 42.toByte()).inputStream()
            assertEquals(caps, offer.reply(input))
            assertEquals(42, input.read())
        }
    }

    @Test fun mobileBonjourProof() {
        val raw = ByteArray(48)
        ip.address.copyInto(raw, 12)
        val ticket = Base64.getUrlEncoder().withoutPadding().encodeToString(raw)
        val fields = mapOf("fk1" to ticket.encodeToByteArray(), "p3" to mobileProof(key, ticket))
        assertTrue(validMobileService(fields, key, ip))
        assertFalse(validMobileService(fields, ByteArray(32), ip))
        assertFalse(validMobileService(fields, key, InetAddress.getByName("192.168.2.10")))
        assertFalse(validMobileService(fields - "p3", key, ip))
    }
}
