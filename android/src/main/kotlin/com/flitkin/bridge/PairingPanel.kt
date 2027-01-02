package com.flitkin.bridge

import android.os.SystemClock.elapsedRealtime
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts.PickVisualMedia
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.SecureFlagPolicy
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.google.zxing.BarcodeFormat
import com.journeyapps.barcodescanner.BarcodeEncoder
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private enum class PairStage { Add, Nearby, Manual, Pairing, Invitation, Issue, Tail }

@Composable
internal fun PairingPanel(
    state: BridgeState, scroll: LazyListState, identityReady: Boolean?,
    onSend: (Computer) -> Unit, permitted: Boolean, onEnable: () -> Unit,
    onSettings: () -> Unit, traySummary: @Composable () -> Unit, onFolders: (Computer) -> Unit,
    recent: List<RecentTransfer>, onHistory: () -> Unit,
    onOneShot: ((ShotEntry) -> Unit)? = null, unread: Boolean = false,
    status: @Composable () -> Unit
) {
    val app = LocalContext.current.applicationContext
    val scope = rememberCoroutineScope()
    val computers by Computers.all.collectAsStateWithLifecycle()
    val secureDialog = DialogProperties(securePolicy = SecureFlagPolicy.SecureOn)
    var pairing by remember { mutableStateOf<Pairing?>(null) }
    var invitation by remember { mutableStateOf<PhoneInvitation?>(null) }
    var editing by remember { mutableStateOf<Pair<PeerStatus, DeviceManageStart>?>(null) }
    var message by remember { mutableStateOf<UiMessage?>(null) }
    val accessibility = LocalAccessibilityManager.current
    fun showSuccess(notice: UiMessage) {
        message = notice
        scope.launch {
            delay(accessibility?.calculateRecommendedTimeoutMillis(5000, false, true, false) ?: 5000)
            if (message === notice) message = null
        }
    }
    var issue by remember { mutableStateOf<PairIssue?>(null) }
    val ready = identityReady == true
    var recovering by remember { mutableStateOf(false) }
    var manual by remember { mutableStateOf(false) }
    var tail by remember { mutableStateOf(false) }
    var tailQr by remember { mutableStateOf<TailQr?>(null) }
    var finding by remember { mutableStateOf(false) }
    var nearbyFromMenu by remember { mutableStateOf(true) }
    var selected by remember { mutableStateOf<LocalEndpoint?>(null) }
    var picking by remember { mutableStateOf(false) }
    var adding by rememberSaveable { mutableStateOf(false) }
    var cameraDenied by rememberSaveable { mutableStateOf(false) }
    fun handleCode(text: String, camera: Boolean) {
        val retry = if (camera) PairRetry.SCAN else PairRetry.PHOTO
        when {
            text.startsWith("flitkin-tail:") -> {
                message = null
                val qr = runCatching { TailQr.parse(text) }.getOrNull()
                if (qr == null) issue = PairIssue(msg(R.string.invalid_qr), msg(R.string.tail_bad_qr), retry)
                else { tailQr = qr; tail = true }
            }
            text.startsWith("FKT1|") && onOneShot != null -> {
                message = null
                adding = false
                issue = null
                onOneShot(ShotEntry(text))
            }
            state.ip4.isEmpty() || !state.enabled -> issue = PairIssue(msg(R.string.pair_wifi), msg(R.string.tail_pair_steps), retry)
            text.startsWith("FKR1|") -> {
                recovering = true
                message = msg(R.string.verifying_computer)
                scope.launch {
                    var parsed = false
                    try {
                        val ticket = NearbyTicket.qr(text, System.currentTimeMillis() / 1000)
                        parsed = true
                        showSuccess(msg(R.string.lan_verified, app.reconnectNearby(ticket, LanStage.QR)))
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: NearbyError) {
                        message = null
                        issue = PairIssue(msg(R.string.reconnect_incomplete), e.detail, retry)
                    } catch (e: Exception) {
                        if (!parsed) Diagnostics.warn(LogEvent.INVITE, e)
                        message = null
                        issue = PairIssue(msg(R.string.invalid_reconnect), msg(R.string.refresh_reconnect), retry)
                    } finally { recovering = false }
                }
            }
            else -> {
                message = null
                runCatching { Invitation.parse(text, System.currentTimeMillis() / 1000) }
                    .onSuccess { pairing = Pairing(it, camera) }
                    .onFailure {
                        Diagnostics.warn(LogEvent.INVITE, it)
                        issue = PairIssue(msg(R.string.invalid_qr), msg(R.string.refresh_qr), retry)
                    }
            }
        }
    }
    val scanner = rememberQrScanner(R.string.scan_pairing, onDenied = {
        cameraDenied = true
        adding = true
    }) { handleCode(it, true) }
    val scanning = scanner.scanning
    if (scanning || pairing?.camera == true || invitation != null) ProtectActivity()
    val photo = rememberLauncherForActivityResult(PickVisualMedia()) { uri ->
        if (uri == null) picking = false else scope.launch {
            try {
                val text = withContext(Dispatchers.IO) { readPairImage(app.contentResolver, uri) }
                if (text != null) handleCode(text, false) else
                    issue = PairIssue(msg(R.string.code_not_found), msg(R.string.one_qr), PairRetry.PHOTO)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.PAIR, e)
                issue = PairIssue(msg(R.string.photo_unreadable), msg(R.string.choose_clear_qr), PairRetry.PHOTO)
            } finally { picking = false }
        }
    }
    fun choosePhoto() {
        message = null
        picking = true
        photo.launch(PickVisualMediaRequest(PickVisualMedia.ImageOnly))
    }

    val accepting by Outbox.ready.collectAsStateWithLifecycle()
    val task by Outbox.state.collectAsStateWithLifecycle()
    val colors = MaterialTheme.colorScheme
    val canScan = ready && !recovering && !picking && !scanning && !tail && pairing == null && invitation == null
    val canDiscover = canScan && state.enabled && !state.busy && state.phase != Phase.BINDING
    val canPair = canDiscover && state.ip4.isNotEmpty()
    fun scanCode() {
        message = null
        adding = false
        cameraDenied = false
        scanner.launch()
    }
    fun showCode() {
        message = null
        invitation = PhoneInvitation(state.ip4)
    }

    val addDevice = {
        cameraDenied = false
        nearbyFromMenu = true
        adding = true
    }
    val findNearby = {
        nearbyFromMenu = false
        message = null
        finding = true
    }
    BridgeHeader(null, home = true) {
        IconButton(onClick = onHistory, modifier = Modifier.size(48.dp).semantics {
            if (unread) stateDescription = tr(R.string.new_arrival)
        }) {
            BadgedBox(badge = { if (unread) Badge(containerColor = MaterialTheme.colorScheme.tertiary) }) {
                Icon(painterResource(R.drawable.ic_history), tr(R.string.transfer_history))
            }
        }
        IconButton(onClick = onSettings) { Icon(painterResource(R.drawable.ic_settings), tr(R.string.settings)) }
    }

    val nearby = rememberNearbyDiscovery(state, computers, accepting,
        canPair && issue == null && !adding && !manual && !finding && editing == null && state.receiving == 0 && task?.activeBatchId == null)
    val firstDevice = ready && computers.isEmpty()
    DeviceList(scroll, state, computers, accepting, nearby, task?.activeBatchId != null,
        { editing = it to DeviceManageStart.Overview }, onSend, recent, onHistory, onFolders, traySummary,
        onAdd = if (firstDevice || identityReady == null) null else addDevice,
        onManageAction = { device, start -> editing = device to start },
        onConnect = onEnable, onNearby = findNearby.takeIf { computers.isNotEmpty() }, canDiscover = canDiscover) {
        status()
        val notice = if (identityReady == false) tr(R.string.identity_failed) else message?.render()
        notice?.let { Text(it, Modifier.padding(horizontal = 18.dp, vertical = 6.dp)
            .semantics { liveRegion = LiveRegionMode.Polite },
            style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant) }
        if (firstDevice) FirstDevice(state, permitted, canDiscover, canPair, onEnable, findNearby, addDevice)
    }

    val stage = when {
        issue != null -> PairStage.Issue
        pairing != null -> PairStage.Pairing
        invitation != null -> PairStage.Invitation
        tail -> PairStage.Tail
        manual -> PairStage.Manual
        finding -> PairStage.Nearby
        adding -> PairStage.Add
        else -> null
    }
    fun closeWizard() {
        pairing?.cancel()
        pairing = null
        invitation?.close()
        invitation = null
        issue = null
        manual = false
        tail = false
        tailQr = null
        selected = null
        finding = false
        adding = false
    }
    if (stage != null) {
        val secureSheet = stage == PairStage.Tail || stage == PairStage.Invitation || (stage == PairStage.Pairing && pairing?.camera != false)
        BridgeSheet(onDismiss = ::closeWizard, secure = secureSheet) {
            key(stage) {
                when (stage) {
                    PairStage.Add -> Column(
                        Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
                            .padding(horizontal = 22.dp).padding(bottom = 24.dp),
                        verticalArrangement = Arrangement.spacedBy(12.dp)
                    ) {
                        TaskSheetHeader(tr(R.string.add_device), ::closeWizard)
                        @Composable fun TailAction() {
                            OutlinedButton(onClick = { adding = false; tail = true }, enabled = canScan,
                                modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                                Text(tr(R.string.tail_pair_action))
                            }
                        }
                        if (!canPair) {
                            TailAction()
                            Surface(
                                Modifier.fillMaxWidth(),
                                shape = RoundedCornerShape(18.dp),
                                color = colors.surfaceContainer
                            ) {
                                Column(Modifier.padding(14.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        if (showRowIcons) LeadingBadge(R.drawable.ic_wifi, colors.secondary, 36.dp, container = colors.surface)
                                        Text(tr(R.string.pair_wifi), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium,
                                            color = colors.onSurfaceVariant)
                                    }
                                    if (!state.enabled) Button(
                                        onClick = onEnable,
                                        enabled = !state.busy,
                                        shape = RoundedCornerShape(14.dp),
                                        modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
                                    ) {
                                        Text(if (permitted) tr(R.string.enable_bridge) else tr(R.string.allow_lan))
                                    }
                                }
                            }
                        }
                        if (cameraDenied && canScan) CameraPermissionNotice(R.string.pair_allow_camera, ::scanCode)
                        PairingActions(
                            canPair,
                            onScan = ::scanCode,
                            onShow = { adding = false; showCode() },
                            onManual = { adding = false; selected = null; manual = true },
                            onPhoto = { adding = false; choosePhoto() },
                            onNearby = { adding = false; finding = true },
                            canDiscover = canDiscover, canPhoto = canScan
                        )
                        if (canPair) TailAction()
                    }
                    PairStage.Tail -> TailPairContent(tailQr, computers, ::closeWizard,
                        back = { tail = false; tailQr = null; adding = true }) { peer, qr ->
                        val device = state.pairedStatuses(computers, accepting).singleOrNull { it.peer == peer }
                        closeWizard()
                        if (device != null && peer.permanent && !peer.mobile) {
                            tailQr = qr
                            editing = device to DeviceManageStart.Connection
                        }
                    }
                    PairStage.Nearby -> LocalPairContent(
                        state = state,
                        dismiss = { finding = false },
                        onBack = if (nearbyFromMenu) ({ finding = false; adding = true }) else null
                    ) { endpoint ->
                        selected = endpoint
                        finding = false
                        manual = true
                    }
                    PairStage.Manual -> PairInputContent(
                        enabled = canPair,
                        dismiss = { manual = false; selected = null },
                        endpoint = selected,
                        onBack = {
                            val fromNearby = selected != null
                            manual = false
                            selected = null
                            if (fromNearby) finding = true else adding = true
                        }
                    ) { join ->
                        manual = false
                        selected = null
                        message = null
                        pairing = Pairing(join)
                    }
                    PairStage.Pairing -> pairing?.let { activeTask ->
                        PairingProgressSheetContent(
                            task = activeTask,
                            onSuccess = {
                                if (pairing === activeTask) {
                                    showSuccess(msg(R.string.paired_verified))
                                    pairing = null
                                }
                            },
                            onError = { error, approved ->
                                if (pairing === activeTask) {
                                    issue = activeTask.issue(error, Bridge.state.value.ip6.isNotEmpty(), approved)
                                    pairing = null
                                }
                            },
                            onCancel = { activeTask.cancel(); pairing = null }
                        )
                    }
                    PairStage.Invitation -> invitation?.let { activeInvite ->
                        InvitationSheetContent(
                            task = activeInvite,
                            ip4 = state.ip4,
                            onSuccess = {
                                if (invitation === activeInvite) {
                                    showSuccess(msg(R.string.paired_verified))
                                    invitation = null
                                }
                            },
                            onFailure = {
                                if (invitation === activeInvite) {
                                    issue = PairIssue(msg(R.string.invite_ended), msg(R.string.regenerate_qr), PairRetry.INVITE)
                                    invitation = null
                                }
                            },
                            onCancel = { activeInvite.close(); invitation = null }
                        )
                    }
                    PairStage.Issue -> issue?.let { problem ->
                        val canRetry = when (problem.retry) {
                            PairRetry.SCAN, PairRetry.PHOTO -> canScan
                            PairRetry.NEARBY -> canDiscover
                            else -> canPair
                        }
                        PairIssueContent(problem, canRetry, dismiss = { issue = null }) {
                            issue = null
                            when (problem.retry) {
                                PairRetry.SCAN -> scanCode()
                                PairRetry.PHOTO -> choosePhoto()
                                PairRetry.MANUAL -> manual = true
                                PairRetry.NEARBY -> finding = true
                                PairRetry.INVITE -> showCode()
                            }
                        }
                    }
                }
            }
        }
    }

    editing?.let { (device, manageStart) ->
        val current = computers.firstOrNull { it.pin == device.peer.pin }
        DeviceManageSheet(device, current, state, accepting,
            task?.takeIf { it.pin == device.peer.pin && it.activeBatchId != null },
            onFolders = { editing = null; tailQr = null; onFolders(it) },
            onDismiss = { editing = null; tailQr = null }, onSaved = { removed ->
                if (removed) showSuccess(msg(R.string.unpaired)) else message = null
                editing = null
                tailQr = null
            }, start = manageStart, tailQr = tailQr)
    }
}

