package com.flitkin.bridge

import android.util.LruCache
import android.widget.Toast
import androidx.activity.compose.BackHandler
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.retain.retain
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.layout.layout
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.zIndex
import androidx.core.content.edit
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal val LocalFolderDialog = staticCompositionLocalOf<MutableState<Boolean>?> { null }

@Composable
internal fun BridgeScreen(
    state: BridgeState, auto: Boolean, enhanced: Boolean, permitted: Boolean,
    unrestricted: Boolean, notifications: Boolean, transferRequests: Int,
    mode: RunMode, onMode: (RunMode) -> Unit, onSendStart: () -> Unit,
    onToggle: () -> Unit, onAuto: (Boolean) -> Unit, onEnhanced: (Boolean) -> Unit,
    onBattery: () -> Unit, onNotifications: () -> Unit,
    prepareIdentity: suspend (android.content.Context) -> Boolean = { app ->
        runCatching { Identity.create(app) }
            .onFailure { Diagnostics.error(LogEvent.IDENTITY, it) }.isSuccess
    }
) {
    var page by rememberSaveable { mutableStateOf(BridgePage.Home) }
    val folderDialog = remember { mutableStateOf(false) }
    LaunchedEffect(page) {
        if (page == BridgePage.Home) Bridge.onResumeCheck?.invoke()
    }
    val context = LocalContext.current
    val pages = rememberSaveableStateHolder()
    val history = remember { TransferHistory.get(context) }
    val unread by inboxFeedback.unread.collectAsStateWithLifecycle()
    val recent by remember { history.recent() }.collectRows()
    val firstPage = historyLoad(history, remember { HistoryQuery() }, 0)?.page
    val incomplete by remember { history.incomplete() }.collectRows()
    val checks = retain { ReceiptChecks() }
    var identityReady by retain { mutableStateOf<Boolean?>(null) }
    var welcome by rememberSaveable { mutableStateOf(false) }
    var welcomeChecked by rememberSaveable { mutableStateOf(false) }
    if ((page == BridgePage.Home || page == BridgePage.Folders) && identityReady != true) LaunchedEffect(Unit) {
        identityReady = withContext(Dispatchers.IO) { prepareIdentity(context.applicationContext) }
    }
    val historyScroll = rememberLazyListState()
    val trayScroll = rememberLazyListState()
    val folders = remember { FolderSession(context.applicationContext) }
    ObserveFolderMemory { folders.localThumbnails.evictAll() }
    LaunchedEffect(folders) {
        val saved = withContext(Dispatchers.IO) { PrivateFolders.trees(context.applicationContext) }
        if (folders.trees == null) folders.trees = saved
    }
    if (!state.enabled) SideEffect { folders.summaries.clear() }
    val homeScroll = rememberLazyListState()
    val settingsScroll = rememberScrollState()
    val store = remember { TrayStore.get(context) }
    val trayResult by remember { store.items() }.collectRows()
    val tray = trayResult?.rows
    val files = tray.orEmpty()
    val videoFrames = remember { LruCache<TrayItem, VideoFrame>(12) }
    LaunchedEffect(files) {
        for (item in videoFrames.snapshot().keys) if (item !in files) videoFrames.remove(item)
    }
    var selected by rememberSaveable { mutableStateOf(emptySet<Long>()) }
    val all = remember(files) { files.mapTo(linkedSetOf()) { it.id } }
    val checked = remember(selected, all) { selected.intersect(all) }
    val trayBatch = checked.ifEmpty { all }
    var oneShot by remember { mutableStateOf<ShotEntry?>(null) }
    var draft by retain { mutableStateOf<SendDraft?>(null) }
    var batch by rememberSaveable { mutableStateOf<Set<Long>?>(null) }
    val trayUpload = retain(batch) { mutableStateOf<FolderSend?>(null) }
    var leavingTray by rememberSaveable { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val stagedNotice = remember { SnackbarHostState() }
    val jobs by TrayImports.jobs.collectAsStateWithLifecycle()
    val review = jobs.firstOrNull()
    val progress = review?.progress?.collectAsStateWithLifecycle()
    val pairing by remember(review) { derivedStateOf { progress?.value?.step == ReviewStep.Pairing } }
    fun sendSheet(ids: Set<Long> = emptySet(), prepared: SendDraft? = null) {
        stagedNotice.currentSnackbarData?.dismiss()
        if (pairing) {
            review?.resumeReview()
            return
        }
        if (ids.isEmpty()) draft = prepared ?: SendDraft() else batch = ids
        if (!state.enabled && !state.busy) onSendStart()
    }
    fun showHome() {
        page = BridgePage.Home
        scope.launch { homeScroll.scrollToItem(0) }
    }
    fun home() {
        batch = null
        draft = null
        showHome()
    }
    if (leavingTray) LaunchedEffect(Unit) {
        // Let the activity draw Home before removing the sheet's separate window.
        withFrameNanos { }
        batch = null
        leavingTray = false
    }
    var addingToTray by rememberSaveable { mutableStateOf(false) }
    fun addFiles() { addingToTray = true }
    fun navigate(next: BridgePage) {
        if (next != page) page = next
        else scope.launch {
            when (next) {
                BridgePage.Home -> homeScroll.animateScrollToItem(0)
                BridgePage.Folders -> folders.activeScroll.animateScrollToItem(0)
                BridgePage.Tray -> trayScroll.animateScrollToItem(0)
                BridgePage.History -> historyScroll.animateScrollToItem(0)
                BridgePage.Settings -> settingsScroll.animateScrollTo(0)
            }
        }
    }
    fun back() {
        selected = emptySet()
        page = BridgePage.Home
    }
    BackHandler(enabled = page != BridgePage.Home, onBack = ::back)
    LaunchedEffect(identityReady) {
        if (welcomeChecked || identityReady != true) return@LaunchedEffect
        welcomeChecked = true
        val prefs = context.startup
        val hasDevices = Computers.all.value.isNotEmpty()
        if (hasDevices) {
            if (!prefs.getBoolean(WELCOME_DONE, false)) prefs.edit { putBoolean(WELCOME_DONE, true) }
        } else if (shouldShowWelcome(
            welcomeDone = prefs.getBoolean(WELCOME_DONE, false),
            identityReady = identityReady,
            hasDevices = false,
            bridgeEnabled = state.enabled,
            transferRequests = transferRequests,
            hasActiveOverlay = folderDialog.value || oneShot != null || draft != null ||
                batch != null || addingToTray || review != null
        )) {
            welcome = true
        }
    }
    LaunchedEffect(transferRequests) {
        if (transferRequests > 0) welcome = false
        if (transferRequests > 0 && !folderDialog.value && oneShot == null &&
            draft == null && batch == null && !addingToTray) home()
    }
    fun closeWelcome() {
        welcome = false
        context.startup.edit { putBoolean(WELCOME_DONE, true) }
    }
    BridgeTheme {
        val colors = MaterialTheme.colorScheme
        Surface(Modifier.fillMaxSize(), color = colors.background, contentColor = colors.onBackground) {
            val sendHistory = rememberHistorySend { sendSheet(prepared = it) }
            CompositionLocalProvider(LocalReceiptChecks provides checks, LocalFolderDialog provides folderDialog,
                LocalHistorySend provides sendHistory) {
                BridgeViewport { toolbar ->
                    Column(Modifier.widthIn(max = pageWidth).fillMaxSize()) {
                        when (page) {
                            BridgePage.Home -> pages.SaveableStateProvider("home") {
                                PairingPanel(state, homeScroll, identityReady, { sendSheet(prepared = SendDraft(it)) },
                                    permitted, onToggle, onSettings = { navigate(BridgePage.Settings) },
                                    onOneShot = { oneShot = it },
                                    traySummary = {
                                        val task by Outbox.state.collectAsStateWithLifecycle()
                                        TraySummary(files, task?.activeBatchId == null,
                                            onOpen = { navigate(BridgePage.Tray) }, onAdd = ::addFiles,
                                            onSend = { sendSheet(all) }, onOneShot = { oneShot = ShotEntry() }, sending = task)
                                    },
                                    onFolders = { peer ->
                                        folders.select(peer.pin)
                                        page = BridgePage.Folders
                                    },
                                    recent = recent?.rows.orEmpty(), unread = unread, onHistory = { navigate(BridgePage.History) }) {
                                    StatusPanel(state, mode, enhanced, permitted, onToggle)
                                    SendingPanel()
                                    UploadPanel()
                                    DownloadPanel()
                                    TrayProgress()
                                    if (state.receipt == Receipt.FAILED) Text(tr(R.string.receiving_failed),
                                        Modifier.padding(horizontal = 18.dp, vertical = 8.dp).semantics { liveRegion = LiveRegionMode.Polite },
                                        color = colors.error, style = MaterialTheme.typography.bodyMedium)
                                }
                            }
                            BridgePage.Folders -> FolderScreen(state, folders, onToggle, { navigate(BridgePage.Home) },
                                send = { file -> sendSheet(prepared = SendDraft().apply { documents = listOf(file) }) })
                            BridgePage.History -> pages.SaveableStateProvider("history") {
                                TransferHistoryScreen(historyScroll, history, ::showHome, firstPage,
                                    incomplete?.rows.orEmpty(), onBack = ::back)
                            }
                            BridgePage.Tray -> if (trayResult == null) BridgeHeader(tr(R.string.tray), ::back)
                                else TrayPanel(store, tray, trayScroll, checked, { selected = it },
                                    onAdd = ::addFiles, onSend = { sendSheet(trayBatch) }, onBack = ::back,
                                    videoFrames = videoFrames)
                            BridgePage.Settings -> SettingsScreen(
                                state, settingsScroll, notifications, unrestricted, mode, auto, enhanced,
                                onNotifications, onBattery, onMode, onAuto, onEnhanced, onBack = ::back
                            )
                        }
                    }
                    LaunchedEffect(page, unread) {
                        if (page == BridgePage.History && unread) inboxFeedback.read()
                    }
                    if (page in destinations) BridgeToolbar(page, files.size, { sendSheet() }, ::navigate, toolbar)
                    if (batch == null && draft == null)
                        SnackbarHost(stagedNotice, Modifier.align(Alignment.BottomCenter).padding(bottom = actionClearance))
                    if (!welcome && !folderDialog.value && oneShot == null && draft == null && batch == null &&
                        !addingToTray && stagedNotice.currentSnackbarData == null) InboxOverlay(
                        Modifier.align(Alignment.BottomCenter).padding(bottom = if (page in destinations) actionClearance else 16.dp),
                        showActive = page != BridgePage.History
                    )
                }
            }
            oneShot?.let { OneShotSheet(state, it, onSendStart) { oneShot = null } }
            if (addingToTray) TrayAddSheet { addingToTray = false }
            if (!pairing && trayResult != null) batch?.let { ids ->
                TraySendSheet(store, ids, files, trayUpload, onSendStart, home = {
                    if (page == BridgePage.Tray) {
                        leavingTray = true
                        showHome()
                    } else home()
                }, onDismiss = { batch = null })
            }
            if (!pairing) draft?.let {
                SendSheet(it, onSendStart, ::home, onDismiss = { draft = null },
                    trayCount = all.size, onTray = { draft = null; sendSheet(all) }, onStaged = { count ->
                        scope.launch {
                            stagedNotice.currentSnackbarData?.dismiss()
                            val result = stagedNotice.showSnackbar(qty(R.plurals.tray_added, count), tr(R.string.view),
                                duration = SnackbarDuration.Short)
                            if (result == SnackbarResult.ActionPerformed) navigate(BridgePage.Tray)
                        }
                    })
            }
            review?.let { request ->
                key(request) {
                    TrayCopyReview(request, onSendStart, ::showHome, onSent = {
                        if (draft?.staging === request) draft = null
                        showHome()
                    })
                }
            }
            ReceiveDialog()
            if (welcome) {
                WelcomeDialog(
                    firstRun = true,
                    bridgeEnabled = state.enabled,
                    bridgeBusy = state.busy,
                    permitted = permitted,
                    unrestricted = unrestricted,
                    onBattery = onBattery,
                    onEnable = {
                        closeWelcome()
                        if (!state.enabled && !state.busy) onToggle()
                    },
                    onDismiss = ::closeWelcome,
                    onOneShot = {
                        closeWelcome()
                        oneShot = ShotEntry()
                    }
                )
            }
        }
    }
}

@Composable
internal fun ProtectActivity() {
    DisposableEffect(Unit) {
        val work = Bridge.beginWork()
        onDispose { work?.close() }
    }
}

@Composable
private fun SendingPanel() {
    val task by Outbox.state.collectAsStateWithLifecycle()
    Column(Modifier.fillMaxWidth().animateContentSize()) {
        task?.takeUnless { it.instant || it.hiddenOnHome }?.let { HomeSendPanel(it, Outbox::hideFinished) }
    }
}

@Composable
internal fun HomeSendPanel(transfer: SendState, hide: (SendState) -> Unit) {
    if (transfer.outcome == null || transfer.failed || transfer.multi) {
        SendingPanel(transfer, Outbox::dismiss)
        return
    }
    val accessibility = LocalAccessibilityManager.current
    LaunchedEffect(transfer) {
        delay(maxOf(5000L, accessibility?.calculateRecommendedTimeoutMillis(5000, true, true, true) ?: 0L))
        hide(transfer)
    }
    val colors = MaterialTheme.colorScheme
    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)
        .background(colors.surface, RoundedCornerShape(18.dp)).padding(start = 14.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Icon(painterResource(R.drawable.ic_check), null, Modifier.size(18.dp), tint = colors.tertiary)
        Text(tr(R.string.detail_pair, transfer.result.orEmpty(), transfer.peer),
            Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite },
            style = MaterialTheme.typography.bodyMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
        IconButton(onClick = { hide(transfer) }) {
            Icon(painterResource(R.drawable.ic_close), tr(R.string.close), Modifier.size(20.dp),
                tint = colors.onSurfaceVariant)
        }
    }
}

