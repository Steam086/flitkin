package com.flitkin.bridge

import android.content.Context
import android.os.Looper
import androidx.test.core.app.ApplicationProvider
import java.io.DataInputStream
import java.io.DataOutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.Shadows.shadowOf
import org.robolectric.shadows.ShadowSystemClock
import java.time.Duration

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class WakeInboxTest {
    private val peer = Computer("wake-test", "desktop")

    private fun inbox(negotiated: Boolean, test: suspend CoroutineScope.(Socket, Socket, PowerPolicy) -> Unit) =
        runBlocking(Dispatchers.IO) {
            val app = ApplicationProvider.getApplicationContext<Context>()
            val power = PowerPolicy(app, RunMode.RESIDENT)
            val loopback = InetAddress.getLoopbackAddress()
            ServerSocket(0, 1, loopback).use { server ->
                Socket(loopback, server.localPort).use { desktop ->
                    val phone = server.accept()
                    assertTrue(Computers.sessions.attach(phone, peer.pin) { true })
                    val reader = launch {
                        Outbox.listen(app, phone, peer.pin, DataInputStream(phone.inputStream),
                            DataOutputStream(phone.outputStream), power, mobile = false, quiet = true,
                            wakeCheck = negotiated)
                    }
                    try {
                        desktop.soTimeout = 3000
                        withTimeout(3000) { Outbox.ready.first { peer.pin in it } }
                        if (negotiated) {
                            coroutineScope { Outbox.checkStandby(this, power) { fail("rechecked a fresh socket") } }
                            desktop.soTimeout = 100
                            assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
                            desktop.soTimeout = 3000
                            ShadowSystemClock.advanceBy(Duration.ofSeconds(31))
                        }
                        test(desktop, phone, power)
                        assertFalse(power.held())
                    } finally {
                        phone.close()
                        reader.join()
                        Computers.sessions.detach(phone)
                        power.stop()
                        assertFalse(peer.pin in Outbox.folderPeers.value)
                    }
                }
            }
        }

    @Test fun healthyStreamSurvivesAndReservedStreamIsLeftAlone() = inbox(true) { desktop, phone, power ->
        coroutineScope {
            Outbox.checkStandby(this, power) { fail("closed a healthy socket") }
            assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
            Outbox.checkStandby(this, power) { fail("duplicate check") }
            desktop.outputStream.standby(PONG)
        }
        assertSame(phone, Outbox.reserve(FolderCall(peer)))
        assertFalse(peer.pin in Outbox.ready.value)
        assertTrue(peer.pin in Outbox.folderPeers.value)
        coroutineScope { Outbox.checkStandby(this, power) { fail("reserved for browsing") } }
        desktop.soTimeout = 100
        assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
    }

    @Test fun browsePresenceBridgesOnlyTheRearmGap() {
        fun browse() = inbox(false) { _, phone, _ ->
            assertTrue(peer.pin in Outbox.ready.value)
            withTimeout(3000) { Outbox.folderPresence.first { peer.pin !in it } }
            assertSame(phone, Outbox.reserve(FolderCall(peer)))
            assertTrue(peer.pin in Outbox.folderPresence.value)
        }
        val main = shadowOf(Looper.getMainLooper())
        browse()
        assertFalse(peer.pin in Outbox.ready.value)
        assertFalse(peer.pin in Outbox.folderPeers.value)
        main.idleFor(Duration.ofMillis(600))
        assertTrue(peer.pin in Outbox.folderPresence.value)
        browse()
        main.idleFor(Duration.ofMillis(600))
        assertTrue(peer.pin in Outbox.folderPresence.value)
        main.idleFor(Duration.ofMillis(500))
        assertFalse(peer.pin in Outbox.folderPresence.value)
    }

    @Test fun noReplyRetiresOnlyTheStaleInbox() = inbox(true) { desktop, phone, power ->
        val lost = mutableListOf<String>()
        coroutineScope {
            Outbox.checkStandby(this, power) { lost.add(it) }
            assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
        }
        assertEquals(listOf(peer.pin), lost)
        assertTrue(phone.isClosed)
        assertFalse(peer.pin in Outbox.ready.value)
    }

    @Test fun desktopFocusAndPhoneWakeCanCross() = inbox(true) { desktop, phone, power ->
        coroutineScope {
            Outbox.checkStandby(this, power) { fail("closed a healthy socket") }
            assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
            desktop.outputStream.standby(PING)
            checkPoll(desktop, null)
            desktop.outputStream.standby(PONG)
        }
        assertTrue(peer.pin in Outbox.ready.value)
        assertSame(phone, Outbox.reserve(FolderCall(peer)))
        desktop.outputStream.standby(PING)
        desktop.soTimeout = 120
        assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
        Outbox.retireStandby(power)
        assertFalse(phone.isClosed)
    }

    @Test fun retiringStandbyRemovesOnlyIdleSockets() = inbox(true) { _, phone, power ->
        Outbox.retireStandby(power)
        assertFalse(peer.pin in Outbox.ready.value)
        withTimeout(2000) { while (!phone.isClosed) delay(10) }
    }

    @Test fun legacyInboxStaysSilentUntilEnhancedStandbyRequiresANewHandshake() = inbox(false) { desktop, phone, power ->
        coroutineScope { Outbox.checkStandby(this, power) { fail("legacy inbox checked") } }
        desktop.soTimeout = 100
        assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
        assertTrue(peer.pin in Outbox.ready.value)
        Outbox.retireStandby(power)
        assertFalse(peer.pin in Outbox.ready.value)
        withTimeout(2000) { while (!phone.isClosed) delay(10) }
    }
}