@Composable
private fun PairStepBar(nearby: Boolean, confirming: Boolean) {
    if (!nearby) return
    val colors = MaterialTheme.colorScheme
    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
        @Composable fun Pill(text: String, active: Boolean, done: Boolean) {
            Surface(
                shape = CircleShape,
                color = if (active) colors.primaryContainer else colors.surfaceContainer
            ) {
                Text(
                    text,
                    Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                    style = MaterialTheme.typography.labelSmall,
                    fontWeight = if (active) FontWeight.Bold else FontWeight.Medium,
                    color = when {
                        active -> colors.onPrimaryContainer
                        done -> colors.tertiary
                        else -> colors.onSurfaceVariant
                    }
                )
            }
        }
        Pill(tr(R.string.discovered_step), active = false, done = true)
        Text("›", color = colors.onSurfaceVariant, style = MaterialTheme.typography.labelSmall)
        Pill(tr(R.string.code_step), active = false, done = true)
        Text("›", color = colors.onSurfaceVariant, style = MaterialTheme.typography.labelSmall)
        Pill(if (confirming) tr(R.string.trust_step) else tr(R.string.connecting_step), active = true, done = false)
    }
}

@Composable
internal fun ConfirmCodeCard(code: String) {
    val colors = MaterialTheme.colorScheme
    Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
        Text(
            code.chunked(3).joinToString(" "),
            Modifier.fillMaxWidth().padding(vertical = 16.dp),
            textAlign = TextAlign.Center,
            fontFamily = FontFamily.Monospace,
            style = MaterialTheme.typography.headlineLarge,
            fontWeight = FontWeight.Bold,
            letterSpacing = 4.sp
        )
    }
}

