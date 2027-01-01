package com.flitkin.bridge

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue

internal enum class SendKind(@param:androidx.annotation.StringRes private val labelId: Int) {
    File(R.string.files_kind), Text(R.string.text_kind);

    val label get() = tr(labelId)
}

internal enum class DraftLoss { Text, Files, Both }

internal class SendDraft(peer: Computer? = null) {
    val recipients = mutableStateOf(listOfNotNull(peer?.pin))
    val clipboardTarget = mutableStateOf(listOfNotNull(peer?.takeIf { it.quickEligible }?.pin))
    var documents by mutableStateOf(emptyList<SendSource.Document>())
    var folderSend by mutableStateOf<FolderSend?>(null)
    var staging by mutableStateOf<TrayImport?>(null)
    var stageError by mutableStateOf<ImportResult?>(null)
    var kind by mutableStateOf(SendKind.File)
    var clipboard by mutableStateOf(peer == null || peer.quickEligible)
    var pending by mutableStateOf<String?>(null)
    var error by mutableStateOf<UiMessage?>(null)
    var input by mutableStateOf(TextFieldValue())
        private set

    val hasUnsentText get() = input.text.isNotEmpty() && pending == null
    val canSend get() = input.text.isNotBlank()

    fun switchTo(next: SendKind, copy: Boolean = clipboard) {
        val fromClipboard = kind == SendKind.Text && clipboard
        val selected = recipients.value
        val peers = Computers.all.value
        val eligible = peers.any { it.quickEligible && (selected.isEmpty() || it.pin == selected.singleOrNull()) }
        val useClipboard = copy && next == SendKind.Text && (kind == SendKind.Text ||
            selected.size <= 1 && (peers.isEmpty() || eligible))
        if (useClipboard && !fromClipboard) {
            clipboardTarget.value = if (eligible) selected else emptyList()
        } else if (fromClipboard && !useClipboard && clipboardTarget.value.isNotEmpty()) {
            recipients.value = clipboardTarget.value
        }
        if (next == SendKind.Text) clipboard = useClipboard
        kind = next
        error = null
    }

    fun resumeFiles(): Boolean {
        if (documents.isEmpty()) return false
        pending = null
        edit(TextFieldValue())
        switchTo(SendKind.File)
        return true
    }

    fun lossOnExit(consumingFiles: Boolean = false): DraftLoss? {
        val text = hasUnsentText
        val files = !consumingFiles && documents.isNotEmpty()
        return when {
            text && files -> DraftLoss.Both
            text -> DraftLoss.Text
            files -> DraftLoss.Files
            else -> null
        }
    }

    fun append(selection: TraySelection): Boolean {
        val added = selection.uris.pickedDocuments(selection.persistable) ?: return false
        val merged = documents.associateByTo(linkedMapOf()) { it.uri }
        for (file in added) {
            if (file.persistable || file.uri !in merged) merged[file.uri] = file
        }
        if (merged.size > MAX_BATCH_FILES) return false
        documents = merged.values.toList()
        stageError = null
        return true
    }

    fun edit(value: TextFieldValue) {
        if (value.text.length > MAX_INLINE_TEXT_UNITS) {
            error = msg(R.string.inline_text_limit)
            return
        }
        input = value
        error = null
    }

    fun paste(text: String?) {
        kind = SendKind.Text
        if (text != null && text.length > MAX_INLINE_TEXT_UNITS - input.text.length + input.selection.length) {
            error = msg(R.string.inline_text_limit)
            return
        }
        if (text.isNullOrBlank()) {
            error = msg(R.string.clipboard_empty)
            return
        }
        val selection = input.selection
        val updated = input.text.replaceRange(selection.min, selection.max, text)
        edit(TextFieldValue(updated, TextRange(selection.min + text.length)))
    }

    fun batch(peer: Computer): SendBatch? {
        if (kind != SendKind.Text || !canSend || pending != null || (clipboard && (peer.mobile || !peer.permanent))) return null
        val text = SendSource.Text(input.text)
        if (clipboard && input.text.length * 3L > CLIPBOARD_LIMIT && text.metadata.size > CLIPBOARD_LIMIT) {
            error = msg(R.string.use_txt)
            return null
        }
        return SendBatch(peer, listOf(text), clipboard = clipboard)
    }
}
