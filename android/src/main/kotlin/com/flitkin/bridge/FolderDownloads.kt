package com.flitkin.bridge

import android.content.Context
import android.os.SystemClock
import java.util.UUID
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.flow.updateAndGet
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

internal enum class DownloadStage { QUEUED, CONNECTING, CHECKING, RECEIVING, SAVING, STOPPING, FINISHED }

internal data class DownloadState(
    val id: String, val peer: String, val item: FolderItem, val count: Int, val total: Long,
    val stage: DownloadStage = DownloadStage.QUEUED, val saved: Int = 0, val savedBytes: Long = 0,
    val progress: Long = 0, val offset: Long = 0, val speed: Long? = null,
    val latest: TransferRecord? = null, val result: UiMessage? = null, val checkpoint: ResumeCheckpoint? = null,
    val pin: String = ""
) {
    val finished get() = stage == DownloadStage.FINISHED
    val done get() = (savedBytes + progress).coerceAtMost(total)
    val percent get() = scaledBytes(done, 100, total).toInt()
    val title get() = when {
        !finished -> tr(R.string.downloading, minOf(saved + 1, count), count, item.name)
        saved < count -> item.name
        else -> latest?.name ?: item.name
    }
    val status: String get() {
        result?.let { return it.render() }
        val part = tr(R.string.byte_progress, formatShortSize(done), formatShortSize(total))
        val label = when (stage) {
            DownloadStage.QUEUED -> tr(R.string.download_queued)
            DownloadStage.CONNECTING -> tr(R.string.connecting)
            DownloadStage.CHECKING -> tr(R.string.checking_resume, formatSize(offset))
            DownloadStage.RECEIVING -> tr(R.string.percentage, percent)
            DownloadStage.SAVING -> tr(R.string.verifying)
            DownloadStage.STOPPING -> tr(R.string.stopping)
            DownloadStage.FINISHED -> return ""
        }
        var text = tr(R.string.detail_pair, label, part)
        if (stage == DownloadStage.RECEIVING) {
            if (speed != null) text = tr(R.string.detail_pair, text, formatSpeed(speed))
            if (offset > 0) text = tr(R.string.detail_pair, text, tr(R.string.resumed_at, formatSize(offset)))
        }
        return text
    }
}

internal class FolderDownload(
    val peer: Computer, val parent: String, private val order: FolderOrder,
    private val selection: DownloadSelection, private val resume: Boolean, val gallery: Boolean,
    private val source: DownloadSource = DownloadSource(peer.pin, parent, "")
) {
    val files = selection.files
    val id = UUID.randomUUID().toString()
    val initial = DownloadState(id, peer.name, files.first(), files.size, files.sumOf { it.size }, pin = peer.pin)
    private val identities = files.mapTo(mutableSetOf()) { it.copy(id = "") }

    fun overlaps(other: FolderDownload) = source == other.source &&
        gallery == other.gallery && identities.any { it in other.identities }

    fun retained(app: Context, item: FolderItem): Long = if (!resume) 0 else
        FolderParts.retainedBytes(app, peer.pin, item.modified.toString(), FileMetadata(item.name, item.size))

    suspend fun run(update: ((DownloadState) -> DownloadState) -> Unit) {
        update { it.copy(stage = DownloadStage.CONNECTING) }
        selection.transfer({ start ->
            FolderCall(peer, parent, start, sorted = SortedQuery(order, selection.token),
                listingTail = selection.route == "Tailscale").run()
        }) { entries ->
            val calls = entries.map { (_, file) ->
                var measured = 0L
                var baseline = 0L
                var speed: Long? = null
                FolderCall(peer, file = file, batchId = id.takeIf { files.size > 1 },
                    resume = resume, gallery = gallery, downloadKey = source.key(file),
                    listingTail = selection.route == "Tailscale", offsetSent = { offset ->
                        measured = SystemClock.elapsedRealtime()
                        baseline = offset
                        update { it.copy(item = file, offset = offset, progress = offset, speed = null,
                            stage = if (offset > 0) DownloadStage.CHECKING else DownloadStage.RECEIVING) }
                    }, onDownloaded = { record ->
                        update { it.copy(saved = it.saved + 1, savedBytes = it.savedBytes + record.size, latest = record,
                            progress = 0, speed = null, offset = 0, stage = DownloadStage.SAVING) }
                    }) { bytes ->
                    val now = SystemClock.elapsedRealtime()
                    if (bytes == 0L) {
                        measured = now
                        baseline = 0L
                        update { it.copy(item = file, stage = DownloadStage.CONNECTING, offset = 0, progress = 0, speed = null) }
                    } else {
                        if (bytes > baseline && now - measured >= 600) {
                            speed = scaledBytes(bytes - baseline, 1000, now - measured).takeIf { it > 0 }
                            baseline = bytes
                            measured = now
                        }
                        update { state ->
                            if (bytes <= state.offset && bytes < file.size) state
                            else state.copy(item = file, progress = bytes, speed = speed,
                                stage = if (bytes == file.size) DownloadStage.SAVING else DownloadStage.RECEIVING)
                        }
                    }
                }
            }
            FolderCall.transfer(calls) { _, _ -> }
        }
    }
}

