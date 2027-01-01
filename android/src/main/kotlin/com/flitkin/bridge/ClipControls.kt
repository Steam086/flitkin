package com.flitkin.bridge

import android.os.SystemClock.elapsedRealtime
import android.widget.Toast
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import java.io.DataInputStream
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
private fun ClipCountdown(notice: ClipNotice) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var left by remember(notice) { mutableLongStateOf(notice.remaining(elapsedRealtime())) }
    LaunchedEffect(notice, lifecycle) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                left = notice.remaining(elapsedRealtime())
                if (left <= 0) break
                delay((left - 1) % 1000 + 1)
            }
        }
    }
    if (left <= 0) return
    val seconds = (left + 999) / 1000
    Text(tr(R.string.clip_sync_remaining, seconds / 60, seconds % 60),
        style = MaterialTheme.typography.labelMedium.copy(fontFeatureSettings = "'tnum' 1"))
}

@Composable
private fun ClipOfferControls(notice: ClipNotice, buttonColors: ButtonColors) {
    val context = LocalContext.current
    key(notice.token) {
        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween,
                itemVerticalAlignment = Alignment.CenterVertically) {
                Text(notice.details, Modifier.padding(end = 8.dp), style = MaterialTheme.typography.bodySmall)
                ClipCountdown(notice)
            }
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                itemVerticalAlignment = Alignment.CenterVertically) {
                TextButton(modifier = Modifier.heightIn(min = 48.dp), onClick = {
                    ClipSync.current?.dismiss(notice.token)
                }) { Text(notice.dismissLabel) }
                Button(modifier = Modifier.heightIn(min = 48.dp), colors = buttonColors, onClick = {
                    val sync = ClipSync.current
                    if (sync == null) Toast.makeText(context, tr(R.string.clip_sync_disconnected), Toast.LENGTH_SHORT).show()
                    else sync.accept(notice.token)
                }) { Text(notice.label) }
            }
        }
    }
}

@Composable
internal fun PendingClipboard(devices: List<PeerStatus>) {
    val notice = ClipSync.pending.collectAsStateWithLifecycle(null).value ?: return
    val device = devices.firstOrNull { it.peer.pin == notice.pin && it.peer.permanent &&
        it.peer.clipSync.receives(notice.candidate.frame.type) } ?: return
    val colors = MaterialTheme.colorScheme
    Surface(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp),
        shape = RoundedCornerShape(18.dp), color = colors.secondaryContainer) {
        Column(Modifier.padding(horizontal = 16.dp, vertical = 10.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(painterResource(R.drawable.ic_clipboard), null, Modifier.size(16.dp))
                Text(tr(R.string.clip_sync_ready), style = MaterialTheme.typography.labelMedium)
            }
            DeviceTitle(device, compact = true)
            ClipOfferControls(notice, ButtonDefaults.buttonColors())
        }
    }
}

