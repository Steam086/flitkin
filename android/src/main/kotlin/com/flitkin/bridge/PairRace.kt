package com.flitkin.bridge

import java.io.IOException
import java.net.Proxy
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference
import kotlin.concurrent.thread

// Bypass JVM SOCKS proxies for local pairing addresses.
internal class PairDial(val target: PairTarget, val raw: Socket = Socket(Proxy.NO_PROXY)) {
    var vpnRestricted = false
}

internal class PairRoutesFailed(val v4: PairProblem, val v6: PairProblem, val restricted: Boolean) :
    IOException("Both pairing routes failed")

internal class PairRace(val first: PairDial) {
    private val second = when (val target = first.target) {
        is Invitation -> target.alternate?.let { PairDial(target.copy(ip = it.address, port = it.port, alternate = null)) }
        is ManualJoin -> target.alternate?.let { PairDial(it) }
    }
    private val winner = AtomicReference<PairDial?>()
    val selected get() = winner.get() ?: first
    val dual get() = second != null
    @Volatile var cancelled = false
        private set

    fun cancel() {
        cancelled = true
        close()
    }

    private fun close() {
        first.raw.closeQuietly()
        second?.raw?.closeQuietly()
    }

    fun run(attempt: (PairDial, claim: () -> Boolean) -> Unit) {
        try {
            if (cancelled) return
            val other = second ?: return attempt(first) { !cancelled }
            fun tryDial(dial: PairDial, loser: PairDial) = runCatching {
                if (!cancelled && winner.get() == null) attempt(dial) {
                    if (cancelled || !winner.compareAndSet(null, dial)) false else {
                        loser.raw.closeQuietly()
                        true
                    }
                }
            }

            val done = CountDownLatch(1)
            var primary: Result<Unit>? = null
            val worker = thread(name = "flitkin-pair-v4") {
                primary = tryDial(first, other)
                done.countDown()
            }
            done.await(150, TimeUnit.MILLISECONDS)
            val secondary = tryDial(other, first)
            worker.join()
            if (cancelled) return
            val initial = checkNotNull(primary)
            when (winner.get()) {
                first -> initial.getOrThrow()
                other -> secondary.getOrThrow()
                else -> {
                    val a = checkNotNull(initial.exceptionOrNull())
                    val b = checkNotNull(secondary.exceptionOrNull())
                    if (a !is PairFailure) throw a
                    if (b !is PairFailure || b.problem == PairProblem.EXPIRED) throw b
                    if (a.problem == PairProblem.EXPIRED || (a.problem == PairProblem.WIFI && b.problem == PairProblem.WIFI)) throw a
                    throw PairRoutesFailed(a.problem, b.problem, first.vpnRestricted || other.vpnRestricted)
                }
            }
        } finally {
            close()
        }
    }
}
