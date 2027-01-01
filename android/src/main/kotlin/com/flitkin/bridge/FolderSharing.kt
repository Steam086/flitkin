package com.flitkin.bridge

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.*

internal enum class FolderTool(@param:androidx.annotation.StringRes private val titleId: Int) {
    Add(R.string.add_shared_folder), Mode(R.string.availability), Log(R.string.access_history), Manage(R.string.manage_sharing);

    val title get() = tr(titleId)
}

internal data class FolderAction(val pin: String, val tool: FolderTool, val grant: FolderGrant? = null)

internal fun FolderGrant.summary(): String {
    val untilLabel = if (until == 0L) tr(R.string.no_expiration) else tr(R.string.expires_at, DisplayDate.EXPIRES.format(until))
    return tr(R.string.title_and_subtitle, tr(if (tail) R.string.allow_tail else R.string.lan_only), untilLabel)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun FolderSharing(peer: Computer, enabled: Boolean, action: FolderAction,
                           onChanged: () -> Unit, close: () -> Unit, local: LocalFolders? = null, nameTag: String? = null) {
    val app = LocalContext.current.applicationContext
    val scope = rememberCoroutineScope()
    val pin = peer.pin
    check(action.pin == pin)
    var tree by remember { mutableStateOf<Uri?>(null) }
    var alias by remember { mutableStateOf("") }
    var overlapsLocal by remember { mutableStateOf(false) }
    val original = action.grant
    var settings by remember(original) {
        mutableStateOf(if (original == null) ShareSettings() else ShareSettings(original.access, original.tail, null))
    }
    val access = settings.access
    val remote = settings.remote
    var error by remember { mutableStateOf<UiMessage?>(null) }
    var busy by remember { mutableStateOf(false) }
    var log by remember(action) { mutableStateOf<List<FolderEvent>?>(null) }
    var modes by remember(action) { mutableStateOf<LocalFolders?>(null) }
    var hasWrite by remember(original) { mutableStateOf<Boolean?>(null) }
    fun load(clear: Boolean = false) {
        if (busy) return
        busy = true
        error = null
        scope.launch {
            try {
                when (action.tool) {
                    FolderTool.Log -> log = withContext(Dispatchers.IO) { FolderShares.activity(app, pin, clear) }
                    FolderTool.Mode -> modes = withContext(Dispatchers.IO) {
                        LocalFolders(FolderShares.grants(app, pin), FolderShares.mode(app, pin), FolderShares.minutesLeft(pin))
                    }
                    else -> Unit
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                error = msg(R.string.share_settings_read_failed)
            } finally { busy = false }
        }
    }
    fun change(action: () -> Unit) {
        if (busy) return
        busy = true
        error = null
        scope.launch {
            try {
                withContext(Dispatchers.IO) { action() }
                onChanged()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.error(LogEvent.SHARE_WRITE, e)
                error = when (e) {
                    is FolderError -> e.detail
                    is SecurityException -> msg(R.string.share_permission_lost)
                    else -> msg(if (original != null) R.string.share_update_failed else R.string.share_save_failed)
                }
            } finally { busy = false }
        }
    }
    var picking by remember { mutableStateOf(action.tool == FolderTool.Add) }
    if (picking) ProtectActivity()
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        picking = false
        if (original != null) {
            when {
                uri == null -> Unit
                uri != original.tree -> error = msg(R.string.select_original)
                else -> change { FolderShares.update(app, peer, original, access, remote, selected = uri, minutes = settings.minutes) }
            }
        } else if (uri == null) close() else scope.launch {
            error = null
            busy = true
            try {
                alias = withContext(Dispatchers.IO) { validateTree(app.contentResolver, uri) }
                overlapsLocal = withContext(Dispatchers.IO) { PrivateFolders.trees(app).any { uri.overlapsTree(it) } }
                tree = uri
                settings = ShareSettings()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.FILE_PICKER, e)
                error = msg(if (e is SecurityException) R.string.share_permission_lost else R.string.select_local)
            } finally { busy = false }
        }
    }
    LaunchedEffect(action) {
        if (picking) runCatching { picker.launch(null) }.onFailure {
            Diagnostics.warn(LogEvent.FILE_PICKER, it)
            picking = false
            error = msg(R.string.folder_picker_failed)
        }
        if (action.tool == FolderTool.Log || action.tool == FolderTool.Mode) load()
    }
    val checkWrite = original != null && access.writable && !original.access.writable
    LaunchedEffect(original, checkWrite) {
        if (checkWrite && hasWrite == null) {
            hasWrite = try {
                withContext(Dispatchers.IO) { FolderShares.hasWritePermission(app, original.tree) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: RuntimeException) {
                Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                false
            }
        }
    }
    BridgeSheet(onDismiss = close, canDismiss = { !busy }, gesturesEnabled = !busy) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 22.dp)
            .padding(bottom = 18.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            TaskSheetHeader(action.tool.title, { if (!busy) close() })
            ShareRecipient(peer, nameTag)
            if (busy) LinearProgressIndicator(Modifier.fillMaxWidth())
            error?.let { Text(it.render(), color = MaterialTheme.colorScheme.error) }
            val draft = tree
            val events = log
            if (draft != null || original != null) {
                val canTail = !peer.mobile && peer.route?.run { enabled && receive } == true
                val validRoute = if (remote) canTail else peer.lanAllowed
                val changed = original != null && (access != original.access || remote != original.tail || settings.minutes != null)
                if (original != null) {
                    HeaderRow(Modifier.fillMaxWidth(), leading = {
                        Column(Modifier.padding(end = 8.dp)) {
                            Text(original.name, style = MaterialTheme.typography.titleMedium)
                            if (local != null) Text(local.effective(original), style = MaterialTheme.typography.labelLarge)
                            Text(original.summary(), style = MaterialTheme.typography.bodySmall)
                        }
                    }) {
                        OutlinedButton({ change { FolderShares.update(app, peer, original, frozen = !original.frozen) } },
                            enabled = !busy && !changed && (!original.frozen || validRoute)) {
                            Text(if (original.frozen) tr(R.string.unfreeze_share) else tr(R.string.freeze_share))
                        }
                    }
                }
                val source = original?.tree ?: checkNotNull(draft)
                val path = if (safeTree(source)) Destination.storageLabel(source) else tr(R.string.directory_unavailable)
                if (draft != null) {
                    OutlinedTextField(alias, { alias = it }, modifier = Modifier.fillMaxWidth(),
                        label = { Text(tr(R.string.share_name)) }, singleLine = true, enabled = !busy,
                        shape = MaterialTheme.shapes.large,
                        leadingIcon = { Icon(painterResource(R.drawable.ic_folder), null, tint = folderColor) },
                        supportingText = { Text(path) })
                } else Text(path, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (overlapsLocal) Text(tr(R.string.share_local_overlap), color = MaterialTheme.colorScheme.error)
                SharePermissions(peer, original?.name ?: alias.ifBlank { path }, settings, original != null, canTail, busy) { settings = it }
                if (!peer.lanAllowed && !remote) Text(tr(R.string.change_remote_access))
                if (draft != null) {
                    Button(onClick = { change { FolderShares.add(app, peer, draft, alias, remote, checkNotNull(settings.minutes), access) } },
                        modifier = Modifier.fillMaxWidth().heightIn(min = 50.dp),
                        enabled = !busy && alias.isNotBlank() && validRoute) {
                        Text(tr(R.string.confirm_share))
                    }
                } else if (original != null) {
                    val needsWrite = checkWrite && hasWrite == false
                    if (needsWrite) Text(tr(R.string.grant_write_again))
                    Text(when {
                        original.access == FolderAccess.DROP && access != FolderAccess.DROP ->
                            tr(R.string.reveal_uploads)
                        original.frozen -> tr(R.string.remains_frozen)
                        changed -> tr(R.string.interrupt_on_save)
                        else -> tr(R.string.freeze_description)
                    }, style = MaterialTheme.typography.bodySmall)
                    FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                        TextButton({ change { FolderShares.remove(app, pin, original.id) } }, enabled = !busy,
                            colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.error)) {
                            Text(tr(R.string.revoke_share))
                        }
                        TextButton(close, enabled = !busy) { Text(tr(R.string.cancel)) }
                        Button({
                            if (needsWrite) {
                                picking = true
                                runCatching { picker.launch(original.tree) }.onFailure {
                                    Diagnostics.warn(LogEvent.FILE_PICKER, it)
                                    picking = false
                                    error = msg(R.string.folder_picker_failed)
                                }
                            } else change { FolderShares.update(app, peer, original, access, remote, minutes = settings.minutes) }
                        }, enabled = !busy && changed && validRoute && (!checkWrite || hasWrite != null)) { Text(tr(R.string.save_changes)) }
                    }
                }
                return@Column
            }
            if (events != null) {
                Text(tr(R.string.history_limit))
                FlowRow(Modifier.fillMaxWidth()) {
                    TextButton(close, enabled = !busy) { Text(tr(R.string.back_shared)) }
                    TextButton({ load() }, enabled = !busy) { Text(tr(R.string.refresh)) }
                    TextButton({ load(clear = true) }, enabled = !busy && events.isNotEmpty()) { Text(tr(R.string.clear_history)) }
                }
                if (events.isEmpty()) Text(tr(R.string.no_access_history))
                val groups = remember(events) {
                    buildList<MutableList<FolderEvent>> {
                        for (event in events) {
                            val previous = lastOrNull()?.first()
                            if (previous != null && event.name == previous.name && event.action == previous.action &&
                                event.denied == previous.denied) last().add(event)
                            else add(mutableListOf(event))
                        }
                    }
                }
                for (group in groups) key(group) { AccessGroup(group) }
                return@Column
            }
            val choices = modes
            when {
                choices != null -> FolderModes(choices, enabled, busy, close) { mode, temporary ->
                    change { FolderShares.setMode(app, pin, mode, temporary) }
                }
                !busy && (action.tool == FolderTool.Log || action.tool == FolderTool.Mode) ->
                    TextButton({ load() }) { Text(tr(R.string.retry)) }
                !busy && !picking -> TextButton(close) { Text(tr(R.string.back_shared)) }
            }
        }
    }
}

