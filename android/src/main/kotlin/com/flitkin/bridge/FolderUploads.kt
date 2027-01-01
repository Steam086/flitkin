package com.flitkin.bridge

import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*

internal data class UploadState(
    val label: UiMessage = msg(R.string.preparing_connection),
    val fraction: Float? = null,
    val confirmed: Int = 0,
    val finished: Boolean = false,
    val fileName: String = ""
)

internal class FolderUploadTask(
    scope: CoroutineScope, target: Computer, parent: String, batch: List<FolderUpload>,
    route: String?, verify: suspend () -> Unit
) {
    val peer = target.name
    val pin = target.pin
    val id = folderId()
    private val current = MutableStateFlow(UploadState(fileName = batch.first().meta.name))
    val state = current.asStateFlow()
    val job = scope.launch(start = CoroutineStart.LAZY) {
        val app = batch.first().app
        val sources = batch.map { it.source }
        val tray = sources.filterIsInstance<TraySource>()
        val notices = launch(start = CoroutineStart.UNDISPATCHED) {
            while (isActive) {
                app.notifyUpload(this@FolderUploadTask)
                delay(1000)
            }
        }
        var failed = false
        var result = try {
            Bridge.withClientTransfer {
                try {
                    app.keepShareAccess(sources, id)
                } catch (e: RuntimeException) {
                    Diagnostics.warn(LogEvent.DOCUMENT_DENIED, e)
                    throw FolderError(msg(R.string.grant_failed))
                }
                if (tray.isNotEmpty() && !withContext(Dispatchers.IO) { TrayStore.get(app).current(tray) })
                    throw SourceChanged()
                verify()
                currentCoroutineContext().ensureActive()
                upload(target, parent, batch, route)
            }
        } catch (e: Exception) {
            failed = true
            val detail = when (e) {
                is CancellationException -> msg(R.string.stopped_verify)
                is SourceChanged -> msg(R.string.source_changed)
                is FolderError -> e.detail
                else -> msg(R.string.unconfirmed_save)
            }
            msg(R.string.confirmed_count, current.value.confirmed, batch.size, detail)
        }
        val confirmed = current.value.confirmed
        if (tray.isNotEmpty() && confirmed > 0) {
            try {
                withContext(NonCancellable) {
                    withContext(Dispatchers.IO) { TrayStore.get(app).confirmed(tray.take(confirmed).map { it.item }) }
                }
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.TRAY_CLEAN, e)
                result = msg(R.string.tray_incomplete, result)
            }
        }
        notices.cancel()
        current.update { it.copy(label = result, finished = true) }
        app.notifyUpload(this@FolderUploadTask)
        if (failed && confirmed < batch.size) {
            val row = IncompleteSend(
                id, id, target.pin, target.name, batch[confirmed].meta.name,
                confirmed, batch.size, storeSendReason(result), System.currentTimeMillis()
            )
            FolderUploads.recordIncomplete(app, id, row)
        }
    }

    fun cancel() = job.cancel()

    private suspend fun upload(target: Computer, parent: String, batch: List<FolderUpload>, route: String?): UiMessage {
        val total = batch.sumOf { it.meta.size }
        var offset = 0L
        var saved = ""
        val calls = batch.mapIndexed { index, item ->
            val before = offset
            offset += item.meta.size
            val status = msg(R.string.uploading, index + 1, batch.size, item.meta.name)
            FolderCall(target, parent, upload = item, batchId = id.takeIf { batch.size > 1 },
                treeRoute = route, listingTail = route?.let { it == "Tailscale" }) { bytes ->
                val fraction = if (total > 0) ((before + bytes).toDouble() / total).toFloat() else null
                val label = if (bytes == item.meta.size) msg(R.string.waiting_confirmation) else status
                current.update { it.copy(label = label, fraction = fraction, fileName = item.meta.name) }
            }
        }
        FolderCall.transfer(calls) { _, page ->
            saved = checkNotNull(page.saved)
            current.update { it.copy(confirmed = it.confirmed + 1) }
        }
        return if (batch.size == 1) msg(R.string.saved_as, saved) else countMessage(R.plurals.uploaded_count, batch.size)
    }
}

internal data class UploadResult(val id: String, val peer: String, val label: UiMessage)

internal object FolderUploads {
    private val completed = MutableStateFlow(emptyList<UploadResult>())
    val results = completed.asStateFlow()

    fun dismiss(id: String) = completed.update { rows -> rows.filterNot { it.id == id } }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val historyWriter = CoroutineScope(Dispatchers.IO.limitedParallelism(1) + SupervisorJob())
    private val running = MutableStateFlow(emptyList<FolderUploadTask>())
    val active = running.asStateFlow()

    internal fun recordIncomplete(app: android.content.Context, id: String, row: IncompleteSend) {
        historyWriter.launch {
            try {
                TransferHistory.get(app).updateIncomplete(id, listOf(row))
            } catch (e: Exception) {
                Diagnostics.error(LogEvent.HISTORY_WRITE, e)
            }
        }
    }

    fun start(peer: Computer, parent: String, batch: List<FolderUpload>, route: String? = null,
              verify: suspend () -> Unit = {}): FolderUploadTask {
        val task = FolderUploadTask(scope, peer, parent, batch, route, verify)
        running.update { it + task }
        task.job.invokeOnCompletion {
            val result = UploadResult(task.id, task.peer, task.state.value.label)
            completed.update { listOf(result) + it }
            running.update { it - task }
        }
        task.job.start()
        return task
    }

    fun cancel(id: String) = active.value.firstOrNull { it.id == id }?.cancel()
}
