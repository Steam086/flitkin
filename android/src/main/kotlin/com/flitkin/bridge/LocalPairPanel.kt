package com.flitkin.bridge

import android.content.pm.PackageManager
import android.os.SystemClock
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.security.SecureRandom
import kotlinx.coroutines.*

private const val searchSeconds = 120

@Composable
internal fun LocalPairPanel(state: BridgeState, dismiss: () -> Unit, choose: (LocalEndpoint) -> Unit) {
    BridgeSheet(onDismiss = dismiss) {
        LocalPairContent(state, dismiss, onBack = null, choose = choose)
    }
}

@Composable
internal fun LocalPairContent(
    state: BridgeState, dismiss: () -> Unit, onBack: (() -> Unit)? = null, choose: (LocalEndpoint) -> Unit
) {
    val app = LocalContext.current.applicationContext
    val network = remember(state.ip4, state.hotspot, state.wifiNetwork, state.boundV6.toSet()) { state }
    val prefix = remember(network) { app.localPairPrefix(network) }
    var bound by remember { mutableStateOf<BridgeState?>(null) }
    if (!state.enabled || bound != null && network != bound) {
        LaunchedEffect(Unit) { dismiss() }
        return
    }
    LaunchedEffect(network) { if (network.ip4.isNotEmpty()) bound = network }
    val end = remember { SystemClock.elapsedRealtime() + searchSeconds * 1000L }
    var rows by remember(network) { mutableStateOf(emptyList<List<LocalEndpoint>>()) }
    var seconds by remember { mutableIntStateOf(searchSeconds) }
    val supported = remember { app.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE) }
    var useBle by remember { mutableStateOf(supported && app.startup.getBoolean(BLE_ENABLED, true) && app.bleAllowed()) }
    var asking by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    var retry by remember { mutableIntStateOf(0) }
    var note by remember(network, useBle) {
        mutableIntStateOf(when {
            useBle -> if (prefix == null) R.string.search_bluetooth else R.string.search_both
            prefix == null && supported && !app.bleAllowed() -> R.string.allow_nearby
            prefix == null -> if (supported) R.string.ble_off else R.string.ble_unsupported
            supported && !app.bleAllowed() -> R.string.ble_permission_needed
            else -> R.string.search_lan
        })
    }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        asking = false
        useBle = app.bleAllowed()
        if (!useBle) note = if (prefix == null) R.string.allow_nearby else R.string.no_nearby_permission
    }
    LifecycleEventEffect(Lifecycle.Event.ON_PAUSE) { if (!asking && bound != null) dismiss() }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { if (bound != null) dismiss() }
    LifecycleResumeEffect(network, useBle, asking, retry) {
        val job = scope.launch {
            if (asking) return@launch
            val remaining = end - SystemClock.elapsedRealtime()
            if (remaining > 0) withTimeoutOrNull(remaining) {
                if (prefix != null || useBle) launch {
                    app.findLocalPairs(network, prefix, useBle, { note = it }) { rows = it }
                }
                while (isActive) {
                    seconds = ((end - SystemClock.elapsedRealtime() + 999) / 1000).toInt().coerceAtLeast(0)
                    delay(1000)
                }
            }
            dismiss()
        }
        onPauseOrDispose {
            job.cancel()
            rows = emptyList()
        }
    }
    val retryBle = note == R.string.ble_check_settings || note == R.string.ble_search_ended
    val offerBle = supported && (!useBle || retryBle)
    val waitingForLan = prefix == null && (!useBle || retryBle)
    val computers by Computers.all.collectAsStateWithLifecycle()
    val accepting by Outbox.ready.collectAsStateWithLifecycle()
    val candidates = remember(rows, computers, state.online, state.tailOnline, accepting) {
        nearbyCandidates(rows, state.pairedStatuses(computers, accepting))
    }
    val phoneID = remember(network) { ByteArray(16).also(SecureRandom()::nextBytes) }
    val visible = remember(network) { mutableStateMapOf<String, PhonePresence>() }
    if (prefix != null && !asking) for (row in candidates.take(8)) {
        val id = row.first().id
        key(id) {
            val latest by rememberUpdatedState(row)
            LifecycleResumeEffect(network, row.first().pairAgain) {
                val job = scope.launch {
                    app.showPhone(network, { latest }, phoneID) { status ->
                        launch(Dispatchers.Main.immediate) {
                            if (status == null) visible.remove(id) else visible[id] = status
                        }
                    }
                }
                onPauseOrDispose {
                    job.cancel()
                    visible.remove(id)
                }
            }
        }
    }
    LocalPairBody(candidates, visible, seconds, tr(note), offerBle, asking, waitingForLan, dismiss, onBack, enableBle = {
        if (app.bleAllowed()) {
            useBle = true
            retry++
        } else {
            asking = true
            permission.launch(nearbyPermissions)
        }
    }, choose.takeIf { prefix != null })
}