@Composable
private fun PairingProgressSheetContent(
    task: Pairing,
    onSuccess: () -> Unit,
    onError: (Throwable, Boolean) -> Unit,
    onCancel: () -> Unit
) {
    val app = LocalContext.current.applicationContext
    val colors = MaterialTheme.colorScheme
    var name by remember(task) { mutableStateOf(task.initialName) }
    var code by remember(task) { mutableStateOf<String?>(null) }
    var paired by remember(task) { mutableStateOf(false) }
    var permanent by remember(task) { mutableStateOf(false) }
    var approved by remember(task) { mutableStateOf(false) }
    DisposableEffect(task) { onDispose { task.cancel() } }
    LaunchedEffect(task) {
        val result = runCatching {
            withContext(Dispatchers.IO) {
                task.connect(app) { peer, value, known ->
                    app.mainExecutor.execute { name = peer; paired = known; code = value }
                }
            }
        }
        val error = result.exceptionOrNull()
        if (error == null) onSuccess() else onError(error, approved)
    }
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
            .padding(horizontal = 22.dp).padding(bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        TaskSheetHeader(if (code != null && !approved) tr(R.string.compare_code) else name, onCancel)
        PairStepBar(task.nearby, code != null)
        Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
            Row(Modifier.padding(14.dp), verticalAlignment = Alignment.CenterVertically) {
                if (showRowIcons) LeadingBadge(if (task.mobile) R.drawable.ic_phone else R.drawable.ic_computer,
                    colors.primary, deviceIconSize, container = colors.surface)
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(name, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
                    Text(
                        when {
                            approved -> tr(R.string.awaiting_verification)
                            code == null -> if (task.dual) tr(R.string.trying_dual) else tr(R.string.connecting_via, task.protocol)
                            task.dual -> tr(R.string.encrypted_via, task.protocol)
                            else -> tr(R.string.compare_digits)
                        },
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant
                    )
                }
            }
        }
        when {
            approved -> BridgeProgressBar()
            code == null -> BridgeProgressBar()
            else -> {
                ConfirmCodeCard(code.orEmpty())
                TrustChoice(permanent, paired) { permanent = it }
            }
        }
        Row(Modifier.fillMaxWidth().padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            OutlinedButton(
                onClick = onCancel,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.weight(1f).heightIn(min = 48.dp)
            ) {
                Text(tr(R.string.cancel))
            }
            if (code != null && !approved) {
                Button(
                    onClick = { approved = true; task.approve(permanent) },
                    shape = RoundedCornerShape(14.dp),
                    modifier = Modifier.weight(1.5f).heightIn(min = 48.dp)
                ) { Text(tr(R.string.pair_match)) }
            }
        }
    }
}

