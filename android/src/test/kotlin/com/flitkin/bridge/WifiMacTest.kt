package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test

class WifiMacTest {
    @Test fun normalizeCurrentRandomizedOrFactoryAddress() {
        for (value in listOf("aabbccddeeff", "aa:bb:cc:dd:ee:ff", " AA-Bb-CC-DD-EE-FF ")) {
            assertEquals("AA:BB:CC:DD:EE:FF", normalizeMac(value))
        }
        assertEquals("00:11:22:33:44:55", normalizeMac("001122334455"))
        assertEquals("02:00:00:00:00:01", normalizeMac("020000000001"))
    }

    @Test fun rejectRedactedMulticastAndInvalidInput() {
        for (value in listOf("02:00:00:00:00:00", "000000000000", "FF-FF-FF-FF-FF-FF",
            "01:23:45:67:89:AB", "192.168.1.2", "2001:db8::1", "AA:BB-CC:DD:EE:FF",
            "00:11:22:33:44:G5", "AA:BB:CC:DD:EE", "00112233445566", "")) {
            assertNull(value, normalizeMac(value))
        }
    }

    @Test fun forgetOnSessionChangeEvenWithIdenticalIp() {
        val before = BridgeState(Phase.ONLINE, "192.168.1.7", wifiMac = WifiMac("AA:BB:CC:DD:EE:FF"))
        assertSame(before.wifiMac, before.received(true).wifiMac)
        assertFalse(before.toString().contains("AA:BB"))
        assertNull(before.disconnected(false).wifiMac)
        assertNull(before.disconnected(true).wifiMac)
        assertNotEquals(WifiMac(null), WifiMac(null))
    }
}
