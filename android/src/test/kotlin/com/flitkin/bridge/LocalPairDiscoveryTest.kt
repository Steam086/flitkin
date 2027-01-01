package com.flitkin.bridge

import android.net.Network
import kotlinx.coroutines.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowNetwork
import java.net.DatagramSocket
import java.net.Inet6Address
import java.net.InetAddress
import java.net.SocketException
import java.nio.ByteBuffer
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class LocalPairDiscoveryTest {
    private val id = "0123456789abcdef0123456789abcdefe719739a92c5f6da68213e3c"
    private val ip = InetAddress.getByName("192.168.1.8")
    private val ip6 = InetAddress.getByName("2001:db8:1::8")

    @Test fun offlineDesktopCanInviteAgainAfterForgettingPhone() {
        val app = RuntimeEnvironment.getApplication()
        val pin = "a".repeat(64)
        Computers.savePair(app, pin, "Desk", false, ip, null, true)
        Bridge.started(RunMode.RESIDENT)
        try {
            val list = LocalPairList()
            val endpoint = LocalEndpoint(id, ip, 54321, PairBeacon(ByteArray(16), 1120))
            list.observe(endpoint, 0)
            list.observe(LocalEndpoint(id, ip6, 54322), 0, "desktop6")
            val state = BridgeState(Phase.LISTENING)
            val peers = state.pairedStatuses(Computers.all.value, emptySet())
            val row = nearbyCandidates(list.snapshot(0, 1000), peers).single()
            assertEquals(2, row.size)
            assertTrue(row.all { it.pairAgain })
            val join = ManualJoin.nearby(row.first().copy(alternate = row.last()), "012345")
            join.checkNearbyHost(pin)
            checkNotNull(join.alternate).checkNearbyHost(pin)
            assertThrows(PairFailure::class.java) { join.checkNearbyHost("b".repeat(64)) }
            assertThrows(PairFailure::class.java) { ManualJoin.nearby(endpoint, "012345").checkNearbyHost(pin) }
            Bridge.updateSession { it.withControls(setOf(pin)) }
            assertThrows(PairFailure::class.java) { join.checkNearbyHost(pin) }
            Bridge.updateSession { it.withControls(emptySet()) }
            Computers.configure(app, pin, "Desk", TailRoute("100.64.0.8", RouteMode.TAIL), true)
            assertThrows(PairFailure::class.java) { join.checkNearbyHost(pin) }
            Computers.remove(app, pin)
            assertThrows(PairFailure::class.java) { join.checkNearbyHost(pin) }
        } finally {
            Bridge.stopped()
            if (Computers.all.value.any { it.pin == pin }) Computers.remove(app, pin)
        }
    }

    @Test fun latestConnectionAndPolicyControlWhetherToOfferPairingAgain() {
        val pin = "a".repeat(64)
        val peer = Computer(pin, "Desk", route = TailRoute("100.64.0.8"))
        val state = BridgeState(Phase.LISTENING)
        val list = LocalPairList()
        val endpoint = LocalEndpoint(id, ip, 54321)
        list.observe(endpoint, 0)
        fun candidates(computer: Computer = peer, bridge: BridgeState = state, ready: Set<String> = emptySet()) =
            nearbyCandidates(list.snapshot(0), bridge.pairedStatuses(listOf(computer), ready))
        assertEquals(endpoint.copy(pairAgain = true), candidates().single().single())
        assertTrue(candidates(bridge = state.withControls(setOf(pin))).isEmpty())
        assertTrue(candidates(ready = setOf(pin)).isEmpty())
        assertTrue(candidates(bridge = state.copy(tailOnline = setOf(pin))).isEmpty())
        assertTrue(candidates(peer.copy(route = TailRoute("100.64.0.8", RouteMode.TAIL))).isEmpty())
        assertTrue(candidates(peer.copy(expires = 1)).isEmpty())
        assertTrue(candidates(peer.copy(phoneAddress = "192.168.1.4")).isEmpty())
        assertEquals(endpoint, candidates(peer.copy(pin = "b".repeat(64))).single().single())
        assertTrue(nearbyCandidates(list.snapshot(10000), state.pairedStatuses(listOf(peer), emptySet())).isEmpty())
    }

    @Implements(Network::class)
    class RestrictedNetwork {
        @Implementation fun bindSocket(socket: DatagramSocket) {
            onSelect(socket)
            throw SocketException("bindSocket: EPERM")
        }
        companion object { lateinit var onSelect: (DatagramSocket) -> Unit }
    }

    @Test
    @Config(sdk = [33], shadows = [RestrictedNetwork::class])
    fun deniedWifiSelectionStillBindsPairQueryToLocalAddress() = runBlocking {
        val state = BridgeState(Phase.LISTENING, ip4 = "127.0.0.1", wifiNetwork = ShadowNetwork.newInstance(42))
        lateinit var query: DatagramSocket
        val scan = launch(start = CoroutineStart.LAZY) {
            RuntimeEnvironment.getApplication().findLocalPairs(state, 24, false, {}) {}
        }
        RestrictedNetwork.onSelect = {
            query = it
            scan.cancel()
        }
        scan.start()
        withTimeout(5000) { scan.join() }
        assertTrue(query.isBound)
        assertTrue(query.isClosed)
        assertEquals(listOf("udp_pair_select"), businessEvents(LogEvent.DISCOVERY).map { it.getString("Stage") })
    }

    @Test fun desktopHintAndShortCode() {
        assertTrue(matchesLocalID(id, "a".repeat(64)))
        assertFalse(matchesLocalID(id, "b".repeat(64)))
        val nonce = ByteArray(16) { 0x23 }
        val data = ByteBuffer.allocate(54).put("FP1!".encodeToByteArray()).put(nonce)
            .put(id.hexToByteArray()).putShort(54321.toShort()).put(ip.address).array()
        val peer = checkNotNull(udpPairHint(data, nonce, ip))
        assertEquals("电脑 · 012345", peer.label)
        assertEquals(54321, peer.port)
        assertEquals(id, peer.id)
        assertNull(udpPairHint(data.copyOf(53), nonce, ip))
        assertNull(udpPairHint(data, ByteArray(16), ip))
        assertNull(udpPairHint(data, nonce, InetAddress.getByName("192.168.1.7")))
        assertThrows(IllegalArgumentException::class.java) { ManualJoin.nearby(peer, "12345") }
        val join = ManualJoin.nearby(peer, "012345")
        assertEquals(ip, join.ip)
        assertEquals(54321, join.port)
        assertEquals(id, join.localID)
        val task = Pairing(join)
        assertEquals(PairRetry.NEARBY, task.issue(PairFailure(PairProblem.INVITATION), false, false).retry)
    }

    @Test fun manualScopeNotQrOrReconnectScope() {
        val local6 = InetAddress.getByName("2001:db8:1:1234::1") as Inet6Address
        val state = BridgeState(ip4 = "192.168.1.2", boundV6 = listOf(local6))
        assertTrue(state.acceptsLocalPair(ip, 24))
        assertTrue(state.acceptsLocalPair(ip6, 24))
        assertFalse(state.acceptsLocalPair(local6, 24))
        for (other in listOf("192.168.1.2", "192.168.1.255", "192.168.1.0", "192.168.2.8",
            "2001:db8::8", "100.64.0.9", "203.0.113.8", "fe80::2")) {
            assertFalse(other, state.acceptsLocalPair(InetAddress.getByName(other), 24))
        }
    }

    @Test fun mergeFamiliesAndForgetExpiredSightings() {
        val v4 = LocalEndpoint(id, ip, 54321)
        val v6 = LocalEndpoint(id, ip6, 54322)
        val peers = LocalPairList()
        peers.observe(v4, 0)
        peers.observe(v4, 10, "desktop4")
        peers.observe(v6, 20, "desktop6")
        assertEquals(listOf(v4, v6), peers.snapshot(100).single())
        peers.lost("desktop4")
        assertEquals(listOf(v4, v6), peers.snapshot(9999).single())
        assertEquals(listOf(v6), peers.snapshot(10000).single())
        peers.lost("desktop6")
        assertTrue(peers.snapshot(10000).isEmpty())
    }
}
