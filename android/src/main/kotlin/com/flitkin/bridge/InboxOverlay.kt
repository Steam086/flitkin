package com.flitkin.bridge

import android.util.Size
import android.view.HapticFeedbackConstants
import androidx.compose.animation.*
import androidx.compose.animation.core.spring
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun InboxOverlay(modifier: Modifier = Modifier, feed: InboxFeedback = inboxFeedback,
                          showActive: Boolean = true) {
    val current by feed.notice.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val picker = rememberFileAppPicker()
    val view = LocalView.current
    val accessibility = LocalAccessibilityManager.current
    var batch by remember { mutableStateOf<TransferRecord?>(null) }
    var visible by remember { mutableStateOf<Long?>(null) }
    val notice = current
    var reviewing by remember(notice?.id) { mutableStateOf(false) }
    var location by remember(notice?.id) { mutableStateOf<TransferRecord?>(null) }
    var attempts by remember(notice?.id) { mutableIntStateOf(0) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(notice?.id, notice?.finished, notice?.checkpoint, reviewing, location, batch, attempts, showActive, lifecycle) {
        if (notice == null || (!showActive && !notice.finished)) {
            visible = null
            return@LaunchedEffect
        }
        if (!notice.finished) delay(350)
        visible = notice.id
        if (feed.hapticOnce(notice)) view.performHapticFeedback(HapticFeedbackConstants.CONFIRM)
        if (notice.finished && !reviewing && location == null && batch == null) lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            val timeout = if (notice.checkpoint == null && attempts == 0) 8000L else 30_000L
            delay(accessibility?.calculateRecommendedTimeoutMillis(timeout, true, true, true) ?: timeout)
            feed.dismiss(notice)
        }
    }
    val n = notice?.takeIf { it.id == visible && (showActive || it.finished) }
    Box(modifier.widthIn(max = 480.dp).padding(horizontal = 16.dp), contentAlignment = Alignment.BottomCenter) {
        if (n != null) key(n.id) {
            InboxCard(n, close = { feed.dismiss(n) }, review = { reviewing = true },
                locate = { location = it }, open = { file ->
                    attempts++
                    if (n.saved > 1 && file.batchId != null && file.devicePin != null) batch = file
                    else scope.launch { file.receivedFile.openIfAvailable(context, picker) }
                })
        }
    }
    location?.let { ReceiptLocation(it) { location = null } }
    if (reviewing && notice?.checkpoint != null) {
        CheckpointDialog(notice.checkpoint, inbox = true, dismiss = { reviewing = false }) {
            reviewing = false
            feed.checkpointResult(notice, it)
        }
    }
    batch?.let { key(it) { ReceivedBatch(it) { batch = null } } }
}

@Composable
internal fun CheckpointDialog(checkpoint: ResumeCheckpoint, inbox: Boolean, dismiss: () -> Unit,
                              result: (Int) -> Unit) {
    val scope = rememberCoroutineScope()
    var deleting by remember(checkpoint) { mutableStateOf(false) }
    BridgeConfirmDialog(
        onDismiss = { if (!deleting) dismiss() },
        title = tr(R.string.discard_checkpoint_title),
        confirmLabel = tr(R.string.discard_checkpoint),
        confirmEnabled = !deleting, dismissEnabled = !deleting, destructive = true,
        onConfirm = {
            if (!deleting) {
                deleting = true
                scope.launch {
                    val cleared = withContext(Dispatchers.IO) { runCatching(checkpoint.discard).getOrDefault(false) }
                    result(when {
                        !cleared -> R.string.discard_checkpoint_failed
                        inbox -> R.string.checkpoint_cleared_inbox
                        else -> R.string.checkpoint_cleared_folder
                    })
                }
            }
        }
    ) { Text(tr(R.string.discard_checkpoint_detail, checkpoint.name, formatSize(checkpoint.bytes))) }
}