@Composable
private fun InvitationSheetContent(
    task: PhoneInvitation,
    ip4: String,
    onSuccess: () -> Unit,
    onFailure: () -> Unit,
    onCancel: () -> Unit
) {
    val app = LocalContext.current.applicationContext
    val colors = MaterialTheme.colorScheme
    var bitmap by remember(task) { mutableStateOf<androidx.compose.ui.graphics.ImageBitmap?>(null) }
    var scanner by remember(task) { mutableStateOf<String?>(null) }
    var code by remember(task) { mutableStateOf<String?>(null) }
    var paired by remember(task) { mutableStateOf(false) }
    var permanent by remember(task) { mutableStateOf(false) }
    var approved by remember(task) { mutableStateOf(false) }
    DisposableEffect(task, ip4) { onDispose { task.close() } }
    LaunchedEffect(task) {
        val result = runCatching {
            withContext(Dispatchers.IO) {
                task.run(app, { text ->
                    val qr = BarcodeEncoder().encodeBitmap(text, BarcodeFormat.QR_CODE, 768, 768)
                    app.mainExecutor.execute { bitmap = qr.asImageBitmap() }
                }) { name, value, known -> app.mainExecutor.execute { scanner = name; paired = known; code = value } }
            }
        }
        if (result.isSuccess) onSuccess() else onFailure()
    }
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
            .padding(horizontal = 22.dp).padding(bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        TaskSheetHeader(scanner ?: tr(R.string.my_qr), onCancel)
        when {
            approved -> {
                Text(tr(R.string.awaiting_verification), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                BridgeProgressBar()
            }
            code != null -> {
                Text(tr(R.string.compare_digits_hint), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                ConfirmCodeCard(code.orEmpty())
                TrustChoice(permanent, paired) { permanent = it }
            }
            bitmap == null -> {
                Text(tr(R.string.generating_qr), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                BridgeProgressBar()
            }
            else -> {
                Surface(
                    Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                    shape = RoundedCornerShape(20.dp),
                    color = androidx.compose.ui.graphics.Color.White,
                    border = BorderStroke(1.dp, colors.outlineVariant)
                ) {
                    Image(checkNotNull(bitmap), tr(R.string.pairing_qr),
                        Modifier.fillMaxWidth().padding(14.dp).aspectRatio(1f))
                }
                BridgeSheetNotice(tr(R.string.qr_expiration))
            }
        }
        Row(Modifier.fillMaxWidth().padding(top = 4.dp), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            OutlinedButton(
                onClick = onCancel,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.weight(1f).heightIn(min = 48.dp)
            ) {
                Text(tr(R.string.cancel))
            }
            if (code != null && !approved) {
                Button(
                    onClick = { approved = true; task.approve(permanent) },
                    shape = RoundedCornerShape(14.dp),
                    modifier = Modifier.weight(1.5f).heightIn(min = 48.dp)
                ) { Text(tr(R.string.pair_match)) }
            }
        }
    }
}

@Composable
private fun NearbyLabel(label: String) {
    if (showRowIcons) {
        Icon(painterResource(R.drawable.ic_wifi), null, Modifier.size(20.dp))
        Spacer(Modifier.width(8.dp))
    }
    Text(label, textAlign = TextAlign.Center, fontWeight = FontWeight.SemiBold)
}

@Composable
private fun FirstDevice(
    state: BridgeState, permitted: Boolean, canDiscover: Boolean, canPair: Boolean, enable: () -> Unit,
    findNearby: () -> Unit, add: () -> Unit
) {
    val colors = MaterialTheme.colorScheme
    val hint = when {
        canPair -> R.string.scan_or_nearby
        canDiscover -> R.string.nearby_offline
        state.enabled && (state.phase == Phase.BINDING || state.errorId != null) -> R.string.pair_waiting
        else -> R.string.join_to_pair
    }
    Surface(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp), shape = RoundedCornerShape(22.dp)) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 22.dp, vertical = if (showRowIcons) 24.dp else 14.dp),
            horizontalAlignment = Alignment.CenterHorizontally) {
            if (showRowIcons) PairDevicesIllustration()
            Text(tr(R.string.add_first), Modifier.padding(top = if (showRowIcons) 12.dp else 0.dp).semantics { heading() },
                style = MaterialTheme.typography.titleLarge.copy(lineBreak = LineBreak.Heading),
                fontWeight = FontWeight.SemiBold, textAlign = TextAlign.Center)
            if (showRowIcons || !canPair) Text(tr(hint), Modifier.widthIn(max = 312.dp).padding(top = 8.dp, bottom = 18.dp),
                style = MaterialTheme.typography.bodyMedium.copy(lineBreak = LineBreak.Heading),
                textAlign = TextAlign.Center, color = colors.onSurfaceVariant)
            else Spacer(Modifier.height(12.dp))
            if (state.enabled) {
                Button(onClick = findNearby, enabled = canDiscover, modifier = Modifier.heightIn(min = 48.dp)) {
                    NearbyLabel(tr(R.string.nearby_devices))
                }
            } else {
                Button(onClick = enable, enabled = !state.busy, modifier = Modifier.heightIn(min = 48.dp)) {
                    Text(tr(if (permitted) R.string.enable_bridge else R.string.allow_lan), textAlign = TextAlign.Center)
                }
            }
            TextButton(onClick = add, modifier = Modifier.heightIn(min = 48.dp)) {
                Text(tr(R.string.more_pairing_methods), textAlign = TextAlign.Center)
            }
        }
    }
}

