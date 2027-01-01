package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.io.DataInputStream
import java.io.DataOutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import java.time.Duration
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowSystemClock

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class AutoStandbyHealthTest {
    private val peer = Computer("idle-test", "Desktop", route = TailRoute("100.64.0.9", receive = true))

    private fun inbox(negotiated: Boolean = true, screens: Boolean = false, initialSleep: Boolean = false,
                      test: suspend CoroutineScope.(Socket, Socket, PowerPolicy, MutableStateFlow<BridgeState>) -> Unit) =
        runBlocking(Dispatchers.IO) {
            val app = ApplicationProvider.getApplicationContext<Context>()
            if (screens) org.robolectric.Shadows.shadowOf(
                app.getSystemService(android.os.PowerManager::class.java)).turnScreenOn(!initialSleep)
            val power = PowerPolicy(app, RunMode.RESIDENT)
            val local = InetAddress.getLoopbackAddress()
            ServerSocket(0, 1, local).use { server ->
                Socket(local, server.localPort).use { desktop ->
                    val phone = server.accept()
                    assertTrue(Computers.sessions.attach(phone, peer.pin) { true })
                    val controls = Controls().apply { renew(phone, peer.pin) }
                    val states = MutableStateFlow(BridgeState().withControls(controls.online))
                    val reader = launch {
                        try {
                            Outbox.listen(app, phone, peer.pin, DataInputStream(phone.inputStream),
                                DataOutputStream(phone.outputStream), power, mobile = false, quiet = true,
                                wakeCheck = negotiated, screenReports = screens)
                        } finally {
                            controls.disconnect(phone)
                            states.value = states.value.withControls(controls.online)
                        }
                    }
                    try {
                        desktop.soTimeout = 4_000
                        if (screens) assertEquals(StandbyFrame(SCREEN, if (initialSleep) 1 else 0), DataInputStream(desktop.inputStream).standbyFrame())
                        withTimeout(3_000) { Outbox.ready.first { peer.pin in it } }
                        withTimeout(10_000) { test(desktop, phone, power, states) }
                        assertFalse(power.held())
                    } finally {
                        phone.close()
                        reader.join()
                        Computers.sessions.detach(phone)
                        power.stop()
                    }
                }
            }
        }

    @Test fun negotiatedSleepSilencesAutoAndWakeChecksEvenAfterShortLocks() =
        inbox(screens = true) { desktop, _, power, _ ->
            val watcher = launch { Outbox.watchStandby(peer.pin) }
            try {
                repeat(2) { cycle ->
                    Outbox.sleepStandby(this, power)
                    Outbox.sleepStandby(this, power)
                    assertEquals(StandbyFrame(SCREEN, 1), DataInputStream(desktop.inputStream).standbyFrame())
                    if (cycle == 0) ShadowSystemClock.advanceBy(Duration.ofHours(8))
                    Outbox.checkStandby(this, power) { fail("sleep check") }
                    Outbox.checkStale(this, power) { fail("stale check") }
                    desktop.soTimeout = 120
                    assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
                    desktop.soTimeout = 3000
                    Outbox.wakeStandby(this, power) { fail("wake timeout") }
                    Outbox.wakeStandby(this, power) { fail("duplicate wake") }
                    assertEquals(StandbyFrame(SCREEN, 0), DataInputStream(desktop.inputStream).standbyFrame())
                    desktop.outputStream.standby(SCREEN_ACK, Outbox.SCREEN_ACTIVE)
                    desktop.outputStream.standby(PING)
                    checkPoll(desktop, 0)
                    assertFalse(power.held())
                }
            } finally { watcher.cancelAndJoin() }
        }

    @Test fun unacknowledgedWakeDropsOnlyStaleInboxAndIgnoresAnOldPong() =
        inbox(screens = true, initialSleep = true) { desktop, phone, power, _ ->
            val lost = CompletableDeferred<String>()
            Outbox.wakeStandby(this, power) { lost.complete(it) }
            assertEquals(StandbyFrame(SCREEN, 0), DataInputStream(desktop.inputStream).standbyFrame())
            desktop.outputStream.standby(PONG)
            assertEquals(peer.pin, lost.await())
            assertTrue(phone.isClosed)
            assertFalse(peer.pin in Outbox.ready.value)
        }

    @Test fun legacyDesktopReceivesNoScreenOpcodes() = inbox { desktop, _, power, _ ->
        Outbox.sleepStandby(this, power)
        Outbox.wakeStandby(this, power) { fail("legacy check") }
        desktop.soTimeout = 150
        assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
    }

    @Test fun adaptiveScreenReplyKeepsLegacyChecksAndUsesNoWakeLock() = inbox { desktop, _, power, _ ->
        val app = ApplicationProvider.getApplicationContext<Context>()
        val screen = org.robolectric.Shadows.shadowOf(app.getSystemService(android.os.PowerManager::class.java))
        for (on in listOf(true, false, true)) {
            screen.turnScreenOn(on)
            desktop.outputStream.standby(PING)
            checkPoll(desktop, if (on) 0 else STATE_ASLEEP)
            desktop.outputStream.standby(PING)
            checkPoll(desktop, null)
            assertFalse(power.held())
        }
    }

    @Test fun localSelfCheckOnlyProbesAnOverduePolledInbox() = inbox { desktop, _, power, _ ->
        desktop.soTimeout = 150
        suspend fun quiet() {
            Outbox.checkStale(this, power) { fail("unnecessary stale check") }
            assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
        }
        ShadowSystemClock.advanceBy(Duration.ofSeconds(120))
        quiet()
        desktop.outputStream.standby(PING)
        checkPoll(desktop, null)
        ShadowSystemClock.advanceBy(Duration.ofSeconds(89))
        quiet()
        ShadowSystemClock.advanceBy(Duration.ofSeconds(1))
        desktop.soTimeout = 3000
        Outbox.checkStale(this, power) { fail("healthy inbox retired") }
        assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
        Outbox.checkStale(this, power) { fail("duplicate stale check") }
        desktop.outputStream.standby(PONG)
        quiet()
    }

    @Test fun silentLossWithoutEofOrFocusResumesTheInitiallyPausedAutoWorker() = inbox { desktop, phone, _, states ->
        ShadowSystemClock.advanceBy(Duration.ofSeconds(91))
        val gate = TailStandby(peer.pin, RouteMode.AUTO)
        val worker = launch { gate.watch(states) }
        try {
            assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
            assertNull(gate.open())
            gate.wake.receive()
            assertTrue(phone.isClosed)
            assertFalse(peer.pin in Outbox.ready.value)
            assertFalse(peer.pin in states.value.online)
            checkNotNull(gate.open()).use { assertTrue(gate.detach(it)) }
        } finally { worker.cancelAndJoin() }
    }

    @Test fun desktopCheckAndPongBothResetTheIdleDeadline() = inbox { desktop, phone, power, _ ->
        val timers = Channel<Pair<Long, CompletableDeferred<Unit>>>(Channel.UNLIMITED)
        val worker = launch {
            Outbox.watchStandby(peer.pin) { millis ->
                val resume = CompletableDeferred<Unit>()
                timers.send(millis to resume)
                resume.await()
            }
        }
        try {
            assertEquals(90_000L, timers.receive().first)
            ShadowSystemClock.advanceBy(Duration.ofSeconds(60))
            desktop.outputStream.standby(PING)
            checkPoll(desktop, null)
            val (remaining, tick) = timers.receive()
            assertEquals(90_000L, remaining)
            ShadowSystemClock.advanceBy(Duration.ofMillis(remaining))
            tick.complete(Unit)
            assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
            Outbox.checkStandby(this, power) { fail("duplicate check") }
            desktop.outputStream.standby(PONG)
            assertEquals(90_000L, timers.receive().first)
            desktop.soTimeout = 120
            assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
            assertFalse(phone.isClosed)
        } finally { worker.cancelAndJoin() }
    }

    @Test fun changingVpnCancelsTheProbeAndReleasesTheSlotForAnotherWorker() = inbox { desktop, phone, _, _ ->
        ShadowSystemClock.advanceBy(Duration.ofSeconds(91))
        repeat(2) {
            val worker = launch { Outbox.watchStandby(peer.pin) }
            try { assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame()) }
            finally { worker.cancelAndJoin() }
            assertFalse(phone.isClosed)
        }
    }

    @Test fun timeoutCannotRetireASocketClaimedForBrowsingOrSending() {
        for (browse in listOf(true, false)) inbox { desktop, phone, power, _ ->
            val remote = TailSender { _, _ -> fail("unexpected fallback") }
            Bridge.started(RunMode.RESIDENT)
            Outbox.attach(remote)
            try {
                ShadowSystemClock.advanceBy(Duration.ofSeconds(91))
                coroutineScope {
                    Outbox.checkStandby(this, power) { fail("closed a claimed socket") }
                    assertEquals(StandbyFrame(PING), DataInputStream(desktop.inputStream).standbyFrame())
                    if (browse) assertSame(phone, Outbox.reserve(FolderCall(peer)))
                    else {
                        assertTrue(Outbox.start(SendBatch(peer, listOf(SendSource.Text("test")))))
                        assertEquals(StandbyFrame(OFFER, TAIL_UPLOAD), DataInputStream(desktop.inputStream).standbyFrame())
                    }
                }
                assertFalse(phone.isClosed)
                noIdleWork(desktop, peer.pin)
            } finally {
                Outbox.cancel()
                Outbox.dismiss()
                Outbox.detach(remote)
                Bridge.stopped()
            }
        }
    }

    @Test fun legacyInboxNeverArmsAnIdleDeadline() = inbox(false) { desktop, _, _, _ ->
        ShadowSystemClock.advanceBy(Duration.ofMinutes(3))
        noIdleWork(desktop, peer.pin)
    }

    @Test fun monitoringADifferentPeerDoesNotPollOrWriteThisInbox() = inbox { desktop, _, _, _ ->
        ShadowSystemClock.advanceBy(Duration.ofMinutes(3))
        noIdleWork(desktop, "other-desktop")
    }

    private suspend fun CoroutineScope.noIdleWork(desktop: Socket, pin: String) {
        val worker = launch { Outbox.watchStandby(pin) { fail("unexpected timer for an ineligible inbox") } }
        try {
            desktop.soTimeout = 150
            assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
        } finally { worker.cancelAndJoin() }
    }
}


internal fun checkPoll(desktop: java.net.Socket, state: Int?) {
    val input = DataInputStream(desktop.inputStream)
    val status = input.standbyFrame()
    assertEquals(STANDBY_STATUS, status.type)
    if (state != null) assertEquals(state, status.code)
    assertEquals(StandbyFrame(PONG), input.standbyFrame())
}