@Composable
internal fun LocalPairSheet(
    rows: List<List<LocalEndpoint>>, seconds: Int, note: String, offerBle: Boolean, asking: Boolean,
    waitingForLan: Boolean, dismiss: () -> Unit, enableBle: () -> Unit, choose: ((LocalEndpoint) -> Unit)?
) {
    TaskListSheet(tr(R.string.nearby_devices), dismiss, stopLabel = tr(R.string.stop_discovery)) {
        localPairListItems(rows, emptyMap(), seconds, note, offerBle, asking, waitingForLan, enableBle, choose)
    }
}

@Composable
internal fun LocalPairBody(
    rows: List<List<LocalEndpoint>>, visible: Map<String, PhonePresence>, seconds: Int, note: String, offerBle: Boolean, asking: Boolean,
    waitingForLan: Boolean, dismiss: () -> Unit, onBack: (() -> Unit)?, enableBle: () -> Unit, choose: ((LocalEndpoint) -> Unit)?
) {
    Column(Modifier.fillMaxWidth().padding(horizontal = 22.dp)) {
        TaskSheetHeader(tr(R.string.nearby_devices), dismiss, stopLabel = tr(R.string.stop_discovery), onBack = onBack)
        LazyColumn(Modifier.fillMaxWidth(), contentPadding = PaddingValues(top = 8.dp, bottom = 24.dp)) {
            localPairListItems(rows, visible, seconds, note, offerBle, asking, waitingForLan, enableBle, choose)
        }
    }
}

private fun LazyListScope.localPairListItems(
    rows: List<List<LocalEndpoint>>, visible: Map<String, PhonePresence>, seconds: Int, note: String, offerBle: Boolean, asking: Boolean,
    waitingForLan: Boolean, enableBle: () -> Unit, choose: ((LocalEndpoint) -> Unit)?
) {
    val waiting = rows.isEmpty() && seconds <= searchSeconds - 10
    item {
        val colors = MaterialTheme.colorScheme
        val badges = bridgeBadges
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Surface(
                Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(20.dp),
                color = colors.surfaceContainer
            ) {
                Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.Top) {
                        if (showRowIcons) {
                            LeadingBadge(
                                R.drawable.ic_wifi,
                                badges.running.icon,
                                deviceIconSize,
                                container = badges.running.container
                            )
                        }
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            FlowRow(
                                Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                                itemVerticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    when {
                                        rows.isNotEmpty() -> qty(R.plurals.computers_found, rows.size)
                                        waitingForLan -> tr(R.string.waiting_wifi)
                                        waiting -> tr(R.string.no_computers)
                                        else -> tr(R.string.looking_computers)
                                    },
                                    Modifier.padding(end = 8.dp).semantics { liveRegion = LiveRegionMode.Polite },
                                    style = MaterialTheme.typography.titleMedium,
                                    fontWeight = FontWeight.SemiBold
                                )
                                Surface(
                                    shape = CircleShape,
                                    color = if (rows.isNotEmpty()) colors.primaryContainer else colors.surface
                                ) {
                                    Text(
                                        qty(R.plurals.seconds_left, seconds),
                                        Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                                        style = MaterialTheme.typography.labelMedium,
                                        fontWeight = FontWeight.SemiBold,
                                        color = if (rows.isNotEmpty()) colors.onPrimaryContainer else colors.onSurfaceVariant
                                    )
                                }
                            }
                            Text(
                                if (asking) tr(R.string.waiting_permission) else note,
                                Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.onSurfaceVariant
                            )
                        }
                    }
                    BridgeProgressBar(progress = { seconds.toFloat() / searchSeconds })
                    if (offerBle) {
                        FilledTonalButton(
                            onClick = enableBle,
                            enabled = !asking,
                            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                            shape = RoundedCornerShape(14.dp),
                            colors = ButtonDefaults.filledTonalButtonColors(
                                containerColor = colors.primaryContainer,
                                contentColor = colors.onPrimaryContainer
                            )
                        ) {
                            if (showRowIcons) {
                                Icon(painterResource(R.drawable.ic_wifi), null, Modifier.size(18.dp))
                                Spacer(Modifier.width(8.dp))
                            }
                            Text(tr(R.string.enable_bluetooth_search), fontWeight = FontWeight.Medium)
                        }
                    }
                }
            }
            if (choose == null) BridgeSheetNotice(tr(R.string.wifi_unavailable))
            if (rows.isEmpty() && !waitingForLan) {
                val command = "flitkin pair --nearby"
                val guidance = tr(R.string.open_nearby, command)
                val styled = remember(guidance, colors.onSurface) {
                    buildAnnotatedString {
                        append(guidance)
                        val start = guidance.indexOf(command)
                        if (start >= 0) {
                            addStyle(
                                SpanStyle(
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.onSurface
                                ),
                                start,
                                start + command.length
                            )
                        }
                    }
                }
                Surface(
                    Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(16.dp),
                    color = colors.surfaceContainerHigh,
                    border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.7f))
                ) {
                    Text(
                        styled,
                        Modifier.padding(horizontal = 14.dp, vertical = 12.dp),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant
                    )
                }
                if (waiting && choose != null) BridgeSheetNotice(tr(R.string.campus_restrictions))
            } else if (choose != null) {
                Text(
                    tr(R.string.check_id),
                    Modifier.padding(horizontal = 4.dp),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant
                )
            }
        }
    }
    items(rows, key = { it.first().id }) { row ->
        LocalPairCard(row, visible[row.first().id], choose)
    }
}

