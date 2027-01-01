package com.flitkin.bridge

import android.content.Context
import android.os.SystemClock
import androidx.annotation.MainThread
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*

internal data class QuickRequest(val pin: String, val clipboard: Boolean, val until: Long = SystemClock.elapsedRealtime() + 5500) {
    suspend fun awaitPeer() = awaitQuickPeer(this, Computers.all, Bridge.state, Outbox.ready,
        { Bridge.onRetryInbox?.invoke(it) }, SystemClock::elapsedRealtime)
}

internal suspend fun awaitQuickPeer(request: QuickRequest, peers: StateFlow<List<Computer>>,
                                    bridge: StateFlow<BridgeState>, ready: StateFlow<Set<String>>,
                                    retry: (String) -> Unit, now: () -> Long): Computer? {
    val pin = request.pin
    fun current() = peers.value.singleOrNull { it.pin == pin && it.quickEligible }
    if (bridge.value.phase == Phase.STARTING) {
        withTimeoutOrNull(request.until - now()) { bridge.first { it.phase != Phase.STARTING } } ?: return null
    }
    if (!bridge.value.enabled || now() >= request.until) return null
    val peer = current() ?: return null
    if (peer.lanAllowed && pin !in ready.value) retry(pin)
    val deadline = minOf(request.until, if (peer.route?.enabled == true) {
        now() + if (peer.lanAllowed) 300 else 0
    } else request.until)
    withTimeoutOrNull(deadline - now()) {
        combine(peers, bridge, ready) { list, state, accepting ->
            !state.enabled || pin in accepting || list.none { it.pin == pin && it.quickEligible }
        }.first { it }
    }
    if (now() >= request.until || !bridge.value.enabled || bridge.value.busy) return null
    return current()?.takeIf { it.lanAllowed && pin in ready.value || it.route?.enabled == true }
}

internal fun Context.instantClipboardPin(): String? =
    if (startup.getBoolean(QUICK_INSTANT, false)) startup.getString(QUICK_DEFAULT, null) else null

internal object InstantClipboard {
    private var sending: Job? = null

    @MainThread fun send(app: Context, pin: String, text: String) {
        if (sending?.isActive == true || Outbox.state.value?.holdsAccess == true)
            return app.clipboardIssue(msg(R.string.quick_busy))
        val request = QuickRequest(pin, clipboard = true)
        val lease = Bridge.beginWork() ?: return app.clipboardIssue(msg(R.string.quick_off))
        app.clearClipboardNotices()
        sending = CoroutineScope(Dispatchers.Main).launch {
            try {
                lease.use { deliver(app, request, SendSource.Text(text)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.CLIPBOARD, e)
                app.clipboardIssue(msg(R.string.send_start_failed))
            }
        }
    }

    private suspend fun deliver(app: Context, request: QuickRequest, text: SendSource.Text) {
        if (text.metadata.size !in 1..CLIPBOARD_LIMIT) return app.clipboardIssue(msg(R.string.use_txt))
        if (Computers.all.value.isEmpty()) {
            withTimeoutOrNull(request.until - SystemClock.elapsedRealtime()) {
                combine(Computers.all, Bridge.state) { peers, state -> peers.isNotEmpty() || !state.enabled }.first { it }
            }
        }
        val peer = request.awaitPeer()
        if (app.instantClipboardPin() != request.pin) return app.clipboardIssue(msg(R.string.quick_unavailable))
        if (peer == null) return app.clipboardIssue(msg(R.string.quick_instant_offline))
        if (Outbox.state.value?.holdsAccess == true) return app.clipboardIssue(msg(R.string.quick_busy))
        val result = CompletableDeferred<UiMessage?>()
        val batch = SendBatch(peer, listOf(text), clipboard = true, reviewed = listOf(text.metadata),
            quick = true, instantResult = result)
        if (!Outbox.start(batch)) return app.clipboardIssue(msg(R.string.send_start_failed))
        app.clipboardResult(result.await())
    }
}
