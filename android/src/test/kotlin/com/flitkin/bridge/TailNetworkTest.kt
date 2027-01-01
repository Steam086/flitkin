package com.flitkin.bridge

import android.net.NetworkCapabilities
import android.net.NetworkCapabilities.*
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetwork
import org.robolectric.shadows.ShadowNetworkCapabilities

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class TailNetworkTest {
    private val network = ShadowNetwork.newInstance(101)
    private val route = TailRoute("100.64.0.42", receive = true)
    private val pc = Computer("desktop", "电脑", route = route)
    private fun capabilities(vararg transports: Int): NetworkCapabilities =
        ShadowNetworkCapabilities.newInstance().also { caps ->
            for (transport in transports) shadowOf(caps).addTransportType(transport)
        }

    @Test fun remoteStandbyRequiresAnEligibleDefaultVpnAndExplicitPermission() {
        assertNull(tailNetwork(network, null))
        assertNull(tailNetwork(network, capabilities(TRANSPORT_WIFI)))
        assertNull(tailNetwork(network, capabilities(TRANSPORT_CELLULAR)))
        val vpn = checkNotNull(tailNetwork(network, capabilities(TRANSPORT_VPN, TRANSPORT_WIFI)))
        assertTrue(vpn.standby(pc))
        assertFalse(vpn.standby(pc.copy(route = null)))
        assertFalse(vpn.standby(pc.copy(expires = Long.MAX_VALUE)))
        assertFalse(vpn.standby(pc.copy(phoneAddress = "192.168.0.2")))
        assertFalse(vpn.standby(pc.copy(route = route.copy(receive = false))))
        assertFalse(vpn.standby(pc.copy(route = route.copy(mode = RouteMode.LAN))))
        assertFalse(vpn.standby(pc.copy(route = route.copy(host = ""))))
        for (caps in listOf(capabilities(TRANSPORT_VPN), capabilities(TRANSPORT_VPN, TRANSPORT_CELLULAR),
            capabilities(TRANSPORT_VPN, TRANSPORT_WIFI, TRANSPORT_CELLULAR))) {
            val restricted = checkNotNull(tailNetwork(network, caps))
            assertFalse(restricted.standby(pc))
            assertTrue(restricted.standby(pc.copy(route = route.copy(cellular = true))))
        }
    }

    @Test fun distinguishesMissingVpnFromBlockedMobileData() {
        val absent = tailNetwork(network, capabilities(TRANSPORT_WIFI))
        assertEquals(R.string.check_vpn, assertThrows(TailConnectionFailure::class.java) {
            absent.requireAllowed(route)
        }.reason)
        val cellular = tailNetwork(network, capabilities(TRANSPORT_VPN, TRANSPORT_CELLULAR))
        assertEquals(R.string.tail_mobile_blocked, assertThrows(TailConnectionFailure::class.java) {
            cellular.requireAllowed(route)
        }.reason)
        assertSame(cellular, cellular.requireAllowed(route.copy(cellular = true)))
    }

    @Test fun capabilityNoiseKeepsTheBindingButAnEquallyEligibleNewVpnDoesNot() {
        val caps = capabilities(TRANSPORT_VPN, TRANSPORT_ETHERNET)
        val initial = checkNotNull(tailNetwork(network, caps))
        val connection = TailBinding(pc.pin, route, network)
        assertTrue(connection.valid(pc, initial))
        shadowOf(caps).addCapability(NET_CAPABILITY_VALIDATED)
        assertEquals(initial, tailNetwork(network, caps))
        assertTrue(connection.valid(pc.copy(name = "新名称"), tailNetwork(network, caps)))
        assertFalse(connection.valid(pc, tailNetwork(ShadowNetwork.newInstance(102), caps)))
        assertFalse(connection.valid(pc, null))
        assertFalse(connection.valid(null, initial))
        assertFalse(connection.valid(pc.copy(expires = Long.MAX_VALUE), initial))
        assertFalse(connection.valid(pc.copy(route = route.copy(receive = false)), initial))
        assertFalse(connection.valid(pc.copy(pin = "other"), initial))
        shadowOf(caps).addTransportType(TRANSPORT_CELLULAR)
        assertFalse(connection.valid(pc, tailNetwork(network, caps)))
    }

    @Test fun staleCallbacksCannotWakeARetiredVpnOrTearDownItsReplacement() {
        val paths = TailNetworks()
        val wifi = capabilities(TRANSPORT_VPN, TRANSPORT_WIFI)
        val next = ShadowNetwork.newInstance(102)
        assertFalse(paths.available(network))
        assertTrue(paths.capabilities(network, wifi))
        repeat(50) {
            assertFalse(paths.available(network))
            assertFalse(paths.capabilities(network, wifi))
        }
        assertTrue(paths.available(next))
        assertNull(paths.path)
        assertFalse(paths.capabilities(network, wifi))
        assertNull(paths.path)
        assertTrue(paths.capabilities(next, wifi))
        assertFalse(paths.lost(network))
        assertEquals(next, paths.path?.network)
        assertTrue(paths.lost(next))
        assertFalse(paths.capabilities(next, wifi))
        assertNull(paths.path)
    }
}
