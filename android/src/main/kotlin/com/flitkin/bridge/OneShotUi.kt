package com.flitkin.bridge

import android.content.ClipboardManager
import android.os.Build
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterExitState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.google.zxing.BarcodeFormat
import com.journeyapps.barcodescanner.BarcodeEncoder
import java.net.InetAddress
import java.net.InetSocketAddress
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext

internal class ShotEntry(val scanned: String? = null, val draft: SendDraft = SendDraft())

@Composable
internal fun OneShotSheet(state: BridgeState, entry: ShotEntry, enable: () -> Unit, close: () -> Unit) {
    val app = LocalContext.current.applicationContext
    val lan = remember(state.enabled, state.ip4, state.boundV6, state.hotspot, state.wifiNetwork) {
        runCatching { app.shotLan(state) }.getOrNull()
    }
    var sending by remember { mutableStateOf(entry.scanned == null) }
    var confirm by remember { mutableStateOf(true) }
    val draft = entry.draft
    var request by remember { mutableStateOf<ShotRequest?>(null) }
    var pendingQr by remember { mutableStateOf<OneShotQR?>(null) }
    var networkLost by remember { mutableStateOf(false) }
    var scanError by remember { mutableStateOf<Int?>(null) }
    var sensitiveReceive by remember { mutableStateOf(false) }
    fun handleScanned(text: String) {
        runCatching { OneShotQR.parse(text) }
            .onSuccess {
                scanError = null
                if (lan == null) pendingQr = it else request = ShotRequest(qr = it)
            }
            .onFailure { scanError = R.string.invalid_qr }
    }
    val scanner = rememberQrScanner(R.string.shot_scan_prompt, onDenied = {
        scanError = R.string.allow_camera
    }, onCode = ::handleScanned)
    val scanning = scanner.scanning
    fun startScan() {
        scanError = null
        scanner.launch()
    }
    LaunchedEffect(entry) { entry.scanned?.let(::handleScanned) }
    LaunchedEffect(sending) { if (sending) sensitiveReceive = false }
    if (state.enabled || scanning) ProtectActivity()
    val initialLan = remember(request) { lan }
    LaunchedEffect(lan, request) {
        if (request != null && (initialLan == null || lan == null ||
            initialLan.state.wifiNetwork != lan.state.wifiNetwork || initialLan.state.hotspot != lan.state.hotspot ||
            initialLan.state.ip4 != lan.state.ip4)) {
            networkLost = true
            request = null
        }
    }
    val secure = request != null || pendingQr != null || scanning || (!sending && sensitiveReceive)
    BridgeSheet(onDismiss = close, gesturesEnabled = false, secure = secure) {
        val colors = MaterialTheme.colorScheme
        val current = request
        val pending = pendingQr
        val tabbed = current == null && pending == null
        val header: @Composable () -> Unit = {
            TaskSheetHeader(tr(R.string.shot_title), close)
            if (tabbed) {
                BridgeTabs(listOf(true, false), sending, { tr(if (it) R.string.send else R.string.receive) }) {
                    sending = it
                    scanError = null
                }
            }
        }
        val body: @Composable ColumnScope.() -> Unit = {
            if (lan == null) {
                BridgeSheetNotice(tr(if (state.enabled) R.string.shot_connect else R.string.enable_and_connect))
                if (!state.enabled) {
                    Button(
                        onClick = enable,
                        enabled = !state.busy,
                        shape = RoundedCornerShape(14.dp),
                        modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
                    ) { Text(tr(R.string.enable_bridge)) }
                }
            }
            when {
                pending != null -> {
                    Text(tr(R.string.shot_scanned), style = MaterialTheme.typography.bodyMedium)
                    ShotCountdown(pending.expires) {
                        pendingQr = null
                        scanError = R.string.shot_expired
                    }
                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        OutlinedButton(
                            onClick = { pendingQr = null },
                            shape = RoundedCornerShape(14.dp),
                            modifier = Modifier.weight(1f).heightIn(min = 48.dp)
                        ) { Text(tr(R.string.cancel)) }
                        Button(
                            enabled = lan != null,
                            shape = RoundedCornerShape(14.dp),
                            modifier = Modifier.weight(1.4f).heightIn(min = 48.dp),
                            onClick = {
                                pendingQr = null
                                request = ShotRequest(qr = pending)
                            }
                        ) { Text(tr(R.string.receive)) }
                    }
                }
                current != null -> if (lan != null) key(current) {
                    val session = remember { OneShotSession(app, lan, current) }
                    LaunchedEffect(session) { session.run() }
                    val stage by session.stage.collectAsState()
                    ShotStatus(stage, close) { request = null }
                }
                else -> {
                    if (networkLost) BridgeSheetNotice(tr(R.string.connection_lost), error = true)
                    if (sending) {
                        if (lan != null) Text(
                            tr(R.string.shot_intro),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant
                        )
                        ShotComposer(draft, lan != null, confirm, { confirm = it }) {
                            request = it
                            confirm = true
                        }
                    } else {
                        ShotBrowser(
                            lan = lan,
                            scanning = scanning,
                            scanError = scanError,
                            onScan = ::startScan,
                            onSensitive = { sensitiveReceive = it }
                        ) {
                            scanError = null
                            request = it
                        }
                    }
                }
            }
        }
        val size = if (tabbed) Modifier.height(480.dp) else Modifier
        BoxWithConstraints(size.fillMaxWidth().padding(horizontal = 22.dp)) {
            val pinHeader = tabbed && maxHeight >= 320.dp
            val spacing = Arrangement.spacedBy(12.dp)
            Column(verticalArrangement = spacing) {
                if (pinHeader) header()
                val scroll = key(current, sending) { rememberScrollState() }
                Column(Modifier.fillMaxWidth().verticalScroll(scroll).padding(bottom = 24.dp), verticalArrangement = spacing) {
                    if (!pinHeader) header()
                    body()
                }
            }
        }
    }
}

