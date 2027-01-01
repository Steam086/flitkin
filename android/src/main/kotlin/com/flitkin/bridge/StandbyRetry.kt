package com.flitkin.bridge

import android.os.SystemClock
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.channels.ReceiveChannel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.withTimeoutOrNull

internal const val TAIL_COLD_FAILURES = 5
internal const val TAIL_PARK_FAILURES = 7
internal const val TAIL_COLD_AWAKE_CAP_MS = 300_000L
internal const val TAIL_COLD_WAKE_COOLDOWN_MS = 60_000L

internal enum class StandbyRetry(private val firstMillis: Long) {
    PHONE(1_000L), TAIL(5_000L);

    fun delayMillis(failures: Int, idle: Boolean): Long {
        val count = failures.coerceAtLeast(0)
        if (this == PHONE) {
            return (firstMillis shl count.coerceAtMost(9)).coerceAtMost(if (idle) 300_000L else 60_000L)
        }
        if (idle) {
            if (count >= TAIL_PARK_FAILURES) return Long.MAX_VALUE
            return (firstMillis shl count.coerceAtMost(9)).coerceAtMost(300_000L)
        }
        return when (count) {
            0 -> 5_000L
            1 -> 10_000L
            2 -> 20_000L
            3 -> 40_000L
            4 -> 60_000L
            5 -> 120_000L
            6 -> 240_000L
            else -> TAIL_COLD_AWAKE_CAP_MS
        }
    }

    suspend fun <T : Any> await(
        failures: Int,
        wake: ReceiveChannel<T>,
        idle: StateFlow<Boolean>,
        unlocked: StateFlow<Boolean>? = null,
        now: () -> Long = { SystemClock.elapsedRealtime() },
        coldWakeCooldownMs: Long = TAIL_COLD_WAKE_COOLDOWN_MS
    ): T? {
        val startedAt = now()
        val cold = this == TAIL && failures >= TAIL_COLD_FAILURES
        while (true) {
            val sleeping = idle.value
            val waitForUnlock = cold && unlocked != null && !unlocked.value
            val effectiveIdle = sleeping || waitForUnlock
            val target = delayMillis(failures, effectiveIdle)
            val elapsed = (now() - startedAt).coerceAtLeast(0L)
            val remaining = if (target == Long.MAX_VALUE) Long.MAX_VALUE else (target - elapsed).coerceAtLeast(0L)
            if (remaining == 0L) return wake.tryReceive().getOrNull()

            // A cold Tailscale peer stays quiet during a brief lockscreen glance and wakes on unlock after cooldown.
            val outcome = coroutineScope {
                val idleWatch = if (!waitForUnlock) {
                    async(start = CoroutineStart.UNDISPATCHED) { idle.first { it != sleeping } }
                } else null
                val unlockWatch = if (waitForUnlock) {
                    async(start = CoroutineStart.UNDISPATCHED) { unlocked!!.first { it } }
                } else null
                try {
                    val wait: suspend () -> WaitOutcome<T> = {
                        select {
                            wake.onReceive { WaitOutcome.Signal(it) }
                            idleWatch?.onAwait { WaitOutcome.IdleChanged(it) }
                            unlockWatch?.onAwait { WaitOutcome.Unlocked }
                        }
                    }
                    if (remaining == Long.MAX_VALUE) wait()
                    else withTimeoutOrNull(remaining) { wait() } ?: WaitOutcome.Expired
                } finally {
                    idleWatch?.cancel()
                    unlockWatch?.cancel()
                }
            }
            when (outcome) {
                is WaitOutcome.Signal -> return outcome.value
                WaitOutcome.Expired -> return null
                is WaitOutcome.IdleChanged -> {
                    if (!outcome.nowIdle && (!cold || (unlocked == null && (now() - startedAt).coerceAtLeast(0L) >= coldWakeCooldownMs))) {
                        return null
                    }
                }
                WaitOutcome.Unlocked -> {
                    if ((now() - startedAt).coerceAtLeast(0L) >= coldWakeCooldownMs) return null
                }
            }
        }
    }

    private sealed interface WaitOutcome<out T> {
        data class Signal<T>(val value: T) : WaitOutcome<T>
        data class IdleChanged(val nowIdle: Boolean) : WaitOutcome<Nothing>
        data object Unlocked : WaitOutcome<Nothing>
        data object Expired : WaitOutcome<Nothing>
    }
}
