package com.flitkin.bridge

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException

@Composable
internal fun DeviceConnection(edit: DeviceDraft, route: TailRoute?, hint: String?) {
    val colors = MaterialTheme.colorScheme
    if (route == null) {
        ManageCard {
            Text(tr(R.string.discover_lan_only), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
            Text(tr(R.string.waiting_address), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            OutlinedButton(
                onClick = {
                    edit.matched = null
                    edit.verified = null
                    edit.lastTest = null
                    edit.route = TailRoute("", automatic = true)
                },
                modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)
            ) {
                Text(if (hint == null) tr(R.string.add_tailscale) else tr(R.string.add_discovered_tail))
            }
        }
        return
    }
    ManageCard {
        Column(Modifier.selectableGroup()) {
            RouteMode.entries.forEach { mode ->
                val enabled = mode != RouteMode.TAIL || !route.automatic || route.host.isNotEmpty()
                Row(Modifier.fillMaxWidth().selectable(route.mode == mode, enabled, Role.RadioButton) {
                    edit.route = route.copy(mode = mode)
                }.heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
                    RadioButton(selected = route.mode == mode, onClick = null, enabled = enabled)
                    Text(mode.label, Modifier.padding(start = 12.dp), style = MaterialTheme.typography.bodyLarge)
                }
            }
        }
        if (route.mode == RouteMode.TAIL) Text(tr(R.string.tailscale_only_warning),
            style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
    }
    if (route.mode != RouteMode.LAN) {
        ManageCard {
            DeviceSwitch(tr(R.string.receive_remotely), route.receive) { edit.route = route.copy(receive = it) }
            Text(
                if (!route.receive) tr(R.string.remote_on_send)
                else if (route.mode == RouteMode.AUTO) tr(R.string.pause_remote) else tr(R.string.maintain_remote),
                style = MaterialTheme.typography.bodySmall,
                color = colors.onSurfaceVariant
            )
            Text(tr(R.string.tail_separate_permissions), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            HorizontalDivider(color = colors.outlineVariant)
            DeviceSwitch(tr(R.string.mobile_data), route.cellular) { edit.route = route.copy(cellular = it) }
        }
    }
    ManageCard {
        Text(tr(R.string.tailscale_name), style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
        DeviceSwitch(tr(R.string.automatic_tail), route.automatic) { automatic ->
            edit.matched = null
            edit.route = route.copy(automatic = automatic,
                mode = if (automatic && hint == null && route.mode == RouteMode.TAIL) RouteMode.AUTO else route.mode,
                host = if (automatic) hint.orEmpty() else edit.original.route?.storedHost.orEmpty())
        }
        if (route.automatic) {
            if (route.host.isEmpty() && route.mode != RouteMode.LAN) MatchTail(edit, route)
            else Text(when {
                route.host.isEmpty() -> tr(R.string.waiting_tail)
                hint != null -> tr(R.string.received_address, route.host)
                else -> tr(R.string.tail_candidate, route.host)
            }, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        } else {
            OutlinedTextField(route.host, { edit.route = route.copy(host = it.trim().lowercase().take(254)) },
                Modifier.fillMaxWidth(), singleLine = true, shape = RoundedCornerShape(14.dp),
                label = { Text(tr(R.string.tail_address)) },
                supportingText = { Text(if (route.host.isNotBlank() && route.host == edit.verified) tr(R.string.address_verified) else tr(R.string.verify_before_saving)) })
        }
        TailScanButton(edit.original.pin, edit::scanned)
        if (route.host.isNotBlank()) {
            if (route.mode == RouteMode.LAN) Text(tr(R.string.lan_test_only), style = MaterialTheme.typography.bodySmall)
            RouteTest(edit, route, detailed = false, autoCheck = !edit.routeVerified(route))
            if (edit.changed && edit.canSave(hint) && edit.lastTest is RouteCheck.Success)
                Text(tr(R.string.tail_save_back), style = MaterialTheme.typography.bodyMedium)
        }
        TextButton(onClick = { edit.route = null }, modifier = Modifier.align(Alignment.End)) {
            Text(tr(R.string.remove_tailscale), color = colors.error)
        }
    }
}

@Composable
private fun MatchTail(edit: DeviceDraft, route: TailRoute) {
    val app = LocalContext.current.applicationContext
    var retry by remember { mutableIntStateOf(0) }
    var issue by remember { mutableStateOf<Int?>(null) }
    LaunchedEffect(route.cellular, retry) {
        issue = null
        try {
            edit.matched = matchTailHost(app, edit.original, route)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            issue = (e as? TailConnectionFailure)?.reason ?: R.string.tail_no_match
        }
    }
    Text(tr(issue ?: R.string.tail_matching), style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant)
    if (issue != null) TextButton(onClick = { retry++ }) { Text(tr(R.string.retry)) }
}
