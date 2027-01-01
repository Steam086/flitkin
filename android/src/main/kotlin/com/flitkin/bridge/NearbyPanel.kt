package com.flitkin.bridge

import android.bluetooth.le.ScanSettings
import android.content.pm.PackageManager
import android.os.SystemClock
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.LifecycleResumeEffect
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

internal enum class RecoveryScan(val mode: Int, val duration: Long) {
    FAST(ScanSettings.SCAN_MODE_LOW_LATENCY, 8_000L),
    QUIET(ScanSettings.SCAN_MODE_LOW_POWER, 112_000L)
}

internal class RecoveryStarts {
    private val starts = ArrayDeque<Long>()

    @Synchronized fun reserve(now: Long): Long {
        while (starts.isNotEmpty() && now - starts.first() >= 30_000L) starts.removeFirst()
        if (starts.size >= 4) return starts.first() + 30_000L - now
        starts.addLast(now)
        return 0
    }
}

internal val recoveryStarts = RecoveryStarts()

internal suspend fun <T : Any> recoveryRounds(
    immediate: Boolean, starts: RecoveryStarts, now: () -> Long = SystemClock::elapsedRealtime,
    sleep: suspend (Long) -> Unit = { delay(it) }, waiting: () -> Unit = {},
    attempt: suspend (RecoveryScan, Long) -> T?
): T? {
    if (!immediate) sleep(500L)
    val deadline = now() + RecoveryScan.entries.sumOf { it.duration }
    for (scan in RecoveryScan.entries) {
        while (true) {
            val time = now()
            if (time >= deadline) return null
            val pause = starts.reserve(time)
            if (pause == 0L) break
            waiting()
            sleep(minOf(pause, deadline - time))
        }
        val remaining = deadline - now()
        if (remaining <= 0) return null
        attempt(scan, minOf(scan.duration, remaining))?.let { return it }
    }
    return null
}

internal data class NearbyDiscovery(
    val hints: Map<String, Int>,
    val retry: (String) -> Unit
)

internal fun recoveryPins(state: BridgeState, peers: List<Computer>, accepting: Set<String>) =
    state.pairedStatuses(peers, accepting).filter { !it.peer.mobile && it.peer.lanAllowed && !it.online }
        .map { it.peer.pin }.sorted()

@Composable
internal fun rememberNearbyDiscovery(
    state: BridgeState, peers: List<Computer>, accepting: Set<String>, enabled: Boolean
): NearbyDiscovery? {
    val app = LocalContext.current.applicationContext
    val pins = recoveryPins(state, peers, accepting)
    if (!enabled || !state.enabled || state.ip4.isEmpty() || pins.isEmpty()) return null
    val missingDefault = state.ipv6Failure == Ipv6Failure.NoDefaultRoute
    val network = listOf(state.wifiNetwork, state.hotspot, state.ip4, state.boundV6.toSet(), missingDefault, state.ipv6Routes)
    val unrouted = remember(pins, network) {
        if (!missingDefault) emptySet() else pins.filterTo(mutableSetOf()) { pin ->
            Computers.lastDesktopIPv6(app, pin)?.let(state::missingIPv6Route) == true
        }
    }
    val available = remember { app.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE) }
    val useBluetooth = available && app.startup.getBoolean(BLE_ENABLED, true)
    var allowed by remember { mutableStateOf(app.bleAllowed()) }
    var denied by remember { mutableStateOf(false) }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        allowed = app.bleAllowed()
        denied = !allowed
        if (denied) Diagnostics.denied(LogEvent.BLE_DENIED)
    }
    LifecycleEventEffect(Lifecycle.Event.ON_RESUME) { allowed = app.bleAllowed() }
    val scope = rememberCoroutineScope()
    var retry by remember(pins, network) { mutableIntStateOf(0) }
    var manual by remember(pins, network) { mutableStateOf(false) }
    var scanning by remember(pins, network) { mutableStateOf(false) }
    var hints by remember(pins, network) { mutableStateOf(emptyMap<String, Int>()) }
    val eligible = pins.filter { it in Computers.keys }
    if (useBluetooth && allowed && eligible.isNotEmpty()) {
        LifecycleResumeEffect(eligible, network, retry) {
            val job = scope.launch {
                val immediate = manual
                manual = false
                scanning = true
                transferScans.enter()
                hints = emptyMap()
                try {
                    recoveryRounds(immediate, recoveryStarts) { scan, duration ->
                        val ticket = app.findNearby(eligible, scan, duration) ?: return@recoveryRounds null
                        try {
                            app.reconnectNearby(ticket, LanStage.BLE).also {
                                hints = hints + (ticket.pin to R.string.waiting_channel)
                            }
                        } catch (e: NearbyError) {
                            hints = hints + (ticket.pin to e.hint)
                            null
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    hints = eligible.associateWith { R.string.check_bluetooth } + hints
                } finally {
                    transferScans.leave()
                    scanning = false
                }
            }
            onPauseOrDispose { job.cancel() }
        }
    }
    val guidance = pins.associateWith { pin ->
        when {
            pin in unrouted && pin !in hints -> R.string.ipv6_no_default_route
            pin !in eligible || !useBluetooth -> R.string.scan_computer_code
            !allowed -> R.string.allow_or_scan
            else -> hints[pin] ?: R.string.stay_or_scan
        }
    }
    return NearbyDiscovery(guidance) { pin ->
        if (pin in pins) {
            Diagnostics.info(LogEvent.LAN_REFRESH)
            Bridge.onRetryInbox?.invoke(pin)
            if (useBluetooth && pin in eligible) {
                if (!allowed && !denied) permission.launch(nearbyPermissions)
                else if (allowed && !scanning) {
                    manual = true
                    retry++
                }
            }
        }
    }
}