@Composable
internal fun PairingActions(enabled: Boolean, onScan: () -> Unit, onShow: () -> Unit,
                           onManual: () -> Unit, onPhoto: () -> Unit, onNearby: () -> Unit, canDiscover: Boolean = enabled,
                           canPhoto: Boolean = enabled) {
    val colors = MaterialTheme.colorScheme
    val badges = bridgeBadges
    val alpha = if (enabled) 1f else 0.45f
    @Composable fun PrimaryTile(
        icon: Int,
        label: String,
        subtitle: String,
        accent: Boolean,
        modifier: Modifier,
        click: () -> Unit
    ) {
        val container = if (accent && enabled) colors.primaryContainer else colors.surfaceContainer
        val content = if (accent && enabled) colors.onPrimaryContainer else colors.onSurface
        val badgeTint = if (accent) colors.tertiary else colors.primary
        val badgeBg = if (accent && enabled) colors.surface.copy(alpha = 0.78f) else colors.surface
        Surface(
            onClick = click,
            enabled = enabled,
            modifier = modifier,
            shape = RoundedCornerShape(20.dp),
            color = container,
            contentColor = content
        ) {
            Column(
                Modifier.fillMaxWidth().padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                if (showRowIcons) RowBadge(icon, badgeTint.copy(alpha = alpha), 40.dp, container = badgeBg.copy(alpha = badgeBg.alpha * alpha))
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(
                        label,
                        style = MaterialTheme.typography.titleSmall,
                        fontWeight = FontWeight.SemiBold,
                        color = if (enabled) content else colors.onSurfaceVariant
                    )
                    Text(
                        subtitle,
                        style = MaterialTheme.typography.bodySmall,
                        color = if (accent && enabled) colors.onPrimaryContainer else colors.onSurfaceVariant
                    )
                }
            }
        }
    }
    if (showRowIcons) {
        Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            PrimaryTile(R.drawable.ic_scan, tr(R.string.scan), tr(R.string.scan_subtitle),
                accent = true, modifier = Modifier.weight(1f).fillMaxHeight(), click = onScan)
            PrimaryTile(R.drawable.ic_qr, tr(R.string.my_qr), tr(R.string.my_qr_subtitle),
                accent = false, modifier = Modifier.weight(1f).fillMaxHeight(), click = onShow)
        }
    } else {
        Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            PrimaryTile(R.drawable.ic_scan, tr(R.string.scan), tr(R.string.scan_subtitle),
                accent = true, modifier = Modifier.fillMaxWidth(), click = onScan)
            PrimaryTile(R.drawable.ic_qr, tr(R.string.my_qr), tr(R.string.my_qr_subtitle),
                accent = false, modifier = Modifier.fillMaxWidth(), click = onShow)
        }
    }
    val dividerStart = if (showRowIcons) 14.dp + listLeadingWidth else 14.dp
    Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer) {
        Column(Modifier.fillMaxWidth().padding(vertical = 4.dp)) {
            SheetActionRow(
                icon = R.drawable.ic_wifi,
                tint = badges.running.icon,
                title = tr(R.string.nearby_devices),
                summary = tr(R.string.nearby_subtitle),
                enabled = canDiscover,
                onClick = onNearby
            )
            HorizontalDivider(Modifier.padding(start = dividerStart, end = 14.dp), color = colors.outlineVariant)
            SheetActionRow(
                icon = R.drawable.ic_edit,
                tint = colors.primary,
                title = tr(R.string.enter_code),
                summary = tr(R.string.enter_code_subtitle),
                enabled = enabled,
                onClick = onManual
            )
            HorizontalDivider(Modifier.padding(start = dividerStart, end = 14.dp), color = colors.outlineVariant)
            SheetActionRow(
                icon = R.drawable.ic_photo,
                tint = colors.secondary,
                title = tr(R.string.scan_photo),
                summary = tr(R.string.scan_photo_subtitle),
                enabled = canPhoto,
                onClick = onPhoto
            )
        }
    }
}

private data class HomeDevice(val status: PeerStatus, val recovery: RecoveryRow?, val inbox: InboxWaitState?,
                              val folderPresent: Boolean) {
    val offline get() = !status.canSend && !status.online && recovery?.pending != true
    val priority get() = when {
        // Browsing borrows the inbox. Preserve its rank without enabling sends.
        folderPresent || (status.canSend && status.online) -> 0
        status.canSend -> 1
        !offline -> 2
        else -> 3
    }
}

// Only the order is frozen while each surface is open. Actions always use the current peer state.
@Composable
private fun rememberDeviceOrder(devices: Map<String, HomeDevice>, recent: List<RecentTransfer>): List<String> =
    remember(devices.keys) {
        val used = recent.mapNotNull { it.latest.devicePin }.distinct().withIndex().associate { it.value to it.index }
        devices.entries.sortedWith(compareBy({ it.value.priority }, { used[it.key] ?: Int.MAX_VALUE })).map { it.key }
    }

@Composable
internal fun DeviceList(
    scroll: LazyListState, state: BridgeState, computers: List<Computer>, accepting: Set<String>,
    nearby: NearbyDiscovery?, busy: Boolean, onManage: (PeerStatus) -> Unit,
    onSend: (Computer) -> Unit, recent: List<RecentTransfer>, onHistory: () -> Unit,
    onFolders: (Computer) -> Unit, traySummary: @Composable () -> Unit = {},
    onAdd: (() -> Unit)? = null,
    onManageAction: (PeerStatus, DeviceManageStart) -> Unit = { device, _ -> onManage(device) },
    onConnect: (() -> Unit)? = null, onNearby: (() -> Unit)? = null, canDiscover: Boolean = false,
    header: @Composable () -> Unit
) {
    val statuses = remember(computers, state, accepting) { state.pairedStatuses(computers, accepting) }
    val presence by Outbox.folderPresence.collectAsStateWithLifecycle()
    val devices = statuses.associate { device ->
        val pin = device.peer.pin
        pin to key(pin) {
            HomeDevice(device, rememberRecovery(device, nearby, state.lanResponses[pin]),
                if (busy) null else rememberInboxWait(device), state.hasFolderPresence(device.peer, presence))
        }
    }
    val order = rememberDeviceOrder(devices, recent)
    val homeOrder = LocalDeviceOrder.current
    val ranks = remember(order) { order.withIndex().associate { it.value to it.index } }
    SideEffect { homeOrder?.value = ranks }
    var expanded by rememberSaveable { mutableStateOf(true) }
    var showAll by remember(devices.isEmpty()) { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    val list = Modifier.fillMaxSize().padding(bottom = actionClearance).drawWithCache {
        val fade = Brush.verticalGradient(listOf(colors.background.copy(alpha = 0f), colors.background),
            startY = size.height - 18.dp.toPx(), endY = size.height)
        onDrawWithContent {
            drawContent()
            if (scroll.canScrollForward) drawRect(fade)
        }
    }
    @Composable fun Item(pin: String, modifier: Modifier, tile: Boolean) {
        val entry = devices.getValue(pin)
        val device = entry.status
        DeviceItem(entry, state, modifier, tile, busy,
            onManage = { showAll = false; onManage(device) },
            onManageStart = { showAll = false; onManageAction(device, it) },
            onSend = { showAll = false; onSend(device.peer) },
            onFolders = { showAll = false; onFolders(device.peer) },
            onConnect = onConnect)
    }
    val offline = devices.values.count { it.offline }
    val summary = tr(R.string.device_availability, statuses.count { it.canSend }, devices.size)
    val overview = if (state.enabled && offline > 0) tr(R.string.detail_pair, summary, tr(R.string.devices_offline, offline))
        else summary
    BoxWithConstraints {
        val grid = showRowIcons && maxWidth >= 32.dp + 280.dp * LocalDensity.current.fontScale
        val columns = if (grid) 2 else 1
        val limit = columns * 2
        LazyColumn(list, state = scroll, contentPadding = PaddingValues(top = 4.dp)) {
            item("status") {
                Column {
                    header()
                    if (state.enabled) PendingClipboard(statuses)
                }
            }
            if (devices.isNotEmpty() || onAdd != null) {
                item("devices") {
                    DeviceHeading(devices.size, expanded, onAdd, onNearby, canDiscover) { expanded = !expanded }
                }
            }
            if (expanded) {
                val rows = order.take(limit).chunked(columns)
                itemsIndexed(rows, key = { _, row -> row.first() }) { index, row ->
                    val tile = row.size == 2
                    val height = if (tile) Modifier.height(IntrinsicSize.Min) else Modifier
                    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp).padding(top = if (index == 0) 0.dp else 10.dp)
                        .then(height), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        for (pin in row) key(pin) {
                            Surface(Modifier.weight(1f), shape = RoundedCornerShape(18.dp),
                                color = colors.surface, shadowElevation = 1.dp) {
                                Item(pin, Modifier.fillMaxWidth(), tile)
                            }
                        }
                    }
                }
                if (order.size > limit) item("all") {
                    Surface(onClick = { showAll = true }, modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp)
                        .padding(top = 10.dp), shape = RoundedCornerShape(16.dp), color = colors.surface) {
                        Row(Modifier.heightIn(min = 48.dp).padding(horizontal = 14.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically) {
                            FlowRow(Modifier.weight(1f), horizontalArrangement = Arrangement.SpaceBetween,
                                itemVerticalAlignment = Alignment.CenterVertically) {
                                Text(tr(R.string.show_all_devices), Modifier.padding(end = 8.dp),
                                    style = MaterialTheme.typography.titleSmall)
                                Text(overview, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                            }
                            Icon(painterResource(R.drawable.chevron), null, Modifier.padding(start = 6.dp).size(18.dp)
                                .rotate(-90f), tint = colors.secondary)
                        }
                    }
                }
            }
            item("tray") { traySummary() }
            item("recent") { Column { RecentTransfers(recent, onHistory) } }
        }
    }
    if (showAll) {
        val pins = rememberDeviceOrder(devices, recent)
        BridgeSheet(onDismiss = { showAll = false }) {
            Column(Modifier.fillMaxWidth().padding(horizontal = 20.dp)) {
                TaskSheetHeader(tr(R.string.all_devices), { showAll = false })
                Text(overview, style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
            }
            LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(top = 8.dp, bottom = 24.dp)) {
                itemsIndexed(pins, key = { _, pin -> pin }) { index, pin ->
                    if (index > 0) HorizontalDivider(Modifier.padding(horizontal = 18.dp), color = colors.outlineVariant)
                    Item(pin, Modifier.padding(horizontal = 6.dp), tile = false)
                }
            }
        }
    }
}

