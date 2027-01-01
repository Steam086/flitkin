package com.flitkin.bridge

import android.content.Context
import android.os.SystemClock
import java.io.EOFException
import java.net.SocketException
import java.net.SocketTimeoutException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

internal data class InboxNotice(
    val id: Long, val peer: String, val name: String, val total: Long, val count: Int,
    val done: Long = 0, val saved: Int = 0, val speed: Long? = null,
    val samples: List<TransferRecord> = emptyList(), @param:androidx.annotation.StringRes val problemId: Int? = null,
    val finished: Boolean = false, val checkpoint: ResumeCheckpoint? = null,
    val notificationTag: String = java.util.UUID.randomUUID().toString(),
    val pin: String = "", val startedAt: Long = 0L
) {
    val problem get() = problemId?.let { tr(it) }
    val title get() = when {
        !finished -> tr(R.string.receiving_index, minOf(count, saved + 1), count)
        problem != null -> tr(R.string.interrupted_count, saved, count)
        else -> qty(R.plurals.received_count, saved)
    }
}

internal val inboxFeedback = InboxFeedback()

internal class InboxFeedback {
    private val active = linkedMapOf<Long, InboxNotice>()
    private val completed = ArrayDeque<InboxNotice>()
    private val current = MutableStateFlow<InboxNotice?>(null)
    val notice = current.asStateFlow()
    private val activeList = MutableStateFlow<List<InboxNotice>>(emptyList())
    val activeNotices = activeList.asStateFlow()
    private val pending = MutableStateFlow(false)
    val unread = pending.asStateFlow()
    private var next = 0L
    private var hidden: Long? = null
    private var lastHaptic: Long? = null
    @Volatile var foreground = false

    @Synchronized fun nextId() = ++next

    private fun refresh() {
        activeList.value = active.values.toList()
        current.value = completed.firstOrNull() ?: active.values.firstOrNull { it.id != hidden }
    }

    @Synchronized fun progress(n: InboxNotice) {
        active[n.id] = n
        refresh()
    }

    @Synchronized fun pause(id: Long) {
        active.remove(id)
        refresh()
    }

    @Synchronized fun finish(n: InboxNotice): Boolean {
        active.remove(n.id)
        if (n.saved > 0) pending.value = true
        val show = foreground
        if (show || n.checkpoint != null) {
            if (completed.size == 8) completed.removeFirst()
            completed.addLast(n)
        }
        refresh()
        return show
    }

    @Synchronized fun checkpointResult(n: InboxNotice, @androidx.annotation.StringRes message: Int) {
        val index = completed.indexOf(n)
        if (index < 0) return
        completed[index] = n.copy(checkpoint = null, problemId = message)
        refresh()
    }

    @Synchronized fun dismiss(n: InboxNotice, opened: Boolean = false) {
        if (n.finished) completed.remove(n) else hidden = n.id
        if (opened && completed.isEmpty()) pending.value = false
        refresh()
    }

    @Synchronized fun hapticOnce(n: InboxNotice): Boolean {
        if (!n.finished || n.problem != null || n.id == lastHaptic || !foreground) return false
        lastHaptic = n.id
        return true
    }

    fun read() { pending.value = false }
}

internal @androidx.annotation.StringRes fun receiveProblem(error: Exception): Int = when {
    error is SafInboxError && error.publishing -> R.string.inbox_publish_unknown
    error is SecurityException || error is SafInboxError -> R.string.check_destination
    error is SocketException || error is SocketTimeoutException || error is EOFException -> R.string.resend_connection
    error is DownloadSpace || error.message?.contains("storage", true) == true || error.message?.contains("ENOSPC") == true -> R.string.storage_low
    error.message?.contains("digest", true) == true || error.message == "Readback failed" -> R.string.resend_verify
    else -> R.string.check_receive
}

internal class InboxProgress(private val peer: String, private val feed: InboxFeedback = inboxFeedback,
                             private val app: Context? = null, private val pin: String = "",
                             private val clock: () -> Long = SystemClock::elapsedRealtime) {
    private var state: InboxNotice? = null
    private var bytes = 0L
    private var last = 0L
    private var measured = 0L
    private var baseline = 0L
    private val samples = mutableListOf<TransferRecord>()

    private var notifiedAt: Long? = null

    private fun update(notice: InboxNotice) {
        feed.progress(notice)
        if (app == null || feed.foreground || notifiedAt?.let { last - it < 750 } == true) return
        notifiedAt = last
        try {
            app.notifyReceiving(notice)
        } catch (e: RuntimeException) {
            Diagnostics.warn(LogEvent.NOTIFICATION, e)
        }
    }

    fun begin(batch: Manifest) {
        val name = batch.files[batch.index].name
        if (state == null) {
            bytes = batch.files.take(batch.index).sumOf { it.size }
            last = clock()
            measured = last
            baseline = bytes
            state = InboxNotice(feed.nextId(), peer, name, batch.files.sumOf { it.size }, batch.count,
                done = bytes, saved = batch.index, pin = pin, startedAt = last)
            update(checkNotNull(state))
        } else state = checkNotNull(state).copy(name = name)
    }

    fun progress(fileBytes: Long) {
        val now = clock()
        if (now - last < 200) return
        last = now
        val n = state ?: return
        val done = bytes + fileBytes
        var speed = n.speed
        if (now - measured >= 800) {
            speed = ((done - baseline).toDouble() * 1000 / (now - measured)).toLong()
            baseline = done
            measured = now
        }
        state = n.copy(done = done, speed = speed).also(::update)
    }

    fun saved(file: TransferRecord) {
        val n = state ?: return
        bytes += file.size
        if (samples.size < 3) samples.add(file)
        state = n.copy(saved = n.saved + 1, done = bytes)
    }

    fun finish(error: Exception?): InboxNotice? {
        val n = state ?: return null
        state = null
        if (n.saved < n.count && error == null) {
            feed.pause(n.id)
            app?.clearReceiving(n)
            return null
        }
        val problem = if (n.saved == n.count) null else error?.let(::receiveProblem)
        return n.copy(done = bytes, finished = true, samples = samples.toList(), problemId = problem,
            checkpoint = (error as? DownloadSpace)?.checkpoint)
    }
}
