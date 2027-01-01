package com.flitkin.bridge

import android.content.Context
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
import java.time.Instant
import java.time.ZoneId
import kotlinx.coroutines.*

internal suspend fun Context.readableRetry(row: IncompleteSend): Boolean = withContext(Dispatchers.IO) {
    val sources = Outbox.retrySources(row) ?: return@withContext false
    try {
        sources.all { file ->
            ensureActive()
            val metadata = file.checkedMetadata(contentResolver)
            file.openVerified(contentResolver, metadata) { ensureActive() }.use { true }
        }
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        false
    }
}

@Composable
internal fun IncompleteSends(rows: List<IncompleteSend>, onStarted: () -> Unit) {
    val heading = tr(R.string.incomplete_sends, rows.size)
    var expanded by remember { mutableStateOf(false) }
    TextButton(onClick = { expanded = true }, modifier = Modifier.padding(horizontal = rowInset)) {
        Text(heading)
    }
    if (!expanded) return
    val active by Outbox.state.collectAsStateWithLifecycle()
    var retry by remember { mutableStateOf<IncompleteSend?>(null) }
    var removing by remember { mutableStateOf<IncompleteSend?>(null) }
    var clearingAll by remember { mutableStateOf(false) }
    var checking by remember { mutableStateOf(false) }
    val busy = active?.activeBatchId != null || checking
    TaskListSheet(heading, { expanded = false }) {
        if (rows.size > 1) item(key = "clear_all") {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                TextButton(
                    onClick = { clearingAll = true },
                    enabled = !busy,
                    colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.error)
                ) { Text(tr(R.string.clear_incomplete)) }
            }
            HorizontalDivider()
        }
        items(rows, key = { it.attempt + "/" + it.pin }) { row ->
            Column(Modifier.fillMaxWidth().padding(vertical = 8.dp)) {
                val time = Instant.ofEpochMilli(row.time).atZone(ZoneId.systemDefault())
                Text(tr(R.string.detail_pair, row.device, DisplayDate.DATE_TIME.format(time)),
                    style = MaterialTheme.typography.titleSmall)
                Text(row.reason, style = MaterialTheme.typography.bodySmall)
                val remaining = row.total - row.confirmed
                val hasName = remember(row.name) {
                    row.name.isNotBlank() && runCatching { validFileName(row.name.encodeToByteArray()) }.isSuccess
                }
                Text(when {
                    !hasName -> qty(R.plurals.unconfirmed_files, remaining)
                    remaining == 1 -> tr(R.string.unconfirmed_file, row.name)
                    else -> tr(R.string.first_unsent, row.name)
                }, style = MaterialTheme.typography.bodyMedium)
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End,
                    verticalAlignment = Alignment.CenterVertically) {
                    if (Outbox.retrySources(row) == null) Text(tr(R.string.retry_reselect),
                        Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
                    else TextButton(onClick = { retry = row }, enabled = !busy) { Text(tr(R.string.retry)) }
                    IconButton(onClick = { removing = row }, enabled = !busy) {
                        Icon(painterResource(R.drawable.ic_delete), tr(R.string.delete_history))
                    }
                }
            }
            HorizontalDivider()
        }
    }
    if (clearingAll) BridgeConfirmDialog(
        onDismiss = { clearingAll = false },
        title = tr(R.string.clear_incomplete_title, rows.size),
        confirmLabel = tr(R.string.clear_incomplete),
        onConfirm = {
            clearingAll = false
            expanded = false
            Outbox.forgetFailures(rows)
        },
        destructive = true,
        confirmEnabled = !busy
    ) { Text(tr(R.string.clear_incomplete_detail)) }
    removing?.takeIf { it in rows }?.let { row ->
        BridgeConfirmDialog({ removing = null }, tr(R.string.forget_incomplete), tr(R.string.delete_history),
            onConfirm = { removing = null; Outbox.forgetFailure(row) }, destructive = true, confirmEnabled = !busy
        ) { Text(tr(R.string.forget_incomplete_detail)) }
    }
    retry?.takeIf { it in rows }?.let { row ->
        RetryConfirmation(row, checking, { checking = it }, { retry = null }) {
            retry = null
            expanded = false
            onStarted()
        }
    }
}

@Composable
internal fun PendingFiles(pin: String, attempt: String? = null, onStarted: () -> Unit) {
    val pending by Outbox.pendingFiles.collectAsStateWithLifecycle()
    val active by Outbox.state.collectAsStateWithLifecycle()
    for ((row, files) in pending) {
        if (row.pin != pin || attempt != null && row.attempt != attempt) continue
        key(row.attempt, pin) {
            var retry by remember { mutableStateOf(false) }
            var checking by remember { mutableStateOf(false) }
            var removing by remember { mutableStateOf(false) }
            var expanded by remember { mutableStateOf(false) }
            val busy = active?.activeBatchId != null || checking
            val title = qty(R.plurals.pending_files, files.size, formatSize(files.sumOf { it.size }))
            Column(Modifier.fillMaxWidth()) {
                if (attempt == null) Text(tr(R.string.send_to, row.device), style = MaterialTheme.typography.titleSmall)
                Text(row.name, style = MaterialTheme.typography.bodyMedium, maxLines = 2,
                    overflow = TextOverflow.Ellipsis)
                if (files.size > 1) TextButton(onClick = { expanded = true }) { Text(title) }
                else Text(title, style = MaterialTheme.typography.bodySmall)
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                    TextButton(onClick = { removing = true }, enabled = !busy) { Text(tr(R.string.remove)) }
                    TextButton(onClick = { retry = true }, enabled = !busy) { Text(tr(R.string.retry)) }
                }
            }
            if (expanded) TaskListSheet(title, { expanded = false }) {
                items(files) { Text(it.name, Modifier.padding(vertical = 8.dp)) }
            }
            if (removing) BridgeConfirmDialog({ removing = false }, tr(R.string.remove_pending, row.device),
                tr(R.string.remove), onConfirm = { Outbox.removePending(row) }, destructive = true,
                confirmEnabled = !busy) { Text(tr(R.string.remove_pending_detail)) }
            if (retry) RetryConfirmation(row, checking, { checking = it }, { retry = false }) {
                retry = false
                onStarted()
            }
        }
    }
}

@Composable
private fun RetryConfirmation(row: IncompleteSend, checking: Boolean, setChecking: (Boolean) -> Unit,
                              dismiss: () -> Unit, onStarted: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val active by Outbox.state.collectAsStateWithLifecycle()
    var problem by remember(row) { mutableStateOf<UiMessage?>(null) }
    BridgeConfirmDialog(
        onDismiss = { if (!checking) dismiss() }, title = tr(R.string.retry_send_title, row.device),
        confirmLabel = tr(if (checking) R.string.processing else R.string.retry),
        confirmEnabled = !checking && active?.activeBatchId == null, dismissEnabled = !checking,
        onConfirm = {
            setChecking(true)
            scope.launch {
                problem = when {
                    !context.readableRetry(row) -> msg(R.string.retry_reselect)
                    !Bridge.state.value.enabled -> msg(R.string.turn_on_first)
                    !Outbox.retry(row.attempt, row.pin) -> msg(R.string.retry_unavailable)
                    else -> null
                }
                setChecking(false)
                if (problem == null) onStarted()
            }
        }
    ) {
        Text(qty(R.plurals.retry_unconfirmed, row.total - row.confirmed))
        problem?.let { Text(it.render(), color = MaterialTheme.colorScheme.error) }
    }
}
