package com.flitkin.bridge

import android.util.LruCache
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun AddToTrayButton(onClick: () -> Unit) {
    OutlinedButton(onClick = onClick, modifier = Modifier.fillMaxWidth()) {
        Icon(painterResource(R.drawable.ic_tray), null, Modifier.size(20.dp))
        Spacer(Modifier.width(8.dp))
        Text(tr(R.string.add_to_tray))
    }
}

@Composable
internal fun ImportStatus(request: TrayImport) {
    val jobs by TrayImports.jobs.collectAsStateWithLifecycle()
    val progress by request.progress.collectAsStateWithLifecycle()
    val position = jobs.indexOf(request)
    val label = if (position > 0) qty(R.plurals.tray_waiting, position) else progress.label
    val cancelled by request.cancelled.collectAsStateWithLifecycle()
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(if (cancelled) tr(R.string.cancelling) else label, Modifier.weight(1f),
            style = MaterialTheme.typography.bodyMedium)
        if (position >= 0 && !cancelled) TextButton(onClick = request::cancel) {
            Text(tr(R.string.cancel_tray))
        }
    }
    if (progress.step == ReviewStep.Pairing && !cancelled) {
        TextButton(onClick = request::resumeReview) { Text(tr(R.string.return_to_send)) }
        return
    }
    val bar = Modifier.fillMaxWidth().padding(vertical = 8.dp)
    if (progress.total <= 0) LinearProgressIndicator(bar)
    else LinearProgressIndicator({ progress.copied.toFloat() / progress.total }, bar)
}