@Composable
private fun ShotComposer(
    draft: SendDraft,
    connected: Boolean,
    confirm: Boolean,
    onConfirm: (Boolean) -> Unit,
    start: (ShotRequest) -> Unit
) {
    val app = LocalContext.current
    val colors = MaterialTheme.colorScheme
    val files = rememberPickedMetadata(draft.documents, SHOT_LIMIT)
    FilePickers(hasFiles = draft.documents.isNotEmpty(), protectSession = true) {
        if (!draft.append(it)) app.invalidSelection()
    }
    when {
        files == null -> BridgeProgressBar()
        files.isNotEmpty() -> SharedPreview(files, null, sources = draft.documents) { remove ->
            draft.documents = draft.documents.filterIndexed { i, _ -> i != remove }
        }
        draft.documents.isNotEmpty() -> {
            BridgeSheetNotice(tr(R.string.shot_files), error = true)
            TextButton(onClick = { draft.documents = emptyList() }) { Text(tr(R.string.clear_selection)) }
        }
    }
    Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
        Row(
            Modifier.fillMaxWidth()
                .clip(RoundedCornerShape(18.dp))
                .toggleable(confirm, role = Role.Switch, onValueChange = onConfirm)
                .heightIn(min = 54.dp)
                .padding(horizontal = 14.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                tr(R.string.shot_confirm),
                Modifier.weight(1f).padding(end = 12.dp),
                style = MaterialTheme.typography.bodyMedium,
                fontWeight = FontWeight.Medium
            )
            BridgeSwitch(confirm)
        }
    }
    Button(
        enabled = connected && !files.isNullOrEmpty(),
        shape = RoundedCornerShape(16.dp),
        modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp),
        onClick = {
            val offer = OneShotManifest(pairModel(Build.MODEL), checkNotNull(files))
            start(ShotRequest(draft.documents, offer, confirm))
        }
    ) { Text(tr(R.string.create_transfer)) }
}

