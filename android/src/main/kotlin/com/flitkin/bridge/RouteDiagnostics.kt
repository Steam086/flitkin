package com.flitkin.bridge

import android.content.Context
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.unit.dp
import java.io.*
import java.net.ConnectException
import java.net.NoRouteToHostException
import java.net.SocketException
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.time.LocalTime
import java.time.format.DateTimeFormatter
import javax.net.ssl.SSLException
import kotlinx.coroutines.*

internal data class TailDetails(
    val phoneIP: String, val desktopIP: String, val rttMicros: Int,
    val phoneNode: String, val desktopNode: String, @param:androidx.annotation.StringRes private val pathId: Int
) {
    val path get() = tr(pathId)
}
internal data class TailTest(
    @param:androidx.annotation.StringRes private val networkId: Int, val target: String, val connectMillis: Long,
    val details: TailDetails?, val at: LocalTime = LocalTime.now()
) {
    val network get() = tr(networkId)
}

private enum class AddressOrigin(val code: Int, @param:androidx.annotation.StringRes private val labelId: Int) {
    AUTO(0, R.string.automatic_address), IP(1, R.string.manual_ip), DNS(2, R.string.manual_dns);

    val label get() = tr(labelId)
}

private val TailRoute.origin get() = when {
    automatic -> AddressOrigin.AUTO
    host.endsWith(".ts.net") -> AddressOrigin.DNS
    else -> AddressOrigin.IP
}

internal fun requestDetails(input: DataInputStream, output: OutputStream, route: TailRoute): TailDetails? {
    val version = try {
        output.write(byteArrayOf('D'.code.toByte(), route.origin.code.toByte()))
        output.flush()
        input.read()
    } catch (_: SocketException) { return null }
    catch (_: EOFException) { return null }
    catch (_: SSLException) { return null }
    if (version == -1) return null
    if (version != 1) throw IOException("Unsupported diagnostic version")
    fun label(): String {
        val count = input.readUnsignedByte()
        if (count > 63) throw IOException("Long node label")
        val name = ByteArray(count).also(input::readFully).decodeToString()
        if (!name.matches(Regex("[A-Za-z0-9-]*"))) throw IOException("Invalid node label")
        return name
    }
    val source = readTailHint(input)
    val target = readTailHint(input)
    val micros = input.readInt()
    if (micros !in 1..10_000_000) throw IOException("Invalid latency")
    val phone = label()
    val desktop = label()
    val path = when (input.readUnsignedByte()) {
        1 -> R.string.direct
        2 -> R.string.derp_relay
        3 -> R.string.peer_relay
        else -> R.string.unknown
    }
    return TailDetails(source, target, micros, phone, desktop, path)
}

private fun failureMessage(e: Exception, route: TailRoute): Int = when {
    !tailHost(route.host) -> R.string.enter_tail
    e is UnknownHostException -> R.string.check_magicdns
    e.identityFailure() -> R.string.tail_data_identity
    e is SSLException -> R.string.tail_secure_failed
    e is SocketTimeoutException || e is ConnectException || e is NoRouteToHostException -> R.string.check_tail_port
    e is TailConnectionFailure -> e.reason
    else -> R.string.test_failed
}

@Composable
internal fun DeviceDiagnostics(peer: Computer, edit: DeviceDraft, route: TailRoute?, state: BridgeState,
                               accepting: Set<String>, active: SendState?) {
    val channels = state.deviceChannels(peer, accepting, active)
    val online = channels.any { it.status.live }
    val events by Computers.verifiedLAN.collectAsState()
    val colors = MaterialTheme.colorScheme
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        ManageCard {
            PairedDevice(peer, if (online) tr(R.string.online) else tr(R.string.currently_offline), online)
            Surface(shape = MaterialTheme.shapes.medium, color = colors.surfaceContainer) {
                Column(Modifier.padding(horizontal = 14.dp)) {
                    channels.forEachIndexed { index, channel ->
                        if (index > 0) HorizontalDivider(color = colors.outlineVariant)
                        ChannelRow(channel)
                    }
                }
            }
            DeviceFact(tr(R.string.saved_preference), peer.preference)
        }
        if (peer.route?.mode != RouteMode.TAIL) {
            ManageCard { LanObservation(events[peer.pin]) }
        }
        ManageCard { TailAddress(peer, edit, route) }
    }
}