internal object FolderDownloads {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private val queue = Mutex()
    private val jobs = java.util.concurrent.ConcurrentHashMap<FolderDownload, Job>()
    private val current = MutableStateFlow(emptyList<DownloadState>())
    val tasks = current.asStateFlow()

    @androidx.annotation.MainThread
    fun submit(context: Context, request: FolderDownload): Boolean {
        if (!Bridge.state.value.enabled || jobs.keys.any { request.overlaps(it) }) return false
        Outbox.hideFinished()
        val app = context.applicationContext
        val id = request.id
        current.update { it.filterNot(DownloadState::finished) + request.initial + it.filter(DownloadState::finished) }
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            try {
                Bridge.withClientTransfer {
                    jobs[request] = currentCoroutineContext().job
                    queue.withLock { withContext(Dispatchers.IO) { execute(app, request) } }
                }
            } catch (_: CancellationException) {
                if (current.value.any { it.id == id && !it.finished }) finish(id, msg(R.string.cancelled))
            } finally {
                jobs.remove(request)
            }
        }
        return true
    }

    private fun change(id: String, edit: (DownloadState) -> DownloadState) {
        current.update { states -> states.map { if (it.id == id && !it.finished) edit(it) else it } }
    }

    private suspend fun execute(app: Context, request: FolderDownload) {
        val id = request.id
        var failure: Exception? = null
        var notified: Long? = null
        try {
            request.run { edit ->
                change(id) { row ->
                    val next = edit(row)
                    if (row.stage == DownloadStage.STOPPING) next.copy(stage = row.stage) else next
                }
                val now = SystemClock.elapsedRealtime()
                if (notified?.let { now - it >= 750 } != false) {
                    notified = now
                    current.value.firstOrNull { it.id == id && !it.finished }?.let { app.notifyDownload(it) }
                }
            }
        } catch (e: Exception) {
            failure = e
            if (e !is CancellationException) Diagnostics.warn(LogEvent.SHARE_LOAD, e)
        } finally {
            val state = current.value.first { it.id == id }
            val complete = state.saved == state.count
            val item = request.files.getOrNull(state.saved) ?: state.item
            val retained = if (complete) 0L else request.retained(app, item)
            val stopped = failure is CancellationException || !currentCoroutineContext().isActive
            val result = if (complete) {
                countMessage(if (request.gallery) R.plurals.gallery_saved else R.plurals.saved_files, state.saved)
            } else {
                val reason = when {
                    stopped -> countMessage(R.plurals.stopped_saved, state.saved)
                    failure is DirectoryUnavailable -> msg(R.string.index_refresh)
                    failure is DownloadSpace -> msg(R.string.storage_low)
                    failure is SafInboxError || failure is SecurityException -> msg(receiveProblem(failure))
                    failure is FolderError -> failure.detail
                    else -> msg(R.string.interrupted_verify)
                }
                val summary = if (stopped) reason else
                    msg(R.string.saved_summary, state.saved, state.count, reason)
                val point = if (retained > 0) msg(R.string.resume_retained, formatSize(retained))
                    else msg(R.string.restart_file)
                msg(R.string.detail_pair, summary, point)
            }
            app.notifyDownload(finish(id, result, (failure as? DownloadSpace)?.checkpoint, item, retained))
        }
    }

    private fun finish(id: String, result: UiMessage, checkpoint: ResumeCheckpoint? = null,
                       item: FolderItem? = null, retained: Long = 0): DownloadState {
        return current.updateAndGet { states ->
            val task = states.first { it.id == id }
            val row = task.copy(stage = DownloadStage.FINISHED, result = result, checkpoint = checkpoint,
                item = item ?: task.item, progress = retained)
            states.filterNot { it.id == id || it.finished } + row + states.filter { it.finished }.take(7)
        }.first { it.id == id }
    }

    @androidx.annotation.MainThread
    fun stop(id: String) {
        val job = jobs.entries.firstOrNull { it.key.id == id }?.value ?: return
        change(id) { it.copy(stage = DownloadStage.STOPPING) }
        job.cancel()
    }

    fun dismiss(id: String) {
        current.update { states -> states.filterNot { it.id == id && it.finished } }
    }

    fun reviewed(id: String, @androidx.annotation.StringRes result: Int) {
        current.update { states -> states.map {
            if (it.id == id && it.finished) it.copy(checkpoint = null, result = msg(result)) else it
        } }
    }
}
