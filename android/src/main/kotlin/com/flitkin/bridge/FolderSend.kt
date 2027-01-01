package com.flitkin.bridge

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.*

internal class FolderSend(
    val peer: Computer, val files: List<SendSource>, val reviewed: List<FileMetadata>,
    val retire: (Int) -> Unit = {}
) {
    var transfer by mutableStateOf<FolderUploadTask?>(null)
    var destination = ""

    init {
        require(peer.permanent && files.size in 1..MAX_BATCH_FILES && files.size == reviewed.size)
        require(files.none { it is TraySource } || files.all { it is TraySource })
    }
}

@Composable
internal fun FolderSendDialog(
    send: FolderSend,
    read: suspend (String, Int, Boolean?) -> FolderPage = { id, offset, tail ->
        FolderCall(send.peer, id, offset, listingTail = tail).run()
    },
    finish: (Int) -> Unit
) {
    val peer = send.peer
    val app = LocalContext.current.applicationContext
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var route by remember { mutableStateOf<String?>(null) }
    var path by remember { mutableStateOf(emptyList<FolderItem>()) }
    var offset by remember(path) { mutableIntStateOf(0) }
    var revision by remember { mutableIntStateOf(0) }
    var page by remember(path, offset, revision) { mutableStateOf<FolderPage?>(null) }
    var error by remember(path, offset, revision) { mutableStateOf<UiMessage?>(null) }
    val transfer = send.transfer
    val state = transfer?.state?.collectAsState()?.value
    val busy = state != null && !state.finished
    val confirmed = state?.confirmed ?: 0
    var stop by remember(busy) { mutableStateOf(false) }
    val selectedPath = path
    val root = selectedPath.firstOrNull()
    val drop = root?.access == FolderAccess.DROP
    val tail = route?.let { it == "Tailscale" }
    val directory = path.joinToString(" / ") { it.name }
    val device = tr(R.string.fingerprint_suffix, peer.name, peer.pin.takeLast(8))
    fun close() {
        transfer?.let { FolderUploads.dismiss(it.id) }
        finish(confirmed)
    }
    fun back() {
        when {
            busy -> stop = true
            state != null || path.isEmpty() -> close()
            else -> path = path.dropLast(1)
        }
    }
    ProtectActivity()
    LaunchedEffect(path, offset, revision, transfer, lifecycle) {
        if (transfer != null) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            page = null
            error = null
            try {
                val loaded = when {
                    root == null -> read("", offset, null)
                    drop -> FolderPage(checkNotNull(route))
                    else -> read(path.last().id, offset, tail)
                }
                ensureActive()
                if (root != null && loaded.route != route) throw FolderError(msg(R.string.refresh_share_route))
                route = loaded.route
                page = loaded
            } catch (e: Exception) {
                ensureActive()
                error = (e as? FolderError)?.detail ?: msg(R.string.shared_read_failed)
            }
        }
    }
    fun upload() {
        if (root == null || !root.access.writable || selectedPath != path || send.transfer != null || page == null) return
        val selectedRoute = checkNotNull(route)
        val batch = send.files.mapIndexed { index, source -> FolderUpload(app, source, send.reviewed[index]) }
        send.destination = directory
        val task = FolderUploads.start(peer, selectedPath.last().id, batch, selectedRoute) {
            val fresh = read("", 0, tail)
            if (fresh.route != selectedRoute || fresh.items.singleOrNull { it.id == root.id } != root)
                throw FolderError(msg(R.string.refresh_share_route))
        }
        send.transfer = task
        task.job.invokeOnCompletion {
            val count = task.state.value.confirmed
            if (count > 0) send.retire(count)
        }
    }
    SendWindow(::back) {
        CompositionLocalProvider(LocalFolderPalette provides peer.folderPalette) {
            Column(Modifier.fillMaxSize().padding(horizontal = 16.dp)) {
                val navigating = state == null
                TaskSheetHeader(tr(R.string.send_to_folder), { if (busy) stop = true else close() },
                    onBack = if (navigating && root != null) ::back else null)
                val loaded = page
                val folders = loaded?.items.orEmpty().filter { it.directory && (root != null || it.access.writable) }
                key(path, offset) {
                    LazyColumn(Modifier.weight(1f), contentPadding = PaddingValues(vertical = 8.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        item {
                            Text(device, style = MaterialTheme.typography.titleMedium)
                            if (!navigating) Text(send.destination)
                            Text(tr(R.string.detail_pair, qty(R.plurals.files_count, send.files.size),
                                formatSize(send.reviewed.sumOf { it.size })), style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant)
                            Text(send.reviewed.joinToString(limit = 3) { it.name }, maxLines = 2,
                                overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodySmall)
                        }
                        if (!navigating) {
                            item {
                                Text(state.label.render())
                                if (busy) UploadProgress(state)
                            }
                        } else if (error != null) item {
                            BridgeSheetNotice(checkNotNull(error).render(), error = true)
                            TextButton({ revision++ }) { Text(tr(R.string.retry)) }
                        } else if (loaded == null) item { FolderReadProgress(Modifier.padding(top = 8.dp)) }
                        else if (drop) item { BridgeSheetNotice(tr(R.string.drop_only_notice)) }
                        else {
                            if (folders.isEmpty()) item {
                                BridgeSheetNotice(tr(if (root == null) R.string.no_writable_folders else R.string.no_subfolders))
                                if (root == null) TextButton({ revision++ }) { Text(tr(R.string.refresh)) }
                            }
                            items(folders, key = { it.id }) { item ->
                                DirectoryRow(item.name, item.access.takeIf { root == null }) { path = path + item }
                            }
                            if (offset > 0 || loaded.more) item {
                                FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                                    TextButton({ offset -= FOLDER_PAGE_SIZE }, enabled = offset > 0) { Text(tr(R.string.previous_page)) }
                                    TextButton({ offset += FOLDER_PAGE_SIZE }, enabled = loaded.more) { Text(tr(R.string.next_page)) }
                                }
                            }
                        }
                    }
                }
                if (root != null || !navigating) SendActionFooter(false, horizontalPadding = 0.dp) {
                    if (navigating) Text(directory, maxLines = 2,
                        overflow = TextOverflow.MiddleEllipsis, style = MaterialTheme.typography.labelLarge)
                    Button({ if (navigating) upload() else back() }, enabled = !navigating || loaded != null,
                        colors = ButtonDefaults.buttonColors().whileReading(navigating && loaded == null && error == null),
                        modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                        Text(tr(when {
                            busy -> R.string.stop_upload
                            !navigating -> R.string.done
                            drop -> R.string.drop_files
                            else -> R.string.send_folder_here
                        }))
                    }
                }
            }
        }
        if (stop) BridgeConfirmDialog({ stop = false }, tr(R.string.stop_upload_title), tr(R.string.stop_transfer),
            { stop = false; transfer?.cancel() }, dismissLabel = tr(R.string.continue_transfer), destructive = true) {
            Text(tr(R.string.resume_notice))
        }
    }
}
