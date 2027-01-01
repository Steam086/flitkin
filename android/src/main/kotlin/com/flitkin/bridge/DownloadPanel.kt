package com.flitkin.bridge

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.launch

@Composable
internal fun DownloadPanel() {
    val tasks by FolderDownloads.tasks.collectAsStateWithLifecycle()
    val task = tasks.firstOrNull() ?: return
    var expanded by remember { mutableStateOf(false) }
    var stopping by remember { mutableStateOf<String?>(null) }
    var reviewing by remember { mutableStateOf<String?>(null) }
    var batch by remember { mutableStateOf<TransferRecord?>(null) }
    var location by remember { mutableStateOf<TransferRecord?>(null) }
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val picker = rememberFileAppPicker()
    val colors = MaterialTheme.colorScheme

    @Composable fun row(item: DownloadState, compact: Boolean) {
        Column(Modifier.fillMaxWidth().padding(horizontal = if (compact) 12.dp else 0.dp, vertical = 6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f).then(if (compact) Modifier.clickable { expanded = true } else Modifier)
                    .heightIn(min = 48.dp).padding(end = 6.dp), verticalArrangement = Arrangement.Center) {
                    Text(tr(R.string.detail_pair, item.peer, item.title), style = MaterialTheme.typography.titleSmall,
                        maxLines = if (compact) 1 else 3, overflow = TextOverflow.Ellipsis)
                    Text(item.status, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant,
                        maxLines = if (compact) 2 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis)
                }
                if (item.finished) {
                    IconButton({ FolderDownloads.dismiss(item.id) }) {
                        Icon(painterResource(R.drawable.ic_close), tr(R.string.close))
                    }
                } else TextButton({ stopping = item.id }, enabled = item.stage != DownloadStage.STOPPING) {
                    Text(tr(R.string.stop_download))
                }
            }
            if (!item.finished) LinearProgressIndicator(progress = {
                item.done.toFloat() / item.total.coerceAtLeast(1)
            }, modifier = Modifier.fillMaxWidth())
            FlowRow(verticalArrangement = Arrangement.Center) {
                if (compact && (tasks.size > 1 || item.finished)) {
                    TextButton({ expanded = true }) { Text(tr(R.string.download_queue, tasks.size)) }
                }
                item.checkpoint?.let { part ->
                    TextButton({ reviewing = item.id }) { Text(tr(R.string.review_checkpoint, formatSize(part.bytes))) }
                }
                if (item.finished) item.latest?.let { file ->
                    if (item.saved == item.count) {
                        TextButton({ location = file }) { Text(tr(R.string.view_location)) }
                    }
                    TextButton({
                        if (item.count > 1) batch = file
                        else scope.launch { file.receivedFile.openIfAvailable(context, picker) }
                    }) { Text(tr(if (item.count > 1) R.string.view_batch else R.string.open_file)) }
                }
            }
        }
    }
    Surface(color = colors.surfaceContainer, shape = MaterialTheme.shapes.medium,
        modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp)) {
        row(task, true)
    }
    if (expanded) TaskListSheet(tr(R.string.download_queue, tasks.size), { expanded = false }) {
        items(tasks, key = { it.id }) { item ->
            row(item, false)
            HorizontalDivider()
        }
    }
    tasks.firstOrNull { it.id == stopping && !it.finished }?.let { target ->
        BridgeConfirmDialog(
            onDismiss = { stopping = null }, title = tr(R.string.stop_download_title),
            confirmLabel = tr(R.string.stop_transfer), dismissLabel = tr(R.string.continue_transfer),
            onConfirm = { stopping = null; FolderDownloads.stop(target.id) }, destructive = true
        ) {
            Text(tr(R.string.detail_pair, target.peer, target.item.name))
            if (target.stage != DownloadStage.QUEUED) Text(tr(R.string.resume_notice))
        }
    }
    tasks.firstOrNull { it.id == reviewing }?.let { target ->
        target.checkpoint?.let { part ->
            CheckpointDialog(part, inbox = false, dismiss = { reviewing = null }) {
                reviewing = null
                FolderDownloads.reviewed(target.id, it)
            }
        }
    }
    location?.let { ReceiptLocation(it) { location = null } }
    batch?.let { ReceivedBatch(it) { batch = null } }
}
