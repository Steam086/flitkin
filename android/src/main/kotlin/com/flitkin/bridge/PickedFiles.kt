package com.flitkin.bridge

import android.content.Context
import android.content.Intent
import android.graphics.ImageDecoder
import android.net.Uri
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContract
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext

internal data class TraySelection(val uris: List<Uri>, val persistable: Boolean)

internal class GrantAwarePicker<I>(private val picker: ActivityResultContract<I, List<Uri>>) :
    ActivityResultContract<I, TraySelection?>() {
    override fun createIntent(context: Context, input: I) = picker.createIntent(context, input)
    override fun parseResult(resultCode: Int, intent: Intent?): TraySelection? {
        if (resultCode != android.app.Activity.RESULT_OK || intent == null) return null
        val invalid = TraySelection(emptyList(), false)
        return try {
            if ((intent.clipData?.itemCount ?: 0) > MAX_BATCH_FILES) return invalid
            val uris = picker.parseResult(resultCode, intent)
            if (uris.isEmpty()) return null
            if (uris.size > MAX_BATCH_FILES) return invalid
            TraySelection(uris, intent.flags and Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION != 0)
        } catch (e: RuntimeException) {
            Diagnostics.warn(LogEvent.FILE_PICKER, e)
            invalid
        }
    }
}

internal fun Context.invalidSelection() = Toast.makeText(this,
    tr(R.string.choose_files_limit, MAX_BATCH_FILES), Toast.LENGTH_LONG).show()

internal fun Context.startDirect(batch: SendBatch, targets: List<Computer>): Boolean {
    if (Outbox.state.value?.activeBatchId != null) {
        Toast.makeText(this, tr(R.string.already_sending), Toast.LENGTH_SHORT).show()
        return false
    }
    try {
        keepShareAccess(batch.files, batch.id)
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.DOCUMENT_DENIED, e)
        Toast.makeText(this, tr(R.string.grant_failed), Toast.LENGTH_LONG).show()
        return false
    }
    if (Outbox.start(batch, targets)) return true
    Toast.makeText(this, tr(R.string.transfer_unavailable), Toast.LENGTH_SHORT).show()
    return false
}

@Composable
private fun PickerButton(label: String, icon: Int, enabled: Boolean, compact: Boolean, modifier: Modifier, pick: () -> Unit) {
    OutlinedButton(onClick = pick, enabled = enabled,
        modifier = modifier.fillMaxHeight(),
        shape = RoundedCornerShape(16.dp),
        contentPadding = if (compact) PaddingValues(horizontal = 8.dp, vertical = 6.dp) else PaddingValues(12.dp)) {
        if (compact) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(painterResource(R.drawable.ic_add), null, Modifier.size(18.dp))
                Text(label, textAlign = TextAlign.Center)
            }
        } else {
            Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(painterResource(icon), null, Modifier.size(24.dp))
                Text(label, textAlign = TextAlign.Center)
            }
        }
    }
}

@Composable
internal fun FilePickers(hasFiles: Boolean = false, protectSession: Boolean = false, onPicked: (TraySelection) -> Unit) {
    val context = LocalContext.current
    var picking by rememberSaveable { mutableStateOf(false) }
    if (picking && protectSession) ProtectActivity()
    fun picked(selection: TraySelection?) {
        picking = false
        if (selection != null) onPicked(selection)
    }
    val media = rememberLauncherForActivityResult(
        GrantAwarePicker(ActivityResultContracts.PickMultipleVisualMedia()), ::picked)
    val files = rememberLauncherForActivityResult(
        GrantAwarePicker(ActivityResultContracts.OpenMultipleDocuments()), ::picked)
    fun launch(action: () -> Unit) {
        if (picking) return
        picking = true
        runCatching(action).onFailure {
            Diagnostics.warn(LogEvent.FILE_PICKER, it)
            picking = false
            Toast.makeText(context, tr(R.string.system_picker_failed), Toast.LENGTH_SHORT).show()
        }
    }
    val minimum = if (hasFiles) 48.dp else 80.dp
    Row(Modifier.fillMaxWidth().heightIn(min = minimum).height(IntrinsicSize.Min),
        horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        val mediaLabel = tr(if (hasFiles) R.string.more_photos_videos else R.string.photos_videos)
        PickerButton(mediaLabel, R.drawable.ic_photo, !picking, hasFiles, Modifier.weight(if (hasFiles) 1.6f else 1f)) {
            launch { media.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageAndVideo)) }
        }
        PickerButton(tr(R.string.files), R.drawable.ic_folder, !picking, hasFiles, Modifier.weight(1f)) {
            launch { files.launch(arrayOf("*/*")) }
        }
    }
}

