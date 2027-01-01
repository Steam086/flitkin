package com.flitkin.bridge

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

internal data class FileSearchScope(val local: Boolean = true, val history: Boolean = true,
                                    val pins: Set<String> = emptySet()) {
    val count get() = pins.size + (if (local) 1 else 0) + (if (history) 1 else 0)
}

internal val PeerStatus.searchable get() = online || canSend
internal val PeerStatus.searchName get() = nameTag?.let { "${peer.name} $it" } ?: peer.name

@Composable
internal fun FileScopeButton(scope: FileSearchScope, trusted: List<PeerStatus>, state: BridgeState,
                             enable: () -> Unit, change: (FileSearchScope) -> Unit) {
    val focus = LocalFocusManager.current
    var choosing by remember { mutableStateOf(false) }
    val available = trusted.filter { state.enabled && it.searchable }.map { it.peer.pin }.toSet()
    val label = when {
        scope.count == 0 -> tr(R.string.search_scope)
        scope.pins.isEmpty() && scope.local && scope.history -> tr(R.string.search_default_scope)
        scope.local && scope.history && scope.pins == available -> tr(R.string.search_all_locations)
        scope.count > 1 -> qty(R.plurals.search_locations, scope.count)
        scope.local -> tr(R.string.local_folders)
        scope.history -> tr(R.string.transfer_history)
        else -> trusted.first { it.peer.pin in scope.pins }.searchName
    }
    FilledTonalButton({ focus.clearFocus(); choosing = true }, Modifier.padding(horizontal = rowInset),
        colors = ButtonDefaults.filledTonalButtonColors(containerColor = folderContainerColor, contentColor = folderColor)) {
        Text(label, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
        Icon(painterResource(R.drawable.chevron), tr(R.string.search_scope), Modifier.padding(start = 8.dp).size(16.dp))
    }
    if (!choosing) return
    var draft by remember { mutableStateOf(scope) }
    val pins = draft.pins.intersect(trusted.map { it.peer.pin }.toSet())
    if (pins != draft.pins) SideEffect { draft = draft.copy(pins = pins) }
    BridgeSheet(onDismiss = { choosing = false }) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 22.dp)) {
            TaskSheetHeader(tr(R.string.search_scope), { choosing = false })
            LazyColumn(Modifier.weight(1f, fill = false)) {
                item {
                    if (trusted.isNotEmpty()) Text(tr(R.string.search_device_notice), Modifier.padding(vertical = 10.dp),
                        style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    val all = draft.local && draft.history && pins.containsAll(available)
                    SourceChoice(tr(R.string.search_all_locations), all) {
                        draft = if (it) FileSearchScope(pins = pins + available) else FileSearchScope(false, false)
                    }
                    HorizontalDivider()
                    SourceChoice(tr(R.string.local_folders), draft.local) { draft = draft.copy(local = it) }
                    SourceChoice(tr(R.string.transfer_history), draft.history) { draft = draft.copy(history = it) }
                }
                if (trusted.isNotEmpty()) {
                    item {
                        HorizontalDivider()
                        if (!state.enabled) TextButton({ choosing = false; enable() }, enabled = !state.busy) {
                            Text(tr(R.string.enable_bridge))
                        }
                    }
                    items(trusted, key = { it.peer.pin }) { device ->
                        val pin = device.peer.pin
                        val online = pin in available
                        SourceChoice(device.searchName, pin in pins, online || pin in pins,
                            if (online) device.statusLabel else tr(R.string.offline)) {
                            draft = draft.copy(pins = if (it) pins + pin else pins - pin)
                        }
                    }
                }
            }
            Button({ change(draft.copy(pins = pins)); choosing = false },
                Modifier.fillMaxWidth().padding(vertical = 12.dp), enabled = draft.local || draft.history || pins.isNotEmpty()) {
                Text(tr(R.string.done))
            }
        }
    }
}

@Composable
private fun SourceChoice(label: String, checked: Boolean, enabled: Boolean = true, status: String? = null,
                         change: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp)
        .toggleable(checked, enabled = enabled, role = Role.Checkbox, onValueChange = change).padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Checkbox(checked, onCheckedChange = null, enabled = enabled)
        Column(Modifier.weight(1f).padding(start = 12.dp)) {
            Text(label, style = MaterialTheme.typography.bodyLarge)
            if (status != null) Text(status, style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}
