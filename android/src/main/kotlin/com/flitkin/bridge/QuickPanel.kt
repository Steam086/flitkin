package com.flitkin.bridge

import android.view.WindowManager
import android.widget.Toast
import androidx.activity.compose.LocalActivity
import androidx.annotation.StringRes
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.retain.retain
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.constrainHeight
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.ensureActive

@Composable
internal fun QuickPanel(files: List<SendSource>, shortcut: String?,
                        enable: () -> Unit, close: () -> Unit, more: () -> Unit,
                        attempted: Boolean, onAttempt: () -> Unit, entry: ShareEntry? = null) {
    val context = LocalContext.current
    val source = files.singleOrNull()
    val text = source as? SendSource.Text
    val items = if (text != null) listOf(text.metadata)
        else rememberPickedMetadata(files)
    val valid = items?.takeIf { it.size == files.size && it.isNotEmpty() }
    val document = if (source is SendSource.Document) valid?.singleOrNull() else null
    val image = document?.canCopyImage == true
    val canCopy = image || text != null && text.metadata.size in 1..CLIPBOARD_LIMIT
    val peers by Computers.all.collectAsStateWithLifecycle()
    val state by Bridge.state.collectAsStateWithLifecycle()
    val ready by Outbox.ready.collectAsStateWithLifecycle()
    val task by Outbox.state.collectAsStateWithLifecycle()
    val preferred = context.startup.getString(QUICK_DEFAULT, null)
    // A shortcut reassigned during preview must not redirect the send.
    val boundPin = rememberSaveable(entry) { entry?.pin(context).orEmpty() }
    val devices = remember(peers, preferred, shortcut, entry, boundPin) {
        if (entry != null) peers.filter { it.quickEligible && it.pin == boundPin }
        else quickPeers(peers, preferred).filter { shortcut == null || it.shortcutId() == shortcut }
    }
    val statuses = state.pairedStatuses(peers, ready).associateBy { it.peer.pin }
    var clipboard by rememberSaveable { mutableStateOf(text != null && canCopy) }
    var request by retain { mutableStateOf<QuickRequest?>(null) }
    var submitted by rememberSaveable { mutableStateOf<String?>(null) }
    var error by retain { mutableStateOf<UiMessage?>(null) }
    fun entryChanged() {
        Toast.makeText(context, tr(R.string.share_entry_changed), Toast.LENGTH_SHORT).show()
        close()
    }
    if (entry != null && submitted == null && rememberShareBindings()[entry] != boundPin) {
        LaunchedEffect(Unit) { entryChanged() }
        return
    }
    val delivery = task?.takeIf { it.queueId == submitted }
    val active = delivery?.outcome == null && submitted != null
    val available = valid != null && state.enabled && request == null && submitted == null &&
        task?.activeBatchId == null && (!clipboard || canCopy)

    LaunchedEffect(valid) {
        if (valid != null && !attempted) {
            onAttempt()
            if (context.lanAllowed() && Bridge.state.value.phase == Phase.OFF) enable()
        }
    }
    fun choose(pin: String, copy: Boolean = clipboard) {
        if (!available || devices.none { it.pin == pin }) return
        if (entry != null && entry.pin(context) != pin) return entryChanged()
        error = null
        request = QuickRequest(pin, copy)
    }
    val pending = request
    LaunchedEffect(pending, valid) {
        if (pending == null || valid == null) return@LaunchedEffect
        val lease = Bridge.beginWork()
        try {
            val peer = pending.awaitPeer()
            ensureActive()
            if (request !== pending) return@LaunchedEffect
            if (entry != null && entry.pin(context) != pending.pin) return@LaunchedEffect entryChanged()
            if (peer == null) {
                error = msg(R.string.quick_connect_failed)
                return@LaunchedEffect
            }
            val batch = SendBatch(peer, files, clipboard = pending.clipboard, reviewed = valid, quick = true)
            if (context.startDirect(batch, listOf(peer))) submitted = batch.id
            else error = msg(R.string.share_send_failed)
        } finally {
            lease?.close()
            if (request === pending) request = null
        }
    }
    LaunchedEffect(delivery?.outcome, submitted) {
        val id = submitted ?: return@LaunchedEffect
        val result = Outbox.state.value?.takeIf { it.queueId == id }
        if (result == null) return@LaunchedEffect close()
        if (result.outcome != null) {
            if (result.failed) {
                error = result.outcome
                submitted = null
            } else {
                Toast.makeText(context, result.outcome.render(), Toast.LENGTH_SHORT).show()
                close()
            }
            if (Outbox.state.value?.queueId == id) Outbox.dismiss()
        }
    }
    fun leave() {
        request = null
        close()
    }
    val host = LocalActivity.current
    val allowCapture = host is NotificationSend && text?.sensitive == false
    if (allowCapture) DisposableEffect(host) {
        val window = host.window
        window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
        onDispose { window.addFlags(WindowManager.LayoutParams.FLAG_SECURE) }
    }
    BridgeSheet(onDismiss = ::leave, secure = text != null && !allowCapture, canDismiss = { !active }) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
            .padding(horizontal = 22.dp).padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            if (delivery != null) {
                SendingPanel(delivery, close)
                if (active) TextButton(onClick = close) { Text(tr(R.string.send_background)) }
                return@Column
            }
            TaskSheetHeader(entry?.let { tr(it.label) } ?: tr(R.string.quick_send), ::leave)
            val colors = MaterialTheme.colorScheme
            if (text != null && canCopy) {
                Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surfaceContainerHigh) {
                    Column(Modifier.padding(horizontal = 16.dp, vertical = 14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Text(if (clipboard) tr(R.string.text_kind) else text.metadata.name,
                                Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis,
                                style = MaterialTheme.typography.labelLarge, color = colors.onSurfaceVariant)
                            Text(formatSize(text.metadata.size), style = MaterialTheme.typography.labelLarge,
                                color = colors.onSurfaceVariant)
                        }
                        Text(text.preview, maxLines = 4, overflow = TextOverflow.Ellipsis,
                            style = MaterialTheme.typography.bodyLarge)
                    }
                }
            } else if (valid != null) {
                SharedPreview(valid, text?.preview, maxListHeight = 106.dp, sources = files)
            } else Text(if (items == null) tr(R.string.reading_share) else tr(R.string.share_local_required))
            if (pending != null) {
                LinearProgressIndicator(Modifier.fillMaxWidth())
                Row(verticalAlignment = Alignment.CenterVertically) {
                    val destination = statuses[pending.pin]?.let { listOfNotNull(it.peer.name, it.nameTag).joinToString(" ") }
                    Text(tr(R.string.quick_connecting, destination.orEmpty()), Modifier.weight(1f))
                    TextButton(onClick = { request = null }) { Text(tr(R.string.cancel_send)) }
                }
                return@Column
            }
            if (canCopy) {
                val send = if (text != null) R.string.quick_txt else R.string.quick_original
                BridgeTabs(listOf(false, true), clipboard, { copy ->
                    tr(if (copy) R.string.write_clipboard else send)
                }) { clipboard = it }
            }
            val warning = when {
                task?.activeBatchId != null -> tr(R.string.quick_busy)
                !state.enabled -> state.error ?: tr(R.string.quick_off)
                devices.isEmpty() && (shortcut != null || entry != null) -> tr(R.string.quick_unavailable)
                devices.isEmpty() -> tr(R.string.quick_no_computers)
                text != null && text.metadata.size > CLIPBOARD_LIMIT -> tr(R.string.quick_text_limit)
                document != null && document.size > CLIPBOARD_IMAGE_LIMIT &&
                    document.name.imageFormat != null -> tr(R.string.quick_image_limit)
                else -> null
            }
            val hintStyle = MaterialTheme.typography.bodyMedium
            if (warning != null) Text(warning, style = hintStyle, color = colors.onSurfaceVariant)
            else {
                val copyHint = tr(if (entry != null) R.string.quick_overwrite else R.string.quick_tap_copy)
                val sendHint = tr(when {
                    entry != null -> R.string.quick_review
                    text != null -> R.string.quick_tap_txt
                    else -> R.string.quick_tap_original
                })
                val reserve = if (canCopy) Modifier.reserveHeight(hintStyle, listOf(copyHint, sendHint)) else Modifier
                Text(if (clipboard) copyHint else sendHint, reserve, style = hintStyle, color = colors.onSurfaceVariant)
            }
            if (!state.enabled && !state.busy && valid != null) {
                Button(onClick = enable) { Text(tr(R.string.enable_bridge)) }
            }
            val single = devices.size == 1
            val strip = if (single) Modifier else Modifier.horizontalScroll(rememberScrollState()).height(IntrinsicSize.Min)
            Row(Modifier.fillMaxWidth().then(strip),
                horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                devices.forEach { peer ->
                    val status = statuses.getValue(peer.pin)
                    val primary = peer.pin == preferred
                    key(peer.pin) {
                        FilledTonalButton(onClick = { choose(peer.pin) }, enabled = available,
                            modifier = if (single) Modifier.fillMaxWidth() else Modifier.width(202.dp).fillMaxHeight(),
                            shape = RoundedCornerShape(20.dp),
                            contentPadding = PaddingValues(14.dp)) {
                            Icon(painterResource(peer.icon), null, Modifier.size(26.dp))
                            Spacer(Modifier.width(12.dp))
                            Column(Modifier.weight(1f).fillMaxHeight(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                Text(peer.name, maxLines = 2, overflow = TextOverflow.Ellipsis,
                                    style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
                                status.nameTag?.let { Text(it, style = MaterialTheme.typography.labelLarge) }
                                QuickDeviceStatus(status, primary)
                            }
                            if (single) Text(if (clipboard) tr(R.string.quick_copy) else tr(R.string.send), Modifier.padding(start = 12.dp))
                        }
                    }
                }
            }
            if (image && !clipboard) {
                val target = if (entry != null || shortcut != null) devices.singleOrNull()
                    else devices.firstOrNull { it.pin == preferred }
                if (target != null) key(target.pin) {
                    OutlinedButton(onClick = { choose(target.pin, copy = true) }, enabled = available,
                        modifier = Modifier.fillMaxWidth()) {
                        Icon(painterResource(R.drawable.ic_clipboard), null, Modifier.size(18.dp))
                        Spacer(Modifier.width(8.dp))
                        Text(statuses.getValue(target.pin).confirmationLabel(clipboard = true))
                    }
                }
            }
            error?.let { Text(it.render(), color = MaterialTheme.colorScheme.error) }
            if (entry == null && shortcut == null && state.enabled && valid != null &&
                (text != null && !text.sensitive || image)) {
                PublishClipboard(files.single(), valid.single(), peers, close)
            }
            Surface(shape = RoundedCornerShape(20.dp), color = colors.surfaceContainerHigh) {
                SheetActionRow(R.drawable.ic_devices, colors.onSurfaceVariant, tr(R.string.quick_more),
                    tr(R.string.quick_more_hint), onClick = more)
            }
        }
    }
}

@Composable
private fun QuickDeviceStatus(status: PeerStatus, primary: Boolean) {
    fun label(@StringRes id: Int) = if (primary) tr(R.string.quick_default_status, tr(id)) else tr(id)
    val ready = label(R.string.ready_to_receive)
    val online = label(R.string.online)
    val connect = label(R.string.quick_tap_connect)
    val current = when {
        status.readyToReceive -> ready
        status.online -> online
        else -> connect
    }
    val style = MaterialTheme.typography.labelMedium
    Text(current, Modifier.reserveHeight(style, listOf(ready, online, connect)), style = style)
}

@Composable
private fun Modifier.reserveHeight(style: TextStyle, labels: List<String>): Modifier {
    val measurer = rememberTextMeasurer()
    return layout { measurable, constraints ->
        val bounds = Constraints(maxWidth = constraints.maxWidth)
        val height = labels.maxOf { measurer.measure(it, style, constraints = bounds).size.height }
        val text = measurable.measure(constraints)
        layout(text.width, constraints.constrainHeight(maxOf(height, text.height))) { text.placeRelative(0, 0) }
    }
}