@Composable
private fun DeviceHeading(count: Int, expanded: Boolean, onAdd: (() -> Unit)?, onNearby: (() -> Unit)?,
                          canDiscover: Boolean, toggle: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val label = if (count == 0) tr(R.string.devices) else tr(R.string.named_detail, tr(R.string.devices), count)
    val icons = showRowIcons && LocalWindowInfo.current.containerDpSize.width >= 350.dp * LocalDensity.current.fontScale
    HeaderRow(Modifier.fillMaxWidth().padding(start = rowInset, end = 12.dp, top = 8.dp, bottom = 5.dp), leading = {
        val disclosure = if (count == 0) Modifier else Modifier.clip(RoundedCornerShape(10.dp))
            .semantics { stateDescription = if (expanded) tr(R.string.expanded) else tr(R.string.collapsed) }
            .clickable(onClick = toggle)
        Row(disclosure.heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(label, Modifier.weight(1f, fill = false).semantics { heading() },
                style = MaterialTheme.typography.titleMedium, fontSize = if (showRowIcons) 18.sp else 16.sp,
                fontWeight = FontWeight.Bold, color = colors.onSurface)
            if (count > 0) {
                val angle by animateFloatAsState(if (expanded) 180f else 0f, label = "Group disclosure")
                Icon(painterResource(R.drawable.chevron), null, Modifier.size(18.dp).rotate(angle), tint = colors.secondary)
            }
        }
    }) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            @Composable fun Action(label: String, description: String, icon: Int, enabled: Boolean, click: () -> Unit) {
                Button(onClick = click, enabled = enabled, shape = CircleShape,
                    modifier = Modifier.semantics { contentDescription = description },
                    colors = ButtonDefaults.buttonColors(containerColor = colors.surface, contentColor = colors.onSurface),
                    elevation = ButtonDefaults.buttonElevation(defaultElevation = 1.dp),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp)) {
                    if (icons) {
                        Icon(painterResource(icon), null, Modifier.size(18.dp),
                            tint = if (enabled && icon == R.drawable.ic_wifi) colors.tertiary else LocalContentColor.current)
                        Spacer(Modifier.width(5.dp))
                    }
                    Text(label, style = MaterialTheme.typography.labelLarge)
                }
            }
            if (onNearby != null) Action(tr(R.string.nearby_short), tr(R.string.nearby_devices), R.drawable.ic_wifi, canDiscover, onNearby)
            if (onAdd != null && !showRowIcons) IconButton(onClick = onAdd) {
                Icon(painterResource(R.drawable.ic_add), tr(R.string.add_device))
            } else if (onAdd != null) Action(tr(R.string.add_device), tr(R.string.add_device), R.drawable.ic_add, true, onAdd)
        }
    }
}

private data class RecoveryRow(val pending: Boolean, val hint: String?, val summary: String?, val retry: (() -> Unit)?)

@Composable
private fun rememberRecovery(device: PeerStatus, nearby: NearbyDiscovery?, response: Long?): RecoveryRow? {
    if (device.online || nearby == null) return null
    val guidance = nearby.hints[device.peer.pin] ?: return null
    var attempt by remember { mutableIntStateOf(0) }
    var phase by remember(attempt) { mutableStateOf(InboxPhase.GRACE) }
    LaunchedEffect(attempt) {
        delay(3_000)
        phase = InboxPhase.WAITING
        delay(12_000)
        phase = InboxPhase.DELAYED
    }
    val pin = device.peer.pin
    var responded by remember(response) { mutableStateOf(response != null && elapsedRealtime() - response < 15_000L) }
    if (response != null) LaunchedEffect(response) {
        delay((response + 15_000L - elapsedRealtime()).coerceAtLeast(0))
        responded = false
    }
    val missingRoute = phase != InboxPhase.GRACE &&
        (guidance == R.string.ipv6_no_default_route || guidance == R.string.ipv6_route_and_vpn)
    val summary = when {
        responded -> tr(R.string.inbox_pending)
        missingRoute && !device.canSend -> tr(R.string.ipv6_route_missing_short)
        !device.canSend && phase == InboxPhase.DELAYED && guidance == R.string.computer_vpn_lan -> tr(R.string.vpn_lan_short)
        attempt > 0 && phase != InboxPhase.DELAYED -> tr(R.string.waiting_desktop_response)
        else -> null
    }
    val hint = when {
        responded -> tr(R.string.waiting_channel)
        phase == InboxPhase.GRACE -> null
        missingRoute || phase == InboxPhase.DELAYED -> tr(guidance)
        else -> tr(R.string.open_devices)
    }
    val retry: (() -> Unit)? = if (phase == InboxPhase.GRACE) null else ({
        if (attempt == 0 || phase == InboxPhase.DELAYED) attempt++
        nearby.retry(pin)
    })
    return RecoveryRow(responded || phase == InboxPhase.GRACE || (attempt > 0 && phase == InboxPhase.WAITING && !missingRoute),
        hint, summary, retry)
}

