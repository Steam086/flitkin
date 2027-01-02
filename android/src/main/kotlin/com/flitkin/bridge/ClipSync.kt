package com.flitkin.bridge

import android.app.KeyguardManager
import android.content.*
import android.os.PowerManager
import android.os.SystemClock.elapsedRealtime
import android.widget.Toast
import androidx.core.content.ContextCompat
import java.io.*
import java.lang.ref.WeakReference
import java.security.SecureRandom
import java.util.UUID
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.*

internal class ClipRenewal {
    private var last = -60_000L
    private var aligning = false

    fun sent(now: Long) {
        last = now
        aligning = false
    }

    fun due(now: Long, poll: Boolean): Boolean {
        val age = now - last
        if (poll) {
            aligning = true
            return age >= 24_000L
        }
        return age >= if (aligning) 35_000L else 30_000L
    }
}

internal const val CLIP_LIVENESS_TIMEOUT_MS = 2_000L
internal const val CLIP_FRESH_MS = 20_000L

internal class ClipRetry {
    var nextAt = 0L
        private set
    private var fast = 0

    fun finish(start: Long, now: Long, established: Boolean, immediate: Boolean = false) {
        val normal = 30_000L
        if (established && now - start >= normal) fast = 0
        if (immediate) {
            nextAt = now
            fast = maxOf(fast, 1)
            return
        }
        if ((established || fast > 0) && fast < 4) {
            nextAt = now + (1_000L shl fast)
            fast++
        } else {
            nextAt = maxOf(now, start + normal)
        }
    }
}

internal fun Context.clipUnlocked() = getSystemService(PowerManager::class.java).isInteractive &&
    !getSystemService(KeyguardManager::class.java).isDeviceLocked &&
    !getSystemService(KeyguardManager::class.java).isKeyguardLocked

internal class ClipNotice(val candidate: ClipCandidate, val part: Int, val count: Int) {
    val token = UUID.randomUUID().toString()
    val pin get() = candidate.pin
    fun remaining(now: Long) = candidate.frame.lifetime - (now - candidate.born)
    val details get() = with(candidate.frame) {
        tr(R.string.clip_sync_details,
            tr(if (privateOffer) R.string.clip_sync_direct_mode else R.string.clip_sync_shared_mode),
            tr(if (type and 3 == ClipWire.IMAGE) R.string.clip_sync_image_type else R.string.clip_sync_text_type),
            formatSize(size.toLong()))
    }
    val dismissLabel get() = tr(if (count > 0) R.string.clip_sync_end_parts else R.string.clip_sync_ignore)
    val label get() = when {
        count > 0 -> tr(R.string.clip_sync_large, part + 1, count)
        candidate.frame.type and 3 == ClipWire.IMAGE -> tr(R.string.clip_sync_copy_image)
        else -> tr(R.string.clip_sync_copy_text)
    }
}

