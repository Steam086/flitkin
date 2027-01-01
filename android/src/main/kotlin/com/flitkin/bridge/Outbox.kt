package com.flitkin.bridge

import android.content.Context
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import java.io.*
import java.lang.ref.WeakReference
import java.net.Socket
import java.net.SocketTimeoutException
import javax.net.ssl.SSLSocket
import java.security.MessageDigest
import java.text.Normalizer
import kotlin.concurrent.thread
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.flow.updateAndGet

internal class MissingReceipt(
    val clipboard: Boolean = false, val proof: Proof? = null, cause: IOException? = null
) : IOException(null, cause)
internal data class ReceiptRecovery(val proof: Proof, val state: SendState)
internal class ClipboardFailure(@param:androidx.annotation.StringRes val reason: Int) : IOException() {
    override val message get() = tr(reason)
}
internal object ClipboardUnconfirmed : UiMessage by msg(R.string.clipboard_uncertain)
internal const val CLIPBOARD_LIMIT = 1L shl 20

internal const val CLIPBOARD_IMAGE_LIMIT = 32L shl 20

private fun checkClipboardReply(code: Int, picture: Boolean) {
    when (code) {
        1 -> return
        2 -> throw ClipboardFailure(if (picture) R.string.clipboard_image_denied else R.string.clipboard_denied)
        3 -> throw ClipboardFailure(R.string.clipboard_image_invalid)
        4 -> throw ClipboardFailure(R.string.clipboard_image_busy)
        0 -> throw ClipboardFailure(R.string.clipboard_failed)
        else -> throw IOException("Missing clipboard response")
    }
}

internal fun sendDocument(
    input: DataInputStream, output: DataOutputStream, source: InputStream,
    name: String, size: Long, attempt: SendAttempt? = null, clipboard: Boolean = false, manifest: Manifest? = null,
    resume: Boolean = false, extended: Boolean = false, download: Boolean = false,
    socket: Socket? = null, picture: Boolean = false, progress: (Long) -> Unit
): String {
    require(!picture || clipboard)
    val bytes = if (clipboard) {
        require(size in 1..(if (picture) CLIPBOARD_IMAGE_LIMIT else CLIPBOARD_LIMIT))
        ByteArray(0)
    } else Normalizer.normalize(name, Normalizer.Form.NFC).encodeToByteArray().also { validFileName(it) }
    require(size in 0..MAX_FILE_BYTES)
    attempt?.attach(source)
    val token = if (extended && !download && !clipboard) java.util.UUID.randomUUID() else null
    val meta = if (manifest != null) {
        require(!clipboard && manifest.files[manifest.index] == FileMetadata(bytes.decodeToString(), size))
        manifest.header()
    } else if (clipboard) java.nio.ByteBuffer.allocate(7)
        .put((if (picture) OFFER_PNG else OFFER_TEXT).toByte()).putShort(0).putInt(size.toInt()).array()
    else Manifest(null, 1, 0, listOf(FileMetadata(bytes.decodeToString(), size))).header()
    if (token == null) output.write(meta)
    else output.write(java.nio.ByteBuffer.allocate(meta.size + 16).put(meta)
        .putLong(token.mostSignificantBits).putLong(token.leastSignificantBits).array())
    output.flush()
    if (clipboard) checkClipboardReply(input.read(), picture)
    else when (val code = input.read()) {
        1 -> Unit
        DECLINED, TIMED_OUT, RECEIVER_BUSY -> throw OfferDeclined(code)
        else -> throw IOException("File declined")
    }
    val skip = if (resume) input.readLong() else 0L
    require(skip in 0..size)
    progress(skip)
    val sha = MessageDigest.getInstance("SHA-256")
    if (skip > 0) {
        val proof = withPayload { buf ->
            readPrefix(source, buf, sha, skip, extended) {
                attempt?.checkRunning()
                progress(skip)
            }
        }
        if (extended) {
            attempt?.finalizing = true
            socket?.soTimeout = FINALIZE_TIMEOUT
            try {
                output.write(proof)
                output.flush()
                when (input.read()) {
                    1 -> Unit
                    0 -> throw FolderError(msg(R.string.resume_mismatch))
                    else -> throw IOException("Resume check interrupted")
                }
            } finally {
                attempt?.finalizing = false
                socket?.soTimeout = TRANSFER_STALL_MILLIS.toInt()
            }
            progress(skip)
        }
    }
    var done = skip
    readBlocks(source, size - skip, attempt) { buffer, count ->
        sha.update(buffer, 0, count)
        var at = 0
        while (at < count) {
            attempt?.checkRunning()
            val len = minOf(count - at, 16 * 1024)
            output.write(buffer, at, len)
            at += len
            done += len
            progress(done)
        }
    }
    attempt?.checkRunning()
    if (source.read() != -1) throw IOException("Source changed")
    val digest = sha.digest()
    attempt?.beginDigest()
    if (resume) {
        attempt?.finalizing = true
        socket?.soTimeout = FINALIZE_TIMEOUT
    }
    try {
        output.write(digest)
        output.flush()
        if (clipboard) checkClipboardReply(input.read(), picture)
        else if (input.read() != 1) throw MissingReceipt()
        val receipt = ByteArray(32).also(input::readFully)
        if (!MessageDigest.isEqual(receipt, digest)) throw MissingReceipt()
        if (clipboard) {
            // Clipboard receipts confirm delivery but have no saved filename.
            attempt?.confirmed("")
            return ""
        }
        val length = input.readUnsignedShort()
        if (length !in 1..255) throw MissingReceipt()
        val actual = validFileName(ByteArray(length).also(input::readFully), 255)
        attempt?.confirmed(actual)
        return actual
    } catch (e: ClipboardFailure) {
        throw e
    } catch (e: IOException) {
        throw MissingReceipt(clipboard, token?.let { Proof(it, digest) }, e.takeUnless { it is MissingReceipt })
    }
}

