package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.time.Duration
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetwork
import org.robolectric.shadows.ShadowSystemClock

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LanNoticeCoalescingTest {
    private val pin = "e".repeat(64)
    private val a = InetAddress.getByName("192.168.44.2")
    private val b = InetAddress.getByName("192.168.44.3")
    private val c = InetAddress.getByName("192.168.44.4")
    private val app get() = ApplicationProvider.getApplicationContext<Context>()
    private val key get() = checkNotNull(Computers.keys[pin])
    private val callbacks = Channel<InetAddress>(Channel.UNLIMITED)
    private val timers = Channel<Timer>(Channel.UNLIMITED)

    private class Timer(val millis: Long, val job: Job) {
        val resume = CompletableDeferred<Unit>()
        suspend fun fire() {
            ShadowSystemClock.advanceBy(Duration.ofMillis(millis))
            resume.complete(Unit)
            job.join()
        }
    }

    private fun notices(test: suspend LanNotices.() -> Unit) = runBlocking {
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val wifi = WifiLink(ShadowNetwork.newInstance(71), InetAddress.getByName("192.168.44.1"),
            emptyList(), prefix = 24)
        Computers.savePair(app, pin, "Phone", false, a, ByteArray(32) { 1 }, true)
        try {
            LanNotices(app, wifi, power) { millis ->
                val timer = Timer(millis, currentCoroutineContext().job)
                timers.send(timer)
                timer.resume.await()
            }.use { notices ->
                notices.onMobile = { _, ip -> callbacks.trySend(ip) }
                withTimeout(5_000) { notices.test() }
            }
        } finally {
            power.stop()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    private fun LanNotices.notice(ip: InetAddress, secret: ByteArray = key) {
        receive(mobileNotice(secret, ip, System.currentTimeMillis() / 1000, ByteArray(12)), ip)
    }

    @Test fun burstKeepsOneLatestAuthenticatedAddressWithoutExtendingTheWindow() = notices {
        notice(a)
        assertEquals(a, callbacks.receive())
        notice(a)
        ShadowSystemClock.advanceBy(Duration.ofMillis(250))
        notice(b)
        val timer = timers.receive()
        assertEquals(2_750L, timer.millis)
        repeat(20) { notice(b); notice(c) }
        notice(a)
        notice(b, ByteArray(32) { 9 })
        assertTrue(callbacks.tryReceive().isFailure)
        timer.fire()
        assertEquals(c, callbacks.receive())
        assertTrue(callbacks.tryReceive().isFailure)
        assertTrue(timers.tryReceive().isFailure)
        assertEquals(c, take(pin, key)?.ip)
        assertNull(take(pin, key))
        assertEquals(a, Computers.lastLAN(app, pin))
        notice(b)
        assertEquals(3_000L, timers.receive().millis)
    }

    @Test fun onDemandSendConsumesTheLatestCandidateWithoutADuplicateWake() = notices {
        notice(a)
        assertEquals(a, callbacks.receive())
        notice(b)
        val timer = timers.receive()
        notice(c)
        assertEquals(c, take(pin, key)?.ip)
        timer.job.join()
        assertTrue(timer.job.isCancelled)
        assertNull(take(pin, key))
        assertTrue(callbacks.tryReceive().isFailure)
    }

    @Test fun rotationAndRevocationInvalidateQueuedHintsEvenBeforeTheKeyCollectorRuns() = notices {
        val old = key
        notice(a)
        assertEquals(a, callbacks.receive())
        notice(b)
        val timer = timers.receive()
        Computers.savePair(app, pin, "Phone", true, c, ByteArray(32) { 2 }, true)
        notice(c)
        assertEquals(c, callbacks.receive())
        timer.job.join()
        assertTrue(timer.job.isCancelled)
        assertNull(take(pin, old))
        assertEquals(c, take(pin, key)?.ip)
        notice(b)
        val revoked = timers.receive()
        val previous = key
        Computers.remove(app, pin)
        Computers.savePair(app, pin, "Phone", false, a, previous, true)
        assertNotSame(previous, key)
        revoked.fire()
        assertTrue(callbacks.tryReceive().isFailure)
        assertNull(take(pin, key))
    }

    @Test fun sleepingThroughTheDeadlineDoesNotResurrectAnExpiredCandidate() = notices {
        notice(a)
        assertEquals(a, callbacks.receive())
        notice(b)
        val timer = timers.receive()
        ShadowSystemClock.advanceBy(Duration.ofMinutes(1))
        timer.fire()
        assertTrue(callbacks.tryReceive().isFailure)
        assertNull(take(pin, key))
        notice(c)
        assertEquals(c, callbacks.receive())
    }

    @Test fun retiringWifiCancelsTheTrailingCallbackAndClearsPendingHints() = notices {
        notice(a)
        assertEquals(a, callbacks.receive())
        notice(b)
        val timer = timers.receive()
        close()
        timer.job.join()
        assertTrue(timer.job.isCancelled)
        assertNull(take(pin, key))
        notice(c)
        assertTrue(callbacks.tryReceive().isFailure)
    }
}
