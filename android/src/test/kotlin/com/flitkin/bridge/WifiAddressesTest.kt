package com.flitkin.bridge

import java.net.BindException
import java.net.InetAddress
import java.net.Inet6Address
import org.junit.Assert.*
import org.junit.Test

class WifiAddressesTest {
    private val local = InetAddress.getByName("192.168.8.7")
    private fun ip6(text: String) = InetAddress.getByName(text) as Inet6Address
    private val stable = ip6("2001:db8::1")
    private val temporary = ip6("2001:db8::2")

    @Test fun enrollmentComplementsTheAuthenticatedAddressWithoutChangingTheWireFormat() {
        val other = ip6("2001:db8:1::1")
        assertNull(enrollmentIPv6(local, emptyList()))
        assertEquals(stable, enrollmentIPv6(local, listOf(stable, temporary)))
        assertEquals(stable, enrollmentIPv6(temporary, listOf(stable, temporary)))
        assertEquals(stable, enrollmentIPv6(stable, listOf(stable, other)))
        assertEquals(temporary, enrollmentIPv6(stable, listOf(stable, other, temporary)))
    }

    @Test fun permissionLossReleasesAllPreviouslyBoundListeners() {
        val released = mutableListOf<Inet6Address>()
        var attempts = 0
        assertThrows(SecurityException::class.java) {
            bindAvailable(listOf(stable, stable, temporary), release = { released.add(it) }) {
                attempts++
                if (it == temporary) throw SecurityException()
                it
            }
        }
        assertEquals(2, attempts)
        assertEquals(listOf(stable), released)
    }

    @Test fun incompleteCallbackUsesOnlyGlobalAddressesFromMatchingWifi() {
        val reported = mapOf(local to 0)
        val snapshot = listOf(local, temporary, stable, ip6("fe80::3"), ip6("fd00::1"), ip6("::1"))
        assertEquals(listOf(stable, temporary), wifiIPv6(local, reported, snapshot))
        assertTrue(wifiIPv6(local, reported, snapshot.drop(1)).isEmpty())
        assertTrue(wifiIPv6(local, reported, emptyList()).isEmpty())
    }

    @Test fun preferStableAndDeduplicateEvenWhenSnapshotOrderChanges() {
        val other = ip6("2001:db8::3")
        val reported = mapOf<InetAddress, Int>(temporary to 1, stable to 0)
        val snapshot = listOf(local, temporary, other, stable)
        val expected = listOf(stable, temporary, other)
        assertEquals(expected, wifiIPv6(local, reported, snapshot))
        assertEquals(expected, wifiIPv6(local, reported, snapshot.reversed()))
        assertEquals(listOf(stable, temporary), wifiIPv6(local, reported, emptyList()))
    }

    @Test fun deprecatedAddressCanStillReceiveButIsLastChoice() {
        val reported = mapOf<InetAddress, Int>(stable to 0x20, temporary to 1)
        assertEquals(listOf(temporary, stable), wifiIPv6(local, reported, emptyList()))
        assertEquals(listOf(stable), wifiIPv6(local, mapOf(stable to 0x20), emptyList()))
    }

    @Test fun vpnDeniedRouteStillTriesBothWifiAddressesWithStaleTentativeFlags() {
        val reported = mapOf<InetAddress, Int>(stable to 0x40, temporary to 0x41)
        val candidates = wifiIPv6(local, reported, listOf(local, temporary, stable), routeSource = null)
        assertEquals(listOf(stable, temporary), candidates)
        val listeners = bindAvailable(candidates) {
            if (it == stable) throw BindException("EADDRNOTAVAIL")
            it
        }
        assertEquals(listOf(temporary), listeners.keys.toList())
    }

    @Test fun tentativeAddressNeedsIndependentConfirmationOnCurrentWifi() {
        val reported = mapOf<InetAddress, Int>(stable to 0x40, temporary to 0x41)
        assertTrue(wifiIPv6(local, reported, emptyList()).isEmpty())
        assertTrue(wifiIPv6(local, reported, listOf(stable, temporary)).isEmpty())
        assertEquals(listOf(stable), wifiIPv6(local, reported, listOf(local, stable)))
    }

    @Test fun conflictsRemainExcludedAndReadyAddressesTakePriority() {
        val reported = mapOf<InetAddress, Int>(stable to 0x40, temporary to 1)
        val snapshot = listOf(local, stable, temporary)
        assertEquals(listOf(temporary, stable), wifiIPv6(local, reported, snapshot))
        assertTrue(wifiIPv6(local, mapOf(stable to 0x48, temporary to 0x09), snapshot, stable).isEmpty())
    }

    @Test fun listenerFailureDoesNotAdvertiseDeadAddressOrPreventOtherBinds() {
        val candidates = listOf(stable, temporary)
        val bound = bindAvailable(candidates) {
            if (it == stable) throw BindException()
            it
        }
        assertEquals(listOf(temporary), bound.keys.toList())
        assertTrue(bindAvailable<Unit>(candidates) { throw BindException() }.isEmpty())
    }

    @Test fun wifiRouteAloneCanProvideAUsableGlobalAddress() {
        val routed = ip6("2400:db8:12:34:5678:0:abcd:1234")
        assertEquals(listOf(routed), wifiIPv6(local, mapOf(local to 0), emptyList(), routed))
        assertEquals(listOf(routed), wifiIPv6(local, mapOf(routed to 0x40), listOf(local, routed), routed))
        assertTrue(wifiIPv6(local, mapOf(routed to 8), emptyList(), routed).isEmpty())
        for (ip in listOf("::", "fe80::2", "fd00::4", "::1")) {
            assertTrue(wifiIPv6(local, emptyMap(), emptyList(), ip6(ip)).isEmpty())
        }
    }

    @Test fun normalizeGlobalScopeBeforeBindAndRemoveRouteDuplicates() {
        val scoped = Inet6Address.getByAddress(null, stable.address, 17)
        val result = wifiIPv6(local, mapOf(scoped to 0), listOf(local, stable), stable)
        assertEquals(listOf(stable), result)
        assertEquals(0, result.single().scopeId)
    }

    @Test fun reportBindFailureAndStillTryTheOtherAddress() {
        val failures = mutableListOf<String>()
        val result = bindAvailable(listOf(stable, temporary), { failures.add(it.javaClass.simpleName) }) {
            if (it == stable) throw BindException()
            it
        }
        assertEquals(listOf("BindException"), failures)
        assertEquals(listOf(temporary), result.keys.toList())
    }
}