internal data class SendState(
    val peer: String, val name: String = "", val sent: Long = 0, val size: Long = -1,
    val outcome: UiMessage? = null, val failed: Boolean = false,
    val batchId: String, val number: Int = 1, val total: Int = 1,
    val startedAt: Long? = null, val bytesPerSecond: Long? = null, val route: String = HistoryValue.LAN.stored, val pin: String = "",
    val queueId: String = batchId, val deliveries: List<Delivery> = emptyList(), val canRetry: Boolean = false, val resumed: Long = 0,
    val clipboard: Boolean = false, val instant: Boolean = false,
    val preflight: SendStage = SendStage.CONNECTING, val hiddenOnHome: Boolean = false,
    val trayId: Long? = null
) {
    val result get() = outcome?.render()
    val multi get() = deliveries.size > 1
    val deviceNumber get() = deliveries.indexOfFirst { it.pin == pin } + 1
    val currentDelivery get() = deliveries.getOrNull(deviceNumber - 1)
    val fileNumber get() = (currentDelivery?.confirmed ?: 0) + number
    val fileCount get() = currentDelivery?.total ?: total
    val partial get() = failed && deliveries.any { it.confirmed > 0 }
    // An in-memory draft must not keep the share service running indefinitely.
    val holdsAccess get() = outcome == null || multi && canRetry
    val activeBatchId get() = if (outcome == null) batchId else null
}

internal object Outbox {
    private val waiting = linkedMapOf<Socket, String>()
    private val browsing = mutableMapOf<Socket, FolderCall>()
    private val folders = MutableStateFlow<Set<String>>(emptySet())
    val folderPeers = folders.asStateFlow()

    private val visibleFolders = MutableStateFlow<Set<String>>(emptySet())
    val folderPresence = visibleFolders.asStateFlow()
    private val rearming = mutableMapOf<String, Runnable>()

    private fun endBrowse(pin: String) {
        folders.value = browsing.values.mapTo(mutableSetOf()) { it.peer.pin }
        if (pin in folders.value) return
        if (pin in peers.value) {
            visibleFolders.value -= pin
            return
        }
        val expire = object : Runnable {
            override fun run() = synchronized(this@Outbox) {
                if (rearming.remove(pin, this)) visibleFolders.value -= pin
            }
        }
        rearming[pin] = expire
        handler.postDelayed(expire, 1_000L)
    }

    internal const val SCREEN_SLEEP = 1
    internal const val SCREEN_ACTIVE = 0
    private class Standby(val power: PowerPolicy, val wakeCheck: Boolean, val screenReports: Boolean,
                          var asleep: Boolean) {
        var expected = PONG
        var polled = false
        var verifiedAt = SystemClock.elapsedRealtime()
    }
    private val standby = mutableMapOf<Socket, Standby>()
    private val checks = mutableMapOf<Socket, CompletableDeferred<Boolean>>()
    private val standbyWatches = mutableMapOf<String, MutableStateFlow<Long>>()

    private fun standbyChanged(pin: String) {
        standbyWatches[pin]?.let { it.value++ }
    }

    suspend fun watchStandby(pin: String, wait: suspend (Long) -> Unit = { delay(it) }) = coroutineScope {
        val changes = MutableStateFlow(0L)
        synchronized(this@Outbox) {
            ensureActive()
            standbyWatches[pin] = changes
        }
        try {
            changes.collectLatest {
                while (isActive) {
                    val next = checkStandby(this@coroutineScope, 90_000L, { peer, _ -> peer == pin }, {}) ?: break
                    wait(next)
                }
            }
        } finally {
            synchronized(this@Outbox) { standbyWatches.remove(pin, changes) }
        }
    }

    private fun leaveStandby(socket: Socket) {
        if (standby.remove(socket)?.wakeCheck != true) return
        checks.remove(socket)?.complete(false)
        waiting[socket]?.let(::standbyChanged)
    }

    fun retireStandby(power: PowerPolicy) {
        val idle = synchronized(this) {
            standby.filter { (socket, owner) ->
                owner.power === power && socket !== active?.transport && socket in waiting
            }.keys.toList().also { sockets ->
                sockets.forEach { leaveStandby(it); waiting.remove(it) }
                if (sockets.isNotEmpty()) peers.value = waiting.values.toSet()
            }
        }
        if (idle.isNotEmpty()) thread(name = "flitkin-retire") { idle.forEach { it.closeQuietly() } }
    }

    private fun answerFocus(socket: Socket, output: DataOutputStream, asleep: Boolean?) = synchronized(socket) {
        if (synchronized(this) { socket in waiting && active?.transport !== socket }) {
            Computers.sessions.requireActive(socket)
            if (asleep != null) output.status(if (asleep) STATE_ASLEEP else 0)
            output.standby(PONG)
        }
    }

    @Synchronized fun sleepStandby(scope: CoroutineScope, power: PowerPolicy) {
        for ((socket, owner) in standby) {
            if (owner.power !== power || !owner.screenReports || owner.asleep) continue
            val pin = waiting[socket] ?: continue
            owner.asleep = true
            checks.remove(socket)?.complete(false)
            standbyChanged(pin)
            scope.launch {
                try {
                    synchronized(socket) {
                        if (synchronized(this@Outbox) {
                            isActive && standby[socket] === owner && owner.asleep
                        }) {
                            Computers.sessions.requireActive(socket)
                            socket.getOutputStream().standby(SCREEN, SCREEN_SLEEP)
                        }
                    }
                } catch (e: IOException) {
                    if (isActive && !socket.isClosed) Diagnostics.note(LogEvent.SEND_CHANNEL, LanStage.WRITE, "channel_failed", e)
                }
            }
        }
    }

    fun wakeStandby(scope: CoroutineScope, power: PowerPolicy, lost: (String) -> Unit) {
        checkStandby(scope, 0, { _, owner -> owner.power === power && owner.screenReports && owner.asleep },
            lost, waking = true)
    }

