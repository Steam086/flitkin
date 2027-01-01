package com.flitkin.bridge

import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothManager
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.os.PowerManager
import android.os.SystemClock.elapsedRealtime
import androidx.core.content.ContextCompat
import java.io.Closeable
import java.net.Inet4Address
import java.net.InetAddress
import java.nio.ByteBuffer
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.first

internal const val BLE_TRANSFER = "ble_transfer"
internal const val BLE_TRANSFER_DEFAULT = true
internal const val BACKGROUND_BLE_SCAN_MS = 12_000L
internal const val BACKGROUND_BLE_GRACE_MS = 1_500L
internal const val BACKGROUND_BLE_EVENT_COOLDOWN_MS = 15_000L
internal const val BACKGROUND_BLE_MANUAL_COOLDOWN_MS = 5_000L
internal const val BACKGROUND_BLE_FALLBACK_MS = 75_000L
internal val DISCONNECT_BLE_RETRY_DELAYS = longArrayOf(1_500L, 15_000L, 45_000L)

internal enum class BleTrigger { START, WAKE, NETWORK, DISCONNECTED, TRANSFER, MANUAL }

internal fun discoveryBroadcast(link: WifiLink): InetAddress? {
    val prefix = link.prefix ?: return null
    if (prefix !in 1..30 || link.local !is Inet4Address) return null
    val ip = ByteBuffer.wrap(link.local.address).int or (-1 ushr prefix)
    return InetAddress.getByAddress(ByteBuffer.allocate(4).putInt(ip).array())
        .takeIf { it.isSiteLocalAddress && it != link.local }
}

internal class BroadcastBudget(private val interval: Long = 60_000L) {
    private val last = mutableMapOf<String, Long>()
    @Synchronized fun take(pin: String, now: Long): Boolean {
        if (now - (last[pin] ?: -interval) < interval) return false
        last[pin] = now
        return true
    }
}

internal fun backgroundBlePins(
    state: BridgeState,
    peers: List<Computer>,
    keys: Map<String, ByteArray>,
    excluding: Set<String> = emptySet()
): List<String> {
    if (!state.enabled || state.ip4.isEmpty()) return emptyList()
    return peers.asSequence()
        .filter { peer ->
            peer.permanent &&
                peer.lanAllowed &&
                !peer.mobile &&
                peer.pin !in excluding &&
                peer.pin !in state.online &&
                peer.pin !in state.tailOnline &&
                keys[peer.pin] != null
        }
        .map { it.pin }
        .sorted()
        .toList()
}

internal class TransferScanBudget {
    private var foreground = 0
    private var background: Job? = null
    private var lastScan = Long.MIN_VALUE / 4
    private val used = ArrayDeque<Long>()
    private val foregroundState = MutableStateFlow(false)
    val foregroundActive = foregroundState.asStateFlow()

    @Synchronized fun enter() {
        foreground++
        foregroundState.value = true
        background?.cancel()
    }

    @Synchronized fun leave() {
        foreground = (foreground - 1).coerceAtLeast(0)
        foregroundState.value = foreground != 0
    }

    @Synchronized fun reserve(
        job: Job, now: Long, nonce: Long?, starts: RecoveryStarts,
        cooldown: Long = BACKGROUND_BLE_EVENT_COOLDOWN_MS
    ): Boolean = tryReserve(job, now, nonce, starts, cooldown) == 0L

    // Returns 0L when reserved, > 0L for remaining wait ms, or -1L when blocked.
    @Synchronized fun tryReserve(
        job: Job, now: Long, nonce: Long?, starts: RecoveryStarts,
        cooldown: Long = BACKGROUND_BLE_EVENT_COOLDOWN_MS
    ): Long {
        if (!job.isActive || foreground != 0 || background?.isActive == true) return -1L
        if (nonce != null && nonce in used) return -1L
        val elapsed = now - lastScan
        if (elapsed < cooldown) return cooldown - elapsed
        val pause = starts.reserve(now)
        if (pause != 0L) return pause
        if (nonce != null) {
            used.addLast(nonce)
            if (used.size > 4) used.removeFirst()
        }
        lastScan = now
        background = job
        job.invokeOnCompletion { synchronized(this) { if (background === job) background = null } }
        return 0L
    }
}

internal val transferScans = TransferScanBudget()

