package com.flitkin.bridge

enum class RunMode(@param:androidx.annotation.StringRes private val labelId: Int, @param:androidx.annotation.StringRes private val descriptionId: Int) {
    TEMPORARY(R.string.temporary, R.string.temporary_description_mode),
    RESIDENT(R.string.resident, R.string.resident_description);

    val label get() = tr(labelId)
    val description get() = tr(descriptionId)

    fun maintainPhones(enabled: Boolean) = this == RESIDENT && enabled
}

internal class IdleWindow(now: Long, sending: Boolean) {
    private var deadline = now + if (sending) AFTER_USE else INITIAL
    private var users = 0
    private var stopped = false

    fun begin(now: Long): Boolean {
        if (stopped || remaining(now) == 0L) return false
        users++
        return true
    }

    fun end(now: Long) {
        check(users > 0)
        if (--users == 0) deadline = now + AFTER_USE
    }

    fun remaining(now: Long): Long? = when {
        stopped -> 0L
        users > 0 -> null
        else -> (deadline - now).coerceAtLeast(0)
    }

    fun expire(now: Long): Boolean {
        if (remaining(now) != 0L) return false
        stopped = true
        return true
    }

    companion object {
        const val INITIAL = 600_000L
        const val AFTER_USE = 120_000L
    }
}
