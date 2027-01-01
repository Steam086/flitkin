package com.flitkin.bridge

import android.database.ContentObserver
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.MediaStore
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.retain.retain
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.time.*
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal enum class HistoryFilter(@param:androidx.annotation.StringRes private val labelId: Int, @param:androidx.annotation.StringRes private val emptyLabelId: Int, val direction: Int) {
    Received(R.string.received, R.string.no_received, 2),
    Sent(R.string.sent, R.string.no_sent, 1),
    All(R.string.all, R.string.no_history, 0);

    val label get() = tr(labelId)
    val emptyLabel get() = tr(emptyLabelId)

    fun matches(file: TransferRecord, device: String?) = file.matches(direction, device)
}

internal enum class HistoryRowAction { Open, Details, Select }

internal fun TransferRecord.rowAction(selecting: Boolean, missing: Boolean) = when {
    selecting -> HistoryRowAction.Select
    sent || missing -> HistoryRowAction.Details
    else -> HistoryRowAction.Open
}

@Composable
private fun DeviceFilter(
    devices: Map<String, String>, selected: String?, label: String, count: Int?,
    onSelect: (String?) -> Unit
) {
    var open by remember { mutableStateOf(false) }
    val peers by Computers.all.collectAsStateWithLifecycle()
    val dark = LocalAppearance.current.isDark()
    val selectedPeer = peers.firstOrNull { it.pin == selected }
    val icon = selectedPeer?.icon ?: R.drawable.ic_computer
    val iconTint = selectedPeer?.folderPalette?.icon(dark) ?: LocalContentColor.current
    HeaderRow(Modifier.fillMaxWidth().padding(horizontal = rowInset), leading = {
        TextButton(onClick = { open = true }) {
            if (showRowIcons) Icon(painterResource(icon), null, Modifier.size(18.dp), tint = iconTint)
            Text(label, Modifier.weight(1f, fill = false).padding(horizontal = 8.dp),
                maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            Icon(painterResource(R.drawable.chevron), null)
        }
        BridgeDropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            for ((key, name) in listOf(null to tr(R.string.all_devices)) + devices.toList()) {
                val peer = key?.let { pin -> peers.firstOrNull { it.pin == pin } }
                DropdownMenuItem(
                    text = { Text(name, maxLines = 1, overflow = TextOverflow.MiddleEllipsis) },
                    leadingIcon = { RadioButton(selected = key == selected, onClick = null) },
                    trailingIcon = peer?.let {
                        {
                            Box(Modifier.size(10.dp).background(it.folderPalette.icon(dark), CircleShape))
                        }
                    },
                    onClick = { open = false; onSelect(key) }
                )
            }
        }
    }) {
        if (count != null) Text(qty(R.plurals.history_count, count), Modifier.padding(horizontal = 6.dp), style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

internal data class HistoryLoad(val page: HistoryPage?)

private fun HistoryPage.preview(query: HistoryQuery, index: Int, emptyHistory: Boolean): List<TransferRecord>? {
    if (range.count == 0 && emptyHistory) return emptyList()
    val source = range.query
    if (this.index != 0 || index != 0 || rows.size != range.count ||
        source.direction != 0 && source.direction != query.direction ||
        source.device != null && source.device != query.device || source.search != query.search) return null
    return rows.filter { it.matches(query.direction, query.device) }
}

@Composable
internal fun historyLoad(history: TransferHistory, query: HistoryQuery, index: Int): HistoryLoad? {
    var previous by remember(history, query) { mutableStateOf<HistoryPage?>(null) }
    val result = key(history, query, index) {
        val flow = remember { history.timeline(query, index, previous).map { HistoryLoad(it) } }
        flow.collectAsStateWithLifecycle(initialValue = null).value
    }
    if (result != null) SideEffect { previous = result.page }
    return result ?: previous?.let { HistoryLoad(it) }
}

@Composable
private fun LoadMoreHistory(scroll: LazyListState, page: HistoryPage?, index: Int, request: (Int) -> Unit) {
    if (page == null || page.index != index || index >= page.lastIndex) return
    LaunchedEffect(scroll, page.range, index) {
        snapshotFlow {
            val layout = scroll.layoutInfo
            val last = layout.visibleItemsInfo.lastOrNull()?.index ?: -1
            layout.totalItemsCount >= page.rows.size && last >= layout.totalItemsCount - 12
        }.first { it }
        request(index + 1)
    }
}

internal enum class ActiveTransferKind(@param:androidx.annotation.StringRes val label: Int) {
    Send(R.string.sending_status),
    Upload(R.string.uploading_status),
    Download(R.string.downloading_status),
    Receive(R.string.receiving_status);

    val sent get() = this == Send || this == Upload
}

internal data class ActiveTransferItem(
    val key: String,
    val kind: ActiveTransferKind,
    val pin: String,
    val peer: String,
    val title: String,
    val detail: String,
    val progress: Float?,
    val stopLabel: String? = null,
    val stopConfirmTitle: String? = null,
    val stopConfirmBody: String? = null,
    val stopEnabled: Boolean = true,
    val onStop: (() -> Unit)? = null
) {
    fun matches(direction: Int, deviceKey: String?, search: String): Boolean {
        if (direction != 0 && kind.sent != (direction == 1)) return false
        if (deviceKey != null) {
            if (deviceKey == "oneshot") return false
            val expected = if (pin.isNotEmpty()) pin else "name:$peer"
            if (deviceKey != expected) return false
        }
        if (search.isNotEmpty() &&
            !title.contains(search, ignoreCase = true) &&
            !peer.contains(search, ignoreCase = true)) return false
        return true
    }
}

@Composable
internal fun collectActiveHistoryTransfers(feed: InboxFeedback = inboxFeedback): List<ActiveTransferItem> {
    val send by Outbox.state.collectAsStateWithLifecycle()
    val uploads by FolderUploads.active.collectAsStateWithLifecycle()
    val downloads by FolderDownloads.tasks.collectAsStateWithLifecycle()
    val receives by feed.activeNotices.collectAsStateWithLifecycle()
    var receiveTick by remember { mutableIntStateOf(0) }
    val now = SystemClock.elapsedRealtime()
    val nextReceiveDelay = receives.mapNotNull { notice ->
        if (notice.finished || notice.startedAt <= 0L) null
        else (350L - (now - notice.startedAt)).takeIf { it > 0L }
    }.minOrNull()
    LaunchedEffect(nextReceiveDelay, receiveTick) {
        if (nextReceiveDelay != null) {
            delay(nextReceiveDelay)
            receiveTick++
        }
    }
    val uploadStates = uploads.map { task ->
        key(task.id) { task to task.state.collectAsStateWithLifecycle().value }
    }
    return buildList {
        send?.takeIf { it.activeBatchId != null && !it.instant }?.let { task ->
            val peer = task.currentDelivery?.name ?: task.peer
            val title = when {
                task.clipboard -> tr(R.string.desktop_clipboard)
                task.name.isEmpty() -> tr(task.stage.label)
                task.fileCount > 1 -> tr(R.string.detail_pair, tr(R.string.file_index, task.fileNumber, task.fileCount), task.name)
                else -> task.name
            }
            add(ActiveTransferItem(
                key = "send:${task.batchId}",
                kind = ActiveTransferKind.Send,
                pin = task.pin,
                peer = peer,
                title = title,
                detail = task.progressText(formatSpeed = ::formatSpeed),
                progress = task.size.takeIf { it > 0 }?.let { task.sent.toFloat() / it },
                stopLabel = tr(if (task.multi) R.string.stop_all else R.string.stop_batch),
                onStop = { Outbox.cancel(task.batchId) }
            ))
        }
        for ((task, state) in uploadStates) {
            if (state.finished) continue
            add(ActiveTransferItem(
                key = "upload:${task.id}",
                kind = ActiveTransferKind.Upload,
                pin = task.pin,
                peer = task.peer,
                title = state.fileName.ifEmpty { tr(R.string.upload_files) },
                detail = state.label.render(),
                progress = state.fraction,
                stopLabel = tr(R.string.stop_upload),
                stopConfirmTitle = tr(R.string.stop_upload_title),
                stopConfirmBody = tr(R.string.resume_notice),
                onStop = task::cancel
            ))
        }
        for (item in downloads) {
            if (item.finished) continue
            val confirmBody = if (item.stage != DownloadStage.QUEUED) {
                tr(R.string.detail_lines, tr(R.string.detail_pair, item.peer, item.item.name), tr(R.string.resume_notice))
            } else tr(R.string.detail_pair, item.peer, item.item.name)
            add(ActiveTransferItem(
                key = "download:${item.id}",
                kind = ActiveTransferKind.Download,
                pin = item.pin,
                peer = item.peer,
                title = item.title,
                detail = item.status,
                progress = if (item.stage == DownloadStage.QUEUED || item.stage == DownloadStage.CONNECTING) null
                    else item.done.toFloat() / item.total.coerceAtLeast(1),
                stopLabel = tr(R.string.stop_download),
                stopConfirmTitle = tr(R.string.stop_download_title),
                stopConfirmBody = confirmBody,
                stopEnabled = item.stage != DownloadStage.STOPPING,
                onStop = { FolderDownloads.stop(item.id) }
            ))
        }
        for (notice in receives) {
            if (notice.finished || (notice.startedAt > 0L && now - notice.startedAt < 350L)) continue
            val title = if (notice.count > 1) tr(R.string.detail_pair, notice.title, notice.name) else notice.name
            val detail = if (notice.done == notice.total && notice.total > 0) tr(R.string.verifying) else {
                val remaining = formatShortSize((notice.total - notice.done).coerceAtLeast(0L))
                val speed = notice.speed?.let { " · ${formatShortSize(it)}/s" }.orEmpty()
                tr(R.string.remaining_data, remaining, speed)
            }
            add(ActiveTransferItem(
                key = "receive:${notice.id}",
                kind = ActiveTransferKind.Receive,
                pin = notice.pin,
                peer = notice.peer,
                title = title,
                detail = detail,
                progress = notice.total.takeIf { it > 0 }?.let { notice.done.toFloat() / it }
            ))
        }
    }
}

@Composable
private fun ActiveTransferCard(item: ActiveTransferItem) {
    val colors = MaterialTheme.colorScheme
    var confirming by remember(item.key) { mutableStateOf(false) }
    val measurer = rememberTextMeasurer()
    val density = LocalDensity.current
    val headerStyle = MaterialTheme.typography.labelMedium
    val titleStyle = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold)
    val detailStyle = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "'tnum' 1")
    // Measure CJK + Latin sample once per typography/locale so fallback font metrics never shift row height.
    val sample = "\u4E2DMg9%"
    val headerHeight = remember(measurer, headerStyle, density, AppText.locale) {
        with(density) { measurer.measure(sample, headerStyle, maxLines = 1, softWrap = false).size.height.toDp() }
    }
    val titleHeight = remember(measurer, titleStyle, density, AppText.locale) {
        with(density) { measurer.measure(sample, titleStyle, maxLines = 1, softWrap = false).size.height.toDp() }
    }
    val detailHeight = remember(measurer, detailStyle, density, AppText.locale) {
        with(density) { measurer.measure(sample, detailStyle, maxLines = 1, softWrap = false).size.height.toDp() }
    }
    Surface(
        Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp),
        shape = RoundedCornerShape(18.dp),
        color = colors.surfaceContainer
    ) {
        Column(Modifier.padding(horizontal = 14.dp, vertical = 10.dp)) {
            Row(
                Modifier.fillMaxWidth().heightIn(min = 48.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Box(Modifier.fillMaxWidth().height(headerHeight), contentAlignment = Alignment.CenterStart) {
                        Text(
                            tr(R.string.detail_pair, tr(item.kind.label), item.peer),
                            style = headerStyle,
                            color = colors.onSurfaceVariant,
                            maxLines = 1, overflow = TextOverflow.MiddleEllipsis
                        )
                    }
                    Box(Modifier.fillMaxWidth().height(titleHeight), contentAlignment = Alignment.CenterStart) {
                        Text(
                            item.title,
                            style = titleStyle,
                            color = colors.onSurface,
                            maxLines = 1, overflow = TextOverflow.MiddleEllipsis
                        )
                    }
                }
                if (item.stopLabel != null && item.onStop != null) {
                    TextButton(
                        onClick = {
                            if (item.stopConfirmTitle != null) confirming = true else item.onStop.invoke()
                        },
                        enabled = item.stopEnabled
                    ) {
                        Text(item.stopLabel, maxLines = 1)
                    }
                }
            }
            BridgeProgressBar(
                progress = item.progress?.let { value -> { value.coerceIn(0f, 1f) } },
                modifier = Modifier.padding(vertical = 8.dp),
                height = 4.dp
            )
            Box(Modifier.fillMaxWidth().height(detailHeight), contentAlignment = Alignment.CenterStart) {
                Text(
                    item.detail,
                    style = detailStyle,
                    color = colors.onSurfaceVariant,
                    maxLines = 1, overflow = TextOverflow.Ellipsis
                )
            }
        }
    }
    if (confirming && item.stopConfirmTitle != null && item.onStop != null) {
        BridgeConfirmDialog(
            onDismiss = { confirming = false },
            title = item.stopConfirmTitle,
            confirmLabel = tr(R.string.stop_transfer),
            dismissLabel = tr(R.string.continue_transfer),
            onConfirm = { confirming = false; item.onStop.invoke() },
            destructive = true
        ) {
            item.stopConfirmBody?.let { Text(it) }
        }
    }
}