@Composable
internal fun SendingPanel(transfer: SendState, dismiss: () -> Unit) {
    val active = transfer.outcome == null
    val problem = transfer.failed && !transfer.partial
    var expanded by remember(transfer.queueId) { mutableStateOf(false) }
    val panel = remember { BringIntoViewRequester() }
    LaunchedEffect(transfer.batchId, active) { if (active) panel.bringIntoView() }
    val colors = MaterialTheme.colorScheme
    Column(Modifier.bringIntoViewRequester(panel).fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp)
        .background(colors.surface, RoundedCornerShape(18.dp))
        .padding(start = 14.dp, end = 14.dp, bottom = 12.dp)) {
        HeaderRow(Modifier.fillMaxWidth(), leading = {
            val route = transfer.route.historyLabel()
            val title = when {
                !active && transfer.multi -> transfer.result ?: tr(R.string.delivery_results)
                transfer.multi -> tr(R.string.send_to, transfer.currentDelivery?.name ?: transfer.peer)
                active && transfer.stage == SendStage.SENDING -> tr(R.string.sending_via, route, transfer.peer)
                else -> tr(R.string.detail_pair, transfer.peer, route)
            }
            Row(Modifier.padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                if (!active) {
                    Icon(painterResource(when {
                        problem -> R.drawable.ic_issue
                        transfer.partial -> R.drawable.ic_history
                        else -> R.drawable.ic_check
                    }), if (problem) tr(R.string.transfer_incomplete) else null,
                        Modifier.size(18.dp), tint = if (problem) colors.error else colors.tertiary)
                    Spacer(Modifier.width(8.dp))
                }
                Text(title, Modifier.weight(1f, fill = false).semantics { if (!active) liveRegion = LiveRegionMode.Polite },
                    maxLines = if (active) 2 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis,
                    style = MaterialTheme.typography.titleSmall, color = if (active) colors.onSurfaceVariant else colors.onSurface)
            }
        }) {
            if (active) TextButton(onClick = { Outbox.cancel(transfer.batchId) },
                colors = ButtonDefaults.textButtonColors(contentColor = colors.onSurfaceVariant)) {
                Text(if (transfer.multi) tr(R.string.stop_all) else tr(R.string.stop_batch))
            } else IconButton(onClick = dismiss) {
                Icon(painterResource(R.drawable.ic_close), tr(R.string.close), Modifier.size(20.dp),
                    tint = colors.onSurfaceVariant)
            }
        }
        if (active) {
            SendingProgress(transfer)
        } else if (!transfer.multi) {
            Text(transfer.result.orEmpty(), modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
        }
        if (!active && !transfer.multi && transfer.canRetry) PendingFiles(transfer.pin, transfer.batchId) {}
        if (transfer.multi && active) {
            val confirmed = transfer.deliveries.sumOf { it.confirmed } + transfer.number - 1
            Text(tr(R.string.confirmed_batch, confirmed, transfer.deliveries.sumOf { it.total }),
                Modifier.padding(top = 3.dp), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            HorizontalDivider(Modifier.padding(top = 10.dp), color = colors.outlineVariant)
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                TextButton(onClick = { expanded = !expanded }, modifier = Modifier.semantics {
                    stateDescription = tr(if (expanded) R.string.expanded else R.string.collapsed)
                }) { Text(tr(R.string.other_recipients, transfer.deliveries.size - 1)) }
                TextButton(onClick = { Outbox.skip(transfer.batchId, transfer.pin) },
                    colors = ButtonDefaults.textButtonColors(contentColor = colors.onSurfaceVariant)) { Text(tr(R.string.skip)) }
            }
        }
        if (transfer.multi && (!active || expanded)) DeliveryResults(transfer)
    }
}