@Composable
private fun ChannelRow(channel: DeviceChannel) {
    val colors = MaterialTheme.colorScheme
    val status = channel.status
    val tint = if (status.live) colors.tertiary else colors.onSurfaceVariant
    FlowRow(Modifier.fillMaxWidth().padding(vertical = 12.dp).semantics(mergeDescendants = true) {},
        horizontalArrangement = Arrangement.SpaceBetween, verticalArrangement = Arrangement.spacedBy(4.dp),
        itemVerticalAlignment = Alignment.CenterVertically) {
        Row(Modifier.padding(end = 8.dp), verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            val icon = if (channel.name == "Tailscale") R.drawable.ic_link else R.drawable.ic_wifi
            Icon(painterResource(icon), null, Modifier.size(20.dp), tint = tint)
            Text(channel.name.historyLabel(), style = MaterialTheme.typography.titleSmall)
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            if (status == ChannelStatus.SENDING || status == ChannelStatus.DUPLEX)
                Icon(painterResource(R.drawable.ic_upload), null, Modifier.size(16.dp), tint = tint)
            if (status == ChannelStatus.RECEIVING || status == ChannelStatus.DUPLEX)
                Icon(painterResource(R.drawable.ic_download), null, Modifier.size(16.dp), tint = tint)
            Text(status.label, style = MaterialTheme.typography.labelLarge, color = tint)
        }
    }
}

@Composable
private fun LanObservation(event: VerifiedLAN?) {
    SectionTitle(tr(R.string.last_lan_address))
    if (event == null) {
        Note(tr(R.string.no_verification))
        return
    }
    SelectionContainer {
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(event.address, style = MaterialTheme.typography.bodyLarge)
            event.previous?.let { Note(tr(R.string.previous_address, it)) }
        }
    }
    Note(listOfNotNull(DisplayDate.EVENT.format(event.at), event.method.historyLabel(),
        event.elapsedMillis?.let { tr(R.string.connect_ms, it) }).joinToString(" · "))
}

@Composable
private fun TailAddress(peer: Computer, edit: DeviceDraft, route: TailRoute?) {
    SectionTitle(tr(R.string.tailscale_name))
    if (!peer.permanent || peer.mobile) {
        Note(if (peer.mobile) tr(R.string.phones_local) else tr(R.string.temporary_local))
        return
    }
    val saved = peer.route
    if (saved != route) {
        if (saved != null && saved.host.isNotBlank() && saved.host != route?.host)
            Note(tr(R.string.saved_address, saved.origin.label, saved.host))
        if (route == null) {
            Note(tr(R.string.unsaved_tail))
            return
        }
        val mobile = if (route.cellular) tr(R.string.mobile_data) else tr(R.string.mobile_disallowed)
        Note(tr(R.string.test_unsaved, route.mode.label, mobile))
    }
    when {
        route == null -> Note(tr(R.string.add_in_connection))
        route.host.isBlank() -> Note(if (route.automatic)
            tr(R.string.waiting_auto)
            else tr(R.string.fill_address_first))
        else -> {
            SelectionContainer { DeviceFact(route.origin.label, route.host) }
            when {
                !route.automatic && edit.verified != route.host -> Note(tr(R.string.manual_verification))
                route.mode == RouteMode.LAN -> Note(tr(R.string.lan_test_only))
                saved == route && !route.receive -> Note(tr(R.string.remote_on_send))
                saved == route && route.mode == RouteMode.AUTO -> Note(tr(R.string.pause_remote_idle))
            }
            RouteTest(edit, route, detailed = true)
        }
    }
}

@Composable
private fun SectionTitle(title: String) {
    Text(title, Modifier.semantics { heading() }, style = MaterialTheme.typography.titleSmall)
}