private val deviceStatusLineHeight = 17.sp

@Composable
private fun DeviceStatusTag(label: String, tint: Color) {
    Text(label, Modifier.background(tint.copy(alpha = 0.1f), RoundedCornerShape(5.dp)).padding(horizontal = 5.dp),
        style = MaterialTheme.typography.labelSmall, color = tint, lineHeight = deviceStatusLineHeight, letterSpacing = 0.sp)
}

@Composable
private fun DeviceItem(
    entry: HomeDevice, state: BridgeState, modifier: Modifier, tile: Boolean, busy: Boolean,
    onManage: () -> Unit, onManageStart: (DeviceManageStart) -> Unit, onSend: () -> Unit,
    onFolders: () -> Unit, onConnect: (() -> Unit)?
) {
    val (device, recovery, inbox) = entry
    val peer = device.peer
    val identity = "${peer.name}${device.nameTag.orEmpty()}"
    val colors = MaterialTheme.colorScheme
    val dark = LocalAppearance.current.isDark()
    var menu by remember(peer.pin) { mutableStateOf(false) }
    val hint = recovery?.hint ?: inbox?.hint
    val retry = recovery?.retry ?: inbox?.retry
    var help by remember(peer.pin, hint != null) { mutableStateOf(false) }
    if (help && hint != null) {
        BridgeConfirmDialog(
            onDismiss = { help = false }, title = identity,
            confirmLabel = tr(R.string.reconnect), confirmEnabled = !busy && retry != null,
            onConfirm = { help = false; retry?.invoke() }, dismissLabel = tr(R.string.close)
        ) { Text(hint) }
    }
    val summary = when {
        recovery?.summary != null -> recovery.summary
        !device.canSend && recovery != null && recovery.retry == null -> tr(R.string.restoring_connection)
        inbox != null -> inbox.summary
        else -> null
    }
    val muted = entry.offline
    val reconnect: (() -> Unit)? = when {
        retry != null -> retry
        !state.enabled && !state.busy && onConnect != null -> onConnect
        device.waitingForInbox && inbox == null && Bridge.onRetryInbox != null -> ({ Bridge.onRetryInbox?.invoke(peer.pin) })
        else -> null
    }
    val retrying = recovery?.retry != null || device.waitingForInbox
    val label = tr(when {
        device.canSend -> R.string.send_to_named
        retrying -> R.string.reconnect_named
        else -> R.string.connect_named
    }, identity)
    val action = if (device.canSend) onSend else reconnect
    val enabled = !busy && action != null
    @Composable fun Details() {
        DeviceTitle(device, compact = true, fontWeight = if (tile) FontWeight.Bold else FontWeight.SemiBold)
        val lines = if (tile && !peer.permanent) 3 else 2
        val slot = with(LocalDensity.current) { deviceStatusLineHeight.toDp() * lines + 2.dp * (lines - 1) }
        FlowRow(
            Modifier.fillMaxWidth().heightIn(min = slot).semantics {
                stateDescription = if (peer.permanent) tr(R.string.trusted)
                    else tr(R.string.temporary_expiry, peer.expiryLabel())
            },
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp),
            itemVerticalAlignment = Alignment.CenterVertically
        ) {
            Text(summary ?: if (muted && state.enabled) tr(R.string.offline) else device.statusLabel,
                style = MaterialTheme.typography.bodySmall, fontSize = 12.sp, lineHeight = deviceStatusLineHeight,
                letterSpacing = 0.sp, color = colors.onSurfaceVariant, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (summary == null) (device.connectedVia ?: device.via)?.let { DeviceStatusTag(it.historyLabel(), colors.secondary) }
            if (!peer.permanent) DeviceStatusTag(tr(R.string.temporary_short), colors.tertiary)
        }
    }
    @Composable fun PrimaryAction() {
        if (tile || device.canSend && showRowIcons && LocalWindowInfo.current.containerDpSize.width >= 360.dp) {
            val size = if (tile) Modifier.fillMaxWidth() else Modifier
            FilledTonalButton(onClick = action ?: {}, enabled = enabled,
                modifier = size.semantics { contentDescription = label },
                shape = RoundedCornerShape(16.dp),
                colors = ButtonDefaults.filledTonalButtonColors(
                    containerColor = if (device.canSend) colors.primaryContainer else colors.surfaceContainer,
                    contentColor = if (device.canSend) colors.onPrimaryContainer else colors.onSurfaceVariant
                ),
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 8.dp)) {
                if (!device.canSend && recovery?.pending == true && retry == null) {
                    CircularProgressIndicator(Modifier.size(18.dp), color = colors.secondary, strokeWidth = 2.dp)
                } else Text(tr(when {
                    device.canSend -> R.string.send
                    retrying -> R.string.reconnect
                    else -> R.string.connect
                }), fontWeight = FontWeight.Bold, fontSize = if (tile) 15.sp else 14.sp)
            }
        } else {
            val icon = when {
                device.canSend -> R.drawable.ic_send
                retrying -> R.drawable.ic_refresh
                else -> R.drawable.ic_link
            }
            RowAction(icon, label, enabled, contentColor = if (muted) colors.onSurfaceVariant else colors.primary, onClick = action ?: {})
        }
    }
    @Composable fun More() {
        Box {
            IconButton(onClick = { menu = true }, modifier = Modifier.size(48.dp)) {
                Icon(
                    painterResource(R.drawable.ic_more),
                    tr(R.string.more_for_named, identity),
                    Modifier.size(20.dp),
                    tint = colors.onSurfaceVariant
                )
            }
            BridgeDropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                if (device.canSend && retry != null) {
                    DropdownMenuItem(
                        text = { Text(tr(R.string.reconnect)) }, enabled = !busy,
                        leadingIcon = { Icon(painterResource(R.drawable.ic_refresh), null, Modifier.size(20.dp)) },
                        onClick = { menu = false; retry() }
                    )
                }
                if (hint != null) {
                    DropdownMenuItem(
                        text = { Text(tr(R.string.connection_help)) },
                        leadingIcon = { Icon(painterResource(R.drawable.ic_help), null, Modifier.size(20.dp)) },
                        onClick = { menu = false; help = true }
                    )
                }
                if (peer.permanent) {
                    DropdownMenuItem(
                        text = { Text(tr(R.string.browse_shares)) },
                        leadingIcon = {
                            Icon(
                                painterResource(R.drawable.ic_folder),
                                null,
                                Modifier.size(20.dp),
                                tint = peer.folderPalette.icon(dark)
                            )
                        },
                        onClick = { menu = false; onFolders() }
                    )
                }
                DropdownMenuItem(
                    text = { Text(tr(R.string.rename)) },
                    leadingIcon = {
                        Icon(painterResource(R.drawable.ic_edit), null, Modifier.size(20.dp),
                            tint = colors.onSurfaceVariant)
                    },
                    onClick = { menu = false; onManageStart(DeviceManageStart.Rename) }
                )
                DropdownMenuItem(
                    text = { Text(if (peer.permanent) tr(R.string.remove_trust) else tr(R.string.trust_device)) },
                    leadingIcon = {
                        Icon(painterResource(R.drawable.ic_devices), null, Modifier.size(20.dp),
                            tint = colors.onSurfaceVariant)
                    },
                    onClick = { menu = false; onManageStart(DeviceManageStart.Trust) }
                )
                DropdownMenuItem(
                    text = { Text(tr(R.string.manage_details)) },
                    leadingIcon = {
                        Icon(painterResource(R.drawable.ic_settings), null, Modifier.size(20.dp),
                            tint = colors.onSurfaceVariant)
                    },
                    onClick = { menu = false; onManage() }
                )
            }
        }
    }
    val manage = Modifier.clickable(onClickLabel = tr(R.string.manage_device), onClick = onManage)
    if (tile) {
        Column(modifier.padding(bottom = 8.dp)) {
            Box(Modifier.fillMaxWidth().weight(1f)) {
                Column(manage.fillMaxSize().padding(start = 14.dp, end = 14.dp, top = 14.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    DeviceBadge(device, colors.surface, 52.dp, muted)
                    Spacer(Modifier.height(4.dp))
                    Details()
                }
                Box(Modifier.align(Alignment.TopEnd)) { More() }
            }
            Box(Modifier.padding(start = 10.dp, end = 10.dp, top = 3.dp)) { PrimaryAction() }
        }
    } else {
        val largeText = LocalDensity.current.fontScale >= 1.8f
        val gap = if (largeText) 0.dp else 4.dp
        Row(modifier.fillMaxWidth().padding(end = gap), verticalAlignment = Alignment.CenterVertically) {
            Row(Modifier.weight(1f).then(manage).heightIn(min = 68.dp)
                .padding(start = if (largeText) 8.dp else 14.dp, end = gap, top = 11.dp, bottom = 11.dp),
                verticalAlignment = Alignment.CenterVertically) {
                if (showRowIcons) DeviceBadge(device, colors.surface, muted = muted)
                Column(Modifier.weight(1f).heightIn(min = 46.dp).animateContentSize(),
                    verticalArrangement = Arrangement.spacedBy(2.dp)) { Details() }
            }
            PrimaryAction()
            More()
        }
    }
}