@Composable
private fun SendingProgress(transfer: SendState) {
    val colors = MaterialTheme.colorScheme
    val sending = transfer.stage == SendStage.SENDING
    val nameStyle = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.SemiBold, letterSpacing = 0.sp)
    val percentStyle = MaterialTheme.typography.titleLarge.copy(fontWeight = FontWeight.SemiBold, fontFeatureSettings = "'tnum' 1")
    val measurer = rememberTextMeasurer()
    val sample = measurer.measure(tr(R.string.percentage, 100), percentStyle, softWrap = false)
    val density = LocalDensity.current
    val width = with(density) { sample.size.width.toDp() }
    val nameSample = if (transfer.fileCount > 1 || transfer.multi) "M\nM" else "M"
    val height = with(density) {
        maxOf(sample.size.height, measurer.measure(nameSample, nameStyle).size.height).toDp()
    }
    Row(Modifier.fillMaxWidth().heightIn(min = height), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Box(Modifier.weight(1f)) {
            if (transfer.name.isNotEmpty()) {
                HistoryFileName(if (transfer.clipboard) tr(R.string.desktop_clipboard) else transfer.name, nameStyle)
            }
        }
        if (sending) {
            val percent = transfer.percentLabel()
            Text(percent, Modifier.widthIn(min = width).clearAndSetSemantics {
                text = AnnotatedString(tr(R.string.sent_progress, percent))
            }, style = percentStyle, textAlign = TextAlign.End, color = colors.tertiary)
        } else Spacer(Modifier.width(width))
    }
    val progress = transfer.size.takeIf { it > 0 }?.let { size -> { transfer.sent.toFloat() / size } }
    BridgeProgressBar(progress, Modifier.padding(vertical = 10.dp), height = 6.dp)
    val device = if (transfer.multi) tr(R.string.device_index, transfer.deviceNumber,
        transfer.deliveries.size, transfer.route.historyLabel()) else null
    val file = if (transfer.fileCount > 1 || transfer.multi) tr(R.string.file_index, transfer.fileNumber, transfer.fileCount) else null
    val detail = if (sending) transfer.speedLabel(::formatSpeed) else tr(transfer.stage.label)
    val style = MaterialTheme.typography.bodySmall.copy(color = colors.onSurfaceVariant, letterSpacing = 0.sp)
    val detailStyle = style.copy(fontWeight = FontWeight.Medium)
    val slot = remember(measurer, detailStyle, AppText.locale, density) {
        val labels = SendStage.entries.map { tr(it.label) } + tr(R.string.transfer_paused) + formatSpeed(999_000_000)
        val sizes = labels.map { measurer.measure(it, detailStyle, softWrap = false).size }
        with(density) {
            Modifier.sizeIn(minWidth = sizes.maxOf { it.width }.toDp(), minHeight = sizes.maxOf { it.height }.toDp())
        }
    }
    FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalArrangement = Arrangement.spacedBy(3.dp)) {
        if (file != null) {
            val label = if (device == null) file else tr(
                if (showRowIcons) R.string.detail_pair else R.string.detail_lines, device, file)
            Text(label, Modifier.padding(end = 12.dp), style = style)
        }
        Text(detail.orEmpty(), slot,
            style = detailStyle, textAlign = if (file == null) TextAlign.Start else TextAlign.End)
    }
}