@Composable
internal fun InboxCard(n: InboxNotice, close: () -> Unit, review: () -> Unit,
                       locate: (TransferRecord) -> Unit, open: (TransferRecord) -> Unit) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    val failed = n.problem != null
    val fill by animateColorAsState(if (failed) colors.errorContainer else colors.primaryContainer,
        spring(dampingRatio = 1f), label = "Incoming background")
    val foreground = if (failed) colors.onErrorContainer else colors.onPrimaryContainer
    val size = formatSize(if (n.finished) n.done else n.total)
    Surface(Modifier.fillMaxWidth().animateContentSize(), shape = RoundedCornerShape(24.dp),
        color = fill, contentColor = foreground, shadowElevation = 6.dp) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(start = 16.dp, end = 12.dp, top = 12.dp, bottom = 12.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.size(42.dp).background(if (failed) colors.error else colors.tertiaryContainer, CircleShape),
                    contentAlignment = Alignment.Center) {
                    AnimatedContent(when {
                        failed -> R.drawable.ic_close
                        n.finished -> R.drawable.ic_check
                        else -> R.drawable.ic_download
                    }, transitionSpec = { (fadeIn() + scaleIn(initialScale = 0.65f)) togetherWith fadeOut() },
                        label = "Incoming state") { icon ->
                        Icon(painterResource(icon), null, Modifier.size(26.dp),
                            tint = if (failed) colors.onError else colors.onTertiaryContainer)
                    }
                }
                Column(Modifier.weight(1f).padding(start = 12.dp)) {
                    Text(n.title, Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                        style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.Bold)
                    Text(tr(R.string.from_size, n.peer, size), maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
                        style = MaterialTheme.typography.bodySmall)
                }
                IconButton(onClick = close) { Icon(painterResource(R.drawable.ic_close), tr(R.string.close_incoming)) }
            }
            if (!n.finished) {
                Text(n.name, maxLines = 1, overflow = TextOverflow.MiddleEllipsis, style = MaterialTheme.typography.bodyMedium)
                LinearProgressIndicator(progress = { n.done.toFloat() / n.total.coerceAtLeast(1) },
                    modifier = Modifier.fillMaxWidth(), color = colors.tertiary, trackColor = colors.surface)
                val remaining = formatShortSize(n.total - n.done)
                val speed = n.speed?.let { " · ${formatShortSize(it)}/s" }.orEmpty()
                Text(if (n.done == n.total) tr(R.string.verifying) else tr(R.string.remaining_data, remaining, speed), style = MaterialTheme.typography.labelMedium)
            }
            n.problem?.let { Text(it, style = MaterialTheme.typography.bodyMedium) }
            n.checkpoint?.let { checkpoint ->
                TextButton(onClick = review, modifier = Modifier.align(Alignment.End)) {
                    Text(tr(R.string.review_checkpoint, formatSize(checkpoint.bytes)))
                }
            }
            if (n.samples.isNotEmpty()) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    n.samples.forEach { file -> key(file.uri) { InboxPreview(file) } }
                    if (n.saved == 1) Box(Modifier.weight(1f)) {
                        HistoryFileName(n.samples.first().name, MaterialTheme.typography.bodyMedium)
                    } else if (n.saved > n.samples.size) {
                        Text(tr(R.string.remaining_plus, n.saved - n.samples.size), style = MaterialTheme.typography.labelLarge)
                    }
                }
                FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End,
                    itemVerticalAlignment = Alignment.CenterVertically) {
                    if (n.saved == 1) TextButton(onClick = { locate(n.samples.first()) }) {
                        Text(tr(R.string.view_location), color = foreground)
                    }
                    Button(onClick = { open(n.samples.first()) }) {
                        Text(if (n.saved == 1) tr(R.string.open_file) else tr(R.string.view_batch))
                    }
                }
            }
        }
    }
}

@Composable
private fun InboxPreview(file: TransferRecord) {
    val resolver = LocalContext.current.contentResolver
    val thumbnail by produceState<ImageBitmap?>(null, file.uri) {
        val type = fileMime(file.name)
        if (type.startsWith("image/") || type.startsWith("video/")) value = withContext(Dispatchers.IO) {
            try {
                resolver.loadThumbnail(file.receivedFile.location, Size(144, 144), null).asImageBitmap()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) { null }
        }
    }
    Box(Modifier.size(46.dp).clip(RoundedCornerShape(12.dp)).background(MaterialTheme.colorScheme.surface),
        contentAlignment = Alignment.Center) {
        val image = thumbnail
        val ext = file.name.substringAfterLast('.', "")
        when {
            image != null -> Image(image, file.name, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
            ext.length in 1..4 -> Text(ext.uppercase(), style = MaterialTheme.typography.labelSmall,
                maxLines = 1, color = MaterialTheme.colorScheme.onSurface)
            else -> Icon(painterResource(R.drawable.ic_document), file.name, tint = MaterialTheme.colorScheme.onSurface)
        }
    }
}