private fun String.shotTag() = "#" + take(6).uppercase()

@Composable
private fun ShotBrowser(
    lan: ShotLan?,
    scanning: Boolean,
    scanError: Int?,
    onScan: () -> Unit,
    onSensitive: (Boolean) -> Unit,
    start: (ShotRequest) -> Unit
) {
    val app = LocalContext.current.applicationContext
    var nearby by remember(lan) { mutableStateOf(emptyList<List<ShotHint>>()) }
    LaunchedEffect(lan) { lan?.browse(app) { nearby = it } }
    ShotReceivePanel(
        nearby = nearby,
        accepts = lan?.let { it::accepts },
        scanning = scanning,
        scanError = scanError,
        onScan = onScan,
        onSensitive = onSensitive,
        start = start
    )
}

@Composable
internal fun ShotReceivePanel(
    nearby: List<List<ShotHint>>,
    accepts: ((InetAddress) -> Boolean)?,
    scanning: Boolean,
    scanError: Int?,
    onScan: () -> Unit,
    onSensitive: (Boolean) -> Unit = {},
    start: (ShotRequest) -> Unit
) {
    val context = LocalContext.current
    val focus = LocalFocusManager.current
    val colors = MaterialTheme.colorScheme
    val badges = bridgeBadges
    var selected by remember { mutableStateOf<String?>(null) }
    var manualExpanded by remember { mutableStateOf(false) }
    var address by remember { mutableStateOf("") }
    var code by remember { mutableStateOf("") }
    var error by remember { mutableStateOf<Int?>(null) }
    val nearbyCodeFocus = remember { FocusRequester() }
    val manualCodeFocus = remember { FocusRequester() }
    val row = nearby.firstOrNull { it.first().id == selected }
    LaunchedEffect(row) {
        if (row != null) nearbyCodeFocus.requestFocus()
    }
    LaunchedEffect(code, address) {
        onSensitive(code.isNotEmpty() || address.trim().startsWith("FKT1|"))
    }
    DisposableEffect(Unit) { onDispose { onSensitive(false) } }

    Surface(
        onClick = onScan,
        enabled = !scanning,
        modifier = Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(20.dp),
        color = colors.primaryContainer,
        contentColor = colors.onPrimaryContainer
    ) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = 68.dp).padding(start = 14.dp, end = 4.dp, top = 12.dp, bottom = 12.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            if (showRowIcons) {
                LeadingBadge(
                    R.drawable.ic_scan,
                    colors.tertiary,
                    deviceIconSize,
                    container = colors.surface.copy(alpha = 0.78f)
                )
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text(
                    tr(R.string.shot_scan_qr),
                    style = MaterialTheme.typography.titleSmall,
                    fontWeight = FontWeight.SemiBold
                )
                Text(
                    tr(R.string.shot_scan_hint),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.onPrimaryContainer.copy(alpha = 0.8f)
                )
            }
            Box(Modifier.width(rowActionSize), contentAlignment = Alignment.Center) {
                Icon(
                    painterResource(R.drawable.chevron),
                    null,
                    Modifier.size(18.dp).graphicsLayer { rotationZ = -90f },
                    tint = colors.onPrimaryContainer
                )
            }
        }
    }

    if (scanError == R.string.allow_camera) CameraPermissionNotice(scanError, onScan)
    else scanError?.let {
        BridgeSheetNotice(tr(it), Modifier.semantics { liveRegion = LiveRegionMode.Polite }, error = true)
    }

    if (accepts != null) Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer) {
        if (nearby.isEmpty()) {
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 14.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                if (showRowIcons) LeadingBadge(R.drawable.ic_wifi, badges.running.icon, rowIconSize, container = badges.running.container)
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(
                        tr(R.string.shot_nearby),
                        style = MaterialTheme.typography.bodyMedium,
                        color = colors.onSurfaceVariant
                    )
                    BridgeProgressBar(height = 4.dp)
                }
            }
        } else {
            Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(
                    tr(R.string.shot_nearby_found),
                    style = MaterialTheme.typography.labelLarge,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.onSurfaceVariant
                )
                Column(Modifier.fillMaxWidth().selectableGroup(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (group in nearby) {
                        val hint = group.first()
                        val chosen = selected == hint.id
                        Surface(
                            Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(14.dp),
                            color = if (chosen) colors.primaryContainer else colors.surface,
                            border = BorderStroke(
                                1.dp,
                                if (chosen) colors.tertiary else colors.outlineVariant.copy(alpha = 0.65f)
                            )
                        ) {
                            Row(
                                Modifier.fillMaxWidth()
                                    .selectable(chosen, role = Role.RadioButton) {
                                        selected = hint.id
                                        manualExpanded = false
                                        address = hint.endpoint.shotAddress()
                                        error = null
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                RadioButton(selected = chosen, onClick = null)
                                Column(Modifier.weight(1f).padding(start = 10.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(
                                        hint.id.shotTag(),
                                        style = MaterialTheme.typography.titleSmall,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = if (chosen) FontWeight.Bold else FontWeight.SemiBold,
                                        color = if (chosen) colors.onPrimaryContainer else colors.onSurface
                                    )
                                    Text(
                                        hint.endpoint.shotAddress(),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = if (chosen) colors.onPrimaryContainer.copy(alpha = 0.8f) else colors.onSurfaceVariant
                                    )
                                }
                            }
                        }
                    }
                }
                if (row != null) {
                    HorizontalDivider(color = colors.outlineVariant)
                    ShotPickupField(code, Modifier.fillMaxWidth().focusRequester(nearbyCodeFocus)) {
                        code = it
                        error = null
                    }
                    error?.let {
                        BridgeSheetNotice(tr(it), Modifier.semantics { liveRegion = LiveRegionMode.Polite }, error = true)
                    }
                    Button(
                        shape = RoundedCornerShape(16.dp),
                        modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp),
                        onClick = {
                            runCatching {
                                require(code.length == 6)
                                val targets = row.map { it.endpoint }
                                require(targets.any { accepts(it.address) })
                                ShotRequest(endpoints = targets, code = code)
                            }.onSuccess(start).onFailure { error = R.string.shot_invalid }
                        }
                    ) { Text(tr(R.string.receive)) }
                }
            }
        }
    }

    val chevronAngle by animateFloatAsState(if (manualExpanded) 180f else 0f, label = "Manual toggle")
    val manual = remember { BringIntoViewRequester() }
    Surface(Modifier.fillMaxWidth().bringIntoViewRequester(manual), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer) {
        Column(Modifier.fillMaxWidth()) {
            SheetActionRow(
                icon = R.drawable.ic_edit,
                tint = colors.primary,
                title = tr(R.string.shot_manual_entry),
                arrowDegrees = chevronAngle
            ) {
                val next = !manualExpanded
                manualExpanded = next
                if (next) {
                    selected = null
                    error = null
                }
            }
            AnimatedVisibility(
                visible = manualExpanded,
                enter = expandVertically(expandFrom = Alignment.Top) + fadeIn(),
                exit = shrinkVertically(shrinkTowards = Alignment.Top) + fadeOut()
            ) {
                if (transition.currentState == EnterExitState.Visible) {
                    LaunchedEffect(Unit) { manual.bringIntoView() }
                }
                val fieldShape = RoundedCornerShape(14.dp)
                val qr = address.trim().startsWith("FKT1|")
                Column(
                    Modifier.fillMaxWidth().padding(start = 14.dp, end = 14.dp, bottom = 14.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp)
                ) {
                    HorizontalDivider(color = colors.outlineVariant)
                    FilledTonalButton(
                        onClick = {
                            val raw = try {
                                val clip = context.getSystemService(ClipboardManager::class.java)?.primaryClip
                                clip?.takeIf { it.itemCount == 1 }?.getItemAt(0)?.text?.toString()?.trim()
                            } catch (e: RuntimeException) {
                                Diagnostics.warn(LogEvent.CLIPBOARD, e)
                                null
                            }
                            when {
                                raw.isNullOrEmpty() || raw.length > 512 -> error = R.string.shot_paste_invalid
                                raw.startsWith("FKT1|") -> {
                                    address = raw
                                    selected = null
                                    error = null
                                    focus.clearFocus()
                                }
                                else -> {
                                    val fields = splitPairText(raw)
                                    if (fields == null) error = R.string.shot_paste_invalid
                                    else {
                                        val (ip, port, inlineCode) = fields
                                        address = if (':' in ip) "[$ip]:$port" else "$ip:$port"
                                        if (inlineCode.isNotEmpty()) code = inlineCode
                                        selected = null
                                        error = null
                                        if (code.isEmpty()) manualCodeFocus.requestFocus() else focus.clearFocus()
                                    }
                                }
                            }
                        },
                        modifier = Modifier.fillMaxWidth().heightIn(min = 46.dp),
                        shape = RoundedCornerShape(14.dp),
                        colors = ButtonDefaults.filledTonalButtonColors(
                            containerColor = colors.surface,
                            contentColor = colors.onSurface
                        )
                    ) {
                        Icon(painterResource(R.drawable.ic_clipboard), null, Modifier.size(18.dp))
                        Spacer(Modifier.width(8.dp))
                        Text(tr(R.string.paste), fontWeight = FontWeight.Medium)
                    }
                    OutlinedTextField(
                        address,
                        {
                            address = it.take(512)
                            selected = null
                            error = null
                        },
                        Modifier.fillMaxWidth(),
                        singleLine = true,
                        shape = fieldShape,
                        label = { Text(tr(R.string.shot_address)) },
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Next)
                    )
                    if (!qr) {
                        ShotPickupField(code, Modifier.fillMaxWidth().focusRequester(manualCodeFocus)) {
                            code = it
                            error = null
                        }
                    }
                    error?.let {
                        BridgeSheetNotice(tr(it), Modifier.semantics { liveRegion = LiveRegionMode.Polite }, error = true)
                    }
                    Button(
                        enabled = accepts != null,
                        shape = RoundedCornerShape(16.dp),
                        modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp),
                        onClick = {
                            if (accepts == null) return@Button
                            runCatching {
                                if (qr) ShotRequest(qr = OneShotQR.parse(address)) else {
                                    val (ip, port, inlineCode) = requireNotNull(splitPairText(address))
                                    val pickup = code.ifEmpty { inlineCode }
                                    require(port.toInt() >= 1024 && pickup.length == 6)
                                    val targets = listOf(InetSocketAddress(pairAddress(ip), port.toInt()))
                                    require(targets.any { accepts(it.address) })
                                    ShotRequest(endpoints = targets, code = pickup)
                                }
                            }.onSuccess(start).onFailure { error = if (qr) R.string.invalid_qr else R.string.shot_invalid }
                        }
                    ) { Text(tr(R.string.receive)) }
                }
            }
        }
    }
}