internal class ClipSync(
    private val app: Context,
    private val now: () -> Long = { elapsedRealtime() },
    private val livenessTimeoutMs: Long = CLIP_LIVENESS_TIMEOUT_MS,
    private val freshMs: Long = CLIP_FRESH_MS
) : Closeable {
    companion object {
        private val owner = MutableStateFlow(WeakReference<ClipSync>(null))
        val current get() = owner.value.get()
        @OptIn(ExperimentalCoroutinesApi::class)
        val pending = owner.flatMapLatest { it.get()?.notification ?: flowOf(null) }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val epoch = SecureRandom().nextLong() or 1L
    private var seq = 0L
    private val links = mutableMapOf<String, Link>()
    private val ledger = ClipLedger()
    private val active = MutableStateFlow(false)
    private var grace: Job? = null
    private var round: Job? = null
    private var verifyJob: Job? = null
    private var verifyId = 0L
    private val verifyPending = mutableMapOf<String, Link>()
    private val candidates = mutableMapOf<String, ClipCandidate>()
    private var probe = 0L
    private var started = 0L
    private var manual = false
    private val awaiting = mutableSetOf<String>()
    private var fetch: ClipCandidate? = null
    private var request = 0L
    private val notification = MutableStateFlow<ClipNotice?>(null)
    private var noticeExpiry: Job? = null
    private val directed = linkedMapOf<String, ClipCandidate>()
    private var sharedNotice: ClipCandidate? = null
    private class Parts(val offer: ClipCandidate, val text: List<String>, var index: Int = 0)
    private var parts: Parts? = null
    private var local: ClipFrame? = null
    private var born = 0L
    private var audience = emptySet<String>()
    private var grants = emptyMap<String, Int>()
    private var closed = false

    private class Link(val socket: SSLSocket, val pin: String, val tail: Boolean, createdAt: Long) {
        val outgoing = Channel<ClipFrame>(8)
        val renewal = ClipRenewal()
        var remote = 0
        var epoch = 0L
        var until = 0L
        var lastInboundAt = createdAt
        var evicted = false
        fun send(f: ClipFrame) {
            if (outgoing.trySend(f).isFailure) socket.closeQuietly()
        }
    }

    private fun peer(pin: String) = Computers.all.value.firstOrNull { it.pin == pin && it.permanent }
    private fun grant(pin: String) = peer(pin)?.clipSync ?: 0
    private fun valid(l: Link) = !closed && links[l.pin] === l &&
        Computers.sessions.belongsTo(l.socket, l.pin) && grant(l.pin) and 15 != 0
    private fun awake() = active.value && app.clipUnlocked() && !closed

    private val screen = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            when (intent.action) {
                Intent.ACTION_SCREEN_OFF -> screen(false)
                Intent.ACTION_USER_PRESENT, Intent.ACTION_SCREEN_ON -> screen(app.clipUnlocked())
            }
        }
    }

    fun start() {
        ContextCompat.registerReceiver(app, screen, IntentFilter(Intent.ACTION_USER_PRESENT).apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_SCREEN_ON)
        }, ContextCompat.RECEIVER_NOT_EXPORTED)
        refresh(Computers.all.value)
        active.value = app.clipUnlocked()
        owner.value = WeakReference(this)
        scope.launch { Computers.all.collect { refresh(it) } }
        scope.launch {
            combine(active, Computers.all) { on, peers ->
                on && peers.any { it.permanent && it.clipSync and 15 != 0 }
            }.distinctUntilChanged().collectLatest { on ->
                if (on) while (isActive) {
                    delay(30_000)
                    synchronized(this@ClipSync) {
                        if (awake()) {
                            val t = now()
                            links.values.filter { it.until > t && it.renewal.due(t, false) }.forEach(::state)
                        } else screen(false)
                    }
                }
            }
        }
    }

    @Synchronized private fun refresh(peers: List<Computer>) {
        val next = peers.filter { it.permanent && it.clipSync and 15 != 0 }.associate { it.pin to it.clipSync }
        for (pin in grants.keys + next.keys) {
            if (grants[pin] == next[pin]) continue
            audience = audience - pin
            if (audience.isEmpty()) local = null
            clearPeer(pin, R.string.clip_sync_permissions_changed)
            if (pin !in next) ledger.forget(pin)
            links[pin]?.let {
                if (pin in next) state(it) else scope.launch { it.socket.closeQuietly() }
            }
        }
        grants = next
    }

    private fun clearPeer(pin: String, reason: Int = R.string.clip_sync_disconnected) {
        verifyPending.remove(pin)
        candidates.remove(pin)
        directed.remove(pin)
        if (sharedNotice?.pin == pin) sharedNotice = null
        if (parts?.offer?.pin == pin) parts = null
        updateNotice()
        if (fetch?.pin == pin) {
            fetch = null
            if (awake()) issue(reason)
        }
        if (manual && awaiting.remove(pin) && awaiting.isEmpty()) finishRound(reason)
    }

    private fun clearVerify() {
        verifyJob?.cancel()
        verifyJob = null
        verifyId = 0L
        verifyPending.clear()
    }

    @Synchronized private fun screen(on: Boolean) {
        if (closed || active.value == on) return
        active.value = on
        grace?.cancel()
        clearVerify()
        resetRound()
        links.values.forEach(::state)
        if (on) {
            updateNotice()
            probe(explicit = false, verify = true)
        } else {
            grace = scope.launch {
                delay(30_000)
                synchronized(this@ClipSync) {
                    if (!active.value) {
                        links.values.filter { peer(it.pin)?.mobile == true }.forEach { it.until = 0 }
                    }
                }
            }
        }
    }

    fun onInboxPoll(pin: String) = onPoll(pin, tail = false)
    fun onTailPoll(pin: String) = onPoll(pin, tail = true)

    private fun onPoll(pin: String, tail: Boolean) {
        scope.launch {
            synchronized(this@ClipSync) {
                val l = links[pin] ?: return@launch
                val t = now()
                if (l.tail == tail && awake() && l.until > t && l.renewal.due(t, true)) state(l)
            }
        }
    }

    private fun state(l: Link) {
        val flags = grant(l.pin) or (if (awake()) ClipWire.ACTIVE else 0)
        l.renewal.sent(now())
        l.send(ClipFrame(ClipWire.STATE, flags, epoch = epoch))
    }

    fun outbound(owner: CoroutineScope, eligible: Flow<List<Computer>>, connect: (Computer) -> Unit) {
        val retries = mutableMapOf<String, Pair<Int, ClipRetry>>()
        val wake = Channel<Unit>(Channel.CONFLATED)
        owner.launch {
            combine(eligible, active) { peers, on ->
                if (on) peers.filter { it.permanent && it.clipSync and 15 != 0 } else emptyList()
            }.distinctUntilChanged().collectLatest { peers ->
                val pins = peers.mapTo(mutableSetOf()) { it.pin }
                retries.keys.retainAll(pins)
                while (isActive && peers.isNotEmpty()) {
                    val t = now()
                    var nextWait = Long.MAX_VALUE
                    for (peer in peers) {
                        val retry = synchronized(this@ClipSync) {
                            val prev = retries[peer.pin]
                            val current = if (prev == null || prev.first != peer.clipSync) {
                                ClipRetry().also { retries[peer.pin] = peer.clipSync to it }
                            } else prev.second
                            if (!awake() || peer.pin in links || peer.pin in dialing) return@synchronized null
                            val wait = current.nextAt - t
                            if (wait > 0L) {
                                nextWait = minOf(nextWait, wait)
                                return@synchronized null
                            }
                            if (!dialing.add(peer.pin)) return@synchronized null
                            lastOutbound.remove(peer.pin)
                            current
                        } ?: continue
                        owner.launch {
                            val start = now()
                            try {
                                connect(peer)
                            } catch (e: Exception) {
                                if (isActive && scope.isActive && e !is CancellationException)
                                    Diagnostics.note(LogEvent.CLIP_CHANNEL, LanStage.DIAL, "channel_failed", e)
                            } finally {
                                synchronized(this@ClipSync) {
                                    dialing.remove(peer.pin)
                                    val outcome = lastOutbound.remove(peer.pin)
                                    retry.finish(
                                        start, now(),
                                        established = outcome?.first == true,
                                        immediate = outcome?.second == true
                                    )
                                }
                                wake.trySend(Unit)
                            }
                        }
                    }
                    if (nextWait == Long.MAX_VALUE) wake.receive()
                    else withTimeoutOrNull(nextWait) { wake.receive() }
                }
            }
        }
    }
    private val dialing = mutableSetOf<String>()
    private val lastOutbound = mutableMapOf<String, Pair<Boolean, Boolean>>()

    fun serve(socket: SSLSocket, pin: String, inbound: Boolean, tail: Boolean = false) {
        val input = DataInputStream(BufferedInputStream(socket.inputStream))
        val out = DataOutputStream(BufferedOutputStream(socket.outputStream))
        val l = Link(socket, pin, tail, now())
        synchronized(this) {
            check(!closed && grant(pin) and 15 != 0 && Computers.sessions.belongsTo(socket, pin))
            links[pin]?.let { old ->
                check(old.tail || !tail)
                clearPeer(pin)
                scope.launch { old.socket.closeQuietly() }
            }
            links[pin] = l
            state(l)
        }
        val writer = scope.launch {
            try {
                for (frame in l.outgoing) {
                    val current = outgoing(l, frame) ?: continue
                    val timeout = scope.launch {
                        delay(10_000)
                        if (isActive && !socket.isClosed)
                            Diagnostics.note(LogEvent.CLIP_CHANNEL, LanStage.WRITE, "send_timeout", timeoutMs = 10_000)
                        socket.closeQuietly()
                    }
                    try { current.write(out) } finally { timeout.cancel() }
                }
            } catch (e: Exception) {
                if (isActive && !socket.isClosed && e !is CancellationException && synchronized(this@ClipSync) { valid(l) })
                    Diagnostics.note(LogEvent.CLIP_CHANNEL, LanStage.WRITE, "channel_failed", e)
                socket.closeQuietly()
            }
        }
        try {
            while (scope.isActive) {
                socket.soTimeout = 0
                val op = input.read()
                if (op < 0) return
                socket.soTimeout = 10_000
                val frame = ClipWire.read(input, op)
                synchronized(this) {
                    if (!valid(l)) return
                    handle(l, frame)
                }
            }
        } finally {
            writer.cancel()
            synchronized(this) {
                if (!inbound) lastOutbound[pin] = (l.epoch != 0L) to l.evicted
                if (links[pin] === l) {
                    links.remove(pin)
                    clearPeer(pin)
                } else if (verifyPending[pin] === l) {
                    verifyPending.remove(pin)
                }
            }
        }
    }

    @Synchronized private fun outgoing(l: Link, f: ClipFrame): ClipFrame? {
        if (!valid(l)) return null
        if (f.op == ClipWire.STATE) return f.takeIf {
            (f.type and ClipWire.ACTIVE != 0) == awake() && f.type and 31 == grant(l.pin)
        }
        if (!awake()) return null
        if (f.op !in ClipWire.NOTIFY..ClipWire.SELECTED && f.op != ClipWire.DATA) return f
        val slot = shared(l) ?: return null
        if (!slot.matches(f) || f.op == ClipWire.NOTIFY && now() >= l.until) return null
        return f.copy(age = now() - born)
    }

    private fun shared(l: Link): ClipFrame? {
        val f = local ?: return null
        if (now() - born >= ClipWire.RETAIN) { local = null; return null }
        return f.takeIf { l.pin in audience && grant(l.pin).shares(f.type) && l.remote.receives(f.type) }
    }

    private fun handle(l: Link, f: ClipFrame) = with(ClipWire) {
        val now = now()
        l.lastInboundAt = now
        // A delayed response to a pre-unlock probe cannot confirm the new one.
        val oldResponse = (f.op == MISS || f.op == REPLY) && f.id < verifyId
        if (verifyPending[l.pin] === l && !oldResponse) verifyPending.remove(l.pin)
        val permission = grant(l.pin)
        if (f.op == STATE) {
            require(f.epoch != 0L && (l.epoch == 0L || l.epoch == f.epoch))
            val resumed = l.epoch != 0L && l.until <= now
            val changed = l.epoch == 0L || l.remote != f.type and 31
            if (changed) clearPeer(l.pin, R.string.clip_sync_permissions_changed)
            l.epoch = f.epoch
            l.remote = f.type and 31
            l.until = when {
                f.type and ACTIVE == 0 -> 0
                peer(l.pin)?.mobile == true -> now + LEASE
                else -> Long.MAX_VALUE
            }
            if (resumed && awake() && l.until > now && peer(l.pin)?.mobile == true) state(l)
            if (changed && awake() && l.until > now && permission.receives(l.remote))
                l.send(ClipFrame(PROBE))
            return@with
        }
        if (!awake() || l.epoch == 0L) return@with
        when (f.op) {
            PROBE, MANUAL, FETCH -> {
                val slot = shared(l)
                if (slot == null || f.op == FETCH && !f.matches(slot)) l.send(ClipFrame(MISS, id = f.id))
                else {
                    val op = when (f.op) { PROBE -> REPLY; MANUAL -> SELECTED; else -> DATA }
                    val inline = op == REPLY && f.id != 0L && slot.type == TEXT && slot.size < INLINE && l.remote and AUTO != 0
                    l.send(slot.copy(op = op, id = f.id, data = slot.data.takeIf { op == DATA || inline }))
                }
            }
            REPLY, NOTIFY, DIRECT, SELECTED -> {
                if (f.epoch != l.epoch || !permission.receives(f.type) || !f.privateOffer && !l.remote.shares(f.type)) return@with
                if (f.op == DIRECT) {
                    prompt(ClipCandidate(l.pin, f, now - f.age, false))
                    l.send(ClipFrame(ACK, id = f.id))
                    return@with
                }
                val response = f.op == SELECTED || f.op == REPLY && f.id != 0L
                if (response && (probe == 0L || f.id != probe || manual != (f.op == SELECTED))) return@with
                if (f.op == SELECTED && !awaiting.remove(l.pin)) return@with
                if (!response && (manual || fetch?.frame?.privateOffer == false)) return@with
                val automatic = f.op == NOTIFY || response && !manual
                val latency = if (response) (now - started) else 0L
                val c = ClipCandidate(l.pin, f, now - f.age - latency / 2,
                    automatic && parts == null && fetch == null && f.age + latency < TTL && permission and AUTO != 0)
                val previous = candidates[l.pin]
                if (previous == null || java.lang.Long.compareUnsigned(previous.frame.seq, f.seq) < 0)
                    candidates[l.pin] = c
                if (manual && awaiting.isEmpty()) finishRound()
                else if (round == null) schedule(100)
            }
            DATA -> {
                val c = fetch ?: return@with
                if (c.pin == l.pin && request == f.id && c.frame.matches(f) && permission.receives(f.type) &&
                    (f.privateOffer || l.remote.shares(f.type))) {
                    fetch = null
                    if (f.privateOffer) deferPendingShares()
                    commit(l, c, f, false)
                }
            }
            MISS -> when {
                fetch?.pin == l.pin && request == f.id -> {
                    retireNotice(checkNotNull(fetch))
                    fetch = null
                    issue(R.string.clip_sync_unavailable)
                }
                manual && f.id == probe && awaiting.remove(l.pin) && awaiting.isEmpty() -> finishRound()
                else -> Unit
            }
        }
    }

    private fun resetRound() {
        fetch = null
        clearCandidates()
    }

    private fun clearCandidates() {
        round?.cancel()
        round = null
        candidates.clear()
        awaiting.clear()
        probe = 0
        manual = false
    }

    // Resolve shares still inside the selection window before a local write advances the ledger.
    private fun deferPendingShares() {
        if (manual || candidates.isEmpty()) return
        ledger.choose(candidates.values, now(), false)?.let(::prompt)
        clearCandidates()
    }

    @Synchronized fun probe(explicit: Boolean, only: String? = null) = probe(explicit, only, verify = false)

    private fun probe(explicit: Boolean, only: String? = null, verify: Boolean) {
        if (!awake()) { if (explicit) issue(R.string.clip_sync_locked); return }
        resetRound()
        val t = now()
        val available = links.values.filter {
            valid(it) && (only == null || only == it.pin) && grant(it.pin).receives(it.remote) &&
                (explicit || it.until > t)
        }
        val shareOnly = if (verify && only == null) {
            links.values.filter {
                valid(it) && it.tail && it !in available && it.until > t && t - it.lastInboundAt >= freshMs
            }
        } else emptyList()
        if (available.isEmpty() && shareOnly.isEmpty()) {
            if (explicit) {
                val connected = links.values.any { (only == null || it.pin == only) && valid(it) && it.epoch != 0L }
                issue(if (connected) R.string.clip_sync_permissions else R.string.clip_sync_disconnected)
            }
            return
        }
        val id = ++seq
        if (available.isNotEmpty()) {
            manual = explicit
            if (explicit) available.mapTo(awaiting) { it.pin }
            started = t
            probe = id
            for (l in available) l.send(ClipFrame(if (explicit) ClipWire.MANUAL else ClipWire.PROBE, id = id))
            schedule(if (explicit) 600 else 280)
        }
        if (verify) {
            clearVerify()
            for (l in shareOnly) l.send(ClipFrame(ClipWire.PROBE, id = id))
            val check = available.filter { it.tail || t - it.lastInboundAt >= freshMs } + shareOnly
            if (check.isNotEmpty()) {
                verifyId = id
                check.forEach { verifyPending[it.pin] = it }
                verifyJob = scope.launch {
                    delay(livenessTimeoutMs)
                    val stale = synchronized(this@ClipSync) {
                        if (verifyId != id || !awake()) return@launch
                        val dead = verifyPending.values.filter { links[it.pin] === it }
                        verifyPending.clear()
                        dead.forEach {
                            it.evicted = true
                            links.remove(it.pin)
                            clearPeer(it.pin)
                        }
                        dead
                    }
                    stale.forEach { link ->
                        Diagnostics.note(
                            LogEvent.CLIP_CHANNEL, LanStage.READ, "receive_timeout",
                            timeoutMs = livenessTimeoutMs.toInt()
                        )
                        link.socket.closeQuietly()
                    }
                }
            }
        }
    }
    private fun schedule(ms: Long) {
        round = scope.launch {
            delay(ms)
            synchronized(this@ClipSync) {
                if (round !== coroutineContext[Job]) return@launch
                round = null
                finishRound()
            }
        }
    }

    private fun finishRound(emptyReason: Int = R.string.clip_sync_unavailable) {
        val explicit = manual
        val timeout = awaiting.isNotEmpty()
        val c = ledger.choose(candidates.values, now(), explicit)
        clearCandidates()
        if (!awake()) return
        val l = c?.let { links[it.pin] }
        if (c == null || l == null || !valid(l)) {
            if (explicit) issue(if (timeout) R.string.clip_sync_timeout else emptyReason)
        } else if (explicit && parts != null && c.frame.type and 3 == ClipWire.TEXT && c.frame.size > SYSTEM_TEXT_LIMIT) {
            prompt(c)
        } else if (explicit) fetch(c)
        else if (parts == null && c.canWrite && c.frame.data != null && now() - c.born < ClipWire.TTL)
            commit(l, c, c.frame, true)
        else prompt(c)
    }

    private fun commit(l: Link, c: ClipCandidate, f: ClipFrame, auto: Boolean) {
        val ok = runCatching {
            Computers.sessions.publish(l.socket, l.pin) {
                val g = grant(l.pin)
                check(awake() && valid(l) && g.receives(f.type) && (f.privateOffer || l.remote.shares(f.type)))
                check(now() - c.born < if (auto) ClipWire.TTL else f.lifetime)
                check(!auto || g and ClipWire.AUTO != 0 && f.type == ClipWire.TEXT && f.size < ClipWire.INLINE)
                if (f.type and 3 == ClipWire.TEXT && f.size > SYSTEM_TEXT_LIMIT) {
                    val text = checkNotNull(f.data).decodeToString(throwOnInvalidSequence = true)
                    parts = Parts(c, clipboardParts(text))
                    retireNotice(c)
                } else app.writeSyncedClip(f)
            }
        }.onFailure {
            if (it !is CancellationException) Diagnostics.note(LogEvent.CLIPBOARD, LanStage.WRITE, "transfer_failed", it)
        }.isSuccess
        if (ok && f.type and 3 == ClipWire.TEXT && f.size > SYSTEM_TEXT_LIMIT) return
        if (ok) {
            ledger.observe(now())
            retireNotice(c)
        } else {
            if ((auto || notification.value == null) && valid(l) && grant(c.pin).receives(f.type)) prompt(c)
            if (!auto) issue(R.string.local_copy_failed)
        }
    }

    private fun retireNotice(c: ClipCandidate) {
        val next = c.frame
        if (next.privateOffer) {
            if (directed[c.pin]?.frame?.matches(next) == true) directed.remove(c.pin)
        } else {
            val old = sharedNotice?.takeIf { it.pin == c.pin }?.frame
            if (old != null && old.epoch == next.epoch && java.lang.Long.compareUnsigned(old.seq, next.seq) <= 0)
                sharedNotice = null
        }
        updateNotice()
    }

    private fun prompt(c: ClipCandidate) {
        val active = parts?.offer
        if (active?.pin == c.pin && active.frame.matches(c.frame)) return
        val offer = ClipCandidate(c.pin, c.frame.copy(data = null), c.born, false)
        if (c.frame.privateOffer) directed[c.pin] = offer else sharedNotice = offer
        updateNotice()
    }

    // Only the active multipart copy holds content. Hidden offers keep their original deadlines.
    private fun updateNotice() {
        val time = now()
        var delayMs = Long.MAX_VALUE
        fun keep(c: ClipCandidate): Boolean {
            val remaining = c.frame.lifetime - (time - c.born)
            val l = links[c.pin] ?: return false
            if (remaining <= 0 || !valid(l) || c.frame.epoch != l.epoch || !grant(c.pin).receives(c.frame.type) ||
                !c.frame.privateOffer && !l.remote.shares(c.frame.type)) return false
            delayMs = minOf(delayMs, remaining)
            return true
        }
        directed.values.removeAll { !keep(it) }
        sharedNotice = sharedNotice?.takeIf(::keep)
        val progress = parts?.takeIf { keep(it.offer) }
        parts = progress
        val next = progress?.offer ?: directed.values.firstOrNull() ?: sharedNotice
        val shown = notification.value
        val index = progress?.index ?: 0
        val count = progress?.text?.size ?: 0
        if (next == null) {
            if (shown != null) app.cancelClipNotification()
            notification.value = null
        } else if (shown?.candidate !== next || shown.part != index || shown.count != count) {
            if (shown != null && shown.candidate !== next) app.cancelClipNotification()
            val notice = ClipNotice(next, index, count)
            notification.value = notice
            app.clipNotification(notice, notice.remaining(time))
        }
        noticeExpiry?.cancel()
        noticeExpiry = if (next == null) null else scope.launch {
            delay(delayMs)
            synchronized(this@ClipSync) { if (noticeExpiry === coroutineContext[Job]) updateNotice() }
        }
    }
    private fun copyPart(progress: Parts) {
        val c = progress.offer
        val l = links[c.pin]
        if (l == null || !valid(l) || !grant(c.pin).receives(ClipWire.TEXT) ||
            now() - c.born >= c.frame.lifetime) { updateNotice(); issue(R.string.clip_sync_unavailable); return }
        val data = progress.text[progress.index].encodeToByteArray()
        val ok = runCatching {
            Computers.sessions.publish(l.socket, c.pin) {
                check(awake() && valid(l) && grant(c.pin).receives(ClipWire.TEXT) && now() - c.born < c.frame.lifetime)
                app.writeSyncedClip(ClipFrame(ClipWire.DATA, ClipWire.TEXT, size = data.size, data = data))
            }
        }.onFailure {
            if (it !is CancellationException) Diagnostics.note(LogEvent.CLIPBOARD, LanStage.WRITE, "transfer_failed", it)
        }.isSuccess
        if (!ok) { issue(R.string.local_copy_failed); return }
        ledger.observe(now())
        if (++progress.index == progress.text.size) parts = null
        updateNotice()
    }
    @Synchronized fun pullFrom(pin: String) {
        updateNotice()
        val n = notification.value
        if (n != null && n.pin == pin) accept(n.token) else probe(true, pin)
    }
    @Synchronized fun dismiss(token: String) {
        updateNotice()
        val n = notification.value?.takeIf { it.token == token } ?: return
        if (!awake()) return issue(R.string.clip_sync_locked)
        val c = n.candidate
        if (fetch?.let { it.pin == c.pin && it.frame.matches(c.frame) } == true) fetch = null
        if (parts != null || c.frame.privateOffer) deferPendingShares()
        if (n.count > 0) {
            parts = null
            updateNotice()
        } else retireNotice(c)
    }

    @Synchronized fun accept(token: String) {
        updateNotice()
        val n = notification.value
        if (n == null || token != n.token) return issue(R.string.clip_sync_unavailable)
        if (!awake()) return issue(R.string.clip_sync_locked)
        if (fetch?.let { it.pin == n.pin && it.frame.matches(n.candidate.frame) } == true) return
        if (parts != null || n.candidate.frame.privateOffer) deferPendingShares()
        resetRound()
        val progress = parts
        if (progress == null) fetch(n.candidate) else copyPart(progress)
    }
    private fun fetch(c: ClipCandidate) {
        val l = links[c.pin]
        if (l == null || !valid(l) || !grant(c.pin).receives(c.frame.type) ||
            now() - c.born >= c.frame.lifetime) {
            retireNotice(c)
            issue(R.string.clip_sync_unavailable)
            return
        }
        fetch = c
        val id = ++seq
        request = id
        l.send(c.frame.copy(op = ClipWire.FETCH, data = null, id = id))
        scope.launch {
            delay(10_000)
            synchronized(this@ClipSync) {
                if (request == id && fetch != null) { fetch = null; issue(R.string.clip_sync_timeout) }
            }
        }
    }
    private fun issue(reason: Int) {
        scope.launch(Dispatchers.Main) { Toast.makeText(app, tr(reason), Toast.LENGTH_SHORT).show() }
    }

    // Direct sends must leave the shared clipboard slot untouched.
    @Synchronized fun publish(type: Int, data: ByteArray, targets: Set<String>): Boolean {
        if (!awake() || !ClipWire.valid(type, data)) return false
        val permitted = targets.filter { grant(it).shares(type) }.toSet()
        if (permitted.isEmpty() || targets != permitted) return false
        resetRound()
        born = now()
        ledger.observe(born)
        val id = ++seq
        val slot = ClipFrame(ClipWire.NOTIFY, type, epoch = epoch, seq = id,
            size = data.size, hash = ClipWire.digest(data), data = data)
        local = slot
        audience = permitted
        for (l in links.values) {
            if (shared(l) == null || born >= l.until) continue
            val inline = type == ClipWire.TEXT && data.size < ClipWire.INLINE && l.remote and ClipWire.AUTO != 0
            l.send(slot.copy(data = data.takeIf { inline }))
        }
        scope.launch {
            delay(ClipWire.RETAIN)
            synchronized(this@ClipSync) { if (local?.seq == id) local = null }
        }
        return true
    }

    @Synchronized override fun close() {
        if (closed) return
        closed = true
        if (current === this) owner.value = WeakReference(null)
        app.unregisterReceiver(screen)
        clearVerify()
        resetRound()
        updateNotice()
        local = null
        scope.cancel()
        val old = links.values.toList()
        links.clear()
        if (old.isNotEmpty()) kotlin.concurrent.thread { old.forEach { it.socket.closeQuietly() } }
    }
}
