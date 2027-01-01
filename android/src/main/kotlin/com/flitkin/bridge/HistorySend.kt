package com.flitkin.bridge

import android.content.ContentResolver
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import java.util.Base64
import kotlinx.coroutines.*

internal val LocalHistorySend = staticCompositionLocalOf<((HistoryBatch) -> Unit)?> { null }

internal suspend fun TransferRecord.forwardDocument(resolver: ContentResolver): SendSource.Document = withContext(Dispatchers.IO) {
    if (sent) throw SourceChanged()
    val file = receivedFile
    val document = file.location.pickedDocument(digest = digest?.let { Base64.getDecoder().decode(it) }) ?: throw SourceChanged()
    if (file.availableType(resolver, size) == null) throw SourceChanged()
    val expected = FileMetadata(name, size).normalized()
    if (document.review(resolver) { ensureActive() } != expected) throw SourceChanged()
    document
}

@Composable
internal fun rememberHistorySend(open: (SendDraft) -> Unit): (HistoryBatch) -> Unit {
    val app = LocalContext.current.applicationContext
    val openDraft by rememberUpdatedState(open)
    var request by remember { mutableStateOf<HistoryBatch?>(null) }
    request?.let { batch ->
        var error by remember(batch) { mutableStateOf<UiMessage?>(null) }
        var current by remember(batch) { mutableStateOf<String?>(null) }
        LaunchedEffect(batch) {
            if (batch.count !in 1..MAX_BATCH_FILES) {
                error = msg(R.string.choose_files_limit, MAX_BATCH_FILES)
                return@LaunchedEffect
            }
            try {
                val rows = withContext(Dispatchers.IO) { TransferHistory.get(app).receivedRows(batch) }
                if (rows.size != batch.count) {
                    error = msg(R.string.history_received_only)
                    return@LaunchedEffect
                }
                if (rows.distinctBy { it.uri }.size != rows.size) {
                    error = msg(R.string.history_duplicate)
                    return@LaunchedEffect
                }
                val files = rows.map { file ->
                    current = file.name
                    file.forwardDocument(app.contentResolver)
                }
                if (request === batch) {
                    request = null
                    openDraft(SendDraft().apply { documents = files })
                }
            } catch (e: CancellationException) { throw e }
            catch (e: Exception) {
                Diagnostics.warn(if (current == null) LogEvent.HISTORY_READ else LogEvent.FILE_OPEN, e)
                error = msg(if (current == null) R.string.history_failed else R.string.history_unavailable)
            }
        }
        AlertDialog(onDismissRequest = { request = null }, title = { Text(tr(R.string.history_send_to)) }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                current?.let { HistoryFileName(it) }
                Text(error?.render() ?: qty(R.plurals.reading_metadata, batch.count))
                if (error == null) LinearProgressIndicator(Modifier.fillMaxWidth())
            }
        }, confirmButton = {
            TextButton(onClick = { request = null }) { Text(tr(if (error == null) R.string.cancel else R.string.close)) }
        })
    }
    return remember {
        { batch ->
            if (request == null) {
                if (batch.range == null && batch.rows.singleOrNull()?.sent == true) openDraft(SendDraft())
                else request = batch
            }
        }
    }
}
