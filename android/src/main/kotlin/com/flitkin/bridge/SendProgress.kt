package com.flitkin.bridge


internal fun scaledBytes(value: Long, scale: Int, divisor: Long): Long {
    if (value <= 0 || divisor <= 0) return 0
    if (value <= Long.MAX_VALUE / scale) return value * scale / divisor
    return (value.toBigInteger() * scale.toBigInteger() / divisor.toBigInteger())
        .min(Long.MAX_VALUE.toBigInteger()).toLong()
}

internal class SendMeter {
    private var previous: SendState? = null
    private var time = 0L

    fun sample(state: SendState, nowMillis: Long): Long? {
        val last = previous
        val sameFile = last != null && last.batchId == state.batchId && last.pin == state.pin &&
            last.number == state.number && last.size == state.size && last.startedAt == state.startedAt
        val since = if (sameFile) time else state.startedAt
        val bytes = state.sent - if (sameFile) last.sent else state.resumed
        previous = state
        time = nowMillis
        if (since == null || nowMillis <= since || bytes < 0 || state.sent >= state.size ||
            state.outcome != null) return null
        if (!sameFile && nowMillis - since < 500) return null
        return scaledBytes(bytes, 1000, nowMillis - since).coerceAtLeast(if (bytes > 0) 1L else 0L)
    }
}

internal enum class SendStage(@param:androidx.annotation.StringRes val label: Int) {
    CONNECTING(R.string.connecting), PREPARING(R.string.preparing_files), APPROVAL(R.string.waiting_recipient),
    SENDING(R.string.sending), CONFIRMING(R.string.waiting_confirmation)
}

internal val SendState.stage: SendStage
    get() = when {
        size < 0 -> preflight
        sent >= size -> SendStage.CONFIRMING
        else -> SendStage.SENDING
    }

internal fun SendState.progressed(bytes: Long, now: Long): SendState {
    val speed = when {
        bytes >= size -> null
        bytes <= sent || bytesPerSecond != 0L -> bytesPerSecond
        startedAt == null || now <= startedAt -> null
        else -> scaledBytes(bytes - resumed, 1000, now - startedAt).coerceAtLeast(1)
    }
    return copy(sent = bytes, bytesPerSecond = speed)
}

internal val SendState.percent: Int?
    get() = if (size <= 0) null else scaledBytes(sent.coerceAtMost(size), 100, size).toInt()

internal fun formatSpeed(bytesPerSecond: Long) =
    tr(R.string.per_second, formatShortSize(bytesPerSecond))

internal fun SendState.percentLabel(): String {
    val value = percent ?: 0
    return if (sent > 0 && value == 0) tr(R.string.less_than_one_percent) else tr(R.string.percentage, value)
}

internal fun SendState.speedLabel(formatSpeed: (Long) -> String) = bytesPerSecond?.let {
    if (it == 0L) tr(R.string.transfer_paused) else formatSpeed(it)
}

internal fun SendState.progressText(showDirection: Boolean = false, formatSpeed: (Long) -> String): String {
    result?.let { return it }
    if (stage != SendStage.SENDING) return tr(stage.label)
    val label = percentLabel()
    val progress = if (showDirection) tr(R.string.sent_progress, label) else label
    val speed = speedLabel(formatSpeed) ?: return progress
    return tr(R.string.detail_pair, progress, speed)
}
