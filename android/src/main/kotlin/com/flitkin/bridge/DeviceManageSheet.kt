package com.flitkin.bridge

import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.compose.animation.*
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private enum class DevicePage(@param:androidx.annotation.StringRes private val titleId: Int) {
    Home(R.string.manage_device), Trust(R.string.trust_type),
    Connection(R.string.connection), Details(R.string.device_details),
    Clipboard(R.string.clip_sync), Diagnostics(R.string.connection_diagnostics),
    Folders(R.string.shared_folders);

    val title get() = tr(titleId)
}

internal enum class DeviceManageStart { Overview, Rename, Trust, Connection }

private enum class ConfirmEdit { Remove, Discard }

private val manageMotion = spring<IntSize>(dampingRatio = 1f, stiffness = 460f)

internal class DeviceDraft(val original: Computer) {
    var name by mutableStateOf(original.name)
    var deviceIcon by mutableStateOf(original.deviceIcon)
    var permanent by mutableStateOf(original.permanent)
    var route by mutableStateOf(original.route)
    var clipSync by mutableIntStateOf(original.clipSync)
    var folderPalette by mutableStateOf(original.folderPalette)
    var matched by mutableStateOf<String?>(null)
    var verified by mutableStateOf(original.route?.takeUnless { it.automatic }?.host)
    var lastTest by mutableStateOf<RouteCheck?>(null)
    val desktop get() = permanent && original.permanent && !original.mobile
    val changed get() = name.trim() != original.name || deviceIcon != original.deviceIcon ||
        permanent != original.permanent || permanent && clipSync != original.clipSync ||
        route?.resolve(null) != original.route?.resolve(null) ||
        folderPalette != original.folderPalette || matched != null && route?.automatic == true

    fun scanned(qr: TailQr) {
        require(desktop && qr.pin == original.pin)
        verified = null
        matched = null
        lastTest = null
        route = (route ?: TailRoute("")).copy(host = qr.host, automatic = false)
    }

    fun resolved(hint: String?) = route?.takeIf { desktop }?.resolve(hint ?: matched)
    fun canSave(hint: String?) = name.isNotBlank() && resolved(hint)?.let(::routeVerified) != false

    fun routeVerified(target: TailRoute): Boolean {
        if (!target.automatic) return target.host.isNotBlank() && target.host == verified
        if (original.route?.automatic == true && matched == null)
            return target.mode != RouteMode.TAIL || target.host.isNotEmpty()
        val tested = (lastTest as? RouteCheck.Success)?.route ?: return false
        return tested.automatic && tested.host.isNotEmpty() && tested.host == target.host && tested.cellular == target.cellular
    }
}