@Composable
private fun DeliveryResults(transfer: SendState) {
    val context = LocalContext.current
    var retry by remember(transfer.batchId, transfer.canRetry) { mutableStateOf<Delivery?>(null) }
    if (transfer.canRetry) Text(tr(R.string.retry_window),
        style = MaterialTheme.typography.bodySmall)
    transfer.deliveries.forEach { row ->
        if (transfer.activeBatchId != null && row.pin == transfer.pin) return@forEach
        Row(Modifier.fillMaxWidth().padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text(row.name, style = MaterialTheme.typography.titleSmall)
                val detail = row.message ?: tr(R.string.send_queued)
                Text(if (row.outcome == null || row.confirmed < row.total && row.total > 1) detail
                    else tr(R.string.confirmed_count, row.confirmed, row.total, detail),
                    style = MaterialTheme.typography.bodySmall)
            }
            if (transfer.canRetry && row.confirmed < row.total) {
                TextButton(onClick = { retry = row }) { Text(tr(R.string.retry)) }
            }
        }
    }
    retry?.let { row ->
        BridgeConfirmDialog(
            onDismiss = { retry = null },
            title = tr(R.string.retry_send_title, row.name),
            confirmLabel = tr(R.string.retry),
            onConfirm = {
                retry = null
                if (!Outbox.retry(transfer.batchId, row.pin)) {
                    Toast.makeText(context, tr(R.string.retry_unavailable), Toast.LENGTH_LONG).show()
                }
            }
        ) { Text(qty(R.plurals.retry_unconfirmed, row.total - row.confirmed)) }
    }
}