@Composable
private fun ShotPickupField(value: String, modifier: Modifier = Modifier, onChange: (String) -> Unit) {
    OutlinedTextField(
        value,
        { onChange(it.filter { digit -> digit in '0'..'9' }.take(6)) },
        modifier,
        singleLine = true,
        shape = RoundedCornerShape(14.dp),
        textStyle = MaterialTheme.typography.titleLarge.copy(
            fontFamily = FontFamily.Monospace,
            fontSize = 20.sp,
            lineHeight = 24.sp,
            letterSpacing = 3.sp,
            textAlign = TextAlign.Center
        ),
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword, imeAction = ImeAction.Done),
        label = { Text(tr(R.string.shot_pickup)) }
    )
}

@Composable
private fun ShotCountdown(expires: Long, onExpired: () -> Unit = {}) {
    val colors = MaterialTheme.colorScheme
    var left by remember(expires) { mutableLongStateOf(expires - shotNow()) }
    LaunchedEffect(expires) {
        while (left > 0) {
            delay(250)
            left = expires - shotNow()
        }
        onExpired()
    }
    Surface(shape = CircleShape, color = colors.primaryContainer) {
        Text(
            tr(R.string.shot_until, left.coerceAtLeast(0)),
            Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
            style = MaterialTheme.typography.labelMedium,
            fontWeight = FontWeight.SemiBold,
            color = colors.onPrimaryContainer
        )
    }
}

