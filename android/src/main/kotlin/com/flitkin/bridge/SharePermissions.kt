package com.flitkin.bridge

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.unit.dp

internal data class ShareSettings(val access: FolderAccess = FolderAccess.READ, val remote: Boolean = false, val minutes: Int? = 60)

@Composable
internal fun ShareRecipient(peer: Computer, nameTag: String?) {
    var expanded by remember(peer.pin) { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    Surface(shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
        Column {
            Row(Modifier.fillMaxWidth().semantics {
                stateDescription = tr(if (expanded) R.string.expanded else R.string.collapsed)
            }.clickable(role = Role.Button, onClickLabel = tr(R.string.certificate_fingerprint)) { expanded = !expanded }
                .heightIn(min = 64.dp).padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                if (showRowIcons) Icon(painterResource(peer.icon), null, tint = colors.onSurfaceVariant)
                Column(Modifier.weight(1f)) {
                    Text(peer.name, style = MaterialTheme.typography.titleMedium.copy(lineBreak = LineBreak.Heading))
                    Text(tr(R.string.share_fingerprint, peer.pin.takeLast(maxOf(8, nameTag?.removePrefix("#")?.length ?: 0))),
                        style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
                Icon(painterResource(R.drawable.chevron), null, Modifier.size(18.dp).rotate(if (expanded) 180f else 0f))
            }
            if (expanded) {
                HorizontalDivider(Modifier.padding(horizontal = 14.dp))
                Text(tr(R.string.certificate_fingerprint), Modifier.padding(start = 14.dp, top = 12.dp),
                    style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                FingerprintValue(peer.pin)
            }
        }
    }
}

@Composable
internal fun SharePermissions(peer: Computer, folder: String, settings: ShareSettings, editing: Boolean, canTail: Boolean,
                              busy: Boolean, update: (ShareSettings) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val remote = settings.remote
    Surface(shape = RoundedCornerShape(18.dp), color = colors.surfaceContainerHigh) {
        Column {
            ShareChoice(tr(R.string.access_permissions), settings.access, FolderAccess.entries, { it.label },
                enabled = !busy, target = tr(R.string.detail_pair, peer.name, folder), detail = { tr(when (it) {
                    FolderAccess.READ -> R.string.read_description
                    FolderAccess.ADD -> R.string.add_description
                    FolderAccess.DROP -> R.string.drop_description
                }) }) { update(settings.copy(access = it)) }
            HorizontalDivider(Modifier.padding(horizontal = 14.dp), color = colors.outlineVariant)
            val options = if (editing) listOf(null, 0, 10, 60, 1440) else listOf(0, 10, 60, 1440)
            ShareChoice(tr(R.string.share_duration), settings.minutes, options, { minutes ->
                tr(when (minutes) {
                    null -> R.string.keep_expiration
                    0 -> R.string.permanent
                    10 -> R.string.minutes_ten
                    60 -> R.string.hour_one
                    else -> R.string.hours_day
                })
            }, enabled = !busy) { update(settings.copy(minutes = it)) }
            HorizontalDivider(Modifier.padding(horizontal = 14.dp), color = colors.outlineVariant)
            if (peer.mobile) {
                Text(tr(R.string.mobile_lan_only), Modifier.padding(14.dp), style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant)
            } else {
                val enabled = !busy && (if (remote) peer.lanAllowed else canTail)
                Column(Modifier.fillMaxWidth().toggleable(remote, enabled = enabled, role = Role.Switch) {
                    update(settings.copy(remote = it))
                }.padding(horizontal = 14.dp, vertical = 8.dp)) {
                    Row(Modifier.heightIn(min = 40.dp), verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        Text(tr(R.string.allow_tail_access), Modifier.weight(1f), style = MaterialTheme.typography.titleSmall)
                        BridgeSwitch(remote, enabled = enabled)
                    }
                    if (!canTail) Text(tr(R.string.enable_remote_first), Modifier.padding(bottom = 6.dp),
                        style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
            }
        }
    }
}

@Composable
private fun <T> ShareChoice(title: String, value: T, options: List<T>, label: (T) -> String, enabled: Boolean,
                            target: String? = null, detail: ((T) -> String)? = null, change: (T) -> Unit) {
    val colors = MaterialTheme.colorScheme
    var open by remember(enabled) { mutableStateOf(false) }
    Column {
        Column(Modifier.fillMaxWidth().semantics {
            stateDescription = tr(if (open) R.string.expanded else R.string.collapsed)
        }.clickable(role = Role.Button, enabled = enabled) { open = !open }
            .heightIn(min = 52.dp).padding(horizontal = 14.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.Center) {
            HeaderRow(Modifier.fillMaxWidth(), leading = {
                Text(title, Modifier.padding(end = 12.dp), style = MaterialTheme.typography.titleSmall)
            }) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (!open) Text(label(value), Modifier.weight(1f, fill = false), style = MaterialTheme.typography.labelLarge, color = folderColor)
                    Icon(painterResource(R.drawable.chevron), null, Modifier.size(16.dp).rotate(if (open) 180f else 0f), tint = folderColor)
                }
            }
            if (!open && detail != null) Text(detail(value), Modifier.padding(top = 6.dp), style = MaterialTheme.typography.bodySmall,
                color = colors.onSurfaceVariant)
        }
        if (open) Column(Modifier.selectableGroup()) {
            target?.let {
                Text(it, Modifier.padding(horizontal = 14.dp), style = MaterialTheme.typography.labelLarge)
            }
            for (option in options) {
                val chosen = value == option
                Row(Modifier.fillMaxWidth().selectable(chosen, enabled, role = Role.RadioButton) {
                    open = false
                    change(option)
                }.heightIn(min = 48.dp).padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    RadioButton(chosen, onClick = null, enabled = enabled)
                    Column(Modifier.weight(1f)) {
                        Text(label(option), style = MaterialTheme.typography.titleSmall)
                        if (detail != null) Text(detail(option), style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant)
                    }
                }
            }
        }
    }
}
