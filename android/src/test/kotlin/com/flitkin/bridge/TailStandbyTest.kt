package com.flitkin.bridge

import java.io.DataInputStream
import java.io.DataOutputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.SocketTimeoutException
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.*
import org.junit.Test

class TailStandbyTest {
    @Test fun onlyTheOnlineDesktopPausesAndActiveRequestsFinish() = runBlocking {
        withTimeout(12_000) {
            val states = MutableStateFlow(BridgeState(Phase.LISTENING))
            val a = TailStandby("a", RouteMode.AUTO)
            val b = TailStandby("b", RouteMode.AUTO)
            val jobs = listOf(a, b).map { launch { it.watch(states) } }
            try {
                a.wake.receive()
                b.wake.receive()
                checkNotNull(a.open()).use { idle ->
                    checkNotNull(b.open()).use { active ->
                        assertTrue(b.detach(active))
                        states.value = states.value.withControls(setOf("a"))
                        a.wake.receive()
                        assertTrue(idle.isClosed)
                        assertFalse(a.detach(idle))
                        assertNull(a.open())
                        assertTrue(b.wake.tryReceive().isFailure)
                        states.value = states.value.withControls(setOf("a", "b"))
                        b.wake.receive()
                        assertFalse(active.isClosed)
                        assertNull(b.open())
                    }
                }
                states.value = states.value.disconnected(false)
                for (gate in listOf(a, b)) {
                    gate.wake.receive()
                    checkNotNull(gate.open()).use { assertTrue(gate.detach(it)) }
                }
            } finally { jobs.forEach { it.cancel() } }
        }
    }

    @Test fun shortInboxGapsDoNotStartRemoteStandby() = runBlocking {
        val states = MutableStateFlow(BridgeState(Phase.ONLINE, online = setOf("a")))
        val gate = TailStandby("a", RouteMode.AUTO)
        val job = launch { gate.watch(states) }
        try {
            delay(100)
            states.value = states.value.withControls(emptySet())
            delay(100)
            states.value = states.value.withControls(setOf("a"))
            delay(1200)
            assertTrue(gate.wake.tryReceive().isFailure)
            assertNull(gate.open())
        } finally { job.cancel() }
    }

    @Test fun tailOnlyIgnoresLanPresence() = runBlocking {
        val gate = TailStandby("a", RouteMode.TAIL)
        val states = MutableStateFlow(BridgeState(Phase.ONLINE, online = setOf("a")))
        withTimeout(2000) { gate.watch(states) }
        checkNotNull(gate.open()).use { assertTrue(gate.detach(it)) }
    }

    private fun withTailSession(
        screenReports: Boolean = true,
        initiallyIdle: Boolean = false,
        wakeTimeoutMs: Long = 200L,
        freshMs: Long = 25_000L,
        clock: AtomicLong = AtomicLong(1_000L),
        polls: AtomicInteger = AtomicInteger(0),
        block: suspend CoroutineScope.(Socket, Socket, TailStandbySession, Deferred<Int>) -> Unit
    ) = runBlocking(Dispatchers.IO) {
        val pin = "tail-session-peer"
        val loopback = InetAddress.getLoopbackAddress()
        ServerSocket(0, 1, loopback).use { server ->
            Socket(loopback, server.localPort).use { phone ->
                server.accept().use { desktop ->
                    assertTrue(Computers.sessions.attach(phone, pin) { true })
                    val session = TailStandbySession(
                        socket = phone,
                        input = DataInputStream(phone.inputStream),
                        output = DataOutputStream(phone.outputStream),
                        screenReports = screenReports,
                        pin = pin,
                        scope = this,
                        now = clock::get,
                        wakeTimeoutMs = wakeTimeoutMs,
                        freshMs = freshMs,
                        onPoll = { polls.incrementAndGet() }
                    )
                    session.start(initiallyIdle)
                    val offer = async(Dispatchers.IO) { runCatching { session.awaitOffer() }.getOrDefault(-1) }
                    try {
                        desktop.soTimeout = 3_000
                        withTimeout(5_000) { block(desktop, phone, session, offer) }
                    } finally {
                        phone.close()
                        runCatching { offer.await() }
                        Computers.sessions.detach(phone)
                    }
                }
            }
        }
    }