@Composable
private fun AccessGroup(group: List<FolderEvent>) {
    val first = group.first()
    var expanded by remember { mutableStateOf(false) }
    val status = tr(if (first.denied) R.string.access_refused else R.string.access_allowed)
    val colors = MaterialTheme.colorScheme
    HorizontalDivider()
    Text(tr(R.string.detail_pair, first.action.historyLabel(), first.name.ifEmpty { tr(R.string.unavailable_share) }))
    for (event in if (expanded) group else group.take(1)) {
        val detail = tr(R.string.detail_pair, DisplayDate.EVENT.format(event.time), event.route.historyLabel())
        Text(tr(R.string.detail_pair, detail, status), style = MaterialTheme.typography.bodySmall,
            color = if (first.denied) colors.error else colors.onSurfaceVariant)
    }
    if (group.size > 1) TextButton({ expanded = !expanded }) {
        Text(tr(R.string.detail_pair, tr(R.string.repeated_access, group.size),
            tr(if (expanded) R.string.collapse else R.string.expand)))
    }
}

@Composable
private fun FolderModes(local: LocalFolders, enabled: Boolean, busy: Boolean, close: () -> Unit,
                        save: (FolderMode, Boolean) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val temporaryBlock = when {
        !enabled -> R.string.enable_home
        local.grants.isEmpty() -> R.string.share_folder_first
        local.grants.all { it.frozen } -> R.string.resume_folder_first
        else -> null
    }
    val current = if (local.minutes > 0) null else local.mode
    var choice by remember(local) { mutableStateOf(current) }
    Text(tr(R.string.availability_scope), style = MaterialTheme.typography.bodyMedium.copy(lineBreak = LineBreak.Heading),
        color = colors.onSurfaceVariant)
    Column(Modifier.selectableGroup().clip(RoundedCornerShape(18.dp))) {
        for (mode in FolderMode.entries + null) {
            val selected = choice == mode
            val allowed = !busy && (mode != null || temporaryBlock == null)
            val detail = when (mode) {
                FolderMode.FOREGROUND -> R.string.foreground_description
                FolderMode.RUNNING -> R.string.running_description
                FolderMode.PAUSED -> R.string.paused_description
                null -> temporaryBlock ?: R.string.temporary_description
            }
            Row(Modifier.fillMaxWidth().background(if (selected) colors.primaryContainer else colors.surfaceContainer)
                .selectable(selected, enabled = allowed, role = Role.RadioButton) { choice = mode }
                .heightIn(min = 56.dp).padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                RadioButton(selected, onClick = null, enabled = allowed,
                    colors = RadioButtonDefaults.colors(selectedColor = colors.tertiary))
                Column(Modifier.weight(1f)) {
                    Text(mode?.label ?: tr(R.string.open_ten), style = MaterialTheme.typography.titleSmall,
                        color = if (allowed) colors.onSurface else colors.onSurfaceVariant)
                    Text(tr(detail), style = MaterialTheme.typography.bodySmall.copy(lineBreak = LineBreak.Heading),
                        color = colors.onSurfaceVariant)
                }
            }
        }
    }
    FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
        TextButton(close, enabled = !busy) { Text(tr(R.string.cancel)) }
        val canConfirm = if (choice == null) temporaryBlock == null else choice != current
        Button({ save(choice ?: FolderMode.PAUSED, choice == null) }, enabled = !busy && canConfirm) {
            Text(if (choice == null && current == null) tr(R.string.reopen_ten) else tr(R.string.confirm))
        }
    }
}