@Composable
private fun LocalPairCard(row: List<LocalEndpoint>, phone: PhonePresence?, choose: ((LocalEndpoint) -> Unit)?) {
    val colors = MaterialTheme.colorScheme
    val first = row.first()
    val dual = row.size > 1
    Surface(
        Modifier.fillMaxWidth().padding(top = 10.dp),
        shape = RoundedCornerShape(20.dp),
        color = colors.surfaceContainer,
        border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
    ) {
        Column(Modifier.padding(14.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (showRowIcons) LeadingBadge(R.drawable.ic_computer, colors.primary, deviceIconSize, container = colors.surface)
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(first.label, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
                    Text(
                        if (choose == null) tr(R.string.bluetooth_only)
                        else if (row.any { it.beacon != null }) tr(R.string.ble_lan)
                        else if (dual) tr(R.string.lan_discovery) else tr(R.string.lan_family, first.family),
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant
                    )
                }
            }
            if (choose == null) return@Column
            if (phone != null) {
                Text(tr(R.string.nearby_phone_id, phone.label), style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant)
                if (phone.invited) Text(tr(R.string.nearby_phone_invited),
                    Modifier.semantics { liveRegion = LiveRegionMode.Polite },
                    style = MaterialTheme.typography.bodyMedium, color = colors.primary)
            }
            val action = Modifier.heightIn(min = 48.dp).semantics {
                onClick(label = tr(when {
                    phone?.invited == true -> R.string.nearby_enter_code_for
                    first.pairAgain -> R.string.pair_again_with
                    else -> R.string.pair_with
                }, first.label), action = null)
            }
            FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Button(
                    onClick = { choose(if (dual) first.copy(alternate = row.last()) else first) },
                    modifier = action,
                    shape = RoundedCornerShape(14.dp),
                    contentPadding = PaddingValues(horizontal = 16.dp, vertical = 10.dp)
                ) {
                    Text(tr(when {
                        phone?.invited == true -> R.string.enter_code
                        first.pairAgain -> R.string.pair_again
                        dual -> R.string.auto_address
                        else -> R.string.pair
                    }))
                }
                if (dual) Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (endpoint in row) {
                        FilledTonalButton(
                            onClick = { choose(endpoint) },
                            modifier = action,
                            shape = RoundedCornerShape(14.dp),
                            colors = ButtonDefaults.filledTonalButtonColors(
                                containerColor = colors.surface,
                                contentColor = colors.onSurface
                            ),
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp)
                        ) {
                            Text(endpoint.family)
                        }
                    }
                }
            }
        }
    }
}