@Composable
internal fun ClipPermissions(edit: DeviceDraft) {
    val colors = MaterialTheme.colorScheme
    @Composable
    fun Choice(bit: Int, @StringRes type: Int, @StringRes permission: Int) {
        val selected = edit.clipSync and bit != 0
        val description = tr(permission)
        val inset = if (selected) 0.dp else FilterChipDefaults.IconSize / 2
        FilterChip(
            selected = selected,
            onClick = { edit.clipSync = edit.clipSync xor bit },
            label = {
                Text(tr(type), Modifier.padding(horizontal = inset).widthIn(min = 46.dp), textAlign = TextAlign.Center)
            },
            modifier = Modifier.semantics { contentDescription = description },
            shape = CircleShape,
            colors = FilterChipDefaults.filterChipColors(selectedContainerColor = colors.primaryContainer,
                selectedLabelColor = colors.onPrimaryContainer, selectedLeadingIconColor = colors.tertiary),
            leadingIcon = if (selected) {
                { Icon(painterResource(R.drawable.ic_check), null, Modifier.size(FilterChipDefaults.IconSize)) }
            } else null
        )
    }
    ManageCard {
        ClipDirection(R.drawable.ic_dir_sent, tr(R.string.clip_sync_outgoing), FolderPalette.TEAL) {
            Choice(1, R.string.clip_sync_text_type, R.string.clip_sync_share_text)
            Choice(2, R.string.clip_sync_image_type, R.string.clip_sync_share_image)
        }
        Text(tr(R.string.clip_sync_info), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        HorizontalDivider(thickness = Dp.Hairline, color = colors.outlineVariant)
        ClipDirection(R.drawable.ic_dir_received, tr(R.string.clip_sync_incoming), FolderPalette.SLATE) {
            Choice(4, R.string.clip_sync_text_type, R.string.clip_sync_read_text)
            Choice(8, R.string.clip_sync_image_type, R.string.clip_sync_read_image)
        }
        val auto = edit.clipSync and ClipWire.AUTO != 0
        if (edit.clipSync.receives(ClipWire.TEXT)) {
            DeviceSwitch(tr(R.string.clip_sync_auto), auto) { on ->
                edit.clipSync = if (on) edit.clipSync or ClipWire.AUTO else edit.clipSync and ClipWire.AUTO.inv()
            }
            Text(tr(R.string.clip_sync_warning), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        } else if (auto) {
            Text(tr(R.string.clip_sync_resume), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
    }
    if (edit.original.clipSync and 12 != 0 && !edit.changed) {
        val pending by ClipSync.pending.collectAsStateWithLifecycle(null)
        val notice = pending?.takeIf { it.pin == edit.original.pin }
        if (notice != null) {
            ClipOfferControls(notice, ButtonDefaults.filledTonalButtonColors())
        } else {
            val context = LocalContext.current
            FilledTonalButton(modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp), onClick = {
                val sync = ClipSync.current
                if (sync == null) Toast.makeText(context, tr(R.string.clip_sync_disconnected), Toast.LENGTH_SHORT).show()
                else sync.pullFrom(edit.original.pin)
            }) { Text(tr(R.string.clip_sync_pull)) }
        }
    }
}

@Composable
private fun ClipDirection(@DrawableRes icon: Int, title: String, palette: FolderPalette, choices: @Composable () -> Unit) {
    val dark = LocalAppearance.current.isDark()
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        if (showRowIcons) Icon(painterResource(icon), null, Modifier.size(18.dp), tint = palette.icon(dark))
        Text(title, Modifier.semantics { heading() }, style = MaterialTheme.typography.titleSmall,
            fontWeight = FontWeight.SemiBold, color = palette.icon(dark))
    }
    FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) { choices() }
}

@Composable
internal fun PublishClipboard(source: SendSource, file: FileMetadata, peers: List<Computer>, close: () -> Unit) {
    val type = if (source is SendSource.Text) ClipWire.TEXT else ClipWire.IMAGE
    val targets = peers.filter { it.permanent && it.clipSync.shares(type) }
    if (targets.isEmpty()) return
    if (file.size > ClipWire.LIMIT) {
        Text(tr(R.string.clip_sync_limit), style = MaterialTheme.typography.bodySmall)
        return
    }
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var busy by remember(source) { mutableStateOf(false) }
    OutlinedButton(modifier = Modifier.fillMaxWidth(), enabled = !busy, onClick = {
        if (busy) return@OutlinedButton
        busy = true
        scope.launch(Dispatchers.Main.immediate) {
            val result = try {
                val bytes = withContext(Dispatchers.IO) {
                    val data = source.openVerified(context.contentResolver, file) { ensureActive() }.use { input ->
                        val body = ByteArray(file.size.toInt())
                        DataInputStream(input).readFully(body)
                        if (input.read() != -1) throw SourceChanged()
                        body
                    }
                    if (type == ClipWire.IMAGE) clipboardPng(data) else data
                }
                val sync = ClipSync.current
                when {
                    sync == null -> R.string.clip_sync_disconnected
                    !context.clipUnlocked() -> R.string.clip_sync_locked
                    sync.publish(type, bytes, targets.map { it.pin }.toSet()) -> R.string.clip_sync_published
                    else -> R.string.clip_sync_missing
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: SourceChanged) {
                R.string.source_changed
            } catch (_: Exception) {
                if (type == ClipWire.IMAGE) R.string.clipboard_image_invalid else R.string.clip_sync_missing
            }
            busy = false
            Toast.makeText(context, tr(result), Toast.LENGTH_SHORT).show()
            if (result == R.string.clip_sync_published) close()
        }
    }) { Text(tr(R.string.clip_sync_publish, targets.joinToString { it.name }), textAlign = TextAlign.Center) }
}
