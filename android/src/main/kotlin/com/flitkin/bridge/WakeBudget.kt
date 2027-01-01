package com.flitkin.bridge

internal class WakeBudget {
    private val leases = mutableMapOf<Any, Long>()
    private var streams = 0
    private var lastProgress = 0L
    val connected get() = leases.isNotEmpty()
    fun renew(peer: Any, now: Long) { leases[peer] = now + 95_000 }
    fun disconnect(peer: Any) { leases.remove(peer) }
    fun begin(now: Long) { streams++; lastProgress = now }
    fun progress(now: Long): Boolean {
        if (streams == 0 || now - lastProgress < 5000) return false
        lastProgress = now
        return true
    }
    fun end() { if (streams > 0) streams-- }

    data class Plan(val pairedUntil: Long = 0, val transferUntil: Long = 0)

    fun plan(now: Long, interactive: Boolean, enhanced: Boolean): Plan {
        if (interactive) return Plan()
        val paired = if (enhanced) leases.values.maxOrNull() ?: 0 else 0
        val transfer = if (streams > 0) lastProgress + 15_000 else 0
        return Plan(paired.takeIf { it > now } ?: 0, transfer.takeIf { it > now && it > paired } ?: 0)
    }
}
