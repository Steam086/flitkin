package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.net.Socket
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LanPolicyTest {
    @Test fun ordinaryComputersHaveIndependentRevocableTargets() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val a = "d".repeat(64)
        val b = "e".repeat(64)
        val old = InetAddress.getByName("192.168.1.2")
        val next = InetAddress.getByName("192.168.1.3")
        Computers.savePair(app, a, "one", false, old, null, true)
        Computers.savePair(app, b, "two", false, old, null, true)
        val first = checkNotNull(Computers.keys[a])
        val second = checkNotNull(Computers.keys[b])
        val socket = Socket()
        try {
            assertFalse(first.contentEquals(second))
            assertThrows(java.io.IOException::class.java) { Computers.learnLAN(app, socket, a, next) }
            assertEquals(old, Computers.lastLAN(app, a))
            assertTrue(Computers.sessions.attach(socket, a) { true })
            assertThrows(java.io.IOException::class.java) { Computers.learnLAN(app, socket, b, next) }
            Computers.learnLAN(app, socket, a, next)
            assertEquals(next, Computers.lastLAN(app, a))
            assertEquals(old.hostAddress, Computers.verifiedLAN.value[a]?.previous)
            assertEquals(old, Computers.lastLAN(app, b))
            val v6 = InetAddress.getByName("2001:db8:d::2")
            Computers.learnLAN(app, socket, a, v6)
            assertEquals(v6, Computers.lastDesktopIPv6(app, a))
            assertNull(Computers.lastDesktopIPv6(app, b))
            assertEquals(next, Computers.lastLAN(app, a))
            Computers.configure(app, a, "one", TailRoute("100.64.0.8", RouteMode.TAIL), true)
            assertNull(Computers.lastLAN(app, a))
            assertNull(Computers.lastDesktopIPv6(app, a))
            assertNull(Computers.keys[a])
            assertNull(Computers.verifiedLAN.value[a])
            assertArrayEquals(second, Computers.keys[b])
            Computers.configure(app, a, "one", null, true)
            Computers.savePair(app, a, "one", true, old, null, true)
            assertNull(Computers.lastDesktopIPv6(app, a))
            assertFalse(first.contentEquals(Computers.keys[a]))
            Computers.remove(app, a)
            assertNull(Computers.lastLAN(app, a))
            assertNull(Computers.lastDesktopIPv6(app, a))
            assertNull(Computers.keys[a])
            assertArrayEquals(second, Computers.keys[b])
        } finally {
            Computers.sessions.detach(socket)
            socket.close()
            for (pin in listOf(a, b)) if (Computers.all.value.any { it.pin == pin }) Computers.remove(app, pin)
        }
    }
}