    fun checkStandby(scope: CoroutineScope, power: PowerPolicy, lost: (String) -> Unit) {
        checkStandby(scope, 30_000L, { _, owner -> owner.power === power }, lost)
    }

    fun checkStale(scope: CoroutineScope, power: PowerPolicy, lost: (String) -> Unit) {
        checkStandby(scope, 90_000L, { _, owner -> owner.power === power && owner.polled }, lost)
    }

    @Synchronized private fun checkStandby(scope: CoroutineScope, idleMillis: Long,
        eligible: (String, Standby) -> Boolean, lost: (String) -> Unit, waking: Boolean = false): Long? {
        var next: Long? = null
        for ((socket, owner) in standby) {
            if (!owner.wakeCheck || socket in checks || socket === active?.transport) continue
            val pin = waiting[socket] ?: continue
            if ((!waking && owner.asleep) || !eligible(pin, owner)) continue
            val remaining = owner.verifiedAt + idleMillis - SystemClock.elapsedRealtime()
            if (remaining > 0) {
                next = minOf(next ?: remaining, remaining)
                continue
            }
            val command = if (waking) SCREEN_ACK else PONG
            owner.asleep = false
            owner.expected = command
            val pong = CompletableDeferred<Boolean>()
            checks[socket] = pong
            scope.launch {
                // Keep network I/O outside the Outbox lock.
                launch {
                    try {
                        synchronized(socket) {
                            if (synchronized(this@Outbox) {
                                isActive && checks[socket] === pong && standby[socket] === owner
                            }) {
                                Computers.sessions.requireActive(socket)
                                if (waking) socket.getOutputStream().standby(SCREEN, SCREEN_ACTIVE)
                                else socket.getOutputStream().standby(PING)
                            }
                        }
                    } catch (e: IOException) {
                        if (isActive && !socket.isClosed) Diagnostics.note(LogEvent.SEND_CHANNEL, LanStage.WRITE, "channel_failed", e)
                        pong.complete(false)
                    }
                }
                if (withTimeoutOrNull(1200) { pong.await() } == true) return@launch
                val stale = synchronized(this@Outbox) {
                    if (!isActive || checks[socket] !== pong || standby[socket] !== owner ||
                        active?.transport === socket || socket in browsing) false
                    else {
                        leaveStandby(socket)
                        waiting.remove(socket)
                        peers.value = waiting.values.toSet()
                        true
                    }
                }
                if (stale) {
                    socket.closeQuietly()
                    if (pin !in peers.value) lost(pin)
                }
            }.invokeOnCompletion {
                synchronized(this@Outbox) {
                    if (checks.remove(socket, pong) && standby[socket] === owner) standbyChanged(pin)
                }
            }
        }
        return next
    }

    @Synchronized fun reserve(call: FolderCall): Socket? {
        val socket = waiting.entries.lastOrNull { it.value == call.peer.pin && active?.transport !== it.key }?.key
            ?: return null
        leaveStandby(socket)
        waiting.remove(socket)
        browsing[socket] = call
        visibleFolders.value += call.peer.pin
        folders.value = folders.value + call.peer.pin
        peers.value = waiting.values.toSet()
        return socket
    }

    @Synchronized fun remoteBrowser() = tails
    @Synchronized fun phoneBrowser() = link.get()

    private val peers = MutableStateFlow<Set<String>>(emptySet())
    val ready = peers.asStateFlow()
    private val current = MutableStateFlow<SendState?>(null)
    val state = current.asStateFlow()

    fun updateSpeed(task: SendState, speed: Long?) =
        current.updateAndGet { latest ->
            if (latest?.activeBatchId == task.batchId && latest.pin == task.pin && latest.number == task.number &&
                latest.startedAt == task.startedAt && latest.sent == task.sent && latest.sent < latest.size)
                latest.copy(bytesPerSecond = speed)
            else latest
        }

    private var link = WeakReference<PhoneLinks>(null)
    private var tails: TailSender? = null
    @Synchronized fun attach(remote: TailSender) { tails = remote }
    @Synchronized fun detach(remote: TailSender) { if (tails === remote) tails = null }

    private var work: Closeable? = null
    private var active: SendAttempt? = null
    private var awaiting: Socket? = null

    @Synchronized fun attach(phones: PhoneLinks) { link = WeakReference(phones) }

    @Synchronized fun detach(phones: PhoneLinks) {
        if (link.get() !== phones) return
        link.clear()
        if (batch?.computer?.mobile == true) stop(msg(R.string.lan_disconnected), "service_unavailable")
    }

    @Synchronized private fun timedOut(socket: Socket, timeoutMs: Int) {
        val attempt = active ?: return
        if (attempt.transport === socket && awaiting === socket) {
            attempt.channelTimeoutMs = timeoutMs
            thread(name = "flitkin-timeout") { socket.closeQuietly() }
        }
    }

    private var batch: SendBatch? = null
    private var queue: SendQueue? = null
    private var expiry: Job? = null
    private val recent = linkedMapOf<String, SendQueue>()
    private val pending = MutableStateFlow<List<PendingDelivery>>(emptyList())
    val pendingFiles = pending.asStateFlow()
    private val historyWriter = CoroutineScope(Dispatchers.IO.limitedParallelism(1) + kotlinx.coroutines.SupervisorJob())

    private fun updateHistory(id: String, rows: List<IncompleteSend>) {
        val history = TransferHistory.get(AppText.context)
        historyWriter.launch {
            try {
                history.updateIncomplete(id, rows)
            } catch (e: Exception) {
                Diagnostics.error(LogEvent.HISTORY_WRITE, e)
            }
        }
    }

