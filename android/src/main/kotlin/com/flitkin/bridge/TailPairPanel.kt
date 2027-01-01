package com.flitkin.bridge

import android.content.Context
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import java.net.UnknownHostException
import kotlinx.coroutines.*

@Composable
internal fun TailScanButton(expected: String?, scanned: (TailQr) -> Unit) {
    var denied by remember { mutableStateOf(false) }
    var issue by remember { mutableStateOf<Int?>(null) }
    val scanner = rememberQrScanner(R.string.tail_scan, { denied = true }) { text ->
        val qr = runCatching { TailQr.parse(text) }.getOrNull()
        when {
            qr == null -> issue = R.string.tail_bad_qr
            expected != null && expected != qr.pin -> issue = R.string.identity_not_verified
            else -> scanned(qr)
        }
    }
    if (scanner.scanning) ProtectActivity()
    fun launch() {
        denied = false
        issue = null
        scanner.launch()
    }
    OutlinedButton(onClick = ::launch, enabled = !scanner.scanning, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
        Icon(painterResource(R.drawable.ic_scan), null, Modifier.size(20.dp))
        Spacer(Modifier.width(8.dp))
        Text(tr(R.string.tail_scan))
    }
    if (denied) CameraPermissionNotice(R.string.pair_allow_camera, ::launch)
    issue?.let { Text(tr(it), color = MaterialTheme.colorScheme.error) }
}

@Composable
internal fun TailPairContent(initial: TailQr?, peers: List<Computer>, dismiss: () -> Unit, back: () -> Unit,
                             setup: (Computer, TailQr?) -> Unit) {
    val app = LocalContext.current.applicationContext
    val colors = MaterialTheme.colorScheme
    var qr by remember { mutableStateOf(initial) }
    var host by remember { mutableStateOf(initial?.host.orEmpty()) }
    var cellular by remember { mutableStateOf(false) }
    var failure by remember { mutableStateOf<Int?>(null) }
    var saved by remember { mutableStateOf<Computer?>(null) }
    var confirmed by remember { mutableStateOf(false) }
    var answer by remember { mutableStateOf<CompletableDeferred<Boolean>?>(null) }
    var challenge by remember { mutableStateOf<Pair<String, String>?>(null) }
    val task = answer
    if (task != null) {
        ProtectActivity()
        LaunchedEffect(task) {
            var committed: Computer? = null
            try {
                saved = Diagnostics.track(LogEvent.PAIR) {
                    joinTail(app, TailRoute(host, cellular = cellular), qr, onSaved = { committed = it }) { name, code ->
                        withContext(Dispatchers.Main) { challenge = name to code }
                        task.await()
                    }
                }
                confirmed = true
            } catch (e: Exception) {
                if (e is CancellationException && e !is TimeoutCancellationException) throw e
                when {
                    committed != null -> saved = committed
                    e is TailConnectionFailure -> failure = e.reason
                    e is UnknownHostException -> failure = R.string.check_magicdns
                    e.identityFailure() -> failure = R.string.identity_not_verified
                    e is TimeoutCancellationException -> failure = R.string.tail_pair_declined
                    else -> failure = R.string.tail_pair_failed
                }
            } finally {
                answer = null
                challenge = null
            }
        }
    }
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 22.dp).padding(bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)) {
        val pair = challenge
        val peer = saved
        TaskSheetHeader(tr(R.string.tail_pair_action), dismiss, onBack = if (task == null && peer == null) back else null)
        when {
            peer != null -> TailPairResult(peer, peers.singleOrNull { it.pin == peer.pin }, confirmed, dismiss,
                connection = { setup(it, null) })
            task != null -> {
                if (pair == null || task.isCompleted) {
                    Text(tr(if (task.isCompleted) R.string.awaiting_verification else R.string.connecting))
                    BridgeProgressBar()
                    TextButton(onClick = dismiss) { Text(tr(R.string.cancel)) }
                } else {
                    Text(pair.first, style = MaterialTheme.typography.titleMedium)
                    Text(host, style = MaterialTheme.typography.bodySmall)
                    Text(tr(R.string.tail_compare))
                    ConfirmCodeCard(pair.second)
                    Text(tr(R.string.tail_pair_trust), style = MaterialTheme.typography.bodyMedium)
                    Button(onClick = { task.complete(true); challenge = null }, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                        Text(tr(R.string.tail_confirm))
                    }
                    OutlinedButton(onClick = { task.complete(false); challenge = null }, modifier = Modifier.fillMaxWidth()) {
                        Text(tr(R.string.decline))
                    }
                }
            }
            else -> {
                val ticket = qr
                val known = peers.firstOrNull { it.pin == ticket?.pin }
                Text(tr(R.string.tail_pair_steps), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                TailScanButton(null) {
                    qr = it
                    host = it.host
                    cellular = false
                    failure = null
                }
                if (ticket != null) {
                    Text(tr(R.string.tail_candidate, ticket.host))
                    TextButton(onClick = { qr = null; host = ""; cellular = false; failure = null }) {
                        Text(tr(R.string.tail_enter_manually))
                    }
                } else {
                    OutlinedTextField(host, {
                        val next = it.trim().lowercase().take(254)
                        if (host != next) cellular = false
                        host = next
                        failure = null
                    }, Modifier.fillMaxWidth(), singleLine = true, shape = RoundedCornerShape(14.dp),
                        label = { Text(tr(R.string.tail_address)) }, isError = host.isNotBlank() && !tailHost(host),
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri))
                }
                if (known != null && ticket != null) {
                    Text(tr(R.string.tail_pair_known))
                    if (known.permanent && !known.mobile) Button(onClick = { setup(known, ticket) },
                        modifier = Modifier.fillMaxWidth()) { Text(tr(R.string.named_detail, tr(R.string.connection), known.name)) }
                } else {
                    DeviceSwitch(tr(R.string.mobile_data), cellular, tailHost(host)) { cellular = it; failure = null }
                    Text(tr(R.string.tail_pair_mobile), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                    failure?.let {
                        Text(tr(it), Modifier.semantics { liveRegion = LiveRegionMode.Polite }, color = colors.error)
                    }
                    Button(onClick = { failure = null; answer = CompletableDeferred() }, enabled = tailHost(host),
                        modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) { Text(tr(R.string.connect)) }
                }
            }
        }
    }
}