@Composable
internal fun DeviceManageSheet(
    device: PeerStatus, current: Computer?, state: BridgeState, accepting: Set<String>, active: SendState?,
    onDismiss: () -> Unit, onSaved: (Boolean) -> Unit, onFolders: (Computer) -> Unit,
    start: DeviceManageStart = DeviceManageStart.Overview, tailQr: TailQr? = null
) {
    val computer = device.peer
    val app = LocalContext.current.applicationContext
    val scope = rememberCoroutineScope()
    val edit = remember(computer, tailQr) { DeviceDraft(computer).apply { tailQr?.let(::scanned) } }
    var page by remember(computer, start) {
        mutableStateOf(when {
            tailQr != null || start == DeviceManageStart.Connection -> DevicePage.Connection
            start == DeviceManageStart.Trust -> DevicePage.Trust
            else -> DevicePage.Home
        })
    }
    var confirm by remember { mutableStateOf<ConfirmEdit?>(null) }
    var busy by remember { mutableStateOf(false) }
    var failed by remember { mutableStateOf(false) }
    LaunchedEffect(current, busy) { if (current == null && !busy) onDismiss() }
    val hint = current?.tailHint
    val route = edit.resolved(hint)
    val colors = MaterialTheme.colorScheme
    fun leave(): Boolean {
        when {
            busy -> return false
            page != DevicePage.Home -> page = DevicePage.Home
            edit.changed -> confirm = ConfirmEdit.Discard
            else -> return true
        }
        return false
    }
    fun save(remove: Boolean) {
        if (busy || current == null || current.permanent != computer.permanent || (!remove && !edit.canSave(hint))) return
        busy = true
        failed = false
        confirm = null
        val name = edit.name.trim()
        val deviceIcon = edit.deviceIcon
        val permanent = edit.permanent
        val clipSync = edit.clipSync
        val folderPalette = edit.folderPalette
        val matched = edit.matched?.takeIf { route?.automatic == true && hint == null && it == route.host }
        scope.launch {
            runCatching {
                withContext(Dispatchers.IO) {
                    if (remove) Computers.remove(app, computer.pin)
                    else Computers.configure(app, computer.pin, name, route, permanent, folderPalette, deviceIcon,
                        clipSync, expected = current, verifiedHint = matched)
                }
            }.onSuccess { onSaved(remove) }.onFailure {
                Diagnostics.warn(if (remove) LogEvent.REVOKE else LogEvent.DEVICES, it)
                busy = false
                failed = true
            }
        }
    }
    // Full-screen Dialog avoids ModalBottomSheet's predictive-back shrink freeze and drag bounce.
    Dialog(
        onDismissRequest = { if (leave()) onDismiss() },
        properties = DialogProperties(
            dismissOnClickOutside = false,
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false
        )
    ) {
        FullScreenBars()
        Surface(Modifier.fillMaxSize(), color = colors.background, contentColor = colors.onBackground) {
            Box(Modifier.fillMaxSize().safeDrawingPadding(), contentAlignment = Alignment.TopCenter) {
                Column(Modifier.widthIn(max = pageWidth).fillMaxSize()) {
                    ManageHeader(
                        title = page.title,
                        backLabel = if (page == DevicePage.Home) tr(R.string.back) else tr(R.string.back_manage),
                        enabled = !busy,
                        onBack = { if (leave()) onDismiss() }
                    )
                    if (busy) {
                        LinearProgressIndicator(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp))
                    } else {
                        key(page) {
                            val screen = page
                            Column(
                                Modifier.weight(1f).fillMaxWidth()
                                    .verticalScroll(rememberScrollState(), overscrollEffect = null)
                                    .padding(horizontal = 12.dp)
                                    .padding(top = 4.dp, bottom = 24.dp),
                                verticalArrangement = Arrangement.spacedBy(if (screen == DevicePage.Home) 0.dp else 12.dp)
                            ) {
                                when (screen) {
                                    DevicePage.Home -> DeviceOverview(device, edit, route, state, accepting, active,
                                        startRenaming = start == DeviceManageStart.Rename,
                                        open = {
                                            if (it != DevicePage.Folders) page = it
                                            else if (current?.permanent == true && !edit.changed) onFolders(current)
                                        }, remove = { confirm = ConfirmEdit.Remove })
                                    DevicePage.Trust -> ManageCard {
                                        TrustChoice(edit.permanent) {
                                            edit.permanent = it
                                            page = DevicePage.Home
                                        }
                                    }
                                    DevicePage.Connection -> DeviceConnection(edit, route, hint)
                                    DevicePage.Details -> DeviceDetails(current ?: computer, edit.changed)
                                    DevicePage.Diagnostics -> DeviceDiagnostics(current ?: computer, edit, route,
                                        state, accepting, active)
                                    DevicePage.Clipboard -> ClipPermissions(edit)
                                    DevicePage.Folders -> Unit
                                }
                            }
                        }
                        if (failed) Text(tr(R.string.save_device_failed),
                            Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                            color = colors.error, style = MaterialTheme.typography.bodySmall)
                        AnimatedVisibility(
                            visible = page == DevicePage.Home && edit.changed,
                            enter = expandVertically(manageMotion, expandFrom = Alignment.Bottom) + fadeIn(tween(150)),
                            exit = shrinkVertically(manageMotion, shrinkTowards = Alignment.Bottom) + fadeOut(tween(110))
                        ) {
                            Surface(Modifier.fillMaxWidth(), color = colors.surface) {
                                Column {
                                    HorizontalDivider(color = colors.outlineVariant)
                                    Row(
                                        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp),
                                        horizontalArrangement = Arrangement.spacedBy(12.dp, Alignment.End),
                                        verticalAlignment = Alignment.CenterVertically
                                    ) {
                                        TextButton(onClick = { confirm = ConfirmEdit.Discard }) { Text(tr(R.string.cancel)) }
                                        Button(enabled = edit.canSave(hint), onClick = { save(false) }) { Text(tr(R.string.save)) }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
    confirm?.let { action ->
        val removing = action == ConfirmEdit.Remove
        val identity = listOfNotNull(computer.name, device.nameTag).joinToString(" ")
        BridgeConfirmDialog(
            onDismiss = { confirm = null },
            title = if (removing) tr(R.string.unpair_title) else tr(R.string.discard_title),
            confirmLabel = if (removing) tr(R.string.unpair) else tr(R.string.discard),
            onConfirm = { if (removing) save(true) else onDismiss() },
            dismissLabel = if (removing) tr(R.string.cancel) else tr(R.string.keep_editing),
            destructive = true
        ) {
            Text(if (!removing) tr(R.string.unsaved_device, identity)
                else tr(R.string.unpair_details, identity))
        }
    }
}

@Composable
private fun ManageHeader(title: String, backLabel: String, enabled: Boolean, onBack: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().heightIn(min = 60.dp).padding(start = 6.dp, end = rowInset),
        verticalAlignment = Alignment.CenterVertically
    ) {
        IconButton(onClick = onBack, enabled = enabled) {
            Icon(painterResource(R.drawable.chevron), backLabel, Modifier.rotate(90f).size(24.dp))
        }
        Text(
            title,
            Modifier.weight(1f).semantics { heading() },
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
            style = MaterialTheme.typography.titleLarge,
            fontWeight = FontWeight.SemiBold,
            fontSize = if (LocalDensity.current.fontScale > 1.4f) 18.sp else 22.sp,
            letterSpacing = (-0.5).sp
        )
    }
}

@Composable
internal fun ManageCard(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    val colors = MaterialTheme.colorScheme
    Surface(
        modifier.fillMaxWidth(),
        shape = RoundedCornerShape(20.dp),
        color = colors.surface,
        border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
    ) {
        Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(10.dp), content = content)
    }
}

@Composable
private fun ManageGroup(title: String? = null, first: Boolean = false, content: @Composable ColumnScope.() -> Unit) {
    val colors = MaterialTheme.colorScheme
    if (title != null) Text(
        title,
        Modifier.padding(start = 14.dp, top = if (first) 12.dp else 14.dp, bottom = 6.dp).semantics { heading() },
        style = MaterialTheme.typography.labelLarge,
        fontWeight = FontWeight.SemiBold,
        color = colors.onSurfaceVariant
    )
    Surface(
        Modifier.fillMaxWidth(),
        shape = RoundedCornerShape(20.dp),
        color = colors.surface,
        border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
    ) {
        Column(Modifier.fillMaxWidth().padding(vertical = 4.dp), content = content)
    }
}

@Composable
private fun ManageRowDivider() {
    val start = if (showRowIcons) 14.dp + listLeadingWidth else 14.dp
    HorizontalDivider(Modifier.padding(start = start, end = 14.dp), color = MaterialTheme.colorScheme.outlineVariant)
}

@Composable
private fun ManageNotice(text: String, error: Boolean = false) {
    val colors = MaterialTheme.colorScheme
    val tint = if (error) colors.error else colors.onSurfaceVariant
    Surface(
        Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 4.dp),
        shape = RoundedCornerShape(12.dp),
        color = if (error) colors.error.copy(alpha = 0.08f) else colors.surfaceContainer
    ) {
        Text(text, Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
            style = MaterialTheme.typography.bodySmall, color = tint)
    }
}

private fun clipSyncSummary(bits: Int): String {
    val share = bits and 3
    val receive = (bits shr 2) and 3
    fun direction(types: Int, @StringRes label: Int): String? {
        val name = when (types) {
            ClipWire.TEXT -> R.string.clip_sync_types_text
            ClipWire.IMAGE -> R.string.clip_sync_types_image
            ClipWire.TEXT or ClipWire.IMAGE -> R.string.clip_sync_types_both
            else -> return null
        }
        return tr(label, tr(name))
    }
    return listOfNotNull(
        direction(share and receive, R.string.clip_sync_both),
        direction(share and receive.inv(), R.string.clip_sync_sharing),
        direction(receive and share.inv(), R.string.clip_sync_receiving),
        if (bits.receives(ClipWire.TEXT) && bits and ClipWire.AUTO != 0) tr(R.string.clip_sync_auto_summary) else null
    ).joinToString(" · ").ifEmpty { tr(R.string.clip_sync_off) }
}

@Composable
private fun DeviceOverview(device: PeerStatus, edit: DeviceDraft, route: TailRoute?, state: BridgeState, accepting: Set<String>,
                           active: SendState?, startRenaming: Boolean = false,
                           open: (DevicePage) -> Unit, remove: () -> Unit) {
    val peer = device.peer
    val colors = MaterialTheme.colorScheme
    val dark = LocalAppearance.current.isDark()
    var editAppearance by remember(peer, startRenaming) { mutableStateOf(startRenaming) }
    var focusName by remember(peer, startRenaming) { mutableStateOf(startRenaming) }
    val links = state.deviceLinks(peer.pin, accepting)
    val online = links.isNotEmpty()
    val palette = edit.folderPalette

    ManageCard {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            if (showRowIcons) RowBadge(
                edit.deviceIcon.resolve(peer.mobile),
                palette.icon(dark),
                deviceIconSize,
                container = palette.container(dark)
            )
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                if (!editAppearance && edit.name.isBlank()) Text(tr(R.string.device_name_hint), color = colors.error)
                else DeviceTitle(device, edit.name.ifBlank { peer.name }, fontWeight = FontWeight.SemiBold)
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Box(Modifier.size(7.dp).background(if (online) colors.tertiary else colors.outline, CircleShape))
                    DiagnosticLinks(links, active, state, peer.pin)
                }
            }
            if (!editAppearance) RowAction(R.drawable.ic_edit, tr(R.string.edit_device_name)) {
                focusName = true
                editAppearance = true
            }
        }
        if (!editAppearance) {
            val fg = palette.icon(dark)
            val bg = palette.container(dark)
            HorizontalDivider(color = colors.outlineVariant)
            Row(
                Modifier.fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .clickable(role = Role.Button) {
                        focusName = false
                        editAppearance = true
                    }
                    .heightIn(min = 48.dp)
                    .padding(horizontal = 4.dp, vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Box(Modifier.size(10.dp).background(fg, CircleShape))
                Text(
                    tr(R.string.device_color),
                    Modifier.weight(1f),
                    style = MaterialTheme.typography.bodyMedium,
                    fontWeight = FontWeight.Medium
                )
                Surface(
                    shape = RoundedCornerShape(10.dp),
                    color = bg,
                    border = BorderStroke(1.dp, fg.copy(alpha = 0.28f))
                ) {
                    Text(
                        palette.label,
                        Modifier.padding(horizontal = 9.dp, vertical = 4.dp),
                        style = MaterialTheme.typography.labelMedium,
                        fontWeight = FontWeight.SemiBold,
                        color = fg,
                        maxLines = 1
                    )
                }
                Icon(painterResource(R.drawable.chevron), null, Modifier.size(16.dp), tint = colors.secondary)
            }
        }
        AnimatedVisibility(
            visible = editAppearance,
            enter = expandVertically(manageMotion, expandFrom = Alignment.Top) + fadeIn(tween(150)),
            exit = shrinkVertically(manageMotion, shrinkTowards = Alignment.Top) + fadeOut(tween(110))
        ) {
            Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                HorizontalDivider(color = colors.outlineVariant)
                val focus = remember { FocusRequester() }
                OutlinedTextField(
                    edit.name,
                    { edit.name = it.takeUtf16(64) },
                    Modifier.fillMaxWidth().focusRequester(focus),
                    singleLine = true,
                    shape = RoundedCornerShape(14.dp),
                    label = { Text(tr(R.string.device_name)) },
                    isError = edit.name.isBlank()
                )
                LaunchedEffect(focusName) { if (focusName) focus.requestFocus() }
                DeviceIconPicker(edit.deviceIcon) { edit.deviceIcon = it }
                DeviceColorPicker(edit.folderPalette) { edit.folderPalette = it }
            }
        }
    }

    ManageGroup(tr(R.string.manage_access_sharing), first = true) {
        DeviceManageRow(
            icon = R.drawable.ic_check,
            tint = if (edit.permanent) colors.tertiary else colors.secondary,
            title = DevicePage.Trust.title,
            summary = when {
                edit.permanent && !peer.permanent -> tr(R.string.trust_after_save)
                edit.permanent -> tr(R.string.trusted_auto_receive)
                peer.permanent -> tr(R.string.make_temporary)
                else -> tr(R.string.temporary_expiry, peer.expiryLabel())
            }
        ) { open(DevicePage.Trust) }
        if (!edit.permanent && peer.permanent) {
            ManageNotice(tr(R.string.temporary_after_save), error = true)
        } else if (edit.permanent && !peer.permanent && !peer.mobile) {
            ManageNotice(tr(R.string.set_up_tail_after_save))
        }
        if (peer.permanent) {
            ManageRowDivider()
            DeviceManageRow(
                icon = R.drawable.ic_folder,
                tint = palette.icon(dark),
                title = DevicePage.Folders.title,
                enabled = !edit.changed,
                summary = tr(if (edit.changed) R.string.save_before_folders else R.string.shared_folder_overview)
            ) { open(DevicePage.Folders) }
            val app = LocalContext.current.applicationContext
            val favorites = FolderPlaces.rememberSavedPlaces(app, peer)
            if (favorites.isNotEmpty()) {
                var confirm by remember(peer, favorites) { mutableStateOf(false) }
                TextButton({ confirm = true }) { Text(tr(R.string.clear_device_favorites)) }
                if (confirm) BridgeConfirmDialog({ confirm = false }, tr(R.string.clear_device_favorites),
                    tr(R.string.clear), {
                        confirm = false
                        FolderPlaces.clearFavorites(app, peer, favorites)
                    }, destructive = true) {
                    Text(tr(R.string.clear_device_favorites_detail, peer.name))
                }
            }
        }
        if (edit.permanent && peer.permanent) {
            ManageRowDivider()
            DeviceManageRow(
                icon = R.drawable.ic_clipboard,
                tint = colors.primary,
                title = DevicePage.Clipboard.title,
                summary = clipSyncSummary(edit.clipSync)
            ) { open(DevicePage.Clipboard) }
        }
    }

    ManageGroup(tr(R.string.manage_connection_info)) {
        var needsDivider = false
        if (edit.desktop) {
            val summary = when {
                route != null && !edit.routeVerified(route) -> tr(R.string.verify_manual)
                route == null -> tr(R.string.lan_add_tail)
                route.automatic && route.host.isEmpty() && route.mode != RouteMode.LAN -> tr(R.string.waiting_tail)
                route.mode != RouteMode.LAN && route.receive -> tr(R.string.detail_pair, route.mode.label, tr(R.string.receive_remotely))
                route.enabled -> tr(R.string.detail_pair, route.mode.label, tr(R.string.tailscale_on_send))
                else -> route.mode.label
            }
            DeviceManageRow(
                icon = R.drawable.ic_link,
                tint = colors.primary,
                title = DevicePage.Connection.title,
                summary = summary
            ) { open(DevicePage.Connection) }
            needsDivider = true
        }
        if (needsDivider) ManageRowDivider()
        DeviceManageRow(
            icon = R.drawable.ic_wifi,
            tint = colors.primary,
            title = DevicePage.Diagnostics.title,
            summary = tr(R.string.diagnostics_summary)
        ) { open(DevicePage.Diagnostics) }
        ManageRowDivider()
        DeviceManageRow(
            icon = R.drawable.ic_folder_info,
            tint = colors.secondary,
            title = DevicePage.Details.title,
            summary = tr(R.string.device_details_summary)
        ) { open(DevicePage.Details) }
    }

    Surface(
        Modifier.fillMaxWidth().padding(top = 14.dp),
        shape = RoundedCornerShape(20.dp),
        color = colors.surface,
        border = BorderStroke(0.75.dp, colors.outlineVariant.copy(alpha = 0.65f))
    ) {
        Row(
            Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = remove)
                .heightIn(min = 52.dp).padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally)
        ) {
            if (showRowIcons) Icon(painterResource(R.drawable.ic_delete), null, Modifier.size(18.dp), tint = colors.error)
            Text(tr(R.string.unpair), style = MaterialTheme.typography.bodyLarge,
                fontWeight = FontWeight.Medium, color = colors.error)
        }
    }
}