@Composable
internal fun TrayProgress() {
    val jobs by TrayImports.jobs.collectAsStateWithLifecycle()
    val error by TrayImports.error.collectAsStateWithLifecycle()
    jobs.firstOrNull()?.let {
        Column(Modifier.padding(horizontal = 18.dp, vertical = 8.dp)) { ImportStatus(it) }
    }
    error?.error?.let { message ->
        Row(Modifier.padding(start = 18.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(message, Modifier.weight(1f), color = MaterialTheme.colorScheme.error,
                style = MaterialTheme.typography.bodySmall)
            TextButton(onClick = { TrayImports.error.value = null }) { Text(tr(R.string.got_it)) }
        }
    }
}

@Composable
internal fun TrayAddSheet(dismiss: () -> Unit) {
    val context = LocalContext.current
    SendPanel(onDismiss = dismiss) {
        TaskSheetHeader(tr(R.string.add_tray_title), dismiss)
        FilePickers { selection ->
            val sources = selection.uris.pickedDocuments(selection.persistable)
            if (sources == null) {
                context.invalidSelection()
                return@FilePickers
            }
            TrayImports.error.value = TrayImports.start(context, TrayImport(UUID.randomUUID().toString(), sources))
            dismiss()
        }
        Text(tr(R.string.tray_no_send), style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

private fun SendState?.trayStage(files: List<TrayItem>): SendStage? =
    if (this != null && outcome == null && trayId != null && files.any { it.id == trayId }) stage else null

@Composable
internal fun TraySummary(
    files: List<TrayItem>, canSend: Boolean, onOpen: () -> Unit, onAdd: () -> Unit, onSend: () -> Unit,
    onOneShot: (() -> Unit)? = null, sending: SendState? = null
) {
    val colors = MaterialTheme.colorScheme
    val hasFiles = files.isNotEmpty()
    val stage = sending.trayStage(files)
    val bytes = remember(files) { files.sumOf { it.size } }
    Surface(
        Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, top = 12.dp),
        shape = RoundedCornerShape(20.dp), color = colors.surface
    ) {
        Column {
            HeaderRow(Modifier.fillMaxWidth().padding(end = 6.dp), leading = {
                Row(
                    Modifier.clickable(onClickLabel = tr(R.string.open_tray), onClick = onOpen)
                        .heightIn(min = 64.dp).padding(start = rowInset, end = 6.dp, top = 10.dp, bottom = 10.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    if (showRowIcons) LeadingIcon(R.drawable.ic_tray, colors.secondary)
                    Column(Modifier.weight(1f, fill = false), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        val count = if (hasFiles) qty(R.plurals.tray_file_count, files.size) else ""
                        Text(tr(R.string.tray) + count, style = MaterialTheme.typography.titleMedium,
                            maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(when {
                            stage != null -> tr(stage.label)
                            hasFiles -> tr(R.string.tray_pending, formatSize(bytes))
                            else -> tr(R.string.tray_hint)
                        },
                            style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant,
                            maxLines = if (stage != null) 2 else 1, overflow = TextOverflow.Ellipsis)
                    }
                }
            }) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    RowAction(R.drawable.ic_add, tr(R.string.add_photos_files), onClick = onAdd)
                    if (hasFiles) {
                        FilledTonalButton(
                            onClick = onSend, enabled = canSend && stage == null,
                            modifier = Modifier.padding(horizontal = 5.dp),
                            colors = ButtonDefaults.filledTonalButtonColors(
                                containerColor = colors.primaryContainer, contentColor = colors.onPrimaryContainer
                            ),
                            contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp)
                        ) { Text(tr(R.string.send_all), fontWeight = FontWeight.SemiBold) }
                    }
                }
            }
            if (onOneShot != null) {
                HorizontalDivider(Modifier.padding(horizontal = 14.dp), color = colors.outlineVariant)
                Row(Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onOneShot)
                    .heightIn(min = 52.dp).padding(start = rowInset, end = 4.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    if (showRowIcons) LeadingIcon(R.drawable.ic_qr, colors.secondary)
                    Text(tr(R.string.shot_title), Modifier.weight(1f), style = MaterialTheme.typography.labelLarge,
                        color = colors.onSurfaceVariant)
                    Arrow()
                }
            }
        }
    }
}

@Composable
internal fun TrayPanel(
    store: TrayStore, items: List<TrayItem>?, scroll: LazyListState, checked: Set<Long>, onChecked: (Set<Long>) -> Unit,
    onAdd: () -> Unit, onSend: () -> Unit, onBack: () -> Unit,
    videoFrames: LruCache<TrayItem, VideoFrame>? = null
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val colors = MaterialTheme.colorScheme
    val files = items.orEmpty()
    val sending by Outbox.state.collectAsStateWithLifecycle()
    var remove by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var failed by remember { mutableStateOf(false) }
    val available = !busy && sending?.activeBatchId == null
    val stage = sending.trayStage(files)
    BackHandler(enabled = checked.isNotEmpty()) { onChecked(emptySet()) }
    BridgeHeader(tr(R.string.tray), onBack) {
        if (checked.isNotEmpty()) IconButton(enabled = available, onClick = { remove = true }) {
            Icon(painterResource(R.drawable.ic_delete), tr(R.string.remove_selected))
        }
        if (files.isNotEmpty()) IconButton(onClick = onAdd, enabled = !busy) {
            Icon(painterResource(R.drawable.ic_add), tr(R.string.add_photos_files))
        }
        if (files.isNotEmpty()) {
            val full = checked.size == files.size
            val toggleAll = { onChecked(if (full) emptySet() else files.mapTo(linkedSetOf()) { it.id }) }
            if (LocalDensity.current.fontScale >= 1.4f) {
                Checkbox(checked = full, onCheckedChange = { toggleAll() },
                    modifier = Modifier.semantics { contentDescription = if (full) tr(R.string.deselect_all) else tr(R.string.select_all) })
            } else {
                val label = MaterialTheme.typography.labelLarge
                val width = rememberTextMeasurer().measure(tr(R.string.deselect_all), label).size.width
                TextButton(onClick = toggleAll) {
                    Text(if (full) tr(R.string.deselect_all) else tr(R.string.select_all), Modifier.width(with(LocalDensity.current) { width.toDp() }),
                        style = label, textAlign = TextAlign.Center, maxLines = 1)
                }
            }
        }
    }
    val sendLabel = traySendLabel(files.size, checked.size)
    PageBody {
        LazyColumn(Modifier.weight(1f).fillMaxWidth(), state = scroll, contentPadding = PaddingValues(
            top = 12.dp, bottom = 16.dp)) {
            item {
                TrayProgress()
                if (failed || items == null) Text(if (failed) tr(R.string.remove_failed) else tr(R.string.tray_read_failed),
                    Modifier.padding(18.dp), color = colors.error)
                else if (files.isEmpty()) {
                    Column(Modifier.fillMaxWidth().padding(32.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        RowBadge(R.drawable.ic_tray, colors.primary)
                        Text(tr(R.string.tray_empty), Modifier.padding(vertical = 12.dp), style = MaterialTheme.typography.titleMedium)
                        Text(tr(R.string.tray_explanation),
                            style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                        Button(onClick = onAdd, modifier = Modifier.padding(top = 16.dp)) { Text(tr(R.string.add_photos_files)) }
                    }
                } else {
                    Row(Modifier.padding(horizontal = 18.dp), verticalAlignment = Alignment.CenterVertically) {
                        val size = remember(files, checked, AppText.locale) {
                            val chosen = if (checked.isEmpty()) files else files.selection(checked)
                            formatSize(chosen.sumOf { it.size })
                        }
                        val count = if (checked.isEmpty()) qty(R.plurals.files_count, files.size) else qty(R.plurals.files_selected, checked.size)
                        AdaptiveLabel(tr(R.string.detail_pair, count, size), tr(R.string.detail_lines, count, size),
                            MaterialTheme.typography.bodyMedium.copy(color = colors.onSurfaceVariant), Modifier.weight(1f))
                    }
                }
            }
            items(files, key = { it.id }) { file ->
                val on = file.id in checked
                TrayFileRow(store, file, on, stage.takeIf { file.id == sending?.trayId }, videoFrames) {
                    onChecked(if (on) checked - file.id else checked + file.id)
                }
            }
        }
        if (sendLabel != null) Button(onClick = onSend, enabled = available,
            modifier = Modifier.fillMaxWidth().padding(16.dp).heightIn(min = 52.dp)) {
            Text(if (stage == null) sendLabel else tr(stage.label))
        }
    }
    if (remove) BridgeConfirmDialog(
        onDismiss = { if (!busy) remove = false },
        title = qty(R.plurals.remove_tray_title, checked.size),
        confirmLabel = tr(R.string.remove),
        confirmEnabled = available,
        dismissEnabled = !busy,
        destructive = true,
        onConfirm = {
            busy = true
            scope.launch {
                try {
                    withContext(Dispatchers.IO) { store.remove(checked) }
                    onChecked(emptySet())
                    failed = false
                } catch (e: kotlinx.coroutines.CancellationException) {
                    throw e
                } catch (e: Exception) {
                    Diagnostics.warn(LogEvent.TRAY_CLEAN, e)
                    failed = true
                } finally { busy = false; remove = false }
            }
        }
    ) { Text(tr(R.string.remove_tray_details)) }
}

@Composable
private fun TrayFileRow(store: TrayStore, file: TrayItem, checked: Boolean, stage: SendStage?,
                        videoFrames: LruCache<TrayItem, VideoFrame>?, toggle: () -> Unit) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    val format = remember(file) { file.imageFormat }
    val title = remember(file, AppText.locale) { file.imageTitle() }
    val compact = remember(file, AppText.locale) { if (title == file.name) title else file.imageTitle(compact = true) }
    val kind = if (file.uri == null) tr(R.string.local_copy) else tr(R.string.original_file)
    val size = formatSize(file.size)
    val facts = if (title == file.name) size else tr(R.string.detail_pair, format, size)
    val scope = rememberCoroutineScope()
    var details by rememberSaveable(file.id) { mutableStateOf(false) }
    var failed by remember(file) { mutableStateOf(false) }
    fun showDetails() { failed = false; details = true }
    val picker = rememberFileAppPicker(file)
    fun open(mode: FileAction) {
        scope.launch {
            if (!file.openIfAvailable(context, picker, mode)) {
                failed = true
                details = true
            }
        }
    }
    if (details) FileDetailsDialog(file.name, tr(R.string.tray_kind, kind), size,
        if (failed) tr(R.string.tray_unreadable) else null, ::open) { details = false }
    Row(Modifier.fillMaxWidth().background(if (checked) colors.primaryContainer else colors.surface),
        verticalAlignment = Alignment.CenterVertically) {
        Spacer(Modifier.width(18.dp))
        if (format != null) TrayThumbnail(store, file, ::showDetails) { open(FileAction.Choose) }
        else LocalFileThumbnail(file.uri?.toUri() ?: file.copyUri(), file.name,
            Modifier.size(60.dp).combinedClickable(role = Role.Button, onClickLabel = tr(R.string.open_file),
                onLongClickLabel = tr(R.string.view_file_details), onLongClick = ::showDetails) { open(FileAction.Open) },
            initial = videoFrames?.get(file)) { frame ->
                if (frame == null) videoFrames?.remove(file) else videoFrames?.put(file, frame)
            }
        Row(Modifier.weight(1f).semantics { toggleableState = ToggleableState(checked) }
            .combinedClickable(role = Role.Checkbox, onLongClickLabel = tr(R.string.view_file_details), onLongClick = ::showDetails,
                onClick = toggle).heightIn(min = 80.dp)
            .padding(start = 12.dp, end = 18.dp, top = 10.dp, bottom = 10.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                if (title == file.name) HistoryFileName(title, MaterialTheme.typography.titleMedium)
                else AdaptiveLabel(title, compact, MaterialTheme.typography.titleMedium)
                file.preview?.let { Text(it, maxLines = 2, overflow = TextOverflow.Ellipsis,
                    style = MaterialTheme.typography.bodyMedium) }
                val status = stage?.let { tr(it.label) } ?: kind
                AdaptiveLabel(tr(R.string.detail_pair, facts, status), tr(R.string.detail_lines, facts, status),
                    MaterialTheme.typography.bodySmall.copy(color = colors.onSurfaceVariant))
            }
            Checkbox(checked, onCheckedChange = null, modifier = Modifier.padding(10.dp))
        }
    }
}

@Composable
internal fun TraySendSheet(
    store: TrayStore, ids: Set<Long>, files: List<TrayItem>, upload: MutableState<FolderSend?>, enable: () -> Unit,
    home: () -> Unit, onDismiss: () -> Unit
) {
    val scope = rememberCoroutineScope()
    var submitting by remember { mutableStateOf<SendTargetState?>(null) }
    var failed by remember { mutableStateOf(false) }
    var folderSend by upload
    folderSend?.let { request ->
        FolderSendDialog(request) { confirmed ->
            folderSend = null
            if (confirmed > 0) onDismiss()
        }
    }
    val chosen = remember(files, ids) { files.selection(ids) }
    val valid = ids.size <= MAX_BATCH_FILES && chosen.size == ids.size
    val sources = remember(store, chosen, valid) { if (valid) store.sources(chosen) else emptyList() }
    val reviewed = rememberPickedMetadata(sources)
    val selection = rememberSaveable { mutableStateOf(emptyList<String>()) }
    val targetState = submitting ?: rememberSendTargetState(chosen.sumOf { it.size },
        actionEnabled = !reviewed.isNullOrEmpty() && folderSend == null, selection = selection)
    SendPanel(
        onDismiss = onDismiss,
        canDismiss = { submitting == null },
        footer = if (valid && targetState.hasAction) {
            {
                SendTargetAction(targetState, enable, submitting = submitting != null) { targets ->
                    if (submitting != null || folderSend != null) return@SendTargetAction
                    submitting = targetState
                    scope.launch {
                        val started = try {
                            withContext(Dispatchers.IO) { store.send(targets, sources) }
                        } catch (e: kotlinx.coroutines.CancellationException) {
                            throw e
                        } catch (e: Exception) {
                            Diagnostics.warn(LogEvent.TRAY_CLEAN, e)
                            false
                        }
                        if (started) home() else {
                            submitting = null
                            failed = true
                        }
                    }
                }
            }
        } else null
    ) {
        if (ids.size > MAX_BATCH_FILES) {
            Text(tr(R.string.tray_batch_limit, MAX_BATCH_FILES))
            return@SendPanel
        }
        if (chosen.size != ids.size) {
            Text(tr(R.string.tray_reselect))
            return@SendPanel
        }
        when {
            reviewed == null -> Text(qty(R.plurals.reading_metadata, chosen.size))
            reviewed.isEmpty() -> Text(tr(R.string.tray_file_changed), color = MaterialTheme.colorScheme.error)
            else -> SharedPreview(reviewed, null, maxListHeight = 148.dp, sources = sources)
        }
        if (failed) Text(tr(R.string.send_retry), color = MaterialTheme.colorScheme.error)
        SendTargetList(targetState, selection, upload = { peer ->
            if (submitting == null && folderSend == null && !reviewed.isNullOrEmpty()) folderSend = FolderSend(peer, sources, reviewed)
        }, manage = home)
    }
}

@Composable
internal fun TrayCopyReview(request: TrayImport, enable: () -> Unit, manage: () -> Unit, onSent: () -> Unit = manage) {
    val progress by request.progress.collectAsStateWithLifecycle()
    val plan = progress.review ?: return
    if (progress.step == ReviewStep.Pairing) {
        val peers by Computers.all.collectAsStateWithLifecycle()
        LaunchedEffect(request, peers.isNotEmpty()) {
            if (peers.isNotEmpty()) request.resumeReview()
        }
        return
    }
    val context = LocalContext.current
    val direct = progress.step == ReviewStep.Recipients
    val selection = rememberSaveable(request.id) { mutableStateOf(emptyList<String>()) }
    val reviewed = if (direct) rememberPickedMetadata(request.files) else null
    val targetState = rememberSendTargetState(plan.files.sumOf { it.size },
        actionEnabled = !reviewed.isNullOrEmpty(), selection = selection)
    SendPanel(
        onDismiss = request::cancel,
        footer = if (direct && targetState.hasAction) {
            {
                SendTargetAction(targetState, enable) { targets ->
                    val batch = SendBatch(targets.first(), request.files, request.id, reviewed = plan.files)
                    if (request.sendInstead { context.startDirect(batch, targets) }) onSent()
                }
            }
        } else null
    ) {
        if (direct) {
            when {
                reviewed == null -> Text(qty(R.plurals.reading_metadata, request.files.size))
                reviewed.isEmpty() -> Text(tr(R.string.batch_read_failed), color = MaterialTheme.colorScheme.error)
                else -> SharedPreview(reviewed, null, maxListHeight = 148.dp, sources = request.files)
            }
            Text(tr(R.string.direct_batch))
            SendTargetList(targetState, selection) {
                if (request.moveReview(ReviewStep.Recipients, ReviewStep.Pairing)) manage()
            }
            TextButton(onClick = { request.moveReview(ReviewStep.Recipients, ReviewStep.Copy) }) {
                Text(tr(R.string.back))
            }
        } else {
            Text(if (plan.fits) tr(R.string.local_copy_required) else tr(R.string.phone_storage_low), style = MaterialTheme.typography.titleLarge)
            val first = plan.files.first().name
            Text(if (plan.files.size == 1) first else tr(R.string.first_in_batch, first, plan.files.size),
                maxLines = 2, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.titleMedium)
            val size = formatSize(plan.bytes)
            Text(qty(R.plurals.temporary_copy, plan.copies, size))
            Text(tr(R.string.direct_no_copy),
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (plan.fits) Button(onClick = request::confirmCopy, modifier = Modifier.fillMaxWidth()) { Text(tr(R.string.continue_adding)) }
            OutlinedButton(onClick = {
                if (request.moveReview(ReviewStep.Copy, ReviewStep.Recipients) &&
                    !Bridge.state.value.enabled && !Bridge.state.value.busy) enable()
            }, modifier = Modifier.fillMaxWidth()) { Text(tr(R.string.send_direct)) }
            TextButton(onClick = request::cancel, modifier = Modifier.fillMaxWidth()) { Text(tr(R.string.cancel_tray)) }
        }
    }
}
