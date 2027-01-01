package com.flitkin.bridge

import android.app.KeyguardManager
import android.os.SystemClock
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.io.Closeable
import java.io.DataInputStream
import java.io.EOFException
import java.io.IOException
import java.net.ProtocolException
import java.net.Socket
import java.net.SocketTimeoutException
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

private const val APPROVAL_READ_MS = 100

internal class ReceiveRequest(val peer: Computer, val files: List<FileMetadata>, val until: Long) {
    val answer = ArrayBlockingQueue<Boolean>(1)
    val size = files.sumOf { it.size }
}

internal val Incoming = ReceiveGate(Computers.sessions, SystemClock::elapsedRealtime)

internal class ReceiveGate(private val sessions: Sessions, private val clock: () -> Long) {
    private val pending = MutableStateFlow<ReceiveRequest?>(null)
    val request = pending.asStateFlow()
    private val batches = Continuations()

    fun clear(pin: String) {
        batches.clear(pin)
        pending.value?.takeIf { it.peer.pin == pin }?.answer?.offer(false)
    }

    fun approve(socket: Closeable, sender: Computer, offer: Manifest,
                notify: (ReceiveRequest) -> Unit, input: DataInputStream? = null, dismiss: () -> Unit): Manifest {
        val req = ReceiveRequest(sender, offer.files, clock() + FILE_OFFER_MS)
        synchronized(sessions) {
            if (!sessions.belongsTo(socket, sender.pin) || sender.expired) throw OfferDeclined(DECLINED)
            if (offer.index > 0) return batches.claim(sender.pin, offer, clock())
            if (sender.permanent) return offer
            if (!pending.compareAndSet(null, req)) throw OfferDeclined(RECEIVER_BUSY)
        }
        try {
            runCatching { notify(req) }.onFailure { Diagnostics.warn(LogEvent.NOTIFICATION, it) }
            if (!awaitAnswer(socket, input, req) || sender.expired) throw OfferDeclined(DECLINED)
            if (clock() >= req.until) throw OfferDeclined(TIMED_OUT)
            if (!sessions.belongsTo(socket, sender.pin)) throw OfferDeclined(DECLINED)
            return offer
        } finally {
            runCatching { dismiss() }.onFailure { Diagnostics.warn(LogEvent.NOTIFICATION, it) }
            pending.compareAndSet(req, null)
        }
    }

    private fun awaitAnswer(socket: Closeable, input: DataInputStream?, req: ReceiveRequest): Boolean {
        val wire = socket as? Socket
        val previous = wire?.soTimeout ?: 0
        try {
            wire?.soTimeout = APPROVAL_READ_MS
            while (true) {
                if (!sessions.belongsTo(socket, req.peer.pin)) throw OfferDeclined(DECLINED)
                val left = req.until - clock()
                if (left <= 0) throw OfferDeclined(TIMED_OUT)
                if (wire == null || input == null) {
                    req.answer.poll(minOf(left, 500L), TimeUnit.MILLISECONDS)?.let { return it }
                    continue
                }
                req.answer.poll()?.let { return it }
                if (left < APPROVAL_READ_MS) wire.soTimeout = left.toInt()
                val failure = try {
                    if (input.read() < 0) EOFException() else ProtocolException()
                } catch (_: SocketTimeoutException) {
                    continue
                } catch (e: IOException) {
                    e
                }
                // Keep the v1 refusal byte, but distinguish wire failure from a decision.
                throw OfferDeclined(DECLINED).apply { initCause(failure) }
            }
        } finally {
            if (wire != null && !wire.isClosed) wire.soTimeout = previous
        }
    }

    fun saved(sender: Computer, batch: Manifest) {
        batches.advance(sender.pin, batch, clock())
    }
}

@Composable
internal fun ReceiveDialog() {
    val current by Incoming.request.collectAsStateWithLifecycle()
    val req = current ?: return
    val app = LocalContext.current
    key(req) {
        var seconds by remember { mutableIntStateOf(0) }
        LaunchedEffect(req) {
            while (true) {
                seconds = ((req.until - SystemClock.elapsedRealtime() + 999) / 1000).coerceAtLeast(0).toInt()
                if (seconds == 0) break
                delay(500)
            }
        }
        val colors = MaterialTheme.colorScheme
        BridgeSheet(
            onDismiss = { req.answer.offer(false) },
            gesturesEnabled = false,
            secure = true
        ) {
            Column(
                Modifier.fillMaxWidth().padding(horizontal = 22.dp).padding(bottom = 24.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp)
            ) {
                LazyColumn(Modifier.fillMaxWidth().weight(1f, fill = false)) {
                    item {
                        TaskSheetHeader(tr(R.string.receive_request), { req.answer.offer(false) })
                        Surface(Modifier.fillMaxWidth().padding(vertical = 12.dp),
                            shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
                            Column(Modifier.padding(14.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                Text(req.peer.name, style = MaterialTheme.typography.titleMedium, maxLines = 2)
                                Text(tr(R.string.temporary_id, req.peer.pin.take(12)), style = MaterialTheme.typography.bodySmall,
                                    color = colors.onSurfaceVariant)
                                Text(qty(R.plurals.file_total, req.files.size, formatSize(req.size)),
                                    style = MaterialTheme.typography.bodyMedium)
                            }
                        }
                    }
                    items(req.files) { file ->
                        HorizontalDivider(color = colors.outlineVariant)
                        Text(file.name, Modifier.padding(top = 8.dp), style = MaterialTheme.typography.bodyMedium)
                        Text(formatSize(file.size), Modifier.padding(bottom = 8.dp),
                            style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                    }
                }
                Text(qty(R.plurals.auto_decline, seconds), style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant)
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    OutlinedButton(
                        onClick = { req.answer.offer(false) },
                        modifier = Modifier.weight(1f).heightIn(min = 48.dp)
                    ) { Text(tr(R.string.decline)) }
                    Button(
                        enabled = seconds > 0,
                        onClick = {
                            if (!app.getSystemService(KeyguardManager::class.java).isKeyguardLocked) req.answer.offer(true)
                        },
                        modifier = Modifier.weight(1.4f).heightIn(min = 48.dp)
                    ) { Text(tr(R.string.receive)) }
                }
            }
        }
    }
}
