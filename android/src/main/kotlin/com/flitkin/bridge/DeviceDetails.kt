package com.flitkin.bridge

import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp

internal fun Computer.expiryLabel() = tr(R.string.expires_at, DisplayDate.EXPIRES.format(expires))

internal val Computer.preference get() = (route?.mode ?: RouteMode.LAN).label

@Composable
internal fun PairedDevice(peer: Computer, subtitle: String, online: Boolean = false) {
    val colors = MaterialTheme.colorScheme
    val dark = LocalAppearance.current.isDark()
    val palette = peer.folderPalette
    Row(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}, verticalAlignment = Alignment.CenterVertically) {
        LeadingBadge(peer.icon, palette.icon(dark), deviceIconSize, container = palette.container(dark))
        Column(Modifier.weight(1f)) {
            Text(peer.name, style = MaterialTheme.typography.titleMedium)
            Text(subtitle, style = MaterialTheme.typography.bodyMedium,
                color = if (online) colors.tertiary else colors.onSurfaceVariant)
        }
    }
}

@Composable
internal fun DeviceFact(label: String, value: String) {
    FlowRow(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {},
        horizontalArrangement = Arrangement.SpaceBetween) {
        Text(label, Modifier.padding(end = 12.dp), style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(value, style = MaterialTheme.typography.bodyMedium)
    }
}

@Composable
internal fun DeviceDetails(peer: Computer, changed: Boolean) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    var copied by remember(peer.pin) { mutableStateOf(false) }
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        val type = if (peer.mobile) tr(R.string.mobile_device) else tr(R.string.computer)
        ManageCard {
            PairedDevice(peer, tr(R.string.fingerprint_suffix, type, peer.pin.takeLast(8)))
            if (changed) Text(tr(R.string.saved_details), style = MaterialTheme.typography.bodySmall,
                color = colors.onSurfaceVariant)
            HorizontalDivider(color = colors.outlineVariant)
            DeviceFact(tr(R.string.trust_type), if (peer.permanent) tr(R.string.trusted_device) else tr(R.string.temporary_device))
            DeviceFact(tr(R.string.validity), if (peer.permanent) tr(R.string.no_expiration) else peer.expiryLabel())
            DeviceFact(tr(R.string.saved_preference), peer.preference)
        }
        ManageCard {
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween,
                itemVerticalAlignment = Alignment.CenterVertically) {
                Text(tr(R.string.certificate_fingerprint), Modifier.semantics { heading() }, style = MaterialTheme.typography.titleSmall)
                TextButton(modifier = Modifier.heightIn(min = 48.dp).semantics {
                    liveRegion = LiveRegionMode.Polite
                }, onClick = {
                    copied = context.copyPrivateText(tr(R.string.certificate_fingerprint), peer.pin)
                }) { Text(if (copied) tr(R.string.copied) else tr(R.string.copy_fingerprint)) }
            }
            Surface(shape = MaterialTheme.shapes.medium, color = colors.surfaceContainer) {
                FingerprintValue(peer.pin)
            }
        }
    }
}

@Composable
internal fun FingerprintValue(pin: String) {
    FlowRow(Modifier.fillMaxWidth().padding(16.dp).clearAndSetSemantics { text = AnnotatedString(pin) },
        maxItemsInEachRow = 2, horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.CenterHorizontally)) {
        pin.chunked(8).forEach { pair ->
            Text(pair.chunked(4).joinToString(" "), fontFamily = FontFamily.Monospace,
                style = MaterialTheme.typography.bodyLarge)
        }
    }
}
