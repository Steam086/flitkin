package com.flitkin.bridge

import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.*
import org.junit.Test

class StandbyRetryTest {
    @Test fun rapidRecoveryAndLongOfflineBounds() {
        for (attempt in 0..3) {
            assertEquals(1_000L shl attempt, StandbyRetry.PHONE.delayMillis(attempt, true))
            assertEquals(1_000L shl attempt, StandbyRetry.PHONE.delayMillis(attempt, false))
            assertEquals(5_000L shl attempt, StandbyRetry.TAIL.delayMillis(attempt, true))
            assertEquals(5_000L shl attempt, StandbyRetry.TAIL.delayMillis(attempt, false))
        }
        assertEquals(60_000L, StandbyRetry.PHONE.delayMillis(Int.MAX_VALUE, false))
        assertEquals(300_000L, StandbyRetry.PHONE.delayMillis(Int.MAX_VALUE, true))

        assertEquals(60_000L, StandbyRetry.TAIL.delayMillis(4, false))
        assertEquals(120_000L, StandbyRetry.TAIL.delayMillis(5, false))
        assertEquals(240_000L, StandbyRetry.TAIL.delayMillis(6, false))
        assertEquals(300_000L, StandbyRetry.TAIL.delayMillis(7, false))
        assertEquals(300_000L, StandbyRetry.TAIL.delayMillis(Int.MAX_VALUE, false))

        assertEquals(80_000L, StandbyRetry.TAIL.delayMillis(4, true))
        assertEquals(160_000L, StandbyRetry.TAIL.delayMillis(5, true))
        assertEquals(300_000L, StandbyRetry.TAIL.delayMillis(6, true))
        assertEquals(Long.MAX_VALUE, StandbyRetry.TAIL.delayMillis(7, true))
        assertEquals(Long.MAX_VALUE, StandbyRetry.TAIL.delayMillis(Int.MAX_VALUE, true))
    }

    @Test fun oneHourOfUninterruptedFailuresWithoutNetworkLatencyOrSignals() {
        fun attempts(policy: StandbyRetry, idle: Boolean): Int {
            var count = 0
            var elapsed = 0L
            while (elapsed < 3_600_000L) {
                val delay = policy.delayMillis(count++, idle)
                if (delay == Long.MAX_VALUE) return count - 1
                elapsed += delay
            }
            return count
        }
        assertEquals(65, attempts(StandbyRetry.PHONE, false))
        assertEquals(20, attempts(StandbyRetry.PHONE, true))
        assertEquals(18, attempts(StandbyRetry.TAIL, false))
        assertEquals(7, attempts(StandbyRetry.TAIL, true))
    }

    @Test fun verifiedHintsAndInteractiveModeInterruptExtendedBackoff() = runBlocking {
        withTimeout(2_000) {
            val idle = MutableStateFlow(true)
            val signal = Channel<String>(Channel.CONFLATED)
            var clock = 0L
            for (policy in StandbyRetry.entries) {
                idle.value = true
                val waiting = async(start = CoroutineStart.UNDISPATCHED) {
                    policy.await(12, signal, idle, now = { clock })
                }
                assertFalse(waiting.isCompleted)
                signal.send("updated")
                assertEquals("updated", waiting.await())
                assertEquals(0, idle.subscriptionCount.value)
                for (attempt in listOf(3, 12)) {
                    idle.value = true
                    val screen = async(start = CoroutineStart.UNDISPATCHED) {
                        policy.await(attempt, signal, idle, now = { clock })
                    }
                    assertFalse(screen.isCompleted)
                    clock += TAIL_COLD_WAKE_COOLDOWN_MS
                    idle.value = false
                    assertNull(screen.await())
                    assertEquals(0, idle.subscriptionCount.value)
                }
                signal.send("queued")
                assertEquals("queued", policy.await(0, signal, idle, now = { clock }))
                idle.value = true
                val stopped = launch(start = CoroutineStart.UNDISPATCHED) {
                    policy.await(12, signal, idle, now = { clock })
                }
                stopped.cancelAndJoin()
                assertEquals(0, idle.subscriptionCount.value)
            }
        }
    }

    @Test fun coldTailPeerIgnoresLockscreenGlanceAndRespectsUnlockCooldown() = runBlocking {
        withTimeout(3_000) {
            val idle = MutableStateFlow(true)
            val unlocked = MutableStateFlow(false)
            val signal = Channel<Unit>(Channel.CONFLATED)
            var clock = 1_000L

            // Hot Tailscale peer wakes immediately on screen-on even before unlock.
            val hot = async(start = CoroutineStart.UNDISPATCHED) {
                StandbyRetry.TAIL.await(3, signal, idle, unlocked, now = { clock })
            }
            assertFalse(hot.isCompleted)
            idle.value = false
            assertNull(hot.await())
            assertEquals(0, idle.subscriptionCount.value)
            assertEquals(0, unlocked.subscriptionCount.value)

            // Cold parked peer stays parked across lockscreen glances and wakes on unlock after cooldown.
            idle.value = true
            unlocked.value = false
            val cold = async(start = CoroutineStart.UNDISPATCHED) {
                StandbyRetry.TAIL.await(TAIL_PARK_FAILURES, signal, idle, unlocked, now = { clock })
            }
            idle.value = false
            delay(40)
            assertFalse("lockscreen glance must not wake cold peer", cold.isCompleted)
            idle.value = true
            delay(40)
            assertFalse(cold.isCompleted)

            // Rapid unlock before cooldown does not wake immediately.
            clock += 10_000L
            idle.value = false
            unlocked.value = true
            delay(40)
            assertFalse("unlock within cooldown must not storm cold peer", cold.isCompleted)

            // Returning to screen-off switches mid-wait back to parked, then later unlock wakes it.
            idle.value = true
            unlocked.value = false
            delay(40)
            assertFalse(cold.isCompleted)
            clock += TAIL_COLD_WAKE_COOLDOWN_MS
            idle.value = false
            unlocked.value = true
            assertNull(cold.await())
            assertEquals(0, idle.subscriptionCount.value)
            assertEquals(0, unlocked.subscriptionCount.value)
        }
    }
}