@Composable
internal fun TransferHistoryScreen(scroll: LazyListState, history: TransferHistory,
                                   onRetryStarted: (() -> Unit)? = null, firstPage: HistoryPage? = null,
                                   incomplete: List<IncompleteSend> = emptyList(),
                                   active: List<ActiveTransferItem>? = null, onBack: () -> Unit) {
    val devices by remember(history) { history.devices() }.collectRows()
    val labels = devices ?: firstPage?.let { ListSnapshot(it.rows) }
    val live = active ?: collectActiveHistoryTransfers()
    HistoryPageScreen(scroll, labels, onBack, incomplete, onRetryStarted ?: onBack, live) { query, index ->
        if (firstPage != null && firstPage.range.query == query && index == 0) HistoryLoad(firstPage)
        else historyLoad(history, query, index)
    }
}

@Composable
internal fun HistoryPageScreen(scroll: LazyListState, deviceRows: ListSnapshot<TransferRecord>?,
                               onBack: () -> Unit = {}, incomplete: List<IncompleteSend> = emptyList(),
                               onRetryStarted: () -> Unit = {},
                               active: List<ActiveTransferItem> = emptyList(),
                               load: @Composable (HistoryQuery, Int) -> HistoryLoad?) {
    var filter by rememberSaveable { mutableStateOf(HistoryFilter.All) }
    val selection = retain { HistorySelection() }
    var device by rememberSaveable { mutableStateOf<String?>(null) }
    var index by rememberSaveable { mutableIntStateOf(0) }
    var deviceLabel by rememberSaveable { mutableStateOf<String?>(null) }
    var attempt by remember { mutableIntStateOf(0) }
    var searching by rememberSaveable { mutableStateOf(false) }
    var keyword by rememberSaveable(stateSaver = TextFieldValue.Saver) { mutableStateOf(TextFieldValue()) }
    var focusSearch by remember { mutableStateOf(false) }
    var resetPosition by remember { mutableStateOf(false) }
    val query = remember(filter, device, keyword.text) { HistoryQuery(filter.direction, device, search = keyword.text.trim()) }
    val result = key(attempt) { load(query, index) }
    var previous by remember { mutableStateOf<HistoryPage?>(null) }
    if (result != null) SideEffect {
        if (resetPosition && result.page?.range?.query == query) {
            scroll.requestScrollToItem(0)
            resetPosition = false
        }
        previous = result.page
    }
    val loading = result == null
    val page = if (result == null) previous else result.page
    val emptyHistory = deviceRows?.rows?.isEmpty() == true
    val preview = remember(loading, page, query, index, emptyHistory) {
        if (loading) page?.preview(query, index, emptyHistory) else null
    }
    // Keep search results visible but inert until the replacement query completes.
    val visible = page?.takeIf {
        val source = it.range.query
        source == query || loading && source.direction == query.direction && source.device == query.device
    }
    val files = preview ?: visible?.rows
    val count = preview?.size ?: visible?.range?.count
    val searched = (visible?.range?.query ?: query).search.isNotEmpty()
    LaunchedEffect(result) {
        if (result == null) return@LaunchedEffect
        val loaded = result.page ?: return@LaunchedEffect selection.clear()
        selection.refresh(loaded.rows, loaded.range)
        if (index > loaded.lastIndex) index = loaded.lastIndex
    }
    val devices = remember(deviceRows, AppText.locale) { historyDevices(deviceRows?.rows.orEmpty()) }
    fun latest() {
        selection.clear()
        index = 0
        resetPosition = true
        scroll.requestScrollToItem(0)
    }
    fun search(input: TextFieldValue) {
        if (keyword.text != input.text) latest()
        keyword = input
    }
    fun exitSearch() {
        search(TextFieldValue())
        searching = false
    }
    fun selectDevice(key: String?) {
        if (device != key) latest()
        device = key
        deviceLabel = deviceRows?.rows?.firstOrNull { it.deviceKey == key && !it.oneShot }?.device
    }
    val selecting = selection.size > 0 && !files.isNullOrEmpty()
    val saveGallery = rememberGalleryExport { selection.clear() }
    var pending by remember { mutableStateOf<HistoryBatch?>(null) }
    BackHandler(enabled = searching && !selecting, onBack = ::exitSearch)
    BackHandler(enabled = selecting) { selection.clear() }
    pending?.let { batch ->
        DeleteDialog(batch, onDeleted = { selection.clear() }) { pending = null }
    }
    val (now, refresh) = historyClock()
    val today = now.toLocalDate()
    Column(Modifier.fillMaxSize()) {
        val colors = MaterialTheme.colorScheme
        if (selecting) {
            Row(Modifier.fillMaxWidth().heightIn(min = 62.dp).padding(horizontal = 8.dp),
                verticalAlignment = Alignment.CenterVertically) {
                IconButton(onClick = selection::clear) {
                    Icon(painterResource(R.drawable.ic_close), tr(R.string.exit_multiselect))
                }
                Text(tr(R.string.records_selected, selection.size), Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                TextButton(onClick = { selection.toggleAll(files.orEmpty(), page?.range) }, enabled = !loading) {
                    Text(if (selection.size == count) tr(R.string.deselect_all) else tr(R.string.select_all))
                }
                IconButton(onClick = { pending = selection.freeze() }, enabled = !loading) {
                    Icon(painterResource(R.drawable.ic_delete), tr(R.string.delete_history), tint = colors.error)
                }
            }
            val send = LocalHistorySend.current
            FlowRow(Modifier.fillMaxWidth().padding(horizontal = 8.dp), horizontalArrangement = Arrangement.End) {
                if (send != null && selection.mayContainReceived) TextButton(
                    onClick = { send(selection.freeze()) }, enabled = !loading
                ) {
                    Icon(painterResource(R.drawable.ic_send), null, Modifier.size(18.dp))
                    Spacer(Modifier.width(8.dp))
                    Text(tr(R.string.history_send_to))
                }
                if (selection.mayContainMedia) TextButton(onClick = { saveGallery(selection.freeze()) }, enabled = !loading) {
                    Icon(painterResource(R.drawable.ic_photo), null, Modifier.size(18.dp))
                    Spacer(Modifier.width(8.dp))
                    Text(tr(R.string.save_gallery))
                }
            }
        } else if (searching) {
            val field = remember { FocusRequester() }
            BridgeSearchHeader(keyword, ::search, tr(R.string.history_search), field, ::exitSearch)
            LaunchedEffect(focusSearch) {
                if (focusSearch) field.requestFocus()
                focusSearch = false
            }
        } else {
            BridgeHeader(tr(R.string.transfer_history), onBack) {
                Box(Modifier.size(48.dp)) {
                    if (scroll.canScrollBackward) IconButton(onClick = ::latest) {
                        Icon(painterResource(R.drawable.chevron), tr(R.string.history_latest), Modifier.rotate(180f))
                    }
                }
                IconButton(onClick = { searching = true; focusSearch = true }) {
                    Icon(painterResource(R.drawable.ic_search), tr(R.string.history_search))
                }
            }
        }
        val groups = remember(files, today, now.zone) {
            files.orEmpty().partition { it.completedToday(today, now.zone) }
        }
        PageBody {
            BridgeTabs(HistoryFilter.entries, filter, { it.label },
                Modifier.padding(horizontal = rowInset).padding(top = 16.dp)) {
                if (filter != it) latest()
                filter = it
            }
            if (devices.isNotEmpty() || device != null) {
                val label = if (device == "oneshot") tr(R.string.shot_history)
                    else devices[device] ?: deviceLabel ?: tr(if (device == null) R.string.all_devices else R.string.unknown)
                DeviceFilter(devices, device, label, count, ::selectDevice)
            }
            val visibleActive = remember(active, query) {
                active.filter { it.matches(query.direction, query.device, query.search) }
            }
            val missed = remember(incomplete, query, filter) {
                if (filter == HistoryFilter.Received) emptyList()
                else incomplete.filter { (device == null || it.pin == device) && it.name.contains(query.search, ignoreCase = true) }
            }
            LoadMoreHistory(scroll, result?.page, index) { index = it }
            if (loading && files == null && (selecting || (visibleActive.isEmpty() && missed.isEmpty()))) {
                LinearProgressIndicator(Modifier.fillMaxWidth())
            } else LazyColumn(Modifier.fillMaxSize(), state = scroll, contentPadding = PaddingValues(bottom = 16.dp)) {
                if (!selecting && visibleActive.isNotEmpty()) {
                    item(key = "active_heading") { Heading(tr(R.string.active_transfers), top = 8.dp) }
                    items(visibleActive, key = { it.key }) { item -> ActiveTransferCard(item) }
                }
                if (!selecting && missed.isNotEmpty()) {
                    item(key = "incomplete") { IncompleteSends(missed, onRetryStarted) }
                }
                if (loading && files == null) {
                    item(key = "loading") { LinearProgressIndicator(Modifier.fillMaxWidth()) }
                } else if (files.isNullOrEmpty()) {
                    item(key = "empty") {
                        Column(Modifier.fillMaxWidth().padding(32.dp),
                            horizontalAlignment = Alignment.CenterHorizontally) {
                            Icon(painterResource(R.drawable.ic_history), null, Modifier.size(36.dp),
                                tint = MaterialTheme.colorScheme.secondary)
                            Text(if (files == null) tr(R.string.history_failed)
                                else if (searched) tr(R.string.no_history_matches)
                                else filter.emptyLabel,
                                Modifier.padding(top = 12.dp), style = MaterialTheme.typography.titleMedium)
                            if (files == null) {
                                TextButton(onClick = { attempt++ }) { Text(tr(R.string.retry)) }
                            } else if (searched) {
                                TextButton(onClick = { search(TextFieldValue()) }) { Text(tr(R.string.clear_search)) }
                            } else if (device != null) {
                                TextButton(onClick = { selectDevice(null) }, enabled = !loading) { Text(tr(R.string.show_all_devices)) }
                            } else {
                                Text(tr(R.string.history_explanation), Modifier.padding(top = 4.dp),
                                    style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                        }
                    }
                } else {
                    val (recent, earlier) = groups
                    for ((label, group) in listOf(tr(R.string.today) to recent, tr(R.string.earlier) to earlier)) {
                        if (group.isEmpty()) continue
                        item(key = label) { Heading(label, top = 8.dp) }
                        items(group, key = { it.id }) { file ->
                            TransferRow(file, now, refresh, selecting, file in selection, enabled = !loading, saveGallery = saveGallery) {
                                selection.toggle(file)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun historyClock(): Pair<ZonedDateTime, Int> {
    val resolver = LocalContext.current.contentResolver
    var refresh by remember { mutableIntStateOf(0) }
    var now by remember { mutableStateOf(ZonedDateTime.now()) }
    LifecycleResumeEffect(resolver) {
        now = ZonedDateTime.now()
        refresh++
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) { refresh++ }
        }
        val registered = try {
            resolver.registerContentObserver(MediaStore.Downloads.EXTERNAL_CONTENT_URI, true, observer)
            true
        } catch (e: RuntimeException) {
            Diagnostics.warn(LogEvent.HISTORY_READ, e)
            false
        }
        onPauseOrDispose {
            if (registered) try {
                resolver.unregisterContentObserver(observer)
            } catch (e: RuntimeException) {
                Diagnostics.warn(LogEvent.CLEANUP, e)
            }
        }
    }
    val today = now.toLocalDate()
    LaunchedEffect(now) {
        val midnight = today.plusDays(1).atStartOfDay(now.zone)
        delay(Duration.between(now, midnight).toMillis().coerceAtLeast(1))
        now = ZonedDateTime.now()
    }
    return now to refresh
}

@Composable
internal fun RecentTransfers(rows: List<RecentTransfer>, onHistory: () -> Unit) {
    if (rows.isEmpty()) return
    val (now, refresh) = historyClock()
    val colors = MaterialTheme.colorScheme
    Row(Modifier.fillMaxWidth().clickable(onClick = onHistory).heightIn(min = 48.dp).padding(horizontal = rowInset),
        verticalAlignment = Alignment.CenterVertically) {
        Text(tr(R.string.recent_transfers), Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
            fontSize = if (showRowIcons) 18.sp else 16.sp, fontWeight = FontWeight.Bold, color = colors.onSurface)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(tr(R.string.more_history), style = MaterialTheme.typography.labelLarge, color = colors.onSurfaceVariant)
            Icon(painterResource(R.drawable.chevron), null, Modifier.size(16.dp).rotate(-90f),
                tint = colors.onSurfaceVariant)
        }
    }
    val saveGallery = rememberGalleryExport()
    var batch by remember { mutableStateOf<TransferRecord?>(null) }
    Surface(Modifier.fillMaxWidth().padding(horizontal = 12.dp), shape = RoundedCornerShape(20.dp),
        color = colors.surface) {
        Column {
            rows.forEachIndexed { index, entry ->
                val file = entry.latest
                if (index > 0) HorizontalDivider(Modifier.padding(horizontal = 14.dp), color = colors.outlineVariant)
                key(file.id) {
                    if (entry.count == 1) {
                        TransferRow(file, now, refresh, selecting = false, checked = false, compact = true, saveGallery = saveGallery, toggle = null)
                    } else {
                        Row(Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = tr(R.string.view_all_in_batch)) {
                            batch = file
                        }.padding(end = rowInset), verticalAlignment = Alignment.CenterVertically) {
                            TransferContent(file, now, Modifier.weight(1f), compact = true, batch = entry)
                            Arrow()
                        }
                    }
                }
            }
        }
    }
    batch?.let { key(it) { BatchSheet(it, now, refresh) { batch = null } } }
}

@Composable
internal fun ReceivedBatch(file: TransferRecord, close: () -> Unit) {
    val (now, refresh) = historyClock()
    BatchSheet(file, now, refresh, close)
}

@Composable
private fun BatchSheet(batch: TransferRecord, now: ZonedDateTime, refresh: Int,
                       close: () -> Unit) {
    val context = LocalContext.current
    var index by rememberSaveable(batch) { mutableIntStateOf(0) }
    val result = historyLoad(TransferHistory.get(context), HistoryQuery(batch = batch), index)
    val page = result?.page
    val files = page?.rows
    val saveGallery = rememberGalleryExport()
    BridgeSheet(onDismiss = close) {
        Box(Modifier.padding(horizontal = 22.dp)) {
            TaskSheetHeader(if (batch.sent) tr(R.string.sent_batch) else tr(R.string.received_batch), close)
        }
        val scroll = rememberLazyListState()
        LoadMoreHistory(scroll, page, index) { index = it }
        if (result == null) {
            LinearProgressIndicator(Modifier.fillMaxWidth())
        } else if (files.isNullOrEmpty()) {
            Text(if (files == null) tr(R.string.history_failed) else tr(R.string.no_file_records), Modifier.padding(22.dp))
        } else LazyColumn(state = scroll, contentPadding = PaddingValues(bottom = 24.dp)) {
            items(files, key = { it.id }) { file ->
                TransferRow(file, now, refresh, selecting = false, checked = false, saveGallery = saveGallery, toggle = null)
            }
        }
    }
}

internal fun transferTimeLabel(time: ZonedDateTime, today: LocalDate, compact: Boolean = false): String {
    val date = time.toLocalDate()
    return when {
        date == today -> DisplayDate.TIME.format(time)
        date.year != today.year -> (if (compact) DisplayDate.DATE else DisplayDate.DATE_TIME).format(time)
        date == today.minusDays(1) -> tr(R.string.yesterday, DisplayDate.TIME.format(time))
        else -> (if (compact) DisplayDate.DAY else DisplayDate.MONTH_TIME).format(time)
    }
}

@Composable
private fun TransferContent(
    file: TransferRecord, now: ZonedDateTime, modifier: Modifier, compact: Boolean,
    missing: Boolean = false, batch: RecentTransfer? = null
) {
    val colors = MaterialTheme.colorScheme
    val showIcon = showRowIcons
    val time = Instant.ofEpochMilli(file.completedAt).atZone(now.zone)
    val date = transferTimeLabel(time, now.toLocalDate(), compact)
    val size = formatSize(batch?.totalSize ?: file.size)
    val vertical = if (compact) 8.dp else 12.dp
    Row(modifier.heightIn(min = if (compact) 56.dp else 64.dp)
        .padding(start = rowInset, end = 6.dp, top = vertical, bottom = vertical),
        verticalAlignment = Alignment.CenterVertically) {
        if (showIcon) FileTypeIcon(file.name)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(if (compact) 2.dp else 3.dp)) {
            if (compact) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(file.name, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
                        style = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.sp, lineHeight = 20.sp,
                            letterSpacing = 0.sp, fontWeight = FontWeight.Medium, color = colors.onSurface))
                    if (missing) {
                        Text(tr(R.string.missing), Modifier.padding(start = 6.dp), style = MaterialTheme.typography.labelSmall,
                            color = colors.error, maxLines = 1)
                    } else if (batch != null) {
                        val count = if (showIcon) tr(R.string.first_of_files, batch.count) else qty(R.plurals.files_count, batch.count)
                        Text(count, Modifier.padding(start = 4.dp), style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant)
                    }
                }
            } else {
                HistoryFileName(file.name, MaterialTheme.typography.bodyLarge.copy(lineHeight = 22.sp,
                    letterSpacing = 0.sp, fontWeight = FontWeight.Medium, color = colors.onSurface))
            }
            HistoryMetadata(file.historyPeer, size, date, file.sent, compact = compact, missing = missing)
        }
    }
}

@Composable
internal fun TransferRow(
    file: TransferRecord, now: ZonedDateTime, refresh: Int,
    selecting: Boolean, checked: Boolean, compact: Boolean = false, enabled: Boolean = true,
    saveGallery: (HistoryBatch) -> Unit, toggle: (() -> Unit)?
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var menu by remember(file, selecting) { mutableStateOf(false) }
    var details by rememberSaveable(file.id) { mutableStateOf(false) }
    var deleting by remember(file) { mutableStateOf(false) }
    val checks = LocalReceiptChecks.current
    var missing by remember(file, checks) {
        if (file.sent) mutableStateOf(false) else checkNotNull(checks.get(file))
    }
    if (!file.sent) LaunchedEffect(file, refresh) {
        missing = file.receivedFile.availableType(context.contentResolver) == null
    }
    val picker = rememberFileAppPicker(file)
    fun open(mode: FileAction) {
        menu = false
        if (file.rowAction(selecting, missing) != HistoryRowAction.Open) return
        scope.launch { missing = !file.receivedFile.openIfAvailable(context, picker, mode) }
    }
    val colors = MaterialTheme.colorScheme
    val action = file.rowAction(selecting, missing)
    val direction = if (file.sent) tr(R.string.to_device) else tr(R.string.from_device)
    val row = if (enabled && action == HistoryRowAction.Select) {
        Modifier.toggleable(checked, role = Role.Checkbox) { toggle?.invoke() }
    } else Modifier
    val rowBackground = if (checked) colors.primaryContainer else colors.surface
    Row(row.fillMaxWidth().background(rowBackground),
        verticalAlignment = Alignment.CenterVertically) {
        val content = Modifier.weight(1f)
        val target = if (!enabled || action == HistoryRowAction.Select) content else content.combinedClickable(
            role = Role.Button, onClickLabel = if (action == HistoryRowAction.Open) tr(R.string.open_file) else tr(R.string.view_details),
            onLongClickLabel = if (toggle != null) tr(R.string.select_records) else null, onLongClick = toggle
        ) {
            if (action == HistoryRowAction.Open) open(FileAction.Open) else details = true
        }
        TransferContent(file, now, target, compact, missing = missing)
        Box(Modifier.padding(end = rowInset).size(rowActionSize), contentAlignment = Alignment.Center) {
            if (selecting) {
                Checkbox(checked = checked, onCheckedChange = null)
            } else {
                IconButton(onClick = { menu = true }, enabled = enabled, modifier = Modifier.fillMaxSize()) {
                    Icon(painterResource(R.drawable.ic_more), tr(R.string.more_for_named, file.name),
                        Modifier.size(18.dp), tint = colors.onSurfaceVariant)
                }
                BridgeDropdownMenu(expanded = enabled && menu, onDismissRequest = { menu = false }) {
                    if (action == HistoryRowAction.Open) {
                        DropdownMenuItem(text = { Text(tr(R.string.open_file)) }, onClick = { open(FileAction.Open) })
                        DropdownMenuItem(text = { Text(tr(R.string.open_with)) }, onClick = { open(FileAction.Choose) })
                        LocalHistorySend.current?.let { send ->
                            DropdownMenuItem(text = { Text(tr(R.string.history_send_to)) }, onClick = {
                                menu = false
                                send(HistoryBatch(listOf(file)))
                            })
                        }
                        DropdownMenuItem(text = { Text(tr(R.string.share)) }, onClick = { open(FileAction.Share) })
                        if (file.canSaveToGallery) DropdownMenuItem(text = { Text(tr(R.string.save_gallery)) }, onClick = {
                            menu = false
                            saveGallery(HistoryBatch(listOf(file)))
                        })
                    }
                    if (file.sent) LocalHistorySend.current?.let { send ->
                        DropdownMenuItem(text = { Text(tr(R.string.history_choose_again)) }, onClick = {
                            menu = false
                            send(HistoryBatch(listOf(file)))
                        })
                    }
                    DropdownMenuItem(text = { Text(tr(R.string.view_details)) }, onClick = {
                        menu = false
                        details = true
                    })
                    DropdownMenuItem(text = { Text(tr(R.string.delete_history), color = MaterialTheme.colorScheme.error) }, onClick = {
                        menu = false
                        deleting = true
                    })
                }
            }
        }
    }
    if (deleting) DeleteDialog(HistoryBatch(listOf(file)), allowFile = !missing) { deleting = false }
    if (details) {
        val reason = when {
            file.sent -> tr(R.string.sent_explanation)
            missing -> missingFile
            else -> null
        }
        val time = Instant.ofEpochMilli(file.completedAt).atZone(now.zone)
        val facts = buildString {
            append(tr(R.string.detail_pair, formatSize(file.size), DisplayDate.DATE_TIME.format(time)))
            file.route?.let { append(tr(R.string.history_connection, it.historyLabel())) }
            file.averageBytesPerSecond?.let { append(tr(R.string.average_speed, formatSpeed(it))) }
        }
        FileDetailsDialog(file.name, tr(R.string.history_peer, direction, file.historyPeer), facts,
            reason, ::open) { details = false }
    }
}

@Composable
private fun DeleteDialog(
    selection: HistoryBatch, allowFile: Boolean = false,
    onDeleted: () -> Unit = {}, close: () -> Unit
) {
    val file = if (selection.range == null) selection.rows.singleOrNull() else null
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var alsoFile by remember(file) { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<UiMessage?>(null) }
    val canDeleteFile = allowFile && file?.canDeleteFile == true
    val removeFile = canDeleteFile && alsoFile
    val colors = MaterialTheme.colorScheme
    BridgeConfirmDialog(
        onDismiss = { if (!busy) close() },
        title = when {
            removeFile -> tr(R.string.delete_file_record_title)
            file != null -> tr(R.string.delete_one_title)
            else -> qty(R.plurals.delete_records_title, selection.count)
        },
        confirmLabel = if (busy) tr(R.string.processing) else if (removeFile) tr(R.string.delete_record_file) else tr(R.string.delete_history),
        confirmEnabled = !busy,
        dismissEnabled = !busy,
        destructive = true,
        onConfirm = {
            busy = true
            scope.launch {
                var fileDeleted = false
                try {
                    withContext(Dispatchers.IO) {
                        if (removeFile) {
                            checkNotNull(file).deleteVerified(context.contentResolver)
                            fileDeleted = true
                        }
                        TransferHistory.get(context).remove(selection)
                    }
                    onDeleted()
                    close()
                } catch (e: kotlinx.coroutines.CancellationException) {
                    throw e
                } catch (e: Exception) {
                    Diagnostics.error(LogEvent.HISTORY_WRITE, e)
                    error = msg(when {
                        fileDeleted -> R.string.record_not_removed
                        removeFile -> R.string.file_not_deleted
                        else -> R.string.delete_record_failed
                    })
                    alsoFile = false
                    busy = false
                }
            }
        }
    ) {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            if (file != null) HistoryFileName(file.name)
            Text(if (removeFile) tr(R.string.delete_local_warning)
                else tr(R.string.keep_files))
            if (canDeleteFile) {
                Row(Modifier.fillMaxWidth().heightIn(min = 48.dp)
                    .toggleable(alsoFile, enabled = !busy, role = Role.Checkbox) { alsoFile = it },
                    verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(checked = alsoFile, onCheckedChange = null, enabled = !busy)
                    Text(tr(R.string.delete_download), Modifier.padding(start = 10.dp))
                }
            }
            error?.let { Text(it.render(), color = colors.error) }
        }
    }
}