@Composable
internal fun rememberPickedMetadata(documents: List<SendSource>, maxSize: Long = MAX_FILE_BYTES): List<FileMetadata>? {
    if (documents.isEmpty()) return emptyList()
    val context = LocalContext.current
    var reviewed by remember(context, maxSize) { mutableStateOf(emptyMap<SendSource, FileMetadata>()) }
    val retained = remember(documents, reviewed) {
        documents.mapNotNull(reviewed::get).takeIf { it.size == documents.size }
    }
    if (retained != null) return retained
    var failed by remember(context, documents, maxSize) { mutableStateOf(false) }
    LaunchedEffect(context, documents, maxSize) {
        try {
            reviewed = withContext(Dispatchers.IO) {
                documents.associateWith {
                    ensureActive()
                    it.review(context.contentResolver, maxSize) { ensureActive() }
                }
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) {
            Diagnostics.warn(LogEvent.FILE_OPEN, e)
            failed = true
        }
    }
    return if (failed) emptyList() else null
}

@Composable
internal fun FileEditor(
    draft: SendDraft, items: List<FileMetadata>?, list: LazyListState, modifier: Modifier,
    header: (@Composable () -> Unit)?, body: @Composable () -> Unit
) {
    val context = LocalContext.current
    val documents = draft.documents
    val hasFiles = documents.isNotEmpty()
    BoxWithConstraints(modifier) {
        val controlsSpace = 48.dp + 80.dp * LocalDensity.current.fontScale
        val pickersFirst = maxHeight < controlsSpace + 96.dp
        val limit = (maxHeight - controlsSpace).coerceIn(96.dp, 204.dp)
        val pickers: @Composable () -> Unit = {
            Surface(color = MaterialTheme.colorScheme.surface) {
                Box(Modifier.padding(horizontal = 22.dp).padding(
                    top = if (hasFiles && !pickersFirst) 12.dp else 0.dp, bottom = 12.dp)) {
                    FilePickers(hasFiles = hasFiles, protectSession = true) { picked ->
                        if (draft.append(picked)) list.requestScrollToItem(0) else context.invalidSelection()
                    }
                }
            }
        }
        LazyColumn(Modifier.fillMaxSize(), state = list) {
            if (header != null) item { header() }
            if (!hasFiles) item(key = "pickers") { pickers() }
            else {
                if (pickersFirst) stickyHeader(key = "pickers") { pickers() }
                item(key = "preview") {
                    Column(Modifier.padding(horizontal = 22.dp).padding(bottom = if (pickersFirst) 12.dp else 0.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        when {
                            items == null -> Text(qty(R.plurals.reading_metadata, documents.size))
                            items.isEmpty() -> {
                                Text(tr(R.string.batch_read_failed), color = MaterialTheme.colorScheme.error)
                                TextButton(onClick = { draft.documents = emptyList(); draft.stageError = null }) {
                                    Text(tr(R.string.clear_selection))
                                }
                            }
                            else -> PickedPreview(documents, items, limit) { file ->
                                draft.documents = draft.documents - file
                                draft.stageError = null
                            }
                        }
                    }
                }
                if (!pickersFirst) stickyHeader(key = "pickers") { pickers() }
            }
            item { body() }
        }
    }
}

@Composable
private fun PickedPreview(
    documents: List<SendSource.Document>, items: List<FileMetadata>, maxListHeight: Dp,
    remove: (SendSource.Document) -> Unit
) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    val (photos, files) = remember(items) { items.indices.partition { items[it].name.imageFormat != null } }
    val total = remember(items, AppText.locale) { formatSize(items.sumOf { it.size }) }
    val summary = tr(R.string.detail_pair, qty(R.plurals.files_count, items.size), total)
    Text(summary, style = MaterialTheme.typography.titleMedium)
    LazyColumn(Modifier.fillMaxWidth().heightIn(max = maxListHeight),
        verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (photos.isNotEmpty()) item(key = "photos") {
            LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                items(photos, key = { documents[it].uri }) { index ->
                    val name = items[index].name
                    val uri = documents[index].uri
                    Box {
                        PhotoThumbnail(name, Modifier.size(96.dp)) {
                            ImageDecoder.createSource(context.contentResolver, uri)
                        }
                        IconButton(onClick = { remove(documents[index]) }, modifier = Modifier.align(Alignment.TopEnd).size(36.dp)) {
                            Surface(shape = RoundedCornerShape(50), color = colors.scrim.copy(alpha = 0.65f)) {
                                Icon(painterResource(R.drawable.ic_close), tr(R.string.remove_named, name),
                                    Modifier.size(24.dp).padding(4.dp), tint = Color.White)
                            }
                        }
                    }
                }
            }
        }
        items(files, key = { documents[it].uri }) { index ->
            val file = items[index]
            Row(verticalAlignment = Alignment.CenterVertically) {
                LocalFileThumbnail(documents[index].uri, file.name,
                    Modifier.size(if (historyFileKind(file.name) == HistoryFileKind.Video) 56.dp else 40.dp))
                Column(Modifier.weight(1f).padding(start = 10.dp)) {
                    Text(file.name, maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
                        style = MaterialTheme.typography.bodyLarge)
                    Text(formatSize(file.size), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
                IconButton(onClick = { remove(documents[index]) }) {
                    Icon(painterResource(R.drawable.ic_close), tr(R.string.remove_named, file.name))
                }
            }
        }
    }
    ReviewFiles(items, summary, documents) { remove(documents[it]) }
}