    @Test fun screenSleepSilencesHeartbeatsAndDeliversImmediateOffer() = withTailSession { desktop, phone, session, offer ->
        session.onIdleChanged(true)
        assertEquals(StandbyFrame(SCREEN, Outbox.SCREEN_SLEEP), DataInputStream(desktop.inputStream).standbyFrame())
        assertTrue(session.asleep)
        assertEquals(0, phone.soTimeout)

        // Duplicate sleep does not emit another frame.
        session.onIdleChanged(true)
        desktop.soTimeout = 100
        assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
        desktop.soTimeout = 3_000

        // Desktop file offer while sleeping succeeds immediately without waiting for wake.
        desktop.outputStream.standby(OFFER, TAIL_UPLOAD)
        desktop.outputStream.flush()
        assertEquals(1, offer.await())
        assertFalse(session.wakeFailed)
    }

    @Test fun screenWakeProbesStaleSocketSkipsRecentTrafficAndAlignsPolls() {
        val clock = AtomicLong(1_000L)
        val polls = AtomicInteger(0)
        withTailSession(clock = clock, polls = polls) { desktop, _, session, offer ->
            // Recent activity skips redundant liveness probes while awake.
            session.checkLiveness()
            desktop.soTimeout = 100
            assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
            desktop.soTimeout = 3_000

            // Awake heartbeat echoes 0 and notifies clipboard poll alignment.
            desktop.outputStream.standby(PING)
            desktop.outputStream.flush()
            assertEquals(StandbyFrame(PONG), DataInputStream(desktop.inputStream).standbyFrame())
            // The socket echo can arrive before the poll callback runs.
            while (polls.get() == 0) delay(5)
            assertEquals(1, polls.get())

            // Sleeping diagnostic ping echoes 0 without waking clipboard polling.
            session.onIdleChanged(true)
            assertEquals(StandbyFrame(SCREEN, Outbox.SCREEN_SLEEP), DataInputStream(desktop.inputStream).standbyFrame())
            desktop.outputStream.standby(PING)
            desktop.outputStream.flush()
            assertEquals(StandbyFrame(PONG), DataInputStream(desktop.inputStream).standbyFrame())
            assertEquals(1, polls.get())

            // Wake sends SCREEN_ACTIVE once (deduplicated) and survives crossed ping 0.
            session.onIdleChanged(false)
            session.onIdleChanged(false)
            assertEquals(StandbyFrame(SCREEN, Outbox.SCREEN_ACTIVE), DataInputStream(desktop.inputStream).standbyFrame())
            desktop.outputStream.standby(PING)
            desktop.outputStream.flush()
            assertEquals(StandbyFrame(PONG), DataInputStream(desktop.inputStream).standbyFrame())
            desktop.outputStream.standby(SCREEN_ACK, Outbox.SCREEN_ACTIVE)
            desktop.outputStream.flush()
            while (session.probing) delay(5)
            assertFalse(session.asleep)
            assertFalse(session.wakeFailed)

            // Stale check after >= freshMs sends SCREEN_ACTIVE and recovers on echo.
            clock.addAndGet(30_000L)
            session.checkLiveness()
            assertEquals(StandbyFrame(SCREEN, Outbox.SCREEN_ACTIVE), DataInputStream(desktop.inputStream).standbyFrame())
            desktop.outputStream.standby(SCREEN_ACK, Outbox.SCREEN_ACTIVE)
            desktop.outputStream.flush()
            while (session.probing) delay(5)

            desktop.outputStream.standby(OFFER, TAIL_BROWSE)
            desktop.outputStream.flush()
            assertEquals(BROWSE_OFFER, offer.await())
        }
    }

    @Test fun unansweredWakeClosesStaleSocketAndMarksImmediateReconnect() =
        withTailSession(initiallyIdle = true, wakeTimeoutMs = 150L) { desktop, phone, session, offer ->
            assertEquals(StandbyFrame(SCREEN, Outbox.SCREEN_SLEEP), DataInputStream(desktop.inputStream).standbyFrame())
            session.onIdleChanged(false)
            assertEquals(StandbyFrame(SCREEN, Outbox.SCREEN_ACTIVE), DataInputStream(desktop.inputStream).standbyFrame())
            // Desktop does not respond (half-open dead connection).
            val deadline = System.currentTimeMillis() + 2_000L
            while (!phone.isClosed && System.currentTimeMillis() < deadline) delay(15)
            assertTrue(phone.isClosed)
            assertTrue(session.wakeFailed)
            runCatching { offer.await() }
        }

    @Test fun legacySessionEmitsNoScreenOpcodes() = withTailSession(screenReports = false) { desktop, _, session, offer ->
        session.onIdleChanged(true)
        session.onIdleChanged(false)
        session.checkLiveness()
        desktop.soTimeout = 100
        assertThrows(SocketTimeoutException::class.java) { desktop.inputStream.read() }
        desktop.soTimeout = 3_000
        desktop.outputStream.standby(OFFER, TAIL_UPLOAD)
        desktop.outputStream.flush()
        assertEquals(1, offer.await())
    }
}
