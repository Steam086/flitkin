package com.flitkin.bridge

import android.database.ContentObserver
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import java.security.MessageDigest
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.update

internal data class DownloadSource(val pin: String, val share: String, val path: String) {
    fun key(file: FolderItem): String? {
        if (file.directory || file.modified <= 0) return null
        val source = listOf(pin, share, path, file.name, file.size.toString(), file.modified.toString())
        return MessageDigest.getInstance("SHA-256").digest(source.joinToString("\u0000").encodeToByteArray()).toHexString()
    }
}

@Composable
internal fun rememberDownloads(page: FolderWindow, source: DownloadSource): Map<FolderItem, List<TransferRecord>> {
    val app = LocalContext.current.applicationContext
    val life = LocalLifecycleOwner.current.lifecycle
    val starts = page.starts
    val matches by produceState<Map<FolderItem, List<TransferRecord>>>(emptyMap(), page, source, starts, life) {
        val files = starts.flatMap { page.batch(it).orEmpty() }.map(page::artworkKey)
        val keys = withContext(Dispatchers.Default) {
            files.mapNotNull { file -> source.key(file)?.let { it to file } }.toMap()
        }
        life.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            TransferHistory.get(app).downloads(keys.keys).collect { rows ->
                value = rows.orEmpty().groupBy { keys.getValue(checkNotNull(it.downloadKey)) }
            }
        }
    }
    return matches
}

@Composable
internal fun rememberLocalCopy(copies: List<TransferRecord>): TransferRecord? {
    val resolver = LocalContext.current.contentResolver
    val life = LocalLifecycleOwner.current.lifecycle
    val copy by produceState<TransferRecord?>(null, copies, life, resolver) {
        life.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            val changes = MutableStateFlow(0)
            val observer = object : ContentObserver(null) {
                override fun onChange(selfChange: Boolean) { changes.update { it + 1 } }
            }
            try {
                for (file in copies) try {
                    resolver.registerContentObserver(file.receivedFile.location, false, observer)
                } catch (e: SecurityException) {
                    Diagnostics.denied(LogEvent.DOCUMENT_DENIED, e)
                }
                changes.collectLatest {
                    value = copies.firstOrNull { file -> file.receivedFile.availableType(resolver, file.size) != null }
                }
            } finally {
                resolver.unregisterContentObserver(observer)
                value = null
            }
        }
    }
    return copy?.takeIf { it in copies }
}

@Composable
internal fun DownloadedFile(file: TransferRecord, download: () -> Unit, preview: (() -> Unit)?, dismiss: () -> Unit) {
    val context = LocalContext.current
    val picker = rememberFileAppPicker()
    val scope = rememberCoroutineScope()
    var location by remember { mutableStateOf(false) }
    BridgeSheet(onDismiss = dismiss) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)
            .padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            TaskSheetHeader(tr(R.string.downloaded), dismiss)
            HistoryFileName(file.name)
            Button({
                scope.launch {
                    file.receivedFile.openIfAvailable(context, picker, expectedSize = file.size)
                    dismiss()
                }
            }, Modifier.fillMaxWidth()) { Text(tr(R.string.open_local)) }
            TextButton({ location = true }) { Text(tr(R.string.view_location)) }
            if (preview != null) TextButton({ dismiss(); preview() }) { Text(tr(R.string.preview)) }
            TextButton({ dismiss(); download() }) { Text(tr(R.string.download_again)) }
        }
    }
    if (location) ReceiptLocation(file) { location = false }
}
