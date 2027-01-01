package com.flitkin.bridge

import java.net.InetAddress
import org.junit.Assert.*
import org.junit.Test

class HotspotTest {
    @Test fun idleFallbackBacksOffAndEventsRestartDetection() {
        val schedule = HotspotSchedule()
        fun miss() = schedule.next(true, null, false)
        assertEquals(listOf(10_000L, 20_000L, 40_000L, 60_000L, 60_000L), List(5) { miss() })
        schedule.reset()
        assertEquals(10_000L, miss())
        assertNull(schedule.next(false, null, false))
        assertEquals(10_000L, miss())
        assertEquals(10_000L, schedule.next(true, null, true))
        assertEquals(10_000L, miss())
    }

    @Test fun noFallbackPollingForAnInactiveHotspotDuringSleep() {
        val schedule = HotspotSchedule()
        assertNull(schedule.next(true, null, false, interactive = false))
        assertNull(schedule.next(true, emptySet(), false, interactive = false))
        assertEquals(2000L, schedule.next(true, setOf("ap0"), false, interactive = false))
        assertEquals(10_000L, schedule.next(true, null, true, interactive = false))
        assertEquals(10_000L, schedule.next(true, null, false, interactive = true))
    }

    @Test fun callbackStopsIdlePollingAndBoundsMissingAddressRetries() {
        val schedule = HotspotSchedule()
        val ap = setOf("ap0")
        assertNull(schedule.next(true, emptySet(), false))
        assertEquals(listOf(2000L, 4000L, 8000L, 16000L, 32000L, 60000L, 60000L),
            List(7) { schedule.next(true, ap, false) })
        assertEquals(10_000L, schedule.next(true, ap, true))
        assertEquals(2000L, schedule.next(true, ap, false))
        assertNull(schedule.next(true, emptySet(), false))
        assertNull(schedule.next(false, ap, false))
    }

    private fun ip(value: String) = InetAddress.getByName(value)
    private val gateway = ip("192.168.52.173")

    @Test fun reportedHotspotHasPriorityAndCanUseVendorInterfaceName() {
        val names = setOf("vendor_bridge")
        val ap = hotspotCandidate("vendor_bridge", gateway, 26, names, emptySet())!!
        assertEquals(ip("192.168.52.191"), ap.broadcast())
        assertTrue(ap.allows(ip("192.168.52.129")))
        assertTrue(ap.allows(ip("192.168.52.190")))
        assertFalse(ap.allows(gateway))
        assertFalse(ap.allows(ip("192.168.52.128")))
        assertFalse(ap.allows(ap.broadcast()))
        assertFalse(ap.allows(ip("192.168.52.192")))
        assertFalse(ap.allows(ip("192.168.52.127")))
        assertFalse(ap.allows(ip("2001:db8::1")))
        assertNull(hotspotCandidate("wlan0", gateway, 24, names, emptySet()))
        assertNull(hotspotCandidate("ap0", gateway, 24, emptySet(), emptySet()))
    }

    @Test fun legacyDetectionExcludesTheUpstreamAndNonWifiAdapters() {
        val upstream = setOf("wlan0")
        for (name in listOf("ap0", "wlan1", "swlan0", "softap0", "ap_br_wlan2")) {
            assertNotNull(hotspotCandidate(name, gateway, 24, null, upstream))
        }
        for (name in listOf("wlan0", "lo", "rmnet_data0", "tun0", "p2p0", "rndis0", "eth0", "bt-pan")) {
            assertNull(hotspotCandidate(name, gateway, 24, null, upstream))
        }
        assertNotNull(hotspotCandidate("wlan0", gateway, 24, null, emptySet()))
        for (bad in listOf("0.0.0.0", "127.0.0.1", "100.64.1.2", "169.254.1.2", "192.168.4.255",
            "192.168.4.0", "203.0.113.1", "fd00::1")) {
            assertNull(hotspotCandidate("ap0", ip(bad), 24, null, upstream))
        }
        for (bits in listOf(0, 7, 31, 32)) assertNull(hotspotCandidate("ap0", gateway, bits, null, upstream))
    }

    @Test fun gatewayDiscoveryAndPairingRemainAuthenticated() {
        val ap = hotspotCandidate("ap0", gateway, 24, null, emptySet())!!
        val link = WifiLink(null, gateway, emptyList(), hotspot = ap)
        val key = ByteArray(32) { it.toByte() }
        val query = phoneQuery(key, ByteArray(16) { 42 })
        val reply = addressReply(key, query, link.local, link.v6)
        assertTrue(validPhoneReply(key, query, reply, gateway))
        assertFalse(validPhoneReply(key, query, reply, ip("192.168.52.1")))
        assertFalse(validPhoneReply(ByteArray(32), query, reply, gateway))
        assertFalse(permitted(null, false, 2, 0))
        assertThrows(IllegalArgumentException::class.java) { WifiLink(null, gateway, emptyList()) }
        assertThrows(IllegalArgumentException::class.java) { WifiLink(null, ip("192.168.52.99"), emptyList(), hotspot = ap) }
    }

    @Test fun hotspotUsesLocalPolicyAndDisconnectKeepsTailscale() {
        val ap = hotspotCandidate("ap0", gateway, 24, null, emptySet())!!
        val state = BridgeState(Phase.ONLINE, gateway.hostAddress!!, hotspot = ap,
            online = setOf("pc"), tailOnline = setOf("pc"), tailConfigured = true, receiving = 2,
            incoming = listOf("pc" to HistoryValue.HOTSPOT.stored, "pc" to "Tailscale"))
        val pc = Computer("pc", "电脑", route = TailRoute("100.64.0.9"))
        fun via(device: Computer) = state.peerStatuses(listOf(device), setOf("pc")).single().via
        assertEquals(HistoryValue.HOTSPOT.stored, via(pc))
        assertEquals("Tailscale", via(pc.copy(route = pc.route!!.copy(mode = RouteMode.TAIL))))
        val reset = state.disconnected(false)
        assertNull(reset.hotspot)
        assertTrue(reset.ip4.isEmpty())
        assertEquals(1, reset.receiving)
        assertEquals(state.tailOnline, reset.tailOnline)
        assertEquals(HistoryValue.LAN.stored, reset.localRoute)
    }
}