    private fun rememberFailures(group: SendQueue, attempt: String, retry: Boolean) {
        recent.entries.removeAll { it.value === group }
        if (group.allDelivered && attempt == group.id) return
        val rows = group.incomplete(attempt)
        val reviewed = group.reviewedDocuments
        if (retry && rows.isNotEmpty() && group.files.none { it is SendSource.Text }) {
            // Keep the selection's block checks in memory only. No new URI grants or document copies.
            recent[attempt] = group
            if (reviewed == null) {
                val cached = recent.filterValues { it.reviewedDocuments == null }
                if (cached.size > 8) recent.remove(cached.keys.first())
            }
        }
        if (reviewed != null) {
            val remaining = pending.value.filterNot { it.row.queueId == group.id }
            pending.value = if (!retry) remaining else remaining + rows.map {
                PendingDelivery(it, reviewed.subList(it.confirmed, reviewed.size))
            }
        }
        updateHistory(group.id, rows)
    }

    @Synchronized fun retrySources(row: IncompleteSend): List<SendSource>? {
        val group = recent[row.attempt] ?: return null
        if (group.id != row.queueId || group.deliveries.none {
                it.pin == row.pin && it.confirmed == row.confirmed && it.confirmed < it.total && it.outcome != null
            }) return null
        return group.files.drop(row.confirmed)
    }

    @Synchronized fun removePending(row: IncompleteSend) {
        if (batch != null || pending.value.none { it.row == row }) return
        val group = recent[row.attempt] ?: return
        if (current.value?.queueId == row.queueId) dismiss()
        group.removeRecipient(row.pin)
        pending.value = pending.value.filterNot { it.row == row }
        val remaining = pending.value.filter { it.row.queueId == row.queueId }
        if (remaining.isEmpty()) recent.remove(row.attempt)
        updateHistory(row.queueId, remaining.map { it.row })
    }

    @Synchronized fun forgetFailure(row: IncompleteSend) {
        if (batch != null && queue?.id == row.queueId ||
            recent.any { (id, group) -> group.id == row.queueId && id != row.attempt }) return
        if (current.value?.queueId == row.queueId) dismiss()
        pending.value = pending.value.filterNot { it.row.queueId == row.queueId }
        recent.remove(row.attempt)
        updateHistory(row.queueId, emptyList())
    }

    @Synchronized fun forgetFailures(rows: List<IncompleteSend>) {
        val removable = rows.filter { row ->
            !(batch != null && queue?.id == row.queueId) &&
                recent.none { (id, group) -> group.id == row.queueId && id != row.attempt }
        }
        if (removable.isEmpty()) return
        val ids = removable.mapTo(mutableSetOf()) { it.queueId }
        if (current.value?.queueId in ids) dismiss()
        pending.value = pending.value.filterNot { it.row.queueId in ids }
        removable.forEach { recent.remove(it.attempt) }
        val history = TransferHistory.get(AppText.context)
        historyWriter.launch {
            try {
                history.clearIncomplete(ids)
            } catch (e: Exception) {
                Diagnostics.error(LogEvent.HISTORY_WRITE, e)
            }
        }
    }

    @Synchronized fun hideFinished(expected: SendState? = null) {
        if (batch == null && (expected == null || current.value === expected)) {
            current.update { it?.copy(hiddenOnHome = true) }
        }
    }

    private val handler by lazy { Handler(Looper.getMainLooper()) }

    @Synchronized fun start(next: SendBatch, targets: List<Computer> = listOf(next.computer)): Boolean {
        if (next.computer.expired || batch != null || (link.get() == null && tails == null)) return false
        require(targets.firstOrNull() == next.computer)
        val group = if (next.clipboard) null else SendQueue(next, targets)
        work = Bridge.beginWork() ?: return false
        expiry?.cancel()
        queue = group
        batch = next
        offer(next)
        return true
    }

    private fun remoteOffer(next: SendBatch, links: TailSender) {
        val plain = Socket()
        active = SendAttempt(plain)
        awaiting = plain
        current.update { it?.copy(route = "Tailscale") }
        thread(name = "flitkin-tail-send") {
            var cause: Exception? = null
            try {
                plain.use { links.send(next.computer, it) }
            } catch (e: Exception) {
                cause = e
            } finally {
                synchronized(this) {
                    if (active?.transport === plain) {
                        active = null
                        val beforeOffer = awaiting === plain
                        awaiting = null
                        if (beforeOffer) remoteFailed(next, cause)
                        else finish(msg(R.string.check_peer_connection), true, cause = cause, reason = "channel_failed")
                    }
                }
            }
        }
    }

    // No clipboard header or body has been sent before READY.
    private fun remoteFailed(job: SendBatch, cause: Exception?) {
        val reason = msg(when {
            cause is TailConnectionFailure -> cause.reason
            cause.identityFailure() -> R.string.identity_not_verified
            cause is SocketTimeoutException -> R.string.connect_timeout
            cause is javax.net.ssl.SSLException -> R.string.tail_secure_failed
            cause is java.net.UnknownHostException -> R.string.check_magicdns
            else -> R.string.check_desktop
        })
        if (cause is NegotiationFailure || !job.clipboard || job.computer.route?.mode != RouteMode.AUTO ||
            cause !is IOException && cause !is TailConnectionFailure) {
            return finish(reason, true, cause = cause, reason = "channel_failed", stage = LanStage.DIAL)
        }
        Diagnostics.note(LogEvent.SEND_CHANNEL, LanStage.DIAL, "channel_failed", cause, job.diagnostic)
        job.clipboardLanFallback = true
        if (job.channel(waiting) != null) return offer(job)
        current.update { it?.copy(route = Bridge.state.value.localRoute) }
        handler.postDelayed({
            synchronized(this) {
                if (batch === job && active == null) finish(msg(R.string.lan_not_ready, reason), true,
                    cause = cause, reason = "receive_timeout", stage = LanStage.WAIT_RECEIVER, timeoutMs = 2000)
            }
        }, 2000)
    }

