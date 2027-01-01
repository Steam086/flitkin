package com.flitkin.bridge

import android.widget.Toast
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.*

@Composable
internal fun rememberGalleryExport(onSuccess: () -> Unit = {}): (HistoryBatch) -> Unit {
    val context = LocalContext.current
    var request by remember { mutableStateOf<HistoryBatch?>(null) }
    request?.let { batch ->
        var files by remember(batch) { mutableStateOf<List<TransferRecord>?>(null) }
        var confirmed by remember(batch) { mutableStateOf(batch.count == 1) }
        var completed by remember(batch) { mutableIntStateOf(0) }
        var saved by remember(batch) { mutableIntStateOf(0) }
        fun finish(message: String) {
            request = null
            Toast.makeText(context, message, Toast.LENGTH_LONG).show()
        }
        LaunchedEffect(batch) {
            try {
                val rows = withContext(Dispatchers.IO) { TransferHistory.get(context).galleryRows(batch) }
                if (rows.isEmpty()) finish(tr(R.string.gallery_empty)) else files = rows
            } catch (e: CancellationException) { throw e }
            catch (e: Exception) {
                Diagnostics.warn(LogEvent.HISTORY_READ, e)
                finish(tr(R.string.history_failed))
            }
        }
        val rows = files
        if (rows != null && !confirmed) {
            BridgeConfirmDialog(onDismiss = { request = null }, title = tr(R.string.save_gallery),
                confirmLabel = tr(R.string.save), onConfirm = { confirmed = true }) {
                Text(tr(R.string.gallery_copy, rows.size, formatSize(rows.sumOf { it.size })))
            }
        } else {
            LaunchedEffect(rows) {
                if (rows == null) return@LaunchedEffect
                for (file in rows) {
                    ensureActive()
                    try {
                        withContext(Dispatchers.IO) { Inbox.copyToGallery(context.contentResolver, file) }
                        saved++
                    } catch (e: CancellationException) { throw e }
                    catch (e: Exception) { Diagnostics.warn(LogEvent.FILE_OPEN, e) }
                    completed++
                }
                if (saved == rows.size) {
                    onSuccess()
                    finish(qty(R.plurals.gallery_saved, saved))
                } else finish(tr(R.string.gallery_failed, saved, rows.size))
            }
            AlertDialog(onDismissRequest = {}, title = { Text(tr(R.string.save_gallery)) },
                text = {
                    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                        rows?.getOrNull(completed)?.let {
                            Text(tr(R.string.gallery_saving, completed + 1, rows.size, it.name),
                                maxLines = 2, overflow = TextOverflow.MiddleEllipsis)
                        }
                        LinearProgressIndicator(Modifier.fillMaxWidth())
                    }
                }, confirmButton = {
                    TextButton({ finish(qty(R.plurals.gallery_saved, saved)) }) { Text(tr(R.string.cancel)) }
                })
        }
    }
    return { if (request == null) request = it }
}