internal class TransferDiscovery(
    private val app: Context,
    private val scope: CoroutineScope,
    private val budget: TransferScanBudget = transferScans,
    private val starts: RecoveryStarts = recoveryStarts,
    private val now: () -> Long = { elapsedRealtime() },
    private val wait: suspend (Long) -> Unit = { delay(it) },
    private val interactive: () -> Boolean = { app.getSystemService(PowerManager::class.java).isInteractive },
    private val hasBleFeature: () -> Boolean = { app.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE) },
    private val blePermitted: () -> Boolean = { app.bleAllowed() },
    private val radioReady: () -> Boolean = {
        val adapter = app.getSystemService(BluetoothManager::class.java)?.adapter
        adapter?.isEnabled == true && adapter.bluetoothLeScanner != null
    },
    private val scan: suspend (List<String>, Long) -> NearbyTicket? = { pins, duration ->
        app.findNearby(pins, RecoveryScan.QUIET, duration)
    },
    private val reconnect: suspend (NearbyTicket) -> String = { ticket ->
        app.reconnectNearby(ticket, LanStage.BLE)
    },
    private val observeRadio: Boolean = true
) : Closeable {
    private sealed interface ReserveOutcome {
        data object Ran : ReserveOutcome
        data class Backoff(val waitMs: Long) : ReserveOutcome
        data object Blocked : ReserveOutcome
    }

    private var closed = false
    private var asleep = !interactive()
    private var runner: Job? = null
    private var activeScan: Job? = null
    private var watcher: Job? = null
    private var pendingTrigger: BleTrigger? = null
    private var pendingNonce: Long? = null
    private var waitingGrace = false
    private var activeBurst = false
    private var upgradeToBurst = false
    private var upgradeToManual = false
    private var lastSkipReason: String? = null
    private var radioRegistered = false
    private val signal = Channel<Unit>(Channel.CONFLATED)
    private val prefs = app.startup

    private val observer = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
        if (key == null || key == BLE_TRANSFER || key == BLE_ENABLED) {
            if (!prefs.getBoolean(BLE_ENABLED, true) || !prefs.getBoolean(BLE_TRANSFER, BLE_TRANSFER_DEFAULT)) {
                stop()
            } else {
                trigger(BleTrigger.START)
            }
        }
    }

    private val radioObserver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            if (intent.action != BluetoothAdapter.ACTION_STATE_CHANGED) return
            when (intent.getIntExtra(BluetoothAdapter.EXTRA_STATE, BluetoothAdapter.ERROR)) {
                BluetoothAdapter.STATE_OFF, BluetoothAdapter.STATE_TURNING_OFF -> stop()
                BluetoothAdapter.STATE_ON -> trigger(BleTrigger.START)
            }
        }
    }

    init {
        prefs.registerOnSharedPreferenceChangeListener(observer)
        if (observeRadio) {
            runCatching {
                ContextCompat.registerReceiver(
                    app, radioObserver, IntentFilter(BluetoothAdapter.ACTION_STATE_CHANGED),
                    ContextCompat.RECEIVER_NOT_EXPORTED
                )
                radioRegistered = true
            }
        }
    }

    private fun eligiblePins(excluding: Set<String> = emptySet()) =
        if (!scope.isActive) emptyList()
        else backgroundBlePins(Bridge.state.value, Computers.all.value, Computers.keys, excluding)

    private fun skipReason(): String? = when {
        !hasBleFeature() -> "ble_unsupported"
        !prefs.getBoolean(BLE_ENABLED, true) || !prefs.getBoolean(BLE_TRANSFER, BLE_TRANSFER_DEFAULT) -> "disabled_by_user"
        !blePermitted() -> "ble_denied"
        !radioReady() -> "radio_unavailable"
        else -> null
    }

    private fun reportSkip(reason: String) {
        val emit = synchronized(this) {
            if (lastSkipReason == reason) return
            lastSkipReason = reason
            reason
        }
        when (emit) {
            "ble_unsupported", "disabled_by_user" ->
                Diagnostics.note(LogEvent.DISCOVERY, LanStage.POLICY, emit, level = LogLevel.INFO)
            "ble_denied", "radio_unavailable" ->
                Diagnostics.note(LogEvent.DISCOVERY, LanStage.BLE, emit, level = LogLevel.WARN)
        }
    }

    private fun mergeTrigger(existing: BleTrigger?, incoming: BleTrigger): BleTrigger = when {
        existing == null -> incoming
        existing == BleTrigger.MANUAL || incoming == BleTrigger.MANUAL -> BleTrigger.MANUAL
        existing == BleTrigger.DISCONNECTED || incoming == BleTrigger.DISCONNECTED -> BleTrigger.DISCONNECTED
        existing == BleTrigger.TRANSFER || incoming == BleTrigger.TRANSFER -> BleTrigger.TRANSFER
        else -> incoming
    }

    @Synchronized fun start() {
        if (closed || watcher?.isActive == true || !scope.isActive) return
        watcher = scope.launch {
            var previous = eligiblePins().toSet()
            Bridge.state.combine(Computers.all) { state, peers ->
                backgroundBlePins(state, peers, Computers.keys)
            }.distinctUntilChanged().collect { pins ->
                val current = pins.toSet()
                val added = current - previous
                previous = current
                if (current.isEmpty()) stop()
                else if (added.isNotEmpty()) trigger(BleTrigger.NETWORK)
            }
        }
    }

    @Synchronized fun trigger(kind: BleTrigger, pin: String? = null, nonce: Long? = null) {
        if (closed || asleep || !scope.isActive || !interactive()) return
        val pins = eligiblePins()
        if (pins.isEmpty() || (pin != null && pin !in pins)) return
        val reason = skipReason()
        if (reason != null) {
            reportSkip(reason)
            return
        }
        if (runner?.isActive == true && waitingGrace) {
            when (kind) {
                BleTrigger.MANUAL -> upgradeToManual = true
                BleTrigger.DISCONNECTED -> if (!activeBurst) upgradeToBurst = true
                BleTrigger.TRANSFER -> if (pendingNonce == null) pendingNonce = nonce
                else -> Unit
            }
            return
        }
        val merged = mergeTrigger(pendingTrigger, kind)
        pendingTrigger = merged
        pendingNonce = when {
            kind == BleTrigger.TRANSFER && merged == BleTrigger.TRANSFER -> nonce
            merged != BleTrigger.TRANSFER -> null
            else -> pendingNonce
        }
        if (runner?.isActive == true) {
            signal.trySend(Unit)
        } else {
            val job = scope.launch { runLoop() }
            runner = job
            job.invokeOnCompletion { synchronized(this) { if (runner === job) runner = null } }
        }
    }

    @Synchronized fun sleep() {
        asleep = true
        stopLocked()
    }

    @Synchronized fun wake() {
        asleep = false
        trigger(BleTrigger.WAKE)
    }

    @Synchronized fun sync() {
        if (closed || !interactive()) return
        asleep = false
        if (runner?.isActive != true) trigger(BleTrigger.START)
    }

    @Synchronized fun connected(pin: String) {
        if (eligiblePins(excluding = setOf(pin)).isEmpty()) stopLocked()
    }

    @Synchronized fun stop() {
        stopLocked()
    }

    private fun stopLocked() {
        pendingTrigger = null
        pendingNonce = null
        waitingGrace = false
        activeBurst = false
        upgradeToBurst = false
        upgradeToManual = false
        activeScan?.cancel()
        activeScan = null
        runner?.cancel()
        runner = null
    }

    private suspend fun sleepUntilEventOrForeground(millis: Long): Boolean {
        if (millis <= 0L) return false
        return coroutineScope {
            val done = CompletableDeferred<Boolean>()
            val timer = launch {
                wait(millis)
                done.complete(false)
            }
            val wake = launch {
                signal.receive()
                done.complete(true)
            }
            val fg = launch {
                budget.foregroundActive.first { it }
                done.complete(true)
            }
            try {
                done.await()
            } finally {
                timer.cancel()
                wake.cancel()
                fg.cancel()
            }
        }
    }

    private suspend fun runLoop() {
        var nextDelay = 0L
        var nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
        var nextNonce: Long? = null
        var burstIndex = -1
        var afterForeground = false

        while (currentCoroutineContext().isActive) {
            if (synchronized(this) { closed || asleep } || !interactive()) return
            val pins = eligiblePins()
            if (pins.isEmpty()) return
            val reason = skipReason()
            if (reason != null) {
                reportSkip(reason)
                return
            }

            if (budget.foregroundActive.value) {
                burstIndex = -1
                budget.foregroundActive.first { !it }
                afterForeground = true
                continue
            }

            val consumed = synchronized(this) {
                while (signal.tryReceive().isSuccess) {}
                val kind = pendingTrigger
                if (kind != null) {
                    pendingTrigger = null
                    val nonce = pendingNonce
                    pendingNonce = null
                    waitingGrace = true
                    activeBurst = kind == BleTrigger.DISCONNECTED
                    upgradeToBurst = false
                    upgradeToManual = false
                    kind to nonce
                } else {
                    waitingGrace = false
                    activeBurst = burstIndex >= 0
                    null
                }
            }
            if (consumed != null) {
                afterForeground = false
                val (kind, nonce) = consumed
                nextNonce = nonce
                when (kind) {
                    BleTrigger.DISCONNECTED -> {
                        burstIndex = 0
                        nextDelay = DISCONNECT_BLE_RETRY_DELAYS[0]
                        nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
                    }
                    BleTrigger.MANUAL -> {
                        burstIndex = -1
                        nextDelay = BACKGROUND_BLE_GRACE_MS
                        nextCooldown = BACKGROUND_BLE_MANUAL_COOLDOWN_MS
                    }
                    else -> {
                        burstIndex = -1
                        nextDelay = BACKGROUND_BLE_GRACE_MS
                        nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
                    }
                }
            } else if (afterForeground) {
                afterForeground = false
                nextDelay = BACKGROUND_BLE_FALLBACK_MS
                nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
                nextNonce = null
            }

            val interrupted = try {
                nextDelay > 0L && sleepUntilEventOrForeground(nextDelay)
            } finally {
                synchronized(this) {
                    waitingGrace = false
                    if (upgradeToManual) {
                        upgradeToManual = false
                        nextCooldown = BACKGROUND_BLE_MANUAL_COOLDOWN_MS
                    }
                    if (upgradeToBurst) {
                        upgradeToBurst = false
                        if (burstIndex < 0) {
                            burstIndex = 0
                            activeBurst = true
                        }
                    }
                    if (nextNonce == null && pendingNonce != null && pendingTrigger == null) {
                        nextNonce = pendingNonce
                        pendingNonce = null
                    }
                }
            }
            if (interrupted) continue

            if (synchronized(this) { closed || asleep } || !interactive()) return
            val currentPins = eligiblePins()
            if (currentPins.isEmpty()) return
            val currentSkip = skipReason()
            if (currentSkip != null) {
                reportSkip(currentSkip)
                return
            }
            if (budget.foregroundActive.value) continue

            var reconnected = false
            val outcome = coroutineScope {
                val gate = CompletableDeferred<Unit>()
                val child = launch {
                    gate.await()
                    reconnected = runSingleScan(currentPins)
                }
                val reserved = budget.tryReserve(child, now(), nextNonce, starts, nextCooldown)
                if (reserved == 0L) {
                    synchronized(this@TransferDiscovery) {
                        lastSkipReason = null
                        activeScan = child
                    }
                    gate.complete(Unit)
                    try {
                        child.join()
                    } finally {
                        synchronized(this@TransferDiscovery) {
                            if (activeScan === child) activeScan = null
                        }
                    }
                    ReserveOutcome.Ran
                } else {
                    child.cancel()
                    if (reserved > 0L) ReserveOutcome.Backoff(reserved) else ReserveOutcome.Blocked
                }
            }
            nextNonce = null

            when (outcome) {
                is ReserveOutcome.Backoff -> nextDelay = outcome.waitMs
                ReserveOutcome.Blocked -> {
                    if (budget.foregroundActive.value) continue
                    burstIndex = -1
                    nextDelay = BACKGROUND_BLE_FALLBACK_MS
                    nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
                }
                ReserveOutcome.Ran -> {
                    if (budget.foregroundActive.value) continue
                    if (!reconnected && burstIndex >= 0 && burstIndex + 1 < DISCONNECT_BLE_RETRY_DELAYS.size) {
                        burstIndex++
                        nextDelay = DISCONNECT_BLE_RETRY_DELAYS[burstIndex]
                        nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
                    } else {
                        burstIndex = -1
                        nextDelay = BACKGROUND_BLE_FALLBACK_MS
                        nextCooldown = BACKGROUND_BLE_EVENT_COOLDOWN_MS
                    }
                }
            }
        }
    }

    private suspend fun runSingleScan(pins: List<String>): Boolean {
        val ticket = try {
            scan(pins, BACKGROUND_BLE_SCAN_MS)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (currentCoroutineContext().isActive) {
                if (e is SecurityException || !blePermitted()) {
                    Diagnostics.denied(LogEvent.BLE_DENIED, e)
                } else {
                    Diagnostics.note(LogEvent.DISCOVERY, LanStage.BLE, "discovery_failed", e)
                }
            }
            return false
        } ?: return false
        currentCoroutineContext().ensureActive()
        if (ticket.pin !in eligiblePins()) return false
        return try {
            reconnect(ticket)
            true
        } catch (e: CancellationException) {
            throw e
        } catch (_: NearbyError) {
            // reconnectNearby already logs candidate/race LAN diagnostics without conflating BLE discovery.
            false
        } catch (e: Exception) {
            if (currentCoroutineContext().isActive)
                Diagnostics.note(LogEvent.DISCOVERY, LanStage.NETWORK, "discovery_failed", e)
            false
        }
    }

    @Synchronized override fun close() {
        if (closed) return
        closed = true
        stopLocked()
        watcher?.cancel()
        watcher = null
        signal.close()
        prefs.unregisterOnSharedPreferenceChangeListener(observer)
        if (radioRegistered) {
            radioRegistered = false
            runCatching { app.unregisterReceiver(radioObserver) }
        }
    }
}
