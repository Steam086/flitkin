package com.flitkin.bridge

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first

internal typealias FolderProgress = (UiMessage, Float) -> Unit

internal fun ButtonColors.whileReading(reading: Boolean = true) = if (reading)
    copy(disabledContainerColor = containerColor, disabledContentColor = contentColor) else this

@Composable
internal fun FolderWriteControls(peer: Computer, parent: String, title: String, access: FolderAccess,
                                 busy: Boolean, loading: Boolean, error: (UiMessage) -> Unit,
                                 start: (FolderUploadTask?, suspend (FolderProgress) -> UiMessage) -> Unit) {
    val app = LocalContext.current.applicationContext
    var picking by remember { mutableStateOf(false) }
    var preparing by remember { mutableStateOf(false) }
    var files by remember { mutableStateOf(emptyList<FolderUpload>()) }
    var confirm by remember { mutableStateOf(false) }
    var draft by remember { mutableStateOf<TextFieldState?>(null) }
    val scope = rememberCoroutineScope()
    if (picking) ProtectActivity()
    val picker = rememberLauncherForActivityResult(GrantAwarePicker(ActivityResultContracts.OpenMultipleDocuments())) { selection ->
        picking = false
        val result = selection?.uris ?: return@rememberLauncherForActivityResult
        if (result.isEmpty()) {
            error(msg(R.string.selected_file_unreadable))
            return@rememberLauncherForActivityResult
        }
        scope.launch {
            preparing = true
            try {
                files = withContext(Dispatchers.IO) {
                    checkNotNull(result.distinct().pickedDocuments()).map { source ->
                        ensureActive()
                        val meta = source.review(app.contentResolver) { ensureActive() }
                        FolderUpload(app, source, meta)
                    }
                }
                confirm = true
            } catch (e: CancellationException) { throw e }
            catch (e: Exception) {
                Diagnostics.warn(LogEvent.FILE_OPEN, e)
                error(msg(R.string.selected_file_unreadable))
            }
            finally { preparing = false }
        }
    }
    var menu by remember { mutableStateOf(false) }
    val ready = !busy && !loading && !preparing && !picking
    fun upload() {
        menu = false
        if (files.isNotEmpty()) confirm = true
        else {
            picking = true
            runCatching { picker.launch(arrayOf("*/*")) }.onFailure {
                Diagnostics.warn(LogEvent.FILE_PICKER, it)
                picking = false
                error(msg(R.string.picker_failed))
            }
        }
    }
    val label = when {
        preparing -> if (showRowIcons) tr(R.string.reading_file) else tr(R.string.reading_short)
        files.isNotEmpty() && !showRowIcons -> tr(R.string.retry_upload)
        files.isNotEmpty() -> tr(R.string.retry_upload_count, files.size)
        access == FolderAccess.DROP -> tr(R.string.drop_files)
        else -> tr(R.string.upload_files)
    }
    if (access == FolderAccess.DROP) {
        Button(::upload, enabled = ready, contentPadding = if (showRowIcons) ButtonDefaults.ContentPadding
            else PaddingValues(horizontal = 12.dp, vertical = 8.dp)) { Text(label) }
    } else {
        val colors = IconButtonDefaults.iconButtonColors()
        IconButton({ menu = true }, enabled = ready, colors = if (loading && !busy)
            colors.copy(disabledContentColor = colors.contentColor) else colors) {
            when {
                preparing -> CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                files.isNotEmpty() -> Icon(painterResource(R.drawable.ic_upload), label)
                else -> Icon(painterResource(R.drawable.ic_add), tr(R.string.add), Modifier.size(22.dp))
            }
        }
        if (menu && ready) TaskListSheet(title, { menu = false }) {
            item { SheetActionRow(R.drawable.ic_upload, MaterialTheme.colorScheme.primary, label, onClick = ::upload) }
            item {
                SheetActionRow(R.drawable.ic_folder, MaterialTheme.colorScheme.primary, tr(R.string.create_folder)) {
                    menu = false
                    draft = TextFieldState()
                }
            }
        }
    }
    val target = tr(R.string.share_target, peer.name, peer.pin.take(12), title)
    draft?.let { field ->
        val name = field.text.toString()
        BridgeConfirmDialog(
            onDismiss = { draft = null },
            title = tr(R.string.create_folder),
            confirmLabel = tr(R.string.create),
            confirmEnabled = runCatching { validFileName(name.encodeToByteArray()) }.isSuccess,
            onConfirm = {
                draft = null
                start(null) { progress ->
                    progress(msg(R.string.creating_folder), 0f)
                    FolderCall(peer, parent, mkdir = name).run()
                    msg(R.string.created_folder, name)
                }
            }
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(target)
                OutlinedTextField(field, label = { Text(tr(R.string.folder_name)) },
                    lineLimits = TextFieldLineLimits.SingleLine)
            }
        }
    }
    if (confirm && files.isNotEmpty()) {
        val batch = files
        fun cancel() { files = emptyList(); confirm = false }
        BridgeConfirmDialog(
            onDismiss = ::cancel,
            title = tr(R.string.upload_here),
            confirmLabel = tr(R.string.confirm_upload),
            onConfirm = submit@{
                if (!confirm) return@submit
                confirm = false
                val upload = FolderUploads.start(peer, parent, batch)
                start(upload) { progress ->
                    val result = upload.state.first { state ->
                        progress(state.label, state.fraction ?: 0f)
                        state.finished
                    }
                    files = batch.drop(result.confirmed)
                    result.label
                }
            }
        ) {
            val total = formatSize(batch.sumOf { it.meta.size })
            val names = batch.take(3).joinToString("\n") { it.meta.name }
            Text(qty(R.plurals.upload_details, batch.size, target, names, total))
        }
    }
}

@Composable
internal fun UploadProgress(state: UploadState) {
    if (state.fraction == null) LinearProgressIndicator(Modifier.fillMaxWidth())
    else LinearProgressIndicator({ state.fraction }, Modifier.fillMaxWidth())
}

@Composable
internal fun UploadPanel() {
    val tasks by FolderUploads.active.collectAsStateWithLifecycle()
    for (task in tasks) key(task.id) {
        val state by task.state.collectAsStateWithLifecycle()
        var stop by remember { mutableStateOf(false) }
        UploadCard(task.peer, state.label, state) { stop = true }
        if (stop) BridgeConfirmDialog({ stop = false }, tr(R.string.stop_upload_title), tr(R.string.stop_transfer),
            { stop = false; task.cancel() }, dismissLabel = tr(R.string.continue_transfer), destructive = true) {
            Text(tr(R.string.resume_notice))
        }
    }
    val results by FolderUploads.results.collectAsStateWithLifecycle()
    for (result in results) key(result.id) {
        UploadCard(result.peer, result.label, null) { FolderUploads.dismiss(result.id) }
    }
}

@Composable
private fun UploadCard(peer: String, label: UiMessage, progress: UploadState?, action: () -> Unit) {
    Surface(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp),
        color = MaterialTheme.colorScheme.surfaceContainer, shape = MaterialTheme.shapes.medium) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    Text(tr(R.string.detail_pair, tr(R.string.upload_files), peer),
                        style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text(label.render(), style = MaterialTheme.typography.bodySmall)
                }
                TextButton(action) { Text(tr(if (progress == null) R.string.done else R.string.stop_upload)) }
            }
            if (progress != null) UploadProgress(progress)
        }
    }
}