    private fun offer(next: SendBatch) {
        if (next.diagnostic == null)
            next.diagnostic = if (next.clipboard) Diagnostics.begin(LogEvent.CLIPBOARD, peer = next.computer.pin)
                else Diagnostics.begin(LogEvent.SEND, next.total, peer = next.computer.pin)
        val tray = (next.file as? TraySource)?.item
        val pending = SendState(next.computer.name, pin = next.computer.pin, route = Bridge.state.value.localRoute,
            name = tray?.name ?: next.reviewed?.get(next.index)?.name.orEmpty(),
            batchId = next.id, number = next.index + 1, total = next.total,
            queueId = queue?.id ?: next.id, deliveries = queue?.deliveries.orEmpty(), clipboard = next.clipboard,
            instant = next.instantResult != null, trayId = tray?.id,
            preflight = if (next.recovery == null) SendStage.CONNECTING else SendStage.CONFIRMING)
        current.value = pending
        if (next.computer.expired) return finish(msg(R.string.pairing_expired), true,
            reason = "pairing_expired", stage = LanStage.OFFER)
        if (next.clipboardLanFallback && Computers.all.value.none {
                it.pin == next.computer.pin && it.permanent && !it.mobile && it.lanAllowed
            }) return finish(msg(R.string.clipboard_route_changed), true, reason = "route_changed")
        val route = next.computer.route
        val socket = if (route?.mode == RouteMode.TAIL) null else next.channel(waiting)
        if (socket == null) {
            if (!next.clipboardLanFallback && route?.enabled == true && !next.computer.mobile) {
                val remote = tails ?: return finish(msg(R.string.restart_bridge), true, reason = "service_unavailable")
                if (route.mode == RouteMode.AUTO && next.computer.pin in Bridge.state.value.online) {
                    handler.postDelayed({
                        synchronized(this) {
                            if (current.value === pending && active == null && batch === next) remoteOffer(next, remote)
                        }
                    }, 300)
                } else remoteOffer(next, remote)
                return
            }
            val phones = link.get()
            val key = Computers.keys[next.computer.pin]
            if (next.computer.mobile && phones != null && key != null) {
                val plain = Socket()
                active = SendAttempt(plain)
                thread(name = "flitkin-direct") {
                    var cause: Exception? = null
                    try {
                        plain.use { phones.sendOnce(next.computer, key, plain) }
                    } catch (e: Exception) {
                        cause = e
                    } finally {
                        synchronized(this) {
                            if (active?.transport === plain) {
                                active = null
                                finish(msg(when {
                                    cause.identityFailure() -> R.string.identity_not_verified
                                    cause is SocketTimeoutException -> R.string.connect_timeout
                                    else -> R.string.check_other_wifi
                                }), true, cause = cause, reason = "channel_failed", stage = LanStage.DIAL)
                            }
                        }
                    }
                }
            } else if (next.index == 0 && next.recovery == null) {
                finish(msg(R.string.peer_offline), true, reason = "peer_offline", stage = LanStage.WAIT_RECEIVER)
            } else handler.postDelayed({
                synchronized(this) {
                    if (current.value === pending && active == null) finish(msg(R.string.receive_timeout), true,
                        reason = "receive_timeout", stage = LanStage.WAIT_RECEIVER, timeoutMs = 15_000)
                }
            }, 15000)
            return
        }
        leaveStandby(socket)
        active = SendAttempt(socket)
        awaiting = socket
        val fallbackReady = !next.clipboardLanFallback && route?.mode == RouteMode.AUTO &&
            next.computer.pin in Bridge.state.value.tailOnline
        val timeout = if (fallbackReady) 300 else if (next.quick) 5500 else 15_000
        handler.postDelayed({ timedOut(socket, timeout) }, timeout.toLong())
        thread(name = "flitkin-offer") {
            try {
                Computers.sessions.requireActive(socket)
                synchronized(socket) { socket.getOutputStream().standby(OFFER, TAIL_UPLOAD) }
            } catch (e: IOException) {
                if (!socket.isClosed) Diagnostics.note(LogEvent.SEND_CHANNEL, LanStage.WRITE, "channel_failed", e, next.diagnostic)
                socket.closeQuietly()
            }
        }
    }

    private fun finish(message: UiMessage, failed: Boolean, stopAll: Boolean = false, cause: Exception? = null,
                       reason: String? = null, stage: LanStage = LanStage.CHANNEL, timeoutMs: Int = 0) {
        val job = batch ?: return
        val outcome = reason ?: when {
            !failed -> "completed"
            job.recovery != null -> "receipt_failed"
            cause is MissingReceipt -> "receipt_missing"
            cause is SourceChanged -> "source_changed"
            cause is OfferDeclined -> "declined"
            cause is SocketTimeoutException -> "send_timeout"
            else -> "transfer_failed"
        }
        if (failed && job.recovery != null && !stopAll && outcome != "skipped") {
            Diagnostics.note(LogEvent.RECEIPT, LanStage.QUERY, "receipt_failed", cause, job.diagnostic, timeoutMs = timeoutMs)
        }
        job.diagnostic?.finish(cause, failed, cancelled = stopAll && failed,
            count = if (job.clipboard) 0 else job.index + if (failed) 0 else 1,
            bytes = if (job.clipboard) 0 else job.confirmedBytes, stage = stage, reason = outcome, timeoutMs = timeoutMs)
        val result = if (failed && job.recovery != null) msg(R.string.delivery_unconfirmed) else message
        val group = queue
        val changed = cause is SourceChanged
        val next = group?.finish(job, result, failed, stopAll || changed)
        if (next != null) {
            batch = next
            offer(next)
            return
        }
        batch = null
        work?.close()
        work = null
        if (job.instantResult != null) {
            current.value = null
            job.instantResult.complete(if (failed) result else null)
            return
        }
        val retry = group != null && !group.allDelivered && !changed &&
            (!stopAll || group.reviewedDocuments != null && job.id != group.id)
        if (group != null) rememberFailures(group, job.id, retry)
        if (group == null || group.deliveries.size == 1) {
            val delivery = group?.deliveries?.single()
            val keep = retry && group?.reviewedDocuments != null
            current.value = current.value?.copy(canRetry = keep, outcome = delivery?.outcome ?: job.summary(result, failed),
                deliveries = group?.deliveries.orEmpty(), failed = failed || job.index + 1 < job.total)
            queue = null
            if (failed && !keep) expireResult(job.id)
            return
        }
        current.value = current.value?.copy(deliveries = group.deliveries, canRetry = retry,
            outcome = group.summary().let {
                when {
                    changed -> msg(R.string.detail_pair, it, result)
                    stopAll -> msg(R.string.stopped_delivery, it)
                    else -> it
                }
            },
            failed = !group.allDelivered)
        if (!retry) queue = null
        if (!group.allDelivered) expireResult(job.id)
    }