@Composable
private fun DeviceManageRow(
    @DrawableRes icon: Int,
    tint: Color,
    title: String,
    summary: String? = null,
    enabled: Boolean = true,
    trailing: (@Composable () -> Unit)? = null,
    onClick: () -> Unit
) {
    val colors = MaterialTheme.colorScheme
    Row(
        Modifier.fillMaxWidth().clickable(enabled = enabled, role = Role.Button, onClick = onClick)
            .heightIn(min = 54.dp).padding(start = 14.dp, end = 6.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        if (showRowIcons) LeadingIcon(icon, tint)
        Column(Modifier.weight(1f).padding(end = 12.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(title, style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.Medium)
            if (summary != null) Text(summary, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
        if (trailing != null) trailing()
        if (enabled) Icon(painterResource(R.drawable.chevron), null,
            Modifier.padding(end = 8.dp).size(18.dp).rotate(-90f), tint = colors.secondary)
    }
}

@Composable
private fun DeviceIconPicker(current: DeviceIcon, change: (DeviceIcon) -> Unit) {
    val colors = MaterialTheme.colorScheme
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(tr(R.string.device_icon), style = MaterialTheme.typography.labelLarge,
            fontWeight = FontWeight.Medium, color = colors.onSurfaceVariant)
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            val columns = if (maxWidth >= 276.dp * LocalDensity.current.fontScale) 3 else 2
            Column(Modifier.selectableGroup(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                DeviceIcon.entries.chunked(columns).forEach { row ->
                    Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        row.forEach { option ->
                            val selected = option == current
                            Surface(
                                Modifier.weight(1f).fillMaxHeight(),
                                shape = RoundedCornerShape(12.dp),
                                color = if (selected) colors.primaryContainer else colors.surfaceContainer,
                                contentColor = if (selected) colors.onPrimaryContainer else colors.onSurfaceVariant,
                                border = if (selected) BorderStroke(1.5.dp, colors.tertiary)
                                    else BorderStroke(1.dp, colors.outlineVariant.copy(alpha = 0.6f))
                            ) {
                                Column(
                                    Modifier.selectable(selected, role = Role.RadioButton) { change(option) }
                                        .heightIn(min = 60.dp).padding(horizontal = 4.dp, vertical = 8.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterVertically)
                                ) {
                                    Icon(painterResource(option.drawable), null, Modifier.size(22.dp))
                                    Text(option.label, textAlign = TextAlign.Center, style = MaterialTheme.typography.labelMedium,
                                        fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium)
                                }
                            }
                        }
                        repeat(columns - row.size) { Spacer(Modifier.weight(1f)) }
                    }
                }
            }
        }
    }
}

@Composable
private fun DeviceColorPicker(current: FolderPalette, change: (FolderPalette) -> Unit) {
    val dark = LocalAppearance.current.isDark()
    val colors = MaterialTheme.colorScheme
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(tr(R.string.device_color), style = MaterialTheme.typography.labelLarge,
            fontWeight = FontWeight.Medium, color = colors.onSurfaceVariant)
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            val columns = if (maxWidth >= 276.dp * LocalDensity.current.fontScale) 3 else 2
            Column(Modifier.fillMaxWidth().selectableGroup(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                FolderPalette.entries.chunked(columns).forEach { row ->
                    Row(Modifier.fillMaxWidth().height(IntrinsicSize.Min), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        row.forEach { option ->
                            val selected = option == current
                            val iconColor = option.icon(dark)
                            val container = option.container(dark)
                            Surface(
                                Modifier.weight(1f).fillMaxHeight(),
                                shape = RoundedCornerShape(12.dp),
                                color = container,
                                border = BorderStroke(
                                    if (selected) 1.75.dp else 1.dp,
                                    if (selected) iconColor else colors.outlineVariant.copy(alpha = 0.55f)
                                )
                            ) {
                                Row(
                                    Modifier.selectable(selected, role = Role.RadioButton) { change(option) }
                                        .heightIn(min = 48.dp).padding(horizontal = 8.dp, vertical = 8.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally)
                                ) {
                                    Box(Modifier.size(10.dp).background(iconColor, CircleShape))
                                    Text(
                                        option.label,
                                        style = MaterialTheme.typography.labelLarge,
                                        fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium,
                                        color = iconColor,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis
                                    )
                                }
                            }
                        }
                        repeat(columns - row.size) { Spacer(Modifier.weight(1f)) }
                    }
                }
            }
        }
        Text(tr(R.string.color_scope), style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
    }
}

@Composable
internal fun DeviceSwitch(label: String, checked: Boolean, enabled: Boolean = true, change: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp).toggleable(checked, enabled = enabled,
        role = Role.Switch, onValueChange = change), verticalAlignment = Alignment.CenterVertically) {
        Text(label, Modifier.weight(1f).padding(end = 12.dp), style = MaterialTheme.typography.bodyLarge,
            color = if (enabled) MaterialTheme.colorScheme.onSurface else MaterialTheme.colorScheme.onSurfaceVariant)
        BridgeSwitch(checked, enabled = enabled)
    }
}