@Composable
internal fun TailPairResult(
    saved: Computer, current: Computer?, confirmed: Boolean, dismiss: () -> Unit, connection: (Computer) -> Unit,
    probe: suspend (Context, String, TailRoute, Computer?) -> TailTest = ::probeTail
) {
    val app = LocalContext.current.applicationContext
    val trusted = current?.takeIf { it.pin == saved.pin && it.permanent && !it.mobile }
    val route = saved.route
    val live = Modifier.semantics { liveRegion = LiveRegionMode.Polite }
    if (trusted != saved || route == null || !route.enabled || !tailHost(route.host)) {
        BridgeSheetNotice(tr(R.string.tail_pair_changed), live, error = true)
    } else {
        PairedDevice(saved, tr(if (confirmed) R.string.tail_pair_saved else R.string.no_save_receipt))
        if (!confirmed) BridgeSheetNotice(tr(R.string.no_save_hint, tr(R.string.computer)), error = true)
        Text(tr(R.string.tail_candidate, route.host), style = MaterialTheme.typography.bodySmall)
        var attempt by remember(saved) { mutableIntStateOf(if (confirmed) 1 else 0) }
        var result by remember(saved, attempt) { mutableStateOf<RouteCheck?>(null) }
        val check = result
        if (attempt > 0 && check == null) {
            ProtectActivity()
            LaunchedEffect(saved, attempt) {
                result = checkTailRoute(route) { probe(app, saved.pin, route, saved) }
            }
            Text(tr(R.string.tail_testing_data), live)
            BridgeProgressBar()
        } else if (check is RouteCheck.Success) {
            Text(tr(R.string.tail_pair_ready), live, style = MaterialTheme.typography.titleMedium,
                color = MaterialTheme.colorScheme.tertiary)
            var expanded by remember { mutableStateOf(false) }
            TextButton(onClick = { expanded = !expanded }, modifier = Modifier.semantics {
                stateDescription = tr(if (expanded) R.string.expanded else R.string.collapsed)
            }) { Text(tr(R.string.connection_diagnostics)) }
            if (expanded) DiagnosticResult(check.sample)
        } else {
            if (check is RouteCheck.Failure) {
                Text(tr(R.string.tail_saved_unreachable), style = MaterialTheme.typography.titleMedium)
                BridgeSheetNotice(check.message, live, error = true)
            }
            Button(onClick = { attempt++ }, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
                Text(tr(if (check == null) R.string.test_connection else R.string.tail_retry_probe))
            }
        }
        Text(tr(R.string.remote_on_send), style = MaterialTheme.typography.bodyMedium)
        Text(tr(R.string.tail_separate_permissions), style = MaterialTheme.typography.bodyMedium)
    }
    if (trusted != null) OutlinedButton(onClick = { connection(trusted) }, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
        Text(tr(R.string.named_detail, tr(R.string.connection), trusted.name))
    }
    TextButton(onClick = dismiss, modifier = Modifier.fillMaxWidth()) { Text(tr(R.string.done)) }
}
