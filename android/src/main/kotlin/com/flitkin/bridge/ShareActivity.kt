package com.flitkin.bridge

import android.content.Intent
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.ui.semantics.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.retain.retain
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

abstract class ReceiveShareActivity : ShareHost() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val entry = ShareEntry.from(intent)
        if (entry != null && intent.action != Intent.ACTION_SEND && intent.action != Intent.ACTION_SEND_MULTIPLE) {
            return finish()
        }
        val files = try {
            intent.sharedFiles()
        } catch (e: InlineTextTooLong) {
            Diagnostics.warn(LogEvent.SHARE_INTENT, e)
            toast(tr(R.string.inline_text_limit))
            return finish()
        } catch (e: RuntimeException) {
            Diagnostics.warn(LogEvent.SHARE_INTENT, e)
            emptyList()
        }
        if (files.isEmpty()) {
            toast(tr(R.string.share_read_failed))
            return finish()
        }
        display(files, entry = entry)
    }
}

abstract class ShareHost : RelayActivity() {
    internal fun display(files: List<SendSource>, entry: ShareEntry? = null) {
        enableEdgeToEdge()
        if (files.singleOrNull() is SendSource.Text) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        val shortcut = if (entry == null) runCatching { intent.getStringExtra(Intent.EXTRA_SHORTCUT_ID) }.getOrNull()
            else null
        setContent {
            BridgeTheme {
                val generalShare = this@ShareHost is ReceiveShareActivity && entry == null && shortcut == null
                var more by rememberSaveable { mutableStateOf<Boolean?>(if (generalShare) null else false) }
                var attempted by rememberSaveable { mutableStateOf(false) }
                LaunchedEffect(Unit) {
                    withContext(Dispatchers.IO) {
                        runCatching { Identity.create(applicationContext) }
                            .onFailure { Diagnostics.warn(LogEvent.IDENTITY, it) }
                    }
                    // Choose once, after cold-start identity loading has restored the paired devices.
                    if (more == null) more = Computers.all.value.none { it.quickEligible }
                }
                if (more == null) {
                    Box(Modifier.fillMaxSize().safeDrawingPadding(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator()
                    }
                } else if (more == false) QuickPanel(files, shortcut, ::enableForSend, ::finish,
                    more = { more = true }, attempted = attempted, onAttempt = { attempted = true }, entry = entry)
                else ShareScreen(files, ::enableForSend, ::finish, attempted, background = { batchId ->
                    try {
                        keepShareAccess(files, batchId)
                        if (!canNotifySend()) toast(tr(R.string.progress_on_home))
                        finish()
                    } catch (e: RuntimeException) {
                        Diagnostics.warn(LogEvent.SHARE_INTENT, e)
                        toast(tr(R.string.keep_share_open))
                    }
                }) {
                    startActivity(Intent(this, Main::class.java))
                }
                ReceiveDialog()
            }
        }
    }
}

@Composable
private fun ShareScreen(shared: List<SendSource>, enable: () -> Unit, close: () -> Unit, alreadyStarted: Boolean,
                        background: (String) -> Unit, manage: () -> Unit) {
    var uploaded by rememberSaveable { mutableIntStateOf(0) }
    val files = remember(uploaded, shared) { shared.drop(uploaded) }
    var folderSend by retain { mutableStateOf<FolderSend?>(null) }
    folderSend?.let { request ->
        FolderSendDialog(request) { confirmed ->
            folderSend = null
            if (confirmed == files.size) close() else uploaded += confirmed
        }
    }
    val context = LocalContext.current
    val task by Outbox.state.collectAsStateWithLifecycle()
    val batchId = rememberSaveable { UUID.randomUUID().toString() }
    var attempted by rememberSaveable { mutableStateOf(alreadyStarted) }
    var submitted by rememberSaveable { mutableStateOf(false) }
    var staging by remember { mutableStateOf(TrayImports.jobs.value.find { it.id == batchId }) }
    var startFailed by rememberSaveable { mutableStateOf(false) }
    var stageError by rememberSaveable { mutableStateOf<ImportResult?>(null) }
    val transfer = task?.takeIf { it.queueId == batchId }
    if (submitted && transfer == null) {
        LaunchedEffect(Unit) {
            if (Outbox.state.value?.queueId != batchId) close()
        }
        return
    }
    val active = transfer != null && transfer.outcome == null
    val colors = MaterialTheme.colorScheme
    var leaving by rememberSaveable { mutableStateOf(false) }
    BackHandler(enabled = active) { leaving = true }
    if (active && leaving) BridgeConfirmDialog(
        onDismiss = { leaving = false },
        title = tr(R.string.leave_share),
        confirmLabel = tr(R.string.send_background),
        onConfirm = { leaving = false; background(batchId) },
        dismissLabel = tr(R.string.stop_sending),
        onDismissAction = { leaving = false; transfer?.let { Outbox.cancel(it.batchId) } }
    ) { Text(tr(R.string.leave_send_detail)) }
    val preview = rememberPickedMetadata(files)
    val validItems = preview?.takeIf { it.isNotEmpty() }
    val selection = rememberSaveable { mutableStateOf(emptyList<String>()) }
    val targetState = rememberSendTargetState(
        bytes = validItems.orEmpty().sumOf { it.size },
        actionEnabled = validItems != null && !submitted && staging == null && folderSend == null,
        selection = selection
    )
    val scroll = rememberScrollState()
    val contentWidth = Modifier.fillMaxWidth().wrapContentWidth().widthIn(max = pageWidth)
    Scaffold(
        modifier = Modifier.background(colors.background).safeDrawingPadding(),
        topBar = {
            Row(contentWidth) {
                BridgeHeader(title = null) {
                    if (transfer == null && staging == null) TextButton(onClick = close) { Text(tr(R.string.cancel)) }
                }
            }
        },
        bottomBar = {
            if (active) Column(contentWidth.padding(horizontal = 20.dp, vertical = 16.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(tr(R.string.returning_background), Modifier.fillMaxWidth(),
                    style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant,
                    textAlign = TextAlign.Center)
                Button(onClick = { background(batchId) }, modifier = Modifier.fillMaxWidth()) {
                    Text(tr(R.string.send_background))
                }
            } else if (transfer == null && staging == null && validItems != null && targetState.hasAction) {
                Surface(contentWidth, color = colors.surface) {
                    SendActionFooter(showDivider = scroll.canScrollForward, horizontalPadding = 20.dp) {
                        SendTargetAction(targetState, enable) { targets ->
                            if (!submitted && staging == null && folderSend == null) {
                                submitted = Outbox.start(SendBatch(targets.first(), files, batchId, reviewed = validItems), targets)
                                startFailed = !submitted
                            }
                        }
                    }
                }
            }
        }
    ) { padding ->
        Column(contentWidth.padding(padding).fillMaxSize()
            .clip(pageShape).background(colors.surface)
            .verticalScroll(scroll).padding(20.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            if (transfer != null) {
                SendingPanel(transfer) { Outbox.dismiss(); close() }
                return@Column
            }

            val request = staging
            if (request != null) {
                val result by request.result.collectAsStateWithLifecycle()
                LaunchedEffect(result) {
                    val message = result ?: return@LaunchedEffect
                    if (message == ImportResult.SUCCESS) close()
                    else {
                        staging = null
                        stageError = message
                    }
                }
                TrayCopyReview(request, enable, manage, onSent = { submitted = true; staging = null })
                ImportStatus(request)
                Text(tr(R.string.tray_background_detail))
                Button(onClick = close, modifier = Modifier.fillMaxWidth()) { Text(tr(R.string.tray_background)) }
                return@Column
            }

            val items = preview
            if (items == null) {
                Text(tr(R.string.reading_share))
                return@Column
            }
            if (validItems == null) {
                Text(tr(R.string.share_local_required), color = colors.error)
                return@Column
            }
            LaunchedEffect(Unit) {
                if (!attempted) {
                    attempted = true
                    if (context.lanAllowed() && Bridge.state.value.phase == Phase.OFF) enable()
                }
            }
            SharedPreview(validItems, (files.singleOrNull() as? SendSource.Text)?.preview, sources = files)
            AddToTrayButton {
                if (staging == null && !submitted && folderSend == null) {
                    val next = TrayImport(batchId, files)
                    stageError = TrayImports.start(context, next, ImportResult.SHARE_FAILED)
                    if (stageError == null) staging = next
                }
            }
            if (stageError != null) Text(stageError?.error.orEmpty(), color = colors.error)
            else if (files.any { it is SendSource.Document }) Text(
                tr(R.string.direct_policy),
                style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)

            SendTargetList(targetState, selection, upload = { peer ->
                if (folderSend == null && staging == null && !submitted) folderSend = FolderSend(peer, files, validItems)
            }, manage = manage)
            if (startFailed) Text(tr(R.string.share_send_failed),
                Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = colors.error)
        }
    }
}

internal data class SendTargetState(
    val destinations: List<PeerStatus>,
    val targets: List<Computer>,
    val selectedCount: Int,
    val unavailable: Boolean,
    val hint: String?,
    val showEnable: Boolean,
    val showManage: Boolean,
    val actionLabel: String,
    val canSubmit: Boolean,
    val clipboard: Boolean,
    val bytes: Long,
    val actionEnabled: Boolean
) {
    val showRecipients get() = !showEnable && hint == null
    val hasAction get() = showEnable || showRecipients
}

@Composable
internal fun rememberSendTargetState(
    bytes: Long,
    actionEnabled: Boolean = true,
    clipboard: Boolean = false,
    selection: MutableState<List<String>> = rememberSaveable { mutableStateOf(emptyList<String>()) },
    pending: String? = null
): SendTargetState {
    val state by Bridge.state.collectAsStateWithLifecycle()
    val peers by Computers.all.collectAsStateWithLifecycle()
    val accepting by Outbox.ready.collectAsStateWithLifecycle()
    val task by Outbox.state.collectAsStateWithLifecycle()
    val selected = selection.value
    val destinations = remember(peers, state, accepting, clipboard, selected) {
        state.peerStatuses(peers, accepting).filter {
            (it.online || it.canSend || it.peer.pin in selected) && (!clipboard || (!it.peer.mobile && it.peer.permanent))
        }
    }.inHomeOrder()
    val hint = when {
        task?.activeBatchId != null && task?.queueId != pending -> tr(R.string.sending_wait)
        state.busy -> state.title
        !state.enabled -> state.error
        state.ip4.isEmpty() && destinations.isEmpty() -> tr(R.string.waiting_for_network)
        peers.isEmpty() -> tr(R.string.no_paired_devices)
        clipboard && destinations.isEmpty() -> tr(R.string.no_computer)
        destinations.isEmpty() -> tr(R.string.no_devices_available)
        else -> null
    }
    val showEnable = !state.enabled && !state.busy
    val showManage = hint != null && state.enabled && peers.isEmpty()
    val byPin = remember(destinations) { destinations.associateBy { it.peer.pin } }
    val targets = remember(selected, byPin) {
        selected.mapNotNull { byPin[it]?.takeIf { device -> device.canSend && !device.peer.expired } }
    }
    val unavailable = targets.size != selected.size
    val label = when {
        showEnable -> tr(R.string.enable_bridge)
        selected.size > 1 -> qty(R.plurals.send_to_devices, selected.size)
        targets.size == 1 -> targets.single().confirmationLabel(clipboard)
        clipboard -> tr(R.string.write_clipboard)
        else -> tr(R.string.send)
    }
    val canSubmit = !showEnable && hint == null && actionEnabled && !unavailable && targets.isNotEmpty() &&
        (!clipboard || targets.size == 1)
    return SendTargetState(
        destinations = destinations,
        targets = targets.map { it.peer },
        selectedCount = selected.size,
        unavailable = unavailable,
        hint = hint,
        showEnable = showEnable,
        showManage = showManage,
        actionLabel = label,
        canSubmit = canSubmit,
        clipboard = clipboard,
        bytes = bytes,
        actionEnabled = actionEnabled
    )
}

@Composable
internal fun SendTargetList(
    state: SendTargetState,
    selection: MutableState<List<String>>,
    chooseOne: Boolean = false,
    upload: ((Computer) -> Unit)? = null,
    manage: () -> Unit
) {
    val colors = MaterialTheme.colorScheme
    if (!state.showRecipients) {
        state.hint?.let {
            FlowRow(itemVerticalAlignment = Alignment.CenterVertically) {
                Text(it, style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                if (state.showManage) TextButton(onClick = manage) { Text(tr(R.string.go_pair)) }
            }
        }
        return
    }
    RecipientList(state.destinations, selection, state.clipboard, state.bytes, state.actionEnabled,
        state.targets, state.unavailable, chooseOne, upload)
}

@Composable
internal fun SendTargetAction(
    state: SendTargetState,
    enable: () -> Unit,
    submitting: Boolean = false,
    send: (List<Computer>) -> Unit
) {
    if (state.showEnable) {
        Button(onClick = enable, modifier = Modifier.fillMaxWidth()) { Text(state.actionLabel) }
    } else if (state.showRecipients) {
        val colors = MaterialTheme.colorScheme
        val button = ButtonDefaults.buttonColors(containerColor = colors.tertiaryContainer,
            contentColor = colors.onTertiaryContainer)
        Button(onClick = { send(state.targets) }, enabled = state.canSubmit && !submitting,
            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            colors = if (submitting) button.copy(disabledContainerColor = button.containerColor,
                disabledContentColor = button.contentColor) else button) {
            Text(state.actionLabel, textAlign = TextAlign.Center, maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
        }
    }
}

@Composable
internal fun SendTargets(
    enable: () -> Unit, manage: () -> Unit, bytes: Long, actionEnabled: Boolean = true, clipboard: Boolean = false,
    selection: MutableState<List<String>> = rememberSaveable { mutableStateOf(emptyList<String>()) },
    send: (List<Computer>) -> Unit
) {
    val targetState = rememberSendTargetState(bytes, actionEnabled, clipboard, selection)
    SendTargetList(targetState, selection, manage = manage)
    SendTargetAction(targetState, enable, send = send)
}

@Composable
internal fun RecipientPicker(
    destinations: List<PeerStatus>, selection: MutableState<List<String>>, clipboard: Boolean,
    bytes: Long, actionEnabled: Boolean, send: (List<Computer>) -> Unit
) {
    val selected = selection.value
    val byPin = destinations.associateBy { it.peer.pin }
    val targets = selected.mapNotNull { byPin[it]?.takeIf { device -> device.canSend && !device.peer.expired } }
    val unavailable = targets.size != selected.size
    RecipientList(destinations, selection, clipboard, bytes, actionEnabled, targets.map { it.peer }, unavailable)
    val label = when {
        selected.size > 1 -> qty(R.plurals.send_to_devices, selected.size)
        targets.size == 1 -> targets.single().confirmationLabel(clipboard)
        clipboard -> tr(R.string.write_clipboard)
        else -> tr(R.string.send)
    }
    Button(onClick = { send(targets.map { it.peer }) },
        enabled = actionEnabled && !unavailable && targets.isNotEmpty() && (!clipboard || targets.size == 1),
        modifier = Modifier.fillMaxWidth()) { Text(label, textAlign = TextAlign.Center) }
}

@Composable
private fun RecipientList(
    destinations: List<PeerStatus>, selection: MutableState<List<String>>, clipboard: Boolean,
    bytes: Long, actionEnabled: Boolean, targets: List<Computer>, unavailable: Boolean, chooseOne: Boolean = false,
    upload: ((Computer) -> Unit)? = null
) {
    val colors = MaterialTheme.colorScheme
    val selected = selection.value
    Text(when {
        selected.isEmpty() && chooseOne -> tr(R.string.pick_one_computer)
        clipboard -> tr(R.string.choose_computer)
        selected.isEmpty() && actionEnabled -> tr(R.string.select_recipient)
        selected.isEmpty() -> tr(R.string.choose_recipients)
        else -> tr(R.string.selected_recipients, selected.size)
    }, style = MaterialTheme.typography.titleMedium)
    Column(if (clipboard) Modifier.selectableGroup() else Modifier,
        verticalArrangement = Arrangement.spacedBy(8.dp)) {
        destinations.forEach { device ->
            val peer = device.peer
            key(peer.pin) {
                val position = selected.indexOf(peer.pin) + 1
                val chosen = position > 0
                val enabled = device.canSend && !peer.expired
                val interaction = if (clipboard) {
                    Modifier.selectable(chosen, enabled = enabled, role = Role.RadioButton) {
                        selection.value = listOf(peer.pin)
                    }
                } else Modifier.semantics {
                    if (chosen) stateDescription = tr(R.string.recipient_position, position)
                }.toggleable(chosen, enabled = enabled || chosen, role = Role.Checkbox) {
                    selection.value = if (it) selected + peer.pin else selected - peer.pin
                }
                val container = if (chosen) colors.primaryContainer else colors.surfaceContainerHigh
                Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(16.dp), color = container,
                    contentColor = colors.onSurface,
                    border = if (chosen) BorderStroke(1.dp, colors.tertiary.copy(alpha = 0.55f)) else null) {
                    Row(interaction.heightIn(min = 64.dp).padding(horizontal = 14.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        if (showRowIcons) {
                            if (enabled) DeviceBadge(device, container, rowIconSize)
                            else LeadingBadge(peer.icon, colors.outline, rowIconSize)
                        }
                        Column(Modifier.weight(1f).padding(end = 6.dp)) {
                            DeviceTitle(device)
                            AdaptiveLabel(device.subtitle, tr(R.string.detail_lines, device.statusLabel, device.routeAndTrust),
                                MaterialTheme.typography.bodySmall.copy(color = colors.onSurfaceVariant))
                            InboxWait(device)
                        }
                        if (clipboard) RadioButton(chosen, onClick = null, enabled = enabled,
                            colors = RadioButtonDefaults.colors(selectedColor = colors.tertiary))
                        else Box(Modifier.sizeIn(minWidth = 32.dp, minHeight = 32.dp), contentAlignment = Alignment.Center) {
                            if (chosen) Surface(color = colors.tertiary, contentColor = colors.onTertiary, shape = RoundedCornerShape(6.dp)) {
                                Box(Modifier.sizeIn(minWidth = 22.dp, minHeight = 22.dp), contentAlignment = Alignment.Center) {
                                    Text(position.toString(), Modifier.clearAndSetSemantics {}.padding(horizontal = 3.dp),
                                        style = MaterialTheme.typography.labelLarge)
                                }
                            } else Checkbox(false, onCheckedChange = null, enabled = enabled)
                        }
                    }
                }
                if (upload != null && !clipboard && chosen && selected.size == 1 && peer.permanent) {
                    OutlinedButton({ upload(peer) }, enabled = enabled && actionEnabled,
                        modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                        Icon(painterResource(R.drawable.ic_folder), null, Modifier.size(20.dp))
                        Spacer(Modifier.width(8.dp))
                        Text(tr(R.string.send_to_folder), textAlign = TextAlign.Center)
                    }
                }
            }
        }
    }
    if (unavailable) {
        Text(tr(R.string.unavailable_recipients), color = colors.error)
        TextButton(onClick = { selection.value = targets.map { it.pin } }) { Text(tr(R.string.remove_unavailable)) }
    }
    if (!clipboard && actionEnabled && selected.size > 1) {
        val total = formatSize(bytes * selected.size)
        Text(tr(R.string.queued_size, total), style = MaterialTheme.typography.bodyMedium,
            color = colors.onSurfaceVariant)
    }
}

@Composable
internal fun ReviewFiles(files: List<FileMetadata>, summary: String, sources: List<SendSource>, remove: ((Int) -> Unit)?) {
    var reviewing by remember { mutableStateOf(false) }
    if (files.size > 1) TextButton(onClick = { reviewing = true }) {
        Text(tr(R.string.review_batch, files.size))
    }
    if (reviewing) TaskListSheet(summary, { reviewing = false }, stopLabel = tr(R.string.done)) {
        items(files.size) { index ->
            val file = files[index]
            Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                SourceThumbnail(sources[index], file.name)
                Column(Modifier.weight(1f)) {
                    Text(file.name, style = MaterialTheme.typography.bodyLarge)
                    Text(formatSize(file.size), style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                if (remove != null) IconButton(onClick = { remove(index) }) {
                    Icon(painterResource(R.drawable.ic_delete), tr(R.string.remove_named, file.name))
                }
            }
        }
    }
}

@Composable
internal fun SharedPreview(files: List<FileMetadata>, text: String?,
                           maxListHeight: Dp = 180.dp, sources: List<SendSource>, remove: ((Int) -> Unit)? = null) {
    val colors = MaterialTheme.colorScheme
    Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = colors.surfaceContainerHigh) {
        Column(Modifier.padding(horizontal = 18.dp, vertical = 14.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            val total = remember(files, AppText.locale) { formatSize(files.sumOf { it.size }) }
            val summary = if (files.size == 1) tr(R.string.ready_to_send) else qty(R.plurals.pending_files, files.size, total)
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween,
                itemVerticalAlignment = Alignment.CenterVertically) {
                Text(summary, style = MaterialTheme.typography.labelLarge, color = colors.onSurfaceVariant)
                ReviewFiles(files, summary, sources, remove)
            }
            LazyColumn(Modifier.heightIn(max = maxListHeight), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                items(files.size) { index ->
                    val file = files[index]
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        SourceThumbnail(sources[index], file.name)
                        Column(Modifier.weight(1f)) {
                            Text(file.name, maxLines = 2, overflow = TextOverflow.Ellipsis,
                                style = MaterialTheme.typography.titleMedium)
                            Text(formatSize(file.size), style = MaterialTheme.typography.bodySmall)
                        }
                        if (remove != null) IconButton(onClick = { remove(index) }) {
                            Icon(painterResource(R.drawable.ic_delete), tr(R.string.remove_named, file.name))
                        }
                    }
                }
            }
            if (text != null) Text(text, maxLines = 3, overflow = TextOverflow.Ellipsis,
                style = MaterialTheme.typography.bodyMedium)
        }
    }
}