private enum class InboxPhase { GRACE, WAITING, DELAYED }

private data class InboxWaitState(val summary: String, val hint: String?, val retry: (() -> Unit)?)

@Composable
private fun rememberInboxWait(device: PeerStatus): InboxWaitState? {
    if (!device.waitingForInbox) return null
    val pin = device.peer.pin
    val folders by Outbox.folderPeers.collectAsStateWithLifecycle()
    if (pin in folders) return InboxWaitState(tr(R.string.folders_in_use), null, null)
    var retry by remember(pin) { mutableIntStateOf(0) }
    var phase by remember(pin, retry) { mutableStateOf(InboxPhase.GRACE) }
    LaunchedEffect(pin, retry) {
        delay(3_000)
        phase = InboxPhase.WAITING
        delay(12_000)
        phase = InboxPhase.DELAYED
    }
    val reconnect: (() -> Unit)? = if (Bridge.onRetryInbox == null) null else ({
        Bridge.onRetryInbox?.invoke(pin)
        retry++
    })
    return when (phase) {
        InboxPhase.GRACE -> null
        InboxPhase.WAITING -> InboxWaitState(tr(R.string.inbox_pending), tr(R.string.waiting_receive_channel), reconnect)
        InboxPhase.DELAYED -> InboxWaitState(tr(R.string.inbox_unavailable), tr(R.string.computer_not_ready), reconnect)
    }
}

@Composable
internal fun InboxWait(device: PeerStatus) {
    val wait = rememberInboxWait(device) ?: return
    Text(wait.hint ?: wait.summary, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    if (wait.retry != null) TextButton(onClick = wait.retry) { Text(tr(R.string.reconnect)) }
}

@Composable
internal fun TrustChoice(permanent: Boolean, paired: Boolean = false, select: (Boolean) -> Unit) {
    val colors = MaterialTheme.colorScheme
    Column(Modifier.selectableGroup(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (paired) Text(tr(R.string.pair_again_places), style = MaterialTheme.typography.bodyMedium)
        for (trusted in listOf(false, true)) {
            val selected = permanent == trusted
            Surface(
                Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(14.dp),
                color = if (selected) colors.primaryContainer else colors.surfaceContainer,
                border = BorderStroke(1.dp, if (selected) colors.tertiary else colors.outlineVariant)
            ) {
                Row(
                    Modifier.fillMaxWidth().selectable(selected, role = Role.RadioButton) { select(trusted) }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    RadioButton(selected = selected, onClick = null)
                    Column(Modifier.padding(start = 10.dp)) {
                        Text(if (trusted) tr(R.string.trusted_device) else tr(R.string.temporary_device), style = MaterialTheme.typography.titleSmall,
                            fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium)
                        if (paired) Text(tr(if (trusted) R.string.pair_keep else R.string.pair_revoke),
                            style = MaterialTheme.typography.bodySmall)
                        Text(if (trusted) tr(R.string.permanent_trust) else tr(R.string.temporary_trust),
                            style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                    }
                }
            }
        }
    }
}
