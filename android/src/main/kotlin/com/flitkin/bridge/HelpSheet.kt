package com.flitkin.bridge

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

private enum class HelpTask(@param:androidx.annotation.StringRes val title: Int) {
    OFFLINE(R.string.help_offline_tab), RECEIVING(R.string.help_receive_tab),
    SENDING(R.string.help_send_tab), SHARING(R.string.help_share_tab)
}

@Composable
internal fun HelpSheet(close: () -> Unit) {
    var task by rememberSaveable { mutableStateOf(HelpTask.OFFLINE) }
    BridgeSheet(onDismiss = close) {
        Column(Modifier.fillMaxWidth().fillMaxHeight(0.9f)) {
            Box(Modifier.padding(horizontal = 22.dp)) { TaskSheetHeader(tr(R.string.help), close) }
            Column(Modifier.verticalScroll(rememberScrollState()).padding(bottom = 24.dp)) {
                BridgeTabs(HelpTask.entries, task, { tr(it.title) }, Modifier.padding(horizontal = rowInset, vertical = 8.dp)) {
                    task = it
                }
                when (task) {
                    HelpTask.OFFLINE -> {
                        HelpTopic(tr(R.string.help_missing),
                            tr(R.string.help_missing_network),
                            tr(R.string.help_reconnect),
                            tr(R.string.lan_reconnect_vpn),
                            tr(R.string.help_remote), initiallyOpen = true)
                        HelpTopic(tr(R.string.help_pair),
                            tr(R.string.help_pair_network),
                            tr(R.string.help_pair_code),
                            tr(R.string.help_pair_scan),
                            tr(R.string.help_pair_verify))
                        HelpTopic(tr(R.string.help_trust),
                            tr(R.string.help_temp),
                            tr(R.string.help_trusted),
                            tr(R.string.help_change_trust))
                    }
                    HelpTask.RECEIVING -> {
                        HelpTopic(tr(R.string.help_downloads),
                            tr(R.string.help_downloads_location),
                            tr(R.string.help_history), initiallyOpen = true)
                        HelpTopic(tr(R.string.help_background),
                            tr(R.string.help_background_mode),
                            tr(R.string.help_restore))
                        HelpTopic(tr(R.string.help_tile),
                            tr(R.string.help_tile_add),
                            tr(R.string.help_tile_session))
                    }
                    HelpTask.SENDING -> {
                        HelpTopic(tr(R.string.help_send),
                            tr(R.string.help_send_picker),
                            tr(R.string.help_send_share), initiallyOpen = true)
                        HelpTopic(tr(R.string.help_recipients),
                            tr(R.string.help_recipients_order),
                            tr(R.string.help_recipients_retry))
                        HelpTopic(tr(R.string.help_tray),
                            tr(R.string.help_tray_add),
                            tr(R.string.help_tray_sources),
                            tr(R.string.help_tray_preview),
                            tr(R.string.help_tray_send))
                        HelpTopic(tr(R.string.help_quick),
                            tr(R.string.help_quick_image),
                            tr(R.string.help_quick_paste),
                            tr(R.string.help_quick_entry),
                            tr(R.string.help_quick_more))
                        HelpTopic(tr(R.string.help_clipboard),
                            tr(R.string.help_clipboard_access),
                            tr(R.string.help_clipboard_send),
                            tr(R.string.help_clipboard_txt))
                    }
                    HelpTask.SHARING -> {
                        HelpTopic(tr(R.string.help_access), tr(R.string.help_access_steps), initiallyOpen = true)
                        HelpTopic(tr(R.string.help_folder_download), tr(R.string.help_folder_download_steps))
                        HelpTopic(tr(R.string.help_open),
                            tr(R.string.help_open_picker),
                            tr(R.string.help_player),
                            tr(R.string.help_open_privacy))
                        HelpTopic(tr(R.string.help_view),
                            tr(R.string.help_grid),
                            tr(R.string.help_thumbnails))
                    }
                }
            }
        }
    }
}

@Composable
private fun HelpTopic(title: String, vararg paragraphs: String, initiallyOpen: Boolean = false) {
    var open by rememberSaveable { mutableStateOf(initiallyOpen) }
    val rotation by animateFloatAsState(if (open) 180f else 0f, label = "Help topic")
    val topic = remember { BringIntoViewRequester() }
    val scope = rememberCoroutineScope()
    Column(Modifier.bringIntoViewRequester(topic)) {
        HorizontalDivider(Modifier.padding(horizontal = rowInset))
        Row(Modifier.fillMaxWidth().semantics { stateDescription = if (open) tr(R.string.expanded) else tr(R.string.collapsed) }
            .clickable(role = Role.Button) {
                open = !open
                if (open) scope.launch {
                    withFrameNanos { }
                    topic.bringIntoView()
                }
            }.heightIn(min = 56.dp).padding(horizontal = rowInset, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Text(title, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
                color = if (open) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.onSurface)
            Arrow(rotation)
        }
        if (open) Column(Modifier.padding(horizontal = rowInset).padding(bottom = 18.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp)) {
            paragraphs.forEach { Text(it, style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant) }
        }
    }
}
