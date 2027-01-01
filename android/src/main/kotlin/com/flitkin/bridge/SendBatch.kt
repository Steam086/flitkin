package com.flitkin.bridge

import java.util.UUID
import kotlinx.coroutines.CompletableDeferred

internal class SendBatch(
    val computer: Computer, val files: List<SendSource>, val id: String = UUID.randomUUID().toString(),
    val clipboard: Boolean = false, val reviewed: List<FileMetadata>? = null, val quick: Boolean = false,
    val instantResult: CompletableDeferred<UiMessage?>? = null
) {
    val picture = clipboard && files.singleOrNull() is SendSource.Document

    init {
        require(files.isNotEmpty())
        require(reviewed == null || reviewed.size == files.size)
        require(instantResult == null || quick && clipboard && !picture)
        require(!clipboard || (!computer.mobile && computer.permanent &&
            (files.singleOrNull() is SendSource.Text || picture && reviewed?.singleOrNull()?.canCopyImage == true)))
    }

    private val wireId = UUID.randomUUID()
    private var metadata: List<FileMetadata>? = null

    fun manifest(current: FileMetadata, read: (SendSource) -> FileMetadata?): Manifest? {
        if (total == 1) {
            if (reviewed != null && reviewed.single().normalized() != current.normalized()) throw SourceChanged()
            return null
        }
        require(total <= MAX_BATCH_FILES)
        val items = metadata ?: files.mapIndexed { i, source ->
            (reviewed?.get(i) ?: if (i == index) current else checkNotNull(read(source))).normalized()
        }.also { metadata = it }
        if (items[index] != current.normalized()) throw SourceChanged()
        return Manifest(wireId, total, index, items)
    }

    var diagnostic: DiagnosticTask? = null
    var clipboardLanFallback = false
    var confirmedBytes = 0L
    var recovery: ReceiptRecovery? = null
    var historyIncomplete = false
    var trayIncomplete = false
    var index = 0
        private set
    val file get() = files[index]
    val total get() = files.size

    fun <T> channel(waiting: Map<T, String>) = waiting.entries.lastOrNull { it.value == computer.pin }?.key

    fun advance(failed: Boolean, cancelled: Boolean): Boolean {
        if (failed || cancelled || index + 1 >= total) return false
        index++
        return true
    }

    fun summary(result: UiMessage, failed: Boolean, previouslyConfirmed: Int = 0): UiMessage {
        val count = previouslyConfirmed + total
        val confirmed = previouslyConfirmed + index + if (failed) 0 else 1
        val status = when {
            count == 1 -> result
            failed -> msg(R.string.confirmed_count, confirmed, count, result)
            confirmed < count -> msg(R.string.stopped_count, confirmed, count)
            else -> countMessage(R.plurals.delivery_count, count, msg(if (computer.mobile) R.string.recipient else R.string.computer))
        }
        val message = if (historyIncomplete) msg(R.string.history_incomplete, status) else status
        return if (trayIncomplete) msg(R.string.tray_incomplete, message) else message
    }
}