@Composable
internal fun ColumnScope.ShotStatus(stage: ShotStage, close: () -> Unit, again: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val badges = bridgeBadges
    when (stage) {
        is ShotStage.Message -> {
            val done = stage.finished && stage.label == R.string.shot_done
            val failed = stage.finished && !done
            Surface(
                Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(20.dp),
                color = if (failed) colors.error.copy(alpha = 0.08f) else colors.surfaceContainer
            ) {
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        if (showRowIcons && stage.finished) {
                            LeadingBadge(
                                if (done) R.drawable.ic_check else R.drawable.ic_issue,
                                if (done) badges.running.icon else colors.error,
                                36.dp,
                                container = if (done) badges.running.container else colors.surface
                            )
                        }
                        Text(
                            tr(stage.label),
                            Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite },
                            style = MaterialTheme.typography.bodyLarge,
                            color = if (failed) colors.error else colors.onSurface
                        )
                    }
                    if (!stage.finished) BridgeProgressBar()
                }
            }
            if (stage.finished) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    if (stage.label != R.string.shot_done && stage.label != R.string.shot_history_failed) {
                        OutlinedButton(
                            onClick = again,
                            shape = RoundedCornerShape(14.dp),
                            modifier = Modifier.weight(1f).heightIn(min = 48.dp)
                        ) { Text(tr(R.string.retry)) }
                    }
                    Button(
                        onClick = close,
                        shape = RoundedCornerShape(14.dp),
                        modifier = Modifier.weight(1.4f).heightIn(min = 48.dp)
                    ) { Text(tr(R.string.done)) }
                }
            }
        }
        is ShotStage.Ready -> {
            val bitmap by produceState<androidx.compose.ui.graphics.ImageBitmap?>(null, stage) {
                value = withContext(Dispatchers.Default) {
                    BarcodeEncoder().encodeBitmap(stage.qr.format(), BarcodeFormat.QR_CODE, 768, 768).asImageBitmap()
                }
            }
            Text(
                tr(R.string.shot_share, stage.id.shotTag()),
                style = MaterialTheme.typography.bodySmall,
                color = colors.onSurfaceVariant
            )
            Surface(
                Modifier.widthIn(max = 236.dp).fillMaxWidth().align(Alignment.CenterHorizontally),
                shape = RoundedCornerShape(20.dp),
                color = Color.White,
                border = BorderStroke(1.dp, colors.outlineVariant)
            ) {
                Box(Modifier.fillMaxWidth().aspectRatio(1f).padding(16.dp), contentAlignment = Alignment.Center) {
                    val image = bitmap
                    if (image != null) Image(image, tr(R.string.shot_title), Modifier.fillMaxSize())
                    else CircularProgressIndicator(Modifier.size(32.dp), color = colors.tertiary, strokeWidth = 3.dp)
                }
            }
            Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    FlowRow(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                        itemVerticalAlignment = Alignment.CenterVertically
                    ) {
                        Text(
                            tr(R.string.shot_pickup),
                            style = MaterialTheme.typography.labelLarge,
                            color = colors.onSurfaceVariant
                        )
                        ShotCountdown(stage.qr.expires)
                    }
                    Text(
                        stage.code.chunked(3).joinToString(" "),
                        Modifier.fillMaxWidth().padding(vertical = 4.dp),
                        textAlign = TextAlign.Center,
                        fontFamily = FontFamily.Monospace,
                        style = MaterialTheme.typography.headlineLarge,
                        fontWeight = FontWeight.Bold,
                        letterSpacing = 4.sp
                    )
                    if (stage.qr.endpoints.isNotEmpty()) {
                        HorizontalDivider(color = colors.outlineVariant)
                        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            for (ep in stage.qr.endpoints) {
                                Text(
                                    ep.shotAddress(),
                                    style = MaterialTheme.typography.bodySmall,
                                    fontFamily = FontFamily.Monospace,
                                    color = colors.onSurfaceVariant
                                )
                            }
                        }
                    }
                }
            }
        }
        is ShotStage.Prompt -> {
            val offer = stage.offer
            Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    FlowRow(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                        itemVerticalAlignment = Alignment.CenterVertically
                    ) {
                        Text(
                            if (offer == null) tr(R.string.shot_allow, stage.peer)
                            else tr(R.string.shot_from, stage.peer.ifBlank { tr(R.string.unknown) }),
                            Modifier.padding(end = 8.dp),
                            style = MaterialTheme.typography.titleMedium,
                            fontWeight = FontWeight.SemiBold
                        )
                        ShotCountdown(stage.expires)
                    }
                    if (offer != null) {
                        Text(
                            tr(R.string.detail_pair, qty(R.plurals.files_count, offer.files.size), formatSize(offer.total)),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant
                        )
                    }
                }
            }
            if (offer != null) {
                Surface(
                    Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(18.dp),
                    color = colors.surfaceContainerHigh,
                    border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
                ) {
                    LazyColumn(Modifier.fillMaxWidth().heightIn(max = 220.dp).padding(horizontal = 14.dp)) {
                        itemsIndexed(offer.files) { index, file ->
                            if (index > 0) HorizontalDivider(color = colors.outlineVariant)
                            Row(
                                Modifier.fillMaxWidth().padding(vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                if (showRowIcons) FileTypeIcon(file.name)
                                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(
                                        file.name,
                                        maxLines = 2,
                                        overflow = TextOverflow.Ellipsis,
                                        style = MaterialTheme.typography.bodyMedium,
                                        fontWeight = FontWeight.Medium
                                    )
                                    Text(
                                        formatSize(file.size),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.onSurfaceVariant
                                    )
                                }
                            }
                        }
                    }
                }
            }
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                OutlinedButton(
                    onClick = { stage.answer.complete(false) },
                    shape = RoundedCornerShape(14.dp),
                    modifier = Modifier.weight(1f).heightIn(min = 48.dp)
                ) { Text(tr(R.string.decline)) }
                Button(
                    onClick = { stage.answer.complete(true) },
                    shape = RoundedCornerShape(14.dp),
                    modifier = Modifier.weight(1.4f).heightIn(min = 48.dp)
                ) { Text(tr(if (offer == null) R.string.confirm else R.string.receive)) }
            }
        }
        is ShotStage.Progress -> {
            Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainer) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        stage.file,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.titleMedium,
                        fontWeight = FontWeight.SemiBold
                    )
                    BridgeProgressBar(progress = { stage.done.toFloat() / stage.total.coerceAtLeast(1) })
                    Text(
                        tr(R.string.shot_progress, stage.index, stage.count, formatSize(stage.done), formatSize(stage.total)),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant
                    )
                }
            }
        }
    }
    if (stage !is ShotStage.Prompt && (stage !is ShotStage.Message || !stage.finished)) {
        OutlinedButton(
            onClick = close,
            shape = RoundedCornerShape(14.dp),
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
        ) { Text(tr(R.string.cancel)) }
    }
}