@Composable
internal fun StatusPanel(state: BridgeState, mode: RunMode, enhanced: Boolean, permitted: Boolean, toggle: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val title = when {
        state.busy || state.receiving > 0 -> state.title
        state.enabled -> tr(R.string.receiving_on)
        else -> tr(R.string.receiving_off)
    }
    val modeHint = when (mode) {
        RunMode.TEMPORARY -> tr(R.string.start_temporary)
        RunMode.RESIDENT -> tr(R.string.start_resident)
    }
    val hint = state.error ?: when {
        !permitted -> tr(R.string.require_lan)
        state.receiving > 0 -> tr(R.string.stay_on)
        state.hotspot != null && state.phase == Phase.ONLINE -> tr(R.string.hotspot_encrypted)
        state.hotspot != null -> tr(R.string.join_hotspot)
        state.phase == Phase.OFF -> modeHint
        state.phase == Phase.WAITING && state.tailOnline.isNotEmpty() -> tr(R.string.tailscale_connected)
        state.phase == Phase.WAITING && state.tailConfigured -> tr(R.string.tailscale_on_send)
        state.phase == Phase.WAITING -> tr(R.string.join_wifi)
        state.phase == Phase.BINDING -> tr(R.string.connecting_lan)
        state.phase == Phase.LISTENING && state.mode == RunMode.TEMPORARY -> tr(R.string.idle_timeout)
        state.phase == Phase.LISTENING -> tr(R.string.resident_ready)
        state.mode == RunMode.TEMPORARY && state.phase == Phase.ONLINE -> tr(R.string.temporary_ready)
        state.phase == Phase.ONLINE -> if (enhanced) tr(R.string.encrypted_screen_off) else tr(R.string.encrypted_on_demand)
        state.phase == Phase.STARTING -> tr(R.string.preparing_connection)
        else -> tr(R.string.disconnecting)
    }
    val titleStyle = MaterialTheme.typography.titleMedium.copy(fontSize = 17.sp, lineHeight = 23.sp,
        fontWeight = FontWeight.Bold, color = colors.onSurface)
    val hintStyle = MaterialTheme.typography.bodySmall.copy(fontSize = 12.sp, lineHeight = 16.sp,
        letterSpacing = 0.sp, color = if (state.error != null) colors.error else colors.onSurfaceVariant)
    val gap = 2.dp
    val measurer = rememberTextMeasurer()
    val separator = tr(R.string.list_separator)
    val stacked = !showRowIcons
    val waitingHint = tr(if (mode == RunMode.TEMPORARY) R.string.idle_timeout else R.string.join_wifi)
    val centered = Modifier.layout { measurable, constraints ->
        val available = constraints.copy(minHeight = 0)
        val content = measurable.measure(available)
        val titleHeight = maxOf(measurer.measure(title, titleStyle).size.height,
            if (stacked) bridgeSwitchHeight.roundToPx() else 0)
        val sample = if (measurer.measure(modeHint, hintStyle).size.width > available.maxWidth)
            modeHint.replace(separator, "\n") else modeHint
        val hintHeight = maxOf(
            measurer.measure(sample, hintStyle, constraints = available).size.height,
            measurer.measure(waitingHint, hintStyle, constraints = available).size.height
        )
        val minimum = titleHeight + gap.roundToPx() + hintHeight
        val height = constraints.constrainHeight(maxOf(minimum, content.height))
        layout(content.width, height) { content.placeRelative(0, (height - content.height) / 2) }
    }
    val badge = bridgeBadges.running
    val progress by animateFloatAsState(if (state.enabled) 1f else 0f, switchMotion, label = "Reception")
    val dark = LocalAppearance.current.isDark()
    val gradient = remember(badge, colors, dark) {
        val accent = lerp(badge.container, colors.tertiaryContainer, if (dark) 0.06f else 0.2f)
        Brush.horizontalGradient(0f to badge.container, 0.55f to badge.container, 1f to accent)
    }
    InfoRow(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 3.dp)
        .shadow(1.dp, RoundedCornerShape(18.dp)).background(colors.surface)
        .drawBehind {
            drawRect(gradient, alpha = progress)
        }.toggleable(state.enabled, enabled = !state.busy, role = Role.Switch, onValueChange = { toggle() })
        .heightIn(min = 68.dp).padding(horizontal = 13.dp, vertical = 10.dp),
        leading = {
            Box(Modifier.padding(end = 10.dp).size(40.dp)
                .background(lerp(colors.surfaceContainer, colors.surface, progress), CircleShape),
                contentAlignment = Alignment.Center) {
                Icon(painterResource(R.drawable.ic_download), null, Modifier.size(22.dp),
                    tint = lerp(colors.secondary, badge.icon, progress))
            }
        },
        verticalSpacing = gap, contentModifier = centered,
        title = {
            Text(title, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = titleStyle)
        }, summary = {
            val split = if (" · " in hint) " · " else separator
            if (state.error == null && split in hint) {
                AdaptiveLabel(hint, hint.replace(split, "\n"), hintStyle)
            } else Text(hint, style = hintStyle)
        }) {
        BridgeSwitch(state.enabled, Modifier.zIndex(-1f).drawBehind {
            if (progress > 0f) {
                val x = if (layoutDirection == LayoutDirection.Ltr) size.width - center.y else center.y
                val origin = Offset(x, center.y)
                val stroke = Stroke(width = 1.dp.toPx())
                for (i in 0..3) {
                    val radius = (39 + i * 19).dp.toPx() * (0.83f + 0.17f * progress)
                    drawCircle(colors.surface, radius, origin, alpha = progress * (0.95f - i * 0.19f), style = stroke)
                }
            }
        })
    }
}