    private fun expireResult(id: String) {
        expiry = CoroutineScope(Dispatchers.Default).launch {
            delay(120_000)
            synchronized(this@Outbox) {
                if (batch == null && current.value?.batchId == id) {
                    clearRetry()
                    hideFinished()
                }
            }
        }
    }

    @Synchronized fun retry(batchId: String, pin: String): Boolean {
        if (batch != null) return false
        val quick = current.value?.let { it.batchId == batchId && it.multi && it.canRetry } == true
        val group = (if (quick) queue else recent[batchId]) ?: return false
        if (group.deliveries.none { it.pin == pin && it.confirmed < group.files.size && it.outcome != null }) return false
        val peer = Computers.all.value.find { it.pin == pin && !it.expired } ?: return false
        if (link.get() == null && tails == null) return false
        work = Bridge.beginWork() ?: return false
        expiry?.cancel()
        queue = group
        val next = group.retry(peer)
        batch = next
        offer(next)
        return true
    }

    @Synchronized fun skip(batchId: String, pin: String) {
        if (queue != null && batch?.id == batchId && batch?.computer?.pin == pin) stop(msg(R.string.skipped), "skipped")
    }

    @Synchronized fun cancel(batchId: String? = null) {
        if (batchId != null && batch?.id != batchId) return
        stop(msg(R.string.send_stopped), "user_stop", stopAll = true)
    }

    @Synchronized fun checkStalled(now: Long) {
        val attempt = active ?: return
        if (attempt.stalled(now)) {
            val timeout = attempt.stallTimeoutMs
            Diagnostics.note(LogEvent.SEND_TIMEOUT, attempt.sendStage(), "send_timeout", task = batch?.diagnostic,
                timeoutMs = timeout)
            stop(msg(R.string.send_timeout), "send_timeout", timeoutMs = timeout)
        }
    }

    private fun SendAttempt.sendStage() = when {
        awaiting === transport -> LanStage.CHANNEL
        batch?.recovery != null -> LanStage.QUERY
        digestStarted -> LanStage.RECEIPT
        waitingForApproval -> LanStage.APPROVAL
        else -> LanStage.PAYLOAD
    }

    private fun stop(reason: UiMessage, outcome: String, stopAll: Boolean = false, timeoutMs: Int = 0) {
        val attempt = active
        val stage = attempt?.sendStage() ?: LanStage.WAIT_RECEIVER
        active = null
        awaiting = null
        if (attempt != null) {
            waiting.remove(attempt.transport)
            peers.value = waiting.values.toSet()
            attempt.abort()
            val clipboard = batch?.clipboard == true
            attempt.receipt?.let {
                val saved = if (clipboard) msg(R.string.clipboard_updated) else msg(R.string.received_named, it)
                return finish(saved, false, stopAll, stage = LanStage.RECEIPT)
            }
            if (attempt.digestStarted) return finish(if (clipboard) ClipboardUnconfirmed
                else msg(R.string.verify_delivery, reason), true, stopAll, reason = outcome, stage = stage, timeoutMs = timeoutMs)
        }
        finish(reason, true, stopAll, reason = outcome, stage = stage, timeoutMs = timeoutMs)
    }

    private fun clearRetry() {
        expiry?.cancel()
        expiry = null
        queue = null
        current.value = current.value?.copy(canRetry = false)
    }

    @Synchronized fun trayConfirmed(id: Long) {
        recent.entries.removeAll { (_, stored) -> stored !== queue && stored.files.any { it is TraySource && it.item.id == id } }
    }

    @Synchronized fun beforeTrayRemoval(ids: Set<Long>) {
        recent.entries.removeAll { (_, stored) -> stored.files.any { it is TraySource && it.item.id in ids } }
        val files = queue?.files ?: batch?.files ?: return
        if (files.none { it is TraySource && it.item.id in ids }) return
        check(batch == null)
        clearRetry()
    }

    @Synchronized fun dismiss() {
        if (batch == null) {
            clearRetry()
            current.value = null
        }
    }

    private fun phoneReply(socket: Socket, input: DataInputStream, output: DataOutputStream): StandbyFrame {
        socket.soTimeout = 35000
        try { return input.standbyFrame() } catch (_: SocketTimeoutException) {
            synchronized(socket) {
                if (synchronized(this) { active?.transport !== socket }) {
                    output.standby(PING)
                }
            }
            socket.soTimeout = 30000
            return input.standbyFrame()
        }
    }

    fun listen(app: Context, socket: Socket, pin: String, input: DataInputStream,
               output: DataOutputStream, power: PowerPolicy, mobile: Boolean, quiet: Boolean, wakeCheck: Boolean = false,
               screenReports: Boolean = false, receive: (FolderCall) -> Boolean = { false }) {
        socket.soTimeout = if (quiet && !mobile) 0 else 95000
        val asleep = screenReports && !power.interactive
        if (screenReports) {
            output.standby(SCREEN, if (asleep) SCREEN_SLEEP else SCREEN_ACTIVE)
        }
        synchronized(this) {
            if (quiet && !mobile) {
                if (power.enhanced || screenReports && asleep == power.interactive) return
                standby[socket] = Standby(power, wakeCheck, screenReports, asleep)
            }
            waiting[socket] = pin
            if (wakeCheck) standbyChanged(pin)
            peers.value = waiting.values.toSet()
            rearming.remove(pin)?.let {
                handler.removeCallbacks(it)
                visibleFolders.value -= pin
            }
            val next = batch
            if (active == null && next != null && pin == next.computer.pin) offer(next)
        }
        Diagnostics.inbound(socket.localAddress is java.net.Inet6Address, LanStage.INBOX, LogStatus.OK)
        if (quiet && !mobile) Diagnostics.info(LogEvent.LAN)
        transmit(app, socket, pin, input, output, power, mobile, wakeCheck = wakeCheck, screenReports = screenReports, receive = receive)
    }