@Composable
private fun Note(message: String) {
    Text(message, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
}

internal sealed class RouteCheck(val route: TailRoute, val at: LocalTime) {
    class Success(route: TailRoute, val sample: TailTest) : RouteCheck(route, sample.at)
    class Failure(route: TailRoute, @param:androidx.annotation.StringRes private val errorId: Int) : RouteCheck(route, LocalTime.now()) {
        val message get() = tr(errorId)
    }
}

internal suspend fun checkTailRoute(route: TailRoute, probe: suspend () -> TailTest): RouteCheck = try {
    val sample = withContext(Dispatchers.IO) { Diagnostics.track(LogEvent.PROBE) { probe() } }
    RouteCheck.Success(route, sample)
} catch (e: CancellationException) {
    throw e
} catch (e: Exception) {
    RouteCheck.Failure(route, failureMessage(e, route))
}

@Composable
internal fun RouteTest(edit: DeviceDraft, route: TailRoute, detailed: Boolean,
                       autoCheck: Boolean = false, probe: suspend (Context, String, TailRoute) -> TailTest = ::probeTail) {
    val app = LocalContext.current.applicationContext
    val pin = edit.original.pin
    key(pin, route.host, route.mode, route.automatic, route.cellular) {
        var attempt by remember { mutableIntStateOf(0) }
        var running by remember { mutableStateOf(false) }
        LaunchedEffect(attempt, autoCheck && attempt == 0) {
            if (attempt == 0 && !(detailed && route.automatic && route.enabled)) {
                if (!autoCheck || !route.enabled || !tailHost(route.host)) return@LaunchedEffect
                delay(600)
            }
            running = true
            if (!route.automatic) edit.verified = null
            edit.lastTest = null
            try {
                val result = checkTailRoute(route) { probe(app, pin, route) }
                edit.lastTest = result
                if (!route.automatic && result is RouteCheck.Success) edit.verified = route.host
            } finally { running = false }
        }
        Column(Modifier.fillMaxWidth().padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedButton(enabled = !running, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp), onClick = {
                if (!route.automatic) edit.verified = null
                attempt++
            }) { Text(if (running) tr(R.string.testing) else tr(R.string.test_connection)) }
            if (running) LinearProgressIndicator(Modifier.fillMaxWidth())
            edit.lastTest?.takeIf { it.route == route }?.let { check ->
                if (detailed) {
                    HorizontalDivider(Modifier.padding(vertical = 4.dp))
                    SectionTitle(tr(R.string.last_test, check.at.format(DateTimeFormatter.ofPattern("HH:mm:ss", AppText.locale))))
                }
                val colors = MaterialTheme.colorScheme
                Text(if (check is RouteCheck.Failure) check.message else tr(R.string.identity_verified),
                    Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = MaterialTheme.typography.bodyMedium,
                    color = if (check is RouteCheck.Failure) colors.error else colors.onSurface)
                if (detailed && check is RouteCheck.Success) DiagnosticResult(check.sample)
            }
        }
    }
}

@Composable
internal fun DiagnosticLinks(links: List<String>, active: SendState?, state: BridgeState, pin: String) {
    val traffic = state.deviceTraffic(pin, active)
    val lines = buildList {
        traffic.sending?.let { add(tr(R.string.active_send, it.historyLabel())) }
        if (traffic.receiving.isNotEmpty()) add(tr(R.string.active_receive, traffic.receiving.joinToString(tr(R.string.enumeration_separator)) { it.historyLabel() }))
        if (isEmpty()) add(if (links.isEmpty()) tr(R.string.currently_offline) else tr(R.string.connected_via_links,
            links.joinToString(tr(R.string.enumeration_separator)) { it.historyLabel() }))
    }
    Text(lines.joinToString("\n"), style = MaterialTheme.typography.bodyMedium,
        color = if (links.isEmpty()) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.tertiary)
}

@Composable
internal fun DiagnosticResult(test: TailTest) {
    val d = test.details
    SelectionContainer {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            fun node(label: String, name: String) = if (name.isBlank()) label else tr(R.string.named_detail, label, name)
            DeviceFact(node(tr(R.string.computer), d?.desktopNode.orEmpty()), d?.desktopIP ?: test.target)
            if (d != null) {
                DeviceFact(node(tr(R.string.phone_source), d.phoneNode), d.phoneIP)
                DeviceFact(tr(R.string.path), d.path)
                DeviceFact(tr(R.string.round_trip), tr(R.string.milliseconds, "%.1f".format(AppText.locale, d.rttMicros / 1000.0)))
            } else Note(tr(R.string.update_service))
            DeviceFact(tr(R.string.connection_time), tr(R.string.milliseconds, test.connectMillis))
            DeviceFact(tr(R.string.test_network), test.network)
        }
    }
}