    fun remoteConnected(app: Context, links: TailSender, plain: Socket, socket: SSLSocket, pin: String, power: PowerPolicy) {
        val input = DataInputStream(socket.inputStream)
        val output = DataOutputStream(socket.outputStream)
        synchronized(this) {
            if (active?.transport !== plain || tails !== links) return
        }
        transmit(app, socket, pin, input, output, power, mobile = false, transport = plain, ready = true)
    }

    fun phoneReady(app: Context, phones: PhoneLinks, plain: Socket, socket: SSLSocket, pin: String, power: PowerPolicy) {
        val input = DataInputStream(socket.inputStream)
        val output = DataOutputStream(socket.outputStream)
        synchronized(this) {
            if (active?.transport !== plain || link.get() !== phones) return
        }
        transmit(app, socket, pin, input, output, power, mobile = false, transport = plain, ready = true)
    }

    private fun transmit(app: Context, socket: Socket, pin: String, input: DataInputStream,
                         output: DataOutputStream, power: PowerPolicy, mobile: Boolean, transport: Socket = socket,
                         ready: Boolean = false, wakeCheck: Boolean = false, screenReports: Boolean = false, receive: (FolderCall) -> Boolean = { false }) {
        val history = HistoryBuffer(app)
        var accepted = ready
        do {
            var again = false
            var result = msg(R.string.check_peer_connection)
            var failed = true
            var failure: Exception? = null
            var lookup: Proof? = null
            try {
                var reply = TAIL_UPLOAD
                if (!accepted) {
                    while (true) {
                        val frame = if (!mobile) input.standbyFrame() else {
                            power.renew(socket)
                            phoneReply(socket, input, output)
                        }
                        val poll = frame.type == PING
                        if (frame.type == SCREEN_ACK && (!screenReports || frame.code != SCREEN_ACTIVE)) return
                        if (wakeCheck) synchronized(this) {
                            standby[socket]?.let {
                                if (poll || frame.type == it.expected) {
                                    it.verifiedAt = SystemClock.elapsedRealtime()
                                    if (poll) it.polled = true else checks.remove(socket)?.complete(true)
                                    standbyChanged(pin)
                                }
                            }
                        }
                        when (frame.type) {
                            PING -> {
                                val asleep = !power.interactive
                                answerFocus(socket, output, asleep.takeIf { wakeCheck })
                                if (wakeCheck && !asleep) ClipSync.current?.onInboxPoll(pin)
                            }
                            SCREEN_ACK, PONG -> continue
                            ACCEPT -> {
                                reply = frame.code
                                break
                            }
                            else -> return
                        }
                    }
                }
                if (reply == BROWSE_OFFER && !mobile && socket === transport) {
                    val call = synchronized(this) { browsing[socket] } ?: return
                    call.exchange(socket, Bridge.state.value.localRoute, input, output, power, receive)
                    return
                }
                if (reply != TAIL_UPLOAD) return
                val (attempt, job) = synchronized(this) {
                    val owner = active?.takeIf { it.transport === transport } ?: return
                    awaiting = null
                    owner.lastProgress = SystemClock.elapsedRealtime()
                    if (batch?.recovery == null) current.update { it?.copy(preflight = SendStage.PREPARING) }
                    owner to checkNotNull(batch)
                }
                val file = job.file
                val retire = file is TraySource && synchronized(this) {
                    active === attempt && queue?.canRetire(job.index) != false
                }
                socket.soTimeout = 45000
                power.duringTransfer {
                    val resolver = app.contentResolver
                    result = if (file is TraySource) msg(R.string.tray_file_changed)
                        else msg(R.string.choose_local_file)
                    val recovery = job.recovery
                    val metadata = recovery?.state?.let { FileMetadata(it.name, it.size) }
                        ?: file.checkedMetadata(resolver)
                    val (name, size) = metadata
                    val manifest = job.manifest(metadata) { it.checkedMetadata(resolver) }
                    val task = synchronized(this) {
                        if (active !== attempt) return@duringTransfer
                        checkNotNull(current.value).copy(name = name).also { current.value = it }
                    }
                    result = msg(R.string.file_size_limit)
                    if (size !in 0..MAX_FILE_BYTES) return@duringTransfer
                    result = msg(R.string.shorten_filename)
                    validFileName(Normalizer.normalize(name, Normalizer.Form.NFC).encodeToByteArray())
                    result = when {
                        job.picture -> msg(R.string.clipboard_image_not_written)
                        job.clipboard -> msg(R.string.clipboard_not_written)
                        else -> msg(R.string.send_failed)
                    }
                    val extended = socket.batchWire() && !job.clipboard
                    var startedAt = 0L
                    var last = 0L
                    val actual = if (recovery != null) {
                        check(extended && !job.computer.expired)
                        Computers.sessions.requireActive(socket)
                        socket.soTimeout = RECEIPT_QUERY_MS
                        attempt.beginDigest()
                        recovery.proof.query(input, output).also(attempt::confirmed)
                    } else file.openVerified(resolver, metadata, attempt).use {
                        Computers.sessions.requireActive(socket)
                        check(!job.computer.expired)
                        attempt.waitingForApproval = true
                        socket.soTimeout = attempt.stallTimeoutMs
                        synchronized(this) {
                            if (active !== attempt) return@duringTransfer
                            current.value = task.copy(preflight = SendStage.APPROVAL)
                        }
                        attempt.lastProgress = SystemClock.elapsedRealtime()
                        sendDocument(input, output, it, name, size, attempt, job.clipboard, manifest,
                            resume = extended && size >= RESUME_MIN, extended = extended, socket = socket, picture = job.picture) { sent ->
                            val now = SystemClock.elapsedRealtime()
                            attempt.lastProgress = now
                            val initial = attempt.waitingForApproval
                            if (initial) {
                                attempt.waitingForApproval = false
                                socket.soTimeout = attempt.stallTimeoutMs
                            }
                            if (sent > 0) power.progress()
                            if (initial || sent == size || now - last >= 100) {
                                synchronized(this) {
                                    attempt.checkRunning()
                                    if (initial) {
                                        startedAt = now
                                        current.value = task.copy(size = size, sent = sent, resumed = sent, startedAt = now)
                                    } else current.update { state -> state?.progressed(sent, now) }
                                }
                                if (sent > 0) last = now
                            }
                        }
                    }
                    val elapsed = if (recovery != null) 0L else SystemClock.elapsedRealtime() - startedAt
                    result = if (job.clipboard) msg(R.string.clipboard_updated) else msg(R.string.received_named, actual)
                    failed = false
                    if (job.quick && job.index + 1 == job.total) QuickDevices.delivered(app, pin)
                    if (job.clipboard) return@duringTransfer
                    if (retire) {
                        try {
                            trayConfirmed(file.item.id)
                            TrayStore.get(app).confirmed(file.item)
                        } catch (e: Exception) {
                            Diagnostics.warn(LogEvent.TRAY_CLEAN, e)
                            synchronized(this) { job.trayIncomplete = true }
                        }
                    }
                    history.add(TransferRecord("", actual, task.peer, size, System.currentTimeMillis(),
                        sent = true, devicePin = pin, elapsedMillis = elapsed, route = recovery?.state?.route ?: task.route,
                        batchId = manifest?.id?.toString()))
                }
            } catch (e: SourceChanged) {
                failure = e
                result = msg(R.string.source_changed)
            } catch (e: OfferDeclined) {
                failure = e
                result = msg(e.reason)
            } catch (e: FolderError) {
                failure = e
                result = e.detail
            } catch (e: ClipboardFailure) {
                failure = e
                result = msg(e.reason)
            } catch (e: MissingReceipt) {
                failure = e
                lookup = e.proof
                result = if (e.clipboard) ClipboardUnconfirmed else msg(R.string.delivery_unconfirmed)
            } catch (e: Exception) {
                failure = e
            } finally {
                if (failed || !socket.batchWire() || synchronized(this) {
                    val job = batch
                    job == null || job.index + 1 >= job.total || job.recovery != null || active?.transport !== transport
                }) history.flush()
                synchronized(this) {
                    leaveStandby(socket)
                    browsing.remove(socket)?.let { call ->
                        endBrowse(call.peer.pin)
                        call.disconnected()
                    }
                    waiting.remove(socket)
                    peers.value = waiting.values.toSet()
                    val attempt = active
                    if (attempt?.transport === transport) {
                        val beforeFile = awaiting === transport
                        val stage = attempt.sendStage()
                        val timeout = when {
                            beforeFile -> attempt.channelTimeoutMs
                            failure?.boundedCauses()?.any { it is SocketTimeoutException } != true -> 0
                            stage == LanStage.QUERY -> RECEIPT_QUERY_MS
                            else -> attempt.stallTimeoutMs
                        }
                        awaiting = null
                        active = null
                        val job = checkNotNull(batch)
                        if (history.failed) job.historyIncomplete = true
                        val remote = tails
                        if (beforeFile && transport !== socket) {
                            remoteFailed(job, failure)
                        } else if (beforeFile && !job.clipboardLanFallback &&
                            job.computer.route?.run { enabled && mode == RouteMode.AUTO } == true && remote != null) {
                            Diagnostics.note(LogEvent.SEND_CHANNEL, LanStage.CHANNEL,
                                if (timeout > 0) "receive_timeout" else "channel_failed", failure, job.diagnostic, timeoutMs = timeout)
                            remoteOffer(job, remote)
                        } else if (lookup != null && job.recovery == null) {
                            Diagnostics.note(LogEvent.RECEIPT, LanStage.RECEIPT, "receipt_missing", failure, job.diagnostic,
                                timeoutMs = timeout)
                            job.recovery = ReceiptRecovery(lookup, checkNotNull(current.value))
                            offer(job)
                        } else {
                            val reuse = !failed && job.recovery == null && socket.batchWire()
                            if (!failed) {
                                if (job.recovery != null) Diagnostics.note(LogEvent.RECEIPT, LanStage.QUERY,
                                    "receipt_recovered", task = job.diagnostic, level = LogLevel.INFO)
                                job.confirmedBytes += (job.recovery?.state ?: current.value)?.size?.coerceAtLeast(0L) ?: 0L
                                job.recovery = null
                            }
                            if (!job.advance(failed, cancelled = false)) finish(result, failed, cause = failure,
                                reason = if (!beforeFile) null else if (timeout > 0) "receive_timeout" else "channel_failed",
                                stage = stage, timeoutMs = timeout)
                            else if (!reuse) offer(job)
                            else {
                                active = SendAttempt(transport)
                                val tray = (job.file as? TraySource)?.item
                                current.value = checkNotNull(current.value).copy(number = job.index + 1, trayId = tray?.id,
                                    name = tray?.name ?: job.reviewed?.get(job.index)?.name.orEmpty(),
                                    sent = 0, size = -1, startedAt = null, bytesPerSecond = null, resumed = 0,
                                    preflight = SendStage.PREPARING)
                                again = true
                            }
                        }
                    }
                }
            }
            accepted = true
        } while (again)
        history.flush()
    }
}
