package com.flitkin.bridge

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.annotation.DrawableRes
import androidx.compose.animation.*
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.edit
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun SettingsScreen(
    state: BridgeState, scroll: ScrollState, notifications: Boolean, unrestricted: Boolean,
    mode: RunMode, auto: Boolean, enhanced: Boolean,
    onNotifications: () -> Unit, onBattery: () -> Unit, onMode: (RunMode) -> Unit,
    onAuto: (Boolean) -> Unit, onEnhanced: (Boolean) -> Unit, onBack: () -> Unit = {}
) {
    var help by rememberSaveable { mutableStateOf(false) }
    var welcome by rememberSaveable { mutableStateOf(false) }
    var showNetwork by rememberSaveable { mutableStateOf(false) }
    var showFolderPrefs by rememberSaveable { mutableStateOf(false) }
    var showAddresses by rememberSaveable { mutableStateOf(false) }
    var showAdvanced by rememberSaveable { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    val context = LocalContext.current
    val runningResident = state.enabled && state.mode == RunMode.RESIDENT
    val maintain = startupFlag(MAINTAIN_PHONES, false)
    val preferHotspot = startupFlag(HOTSPOT_PREF, true)
    val bleEnabled = startupFlag(BLE_ENABLED, true)
    val bleAvailable = remember(context) { context.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE) }
    var bleAllowed by remember(context) { mutableStateOf(context.bleAllowed()) }
    LifecycleResumeEffect(context) {
        bleAllowed = context.bleAllowed()
        onPauseOrDispose {}
    }

    BridgeHeader(tr(R.string.settings), onBack) {
        TextButton(onClick = { help = true }, colors = ButtonDefaults.textButtonColors(contentColor = colors.onSurfaceVariant)) {
            Icon(painterResource(R.drawable.ic_help), null, Modifier.size(18.dp))
            Spacer(Modifier.width(6.dp))
            Text(tr(R.string.help))
        }
    }
    HorizontalDivider(thickness = Dp.Hairline, color = if (scroll.canScrollBackward) colors.outlineVariant else Color.Transparent)
    Column(Modifier.fillMaxSize().verticalScroll(scroll).padding(bottom = 24.dp).padding(horizontal = 12.dp)) {
        SettingsGroup(tr(R.string.transfers_notifications), first = true) {
            FolderSetting()
            SettingDivider()
            QuickSetting()
            SettingDivider()
            Setting(
                R.drawable.ic_bell,
                tr(R.string.notification_settings),
                if (notifications) tr(R.string.notification_enabled) else tr(R.string.notification_disabled),
                Modifier.clickable {
                    if (!notifications) onNotifications() else runCatching {
                        context.createBridgeChannels()
                        context.startActivity(Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
                            .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
                            .putExtra(Settings.EXTRA_CHANNEL_ID, RECEIVED))
                    }.onFailure { Diagnostics.warn(LogEvent.NOTIFICATION, it); onNotifications() }
                }
            )
        }

        SettingsGroup(tr(R.string.background_settings)) {
            ModeTabs(mode, state, onMode)
            SettingDivider(inset = false)
            val canRestore = mode == RunMode.RESIDENT
            Toggle(R.drawable.ic_restore, tr(R.string.restore_on_boot), when {
                !canRestore -> tr(R.string.requires_background)
                !auto -> tr(R.string.manual_after_restart)
                state.enabled && !runningResident -> tr(R.string.temporary_no_restore)
                else -> tr(R.string.restore_active)
            }, canRestore && auto, enabled = canRestore, variants = listOf(tr(R.string.requires_background),
                tr(R.string.manual_after_restart), tr(R.string.temporary_no_restore), tr(R.string.restore_active)),
                change = onAuto)
            SettingDivider()
            Setting(R.drawable.ic_battery, tr(R.string.battery),
                if (unrestricted) tr(R.string.battery_unrestricted) else tr(R.string.battery_optimized),
                Modifier.clickable(onClick = onBattery))
            SettingDivider()
            TileSetting(state.enabled)
            SettingDivider(inset = false)
            Setting(null, tr(R.string.advanced_background), tr(R.string.advanced_background_hint),
                Modifier.clickable { showAdvanced = true })
        }

        SettingsGroup(tr(R.string.connections_group)) {
            Setting(R.drawable.ic_link, tr(R.string.network_information), connectionSummary(state),
                Modifier.clickable { showAddresses = true })
            SettingDivider()
            val networkSummary = buildList {
                add(when {
                    !preferHotspot -> tr(R.string.hotspot_disabled)
                    state.hotspot != null -> tr(R.string.hotspot_in_use)
                    else -> tr(R.string.prefer_hotspot)
                })
                add(when {
                    !bleAvailable -> tr(R.string.ble_unsupported)
                    !bleEnabled -> tr(R.string.ble_off)
                    else -> tr(R.string.ble_on)
                })
            }.joinToString(tr(R.string.list_separator))
            Setting(R.drawable.ic_wifi, tr(R.string.hotspot_bluetooth), networkSummary,
                Modifier.clickable { showNetwork = true })
        }

        SettingsGroup(tr(R.string.appearance_settings)) {
            AppearancePicker(LocalAppearance.current, context::setAppearance)
            SettingDivider(inset = false)
            LanguageSetting()
            SettingDivider()
            val display = rememberFolderDisplay()
            val folderSummary = buildList {
                add(display.summary)
                add(if (display.thumbnails) tr(R.string.thumbnails_on) else tr(R.string.icons_only))
                if (display.choosePlayer) add(tr(R.string.always_pick_player))
            }.joinToString(tr(R.string.list_separator))
            Setting(
                if (display.grid) R.drawable.ic_view_grid else R.drawable.ic_view_list,
                tr(R.string.shared_preferences),
                folderSummary,
                Modifier.clickable { showFolderPrefs = true }
            )
        }

        SettingsGroup(tr(R.string.help_group)) {
            Setting(R.drawable.ic_help, tr(R.string.help_tasks), tr(R.string.help_tasks_hint),
                Modifier.clickable { help = true })
            SettingDivider()
            DiagnosticSetting()
            SettingDivider()
            Setting(
                R.drawable.ic_tile_bridge,
                tr(R.string.welcome_guide),
                tr(R.string.welcome_guide_hint),
                Modifier.clickable { welcome = true }
            )
        }

        Text(tr(R.string.app_version, BuildConfig.VERSION_NAME), Modifier.fillMaxWidth().padding(vertical = 18.dp),
            textAlign = TextAlign.Center, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
    }

    if (showNetwork) {
        NetworkPreferencesSheet(state, preferHotspot, bleAvailable, bleEnabled, bleAllowed,
            onBleAllowed = { bleAllowed = it }) { showNetwork = false }
    }
    if (showFolderPrefs) {
        FolderPreferencesSheet { showFolderPrefs = false }
    }
    if (showAddresses) NetworkInformationSheet(state) { showAddresses = false }
    if (showAdvanced) {
        BackgroundOptionsSheet(
            state = state,
            mode = mode,
            runningResident = runningResident,
            maintain = maintain,
            enhanced = enhanced,
            onMaintain = { context.startup.edit { putBoolean(MAINTAIN_PHONES, it) } },
            onEnhanced = onEnhanced,
            dismiss = { showAdvanced = false }
        )
    }
    if (welcome) {
        WelcomeDialog(
            firstRun = false,
            bridgeEnabled = state.enabled,
            bridgeBusy = state.busy,
            permitted = true,
            unrestricted = unrestricted,
            onBattery = onBattery,
            onEnable = { welcome = false },
            onDismiss = { welcome = false },
            onHelp = { help = true }
        )
    }
    if (help) HelpSheet { help = false }
}

private enum class QuickPage(@param:androidx.annotation.StringRes val title: Int) {
    OVERVIEW(R.string.quick_send), TARGET(R.string.quick_default), SHORTCUTS(R.string.quick_methods),
    ENTRIES(R.string.share_entries)
}

@Composable
private fun QuickSetting() {
    val context = LocalContext.current
    val peers by Computers.all.collectAsStateWithLifecycle()
    var page by rememberSaveable { mutableStateOf<QuickPage?>(null) }
    var preferred by remember { mutableStateOf(context.startup.getString(QUICK_DEFAULT, null)) }
    val computers = peers.filter { it.quickEligible }
    val selected = computers.firstOrNull { it.pin == preferred }
    val instant = startupFlag(QUICK_INSTANT, false)
    val publish = startupFlag(QUICK_PUBLISH, true)
    val target = selected?.let { peer ->
        if (computers.count { it.name == peer.name } > 1)
            tr(R.string.fingerprint_suffix, peer.name, peer.fingerprintSuffix(computers))
        else peer.name
    }
    val summary = target?.let { tr(if (instant) R.string.quick_instant_name else R.string.quick_default_name, it) }
    Setting(R.drawable.ic_send, tr(R.string.quick_send), summary ?: tr(R.string.quick_settings_hint),
        Modifier.clickable { page = QuickPage.OVERVIEW })

    val current = page ?: return
    key(current) {
        SettingsSheet(tr(current.title), { page = if (current == QuickPage.OVERVIEW) null else QuickPage.OVERVIEW }) {
            when (current) {
                QuickPage.OVERVIEW -> {
                    SettingsGroup {
                        Setting(selected?.icon ?: R.drawable.ic_computer, tr(R.string.quick_default), target ?: tr(R.string.quick_ask),
                            Modifier.clickable { page = QuickPage.TARGET }, devicePalette = selected?.folderPalette)
                        SettingDivider()
                        Toggle(R.drawable.ic_clipboard, tr(R.string.quick_instant), when {
                            selected == null -> tr(R.string.quick_choose_first)
                            !instant -> tr(R.string.quick_review_hint)
                            else -> tr(R.string.quick_instant_hint)
                        }, selected != null && instant, enabled = selected != null) {
                            context.startup.edit { putBoolean(QUICK_INSTANT, it) }
                        }
                    }
                    Spacer(Modifier.height(12.dp))
                    SettingsGroup {
                        Setting(R.drawable.ic_send, tr(R.string.quick_methods), tr(R.string.quick_shortcuts_hint),
                            Modifier.clickable { page = QuickPage.SHORTCUTS })
                        SettingDivider()
                        Setting(R.drawable.ic_devices, tr(R.string.share_entries), tr(R.string.share_entries_summary),
                            Modifier.clickable { page = QuickPage.ENTRIES })
                    }
                }
                QuickPage.TARGET -> SettingsGroup {
                    if (computers.isEmpty()) Text(tr(R.string.quick_trust_required), Modifier.padding(16.dp))
                    else Column(Modifier.selectableGroup()) {
                        for (peer in listOf(null) + computers) {
                            if (peer != null) SettingDivider()
                            val checked = selected?.pin == peer?.pin
                            val hint = peer?.let { tr(R.string.quick_pin_suffix, it.fingerprintSuffix(computers)) }
                                ?: tr(R.string.quick_tap_device)
                            Setting(peer?.icon ?: R.drawable.ic_computer, peer?.name ?: tr(R.string.quick_ask), hint,
                                Modifier.selectable(checked, role = Role.RadioButton) {
                                    if (!checked) {
                                        preferred = peer?.pin
                                        context.startup.edit { putString(QUICK_DEFAULT, peer?.pin); remove(QUICK_INSTANT) }
                                        QuickDevices.changed(context, peers)
                                    }
                                    page = QuickPage.OVERVIEW
                                }, devicePalette = peer?.folderPalette) { SettingRadio(checked) }
                        }
                    }
                }
                QuickPage.SHORTCUTS -> {
                    SettingsGroup {
                        Toggle(R.drawable.ic_send, tr(R.string.quick_publish), tr(R.string.quick_publish_hint), publish) {
                            context.startup.edit { putBoolean(QUICK_PUBLISH, it) }
                            QuickDevices.changed(context, peers)
                        }
                    }
                    SettingsGroup(tr(R.string.quick_home)) {
                        for ((index, item) in QuickDevices.homeActions.entries.withIndex()) {
                            val (action, label) = item
                            if (index > 0) SettingDivider()
                            Setting(if (action == QUICK_PASTE) R.drawable.ic_clipboard else R.drawable.ic_photo,
                                label, tr(R.string.quick_home_hint), Modifier.clickable {
                                    if (!QuickDevices.pin(context, action, label))
                                        Toast.makeText(context, tr(R.string.quick_pin_failed), Toast.LENGTH_SHORT).show()
                                })
                        }
                    }
                }
                QuickPage.ENTRIES -> ShareEntrySettings(computers)
            }
        }
    }
}

@Composable
internal fun ShareEntrySettings(computers: List<Computer>) {
    val context = LocalContext.current
    val bindings = rememberShareBindings()
    val scope = rememberCoroutineScope()
    var editing by rememberSaveable { mutableStateOf<String?>(null) }
    var saving by remember { mutableStateOf(false) }
    SettingsGroup {
        Text(if (computers.isEmpty()) tr(R.string.quick_trust_required)
            else tr(R.string.share_entries_hint),
            Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
            style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        for ((index, peer) in computers.withIndex()) {
            if (index > 0) SettingDivider()
            val entry = bindings.entries.firstOrNull { it.value == peer.pin }?.key
            val name = entry?.let { tr(it.label) } ?: tr(R.string.share_entry_disabled)
            Setting(peer.icon, peer.name, tr(R.string.fingerprint_suffix, name, peer.fingerprintSuffix(computers)),
                Modifier.clickable(enabled = !saving) { editing = peer.pin }, devicePalette = peer.folderPalette)
        }
    }
    val peer = computers.firstOrNull { it.pin == editing } ?: return
    val current = bindings.entries.firstOrNull { it.value == peer.pin }?.key
    AlertDialog(
        onDismissRequest = { editing = null },
        title = { Text(tr(R.string.share_entry_title)) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()).selectableGroup()) {
                Text(tr(R.string.fingerprint_suffix, peer.name, peer.fingerprintSuffix(computers)), Modifier.padding(bottom = 12.dp))
                for (entry in listOf(null) + ShareEntry.entries) {
                    val selected = current == entry
                    val owner = entry?.let { bindings[it] }?.takeUnless { it == peer.pin }
                    val enabled = owner == null && !saving
                    Row(Modifier.fillMaxWidth().heightIn(min = 52.dp)
                        .selectable(selected, enabled, Role.RadioButton) {
                            editing = null
                            if (!selected) scope.launch {
                                saving = true
                                val success = withContext(Dispatchers.IO) { ShareEntry.assign(context, peer.pin, entry) }
                                saving = false
                                if (!success) Toast.makeText(context, tr(R.string.share_entry_failed), Toast.LENGTH_SHORT).show()
                            }
                        }, verticalAlignment = Alignment.CenterVertically) {
                        if (entry != null) Image(painterResource(entry.icon), null, Modifier.size(32.dp))
                        else Icon(painterResource(R.drawable.ic_close), null, Modifier.size(32.dp).padding(5.dp))
                        Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
                            Text(entry?.let { tr(it.label) } ?: tr(R.string.share_entry_off), style = MaterialTheme.typography.titleSmall)
                            if (owner != null) Text(tr(R.string.share_entry_taken, computers.firstOrNull { it.pin == owner }?.name.orEmpty()),
                                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                        SettingRadio(selected, enabled)
                    }
                }
            }
        },
        confirmButton = { TextButton({ editing = null }) { Text(tr(R.string.cancel)) } }
    )
}

private fun connectionSummary(state: BridgeState) = when {
    !state.enabled -> if (state.busy) state.title else tr(R.string.bridge_off)
    state.hotspot != null -> tr(R.string.hotspot_ipv4)
    state.busy || state.phase == Phase.BINDING -> state.title
    state.ip4.isEmpty() && state.tailOnline.isNotEmpty() -> tr(R.string.tailscale_connected)
    state.ip4.isEmpty() && state.ip6.isEmpty() -> tr(R.string.no_lan_address)
    state.ip4.isEmpty() -> tr(R.string.wifi_ipv6)
    state.ip6.isEmpty() -> tr(R.string.wifi_ipv4)
    else -> tr(R.string.wifi_dual)
}

@Composable
private fun ModeTabs(mode: RunMode, state: BridgeState, change: (RunMode) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val current = if (state.enabled) tr(R.string.mode_current, state.mode.label) else tr(R.string.receiving_off)
    Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(top = 10.dp, bottom = 2.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        val tint = if (state.enabled) colors.tertiary else colors.outline
        Box(Modifier.size(14.dp).background(tint.copy(alpha = 0.14f), CircleShape), contentAlignment = Alignment.Center) {
            Spacer(Modifier.size(7.dp).background(tint, CircleShape))
        }
        SettingHint(current, MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
            variants = RunMode.entries.map { tr(R.string.mode_current, it.label) } + tr(R.string.receiving_off),
            color = colors.onSurface)
    }
    val padding = Modifier.fillMaxWidth().padding(horizontal = 16.dp)
    SettingHint(tr(R.string.mode_next, mode.label), settingHintStyle, padding.padding(top = 2.dp, bottom = 3.dp),
        RunMode.entries.map { tr(R.string.mode_next, it.label) })
    SettingsTabs(RunMode.entries, mode, { it.label }, change)
    SettingHint(mode.description, MaterialTheme.typography.bodySmall.copy(letterSpacing = 0.sp),
        padding.padding(top = 2.dp, bottom = 10.dp),
        RunMode.entries.map { it.description })
}

private val settingHintStyle: TextStyle
    @Composable get() = MaterialTheme.typography.bodyMedium.copy(fontSize = 13.sp, lineHeight = 18.sp,
        letterSpacing = 0.sp, lineBreak = LineBreak.Heading)

@Composable
private fun SettingHint(hint: String, style: TextStyle, modifier: Modifier = Modifier, variants: List<String>,
                        color: Color = MaterialTheme.colorScheme.onSurfaceVariant) {
    val stable = if (variants.isEmpty()) modifier else {
        val measurer = rememberTextMeasurer()
        modifier.layout { measurable, constraints ->
            val text = measurable.measure(constraints)
            val height = maxOf(text.height, variants.maxOf { measurer.measure(it, style, constraints = constraints).size.height })
            layout(text.width, height) { text.placeRelative(0, (height - text.height) / 2) }
        }
    }
    Text(hint, stable, style = style, color = color)
}

private val settingsMotion = spring<IntSize>(dampingRatio = 1f, stiffness = 460f)

@Composable
private fun ExpandingSetting(visible: Boolean, content: @Composable () -> Unit) {
    AnimatedVisibility(
        visible,
        enter = expandVertically(settingsMotion, expandFrom = Alignment.Top) + fadeIn(tween(150)),
        exit = shrinkVertically(settingsMotion, shrinkTowards = Alignment.Top) + fadeOut(tween(110))
    ) { content() }
}

@Composable
private fun SettingsGroup(title: String? = null, first: Boolean = false, content: @Composable ColumnScope.() -> Unit) {
    val colors = MaterialTheme.colorScheme
    if (title != null) Text(title, Modifier.padding(horizontal = 16.dp).padding(top = if (first) 4.dp else 18.dp, bottom = 7.dp)
        .semantics { heading() }, style = MaterialTheme.typography.labelLarge, fontSize = 13.sp, fontWeight = FontWeight.SemiBold,
        color = colors.onSurfaceVariant)
    Surface(shape = RoundedCornerShape(20.dp), color = colors.surface,
        border = BorderStroke(Dp.Hairline, colors.outlineVariant.copy(alpha = 0.6f))) {
        Column(Modifier.fillMaxWidth().padding(vertical = 3.dp), content = content)
    }
}

@Composable
private fun SettingDivider(inset: Boolean = true) {
    val start = if (inset && showRowIcons) 16.dp + listLeadingWidth else 16.dp
    HorizontalDivider(Modifier.padding(start = start, end = 16.dp), thickness = Dp.Hairline,
        color = MaterialTheme.colorScheme.outlineVariant.copy(alpha = 0.72f))
}

@Composable
private fun SettingRadio(selected: Boolean, enabled: Boolean = true) {
    RadioButton(selected, onClick = null, enabled = enabled,
        colors = RadioButtonDefaults.colors(selectedColor = MaterialTheme.colorScheme.tertiary))
}

@Composable
private fun SettingsSheet(title: String, dismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    BridgeSheet(onDismiss = dismiss, containerColor = MaterialTheme.colorScheme.background) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())
            .padding(horizontal = 12.dp).padding(bottom = 24.dp)) {
            Box(Modifier.padding(start = 8.dp, bottom = 10.dp)) {
                TaskSheetHeader(title, dismiss)
            }
            content()
        }
    }
}

@Composable
private fun startupFlag(key: String, default: Boolean): Boolean {
    val prefs = LocalContext.current.startup
    var value by remember(prefs, key) { mutableStateOf(prefs.getBoolean(key, default)) }
    DisposableEffect(prefs, key) {
        val listener = SharedPreferences.OnSharedPreferenceChangeListener { _, changed ->
            if (changed == key) value = prefs.getBoolean(key, default)
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        value = prefs.getBoolean(key, default)
        onDispose { prefs.unregisterOnSharedPreferenceChangeListener(listener) }
    }
    return value
}

@Composable
private fun TileSetting(enabled: Boolean) {
    val context = LocalContext.current
    val added = startupFlag(TILE_ADDED, false)
    var showSteps by rememberSaveable(added) { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    val hint = when {
        added -> if (enabled) tr(R.string.tile_stop) else tr(R.string.tile_start)
        Build.VERSION.SDK_INT < 33 || showSteps -> tr(R.string.tile_add_hint)
        else -> tr(R.string.tile_temporary)
    }
    val action = if (!added && Build.VERSION.SDK_INT >= 33) {
        Modifier.clickable(role = Role.Button, onClickLabel = tr(R.string.tile_add)) {
            context.requestBridgeTile { showSteps = true }
        }
    } else Modifier
    Setting(R.drawable.ic_tiles, tr(R.string.tile_setting), hint, action) {
        if (added) Text(tr(R.string.added), style = MaterialTheme.typography.labelLarge, color = colors.tertiary)
        else if (Build.VERSION.SDK_INT >= 33) Surface(shape = CircleShape, color = colors.primaryContainer) {
            Text(tr(R.string.add), Modifier.padding(horizontal = 12.dp, vertical = 7.dp),
                color = colors.onPrimaryContainer, style = MaterialTheme.typography.labelLarge)
        }
    }
}

@Composable
private fun FolderPreferencesSheet(dismiss: () -> Unit) {
    val context = LocalContext.current
    val display = rememberFolderDisplay()
    var showDisplay by remember { mutableStateOf(false) }
    SettingsSheet(tr(R.string.shared_preferences), dismiss) {
        SettingsGroup {
            Setting(if (display.grid) R.drawable.ic_view_grid else R.drawable.ic_view_list, tr(R.string.view_sort),
                display.summary, Modifier.clickable { showDisplay = true })
            SettingDivider()
            Toggle(R.drawable.ic_photo, tr(R.string.media_thumbnails),
                if (display.thumbnails) tr(R.string.visible_first) else tr(R.string.show_type_icons), display.thumbnails) {
                display.copy(thumbnails = it).save(context)
            }
            ExpandingSetting(display.thumbnails) {
                SettingDivider()
                Toggle(R.drawable.ic_link, tr(R.string.remote_thumbnails),
                    if (display.remoteThumbnails) tr(R.string.load_remote)
                    else tr(R.string.skip_remote), display.remoteThumbnails, enabled = display.thumbnails) {
                    display.copy(remoteThumbnails = it).save(context)
                }
            }
            SettingDivider()
            Toggle(R.drawable.ic_video, tr(R.string.choose_player),
                if (display.choosePlayer) tr(R.string.prompt_player) else tr(R.string.default_player), display.choosePlayer) {
                display.copy(choosePlayer = it).save(context)
            }
        }
    }
    if (showDisplay) FolderDisplaySheet(display, dismiss = { showDisplay = false }) { it.save(context) }
}

@Composable
private fun NetworkPreferencesSheet(
    state: BridgeState, preferHotspot: Boolean, bleAvailable: Boolean, bleEnabled: Boolean,
    bleAllowed: Boolean, onBleAllowed: (Boolean) -> Unit, dismiss: () -> Unit
) {
    val context = LocalContext.current
    val blePermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        val granted = context.bleAllowed()
        onBleAllowed(granted)
        if (granted) {
            context.startup.edit { putBoolean(BLE_TRANSFER, true) }
            Bridge.onResumeCheck?.invoke()
        } else {
            Diagnostics.denied(LogEvent.BLE_DENIED)
        }
    }
    SettingsSheet(tr(R.string.hotspot_bluetooth), dismiss) {
        SettingsGroup {
            Toggle(R.drawable.ic_wifi, tr(R.string.hotspot_mode), when {
                !preferHotspot -> tr(R.string.ignore_hotspot)
                state.hotspot != null -> tr(R.string.hotspot_in_use)
                else -> tr(R.string.hotspot_priority)
            }, preferHotspot) { prefer ->
                if (transferInProgress()) {
                    Toast.makeText(context, tr(R.string.wait_hotspot), Toast.LENGTH_SHORT).show()
                } else context.startup.edit { putBoolean(HOTSPOT_PREF, prefer) }
            }
            SettingDivider()
            Toggle(R.drawable.ic_wifi, tr(R.string.auto_bluetooth), when {
                !bleAvailable -> tr(R.string.no_ble)
                !bleEnabled -> tr(R.string.ble_disabled_scan)
                !bleAllowed -> tr(R.string.grant_ble)
                else -> tr(R.string.scan_visible)
            }, bleAvailable && bleEnabled, enabled = bleAvailable) { ble ->
                context.startup.edit { putBoolean(BLE_ENABLED, ble) }
            }
            val transferBle = startupFlag(BLE_TRANSFER, BLE_TRANSFER_DEFAULT)
            val canToggle = bleAvailable && bleEnabled
            val active = canToggle && bleAllowed && transferBle
            SettingDivider()
            Toggle(R.drawable.ic_devices, tr(R.string.transfer_ble),
                tr(if (canToggle && !bleAllowed) R.string.grant_ble_transfer else R.string.transfer_ble_hint),
                active, enabled = canToggle) { allow ->
                if (allow && !bleAllowed) blePermission.launch(nearbyPermissions)
                else context.startup.edit { putBoolean(BLE_TRANSFER, allow) }
            }
        }
    }
}

@Composable
private fun FolderSetting() {
    val context = LocalContext.current
    val app = context.applicationContext
    val scope = rememberCoroutineScope()
    var selection by remember { mutableStateOf<Destination.Selection?>(null) }
    var loading by remember { mutableStateOf(true) }
    var saving by remember { mutableStateOf(false) }
    var choosing by rememberSaveable { mutableStateOf(false) }
    var picking by rememberSaveable { mutableStateOf(false) }
    var revision by remember { mutableIntStateOf(0) }
    LaunchedEffect(revision) {
        selection = try {
            withContext(Dispatchers.IO) { Destination.selection(app) }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (e: Exception) {
            Diagnostics.warn(LogEvent.DESTINATION, e)
            null
        }
        loading = false
    }
    fun select(uri: android.net.Uri?) {
        if (saving) return
        saving = true
        scope.launch(Dispatchers.Main.immediate) {
            try {
                withContext(Dispatchers.IO) { Destination.select(app, uri) }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Exception) {
                if (e is SecurityException) Diagnostics.denied(LogEvent.DOCUMENT_DENIED, e)
                else Diagnostics.warn(LogEvent.DESTINATION, e)
                Toast.makeText(app, tr(R.string.destination_denied), Toast.LENGTH_LONG).show()
            } finally {
                loading = true
                saving = false
                revision++
            }
        }
    }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        picking = false
        if (uri != null) select(uri)
    }
    fun launchPicker() {
        if (saving || picking || loading) return
        picking = true
        runCatching { picker.launch(selection?.tree) }
            .onFailure {
                picking = false
                Diagnostics.warn(LogEvent.FILE_PICKER, it)
                Toast.makeText(app, tr(R.string.directory_picker_failed), Toast.LENGTH_SHORT).show()
            }
    }
    val label = when {
        saving -> tr(R.string.destination_saving)
        loading -> tr(R.string.destination_loading)
        else -> selection?.label ?: tr(R.string.directory_unavailable)
    }
    val ready = !loading && !saving && !picking
    Setting(R.drawable.ic_folder, tr(R.string.destination_folder), label, Modifier.clickable(enabled = ready) {
        choosing = true
    })
    if (choosing && ready) {
        SettingsSheet(tr(R.string.destination_folder), { choosing = false }) {
            Column(Modifier.padding(horizontal = 10.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(16.dp)) {
                    Row(Modifier.padding(14.dp), verticalAlignment = Alignment.CenterVertically) {
                        if (showRowIcons) LeadingIcon(R.drawable.ic_folder)
                        Text(label, fontWeight = FontWeight.Medium)
                    }
                }
                Text(tr(R.string.destination_hint),
                    style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Button(onClick = { selection?.let { context.openDirectory(it.tree) } }, enabled = selection != null,
                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) { Text(tr(R.string.open_folder)) }
                OutlinedButton(onClick = { choosing = false; launchPicker() },
                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) { Text(tr(R.string.change_destination)) }
                TextButton(onClick = { choosing = false; select(null) },
                    enabled = selection == null || selection?.tree != null,
                    modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) { Text(tr(R.string.reset_destination)) }
            }
        }
    }
}

@Composable
private fun NetworkInformationSheet(state: BridgeState, dismiss: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    var entered by remember(state.wifiMac) { mutableStateOf<String?>(null) }
    SettingsSheet(tr(R.string.network_information), dismiss) {
        Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(20.dp), color = colors.surface) {
            Column(Modifier.animateContentSize(settingsMotion).padding(14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    if (showRowIcons) LeadingIcon(R.drawable.ic_wifi)
                    Text(connectionSummary(state), style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
                }
                if (!state.enabled) {
                    Text(tr(R.string.enable_for_address),
                        style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                } else {
                    if (state.ip4.isNotEmpty()) Address(tr(R.string.ip_version4), state.ip4)
                    if (state.ip6.isNotEmpty()) Address(tr(R.string.ip_version6), state.ip6)
                    state.ipv6Status?.let {
                        Text(it, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                    }
                    state.wifiMac?.let { wifi ->
                        HorizontalDivider(Modifier.padding(vertical = 4.dp), color = colors.outlineVariant)
                        key(wifi) { WifiMacRow(wifi, entered) { entered = it } }
                    }
                    Text(qty(R.plurals.session_events, state.count), color = colors.onSurfaceVariant,
                        style = MaterialTheme.typography.bodySmall, modifier = Modifier.padding(top = 4.dp))
                }
            }
        }
    }
}

@Composable
private fun BackgroundOptionsSheet(
    state: BridgeState,
    mode: RunMode,
    runningResident: Boolean,
    maintain: Boolean,
    enhanced: Boolean,
    onMaintain: (Boolean) -> Unit,
    onEnhanced: (Boolean) -> Unit,
    dismiss: () -> Unit
) {
    SettingsSheet(tr(R.string.advanced_background), dismiss) {
        val enabled = mode == RunMode.RESIDENT
        SettingsGroup {
            Toggle(R.drawable.ic_moon, tr(R.string.screen_off_boost), when {
                !enabled -> tr(R.string.requires_background)
                !enhanced -> tr(R.string.boost_hint)
                !runningResident -> tr(R.string.background_only)
                else -> tr(R.string.boost_active)
            }, enabled && enhanced, enabled = enabled, change = onEnhanced)
            SettingDivider()
            Toggle(R.drawable.ic_phone, tr(R.string.keep_phone_connections), when {
                !enabled -> tr(R.string.requires_background)
                runningResident && maintain != state.maintainPhones -> tr(R.string.next_background)
                maintain -> tr(R.string.legacy_phones)
                else -> tr(R.string.on_demand_phones)
            }, enabled && maintain, enabled = enabled, change = onMaintain)
        }
    }
}

private fun Context.copyAddress(label: String, address: String) {
    if (copyPrivateText(label, address) && Build.VERSION.SDK_INT < 33) Toast.makeText(this, tr(R.string.copied_label, label), Toast.LENGTH_SHORT).show()
}

private val isXiaomi = Build.MANUFACTURER.equals("Xiaomi", ignoreCase = true) ||
    Build.BRAND.lowercase() in setOf("xiaomi", "redmi", "poco")

private fun Context.openDeviceStatus() {
    fun tryOpen(intent: Intent): Boolean = try {
        startActivity(intent)
        true
    } catch (e: ActivityNotFoundException) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        false
    } catch (e: SecurityException) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        false
    }

    if (isXiaomi) {
        val status = Intent().setClassName("com.android.settings", "com.android.settings.SubSettings")
            .putExtra(":settings:show_fragment", "com.android.settings.deviceinfo.aboutphone.MyDeviceInfoFragment")
        if (tryOpen(status)) return
    }
    if (!tryOpen(Intent(Settings.ACTION_DEVICE_INFO_SETTINGS))) {
        Toast.makeText(this, tr(R.string.search_status), Toast.LENGTH_LONG).show()
    }
}

@Composable
private fun WifiMacRow(wifi: WifiMac, entered: String?, onEntered: (String?) -> Unit) {
    val context = LocalContext.current
    if (wifi.detected != null) {
        Address(tr(R.string.mac_label), wifi.detected)
        return
    }
    var editing by remember { mutableStateOf(false) }
    if (editing) {
        var input by remember { mutableStateOf(entered.orEmpty()) }
        val mac = normalizeMac(input)
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(tr(R.string.local_wifi_mac), fontWeight = FontWeight.Medium)
            Text(tr(R.string.mac_hint),
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            OutlinedTextField(input, { input = it }, singleLine = true,
                modifier = Modifier.fillMaxWidth(),
                label = { Text(tr(R.string.mac_address)) },
                placeholder = { Text(tr(R.string.mac_address_example)) },
                isError = input.isNotBlank() && mac == null,
                supportingText = { Text(mac ?: tr(R.string.mac_format)) })
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End)) {
                TextButton(onClick = { editing = false }) { Text(tr(R.string.cancel)) }
                Button(enabled = mac != null, onClick = {
                    if (mac != null && Bridge.state.value.wifiMac === wifi) {
                        onEntered(mac)
                        context.copyAddress(tr(R.string.mac_label), mac)
                    }
                    editing = false
                }) { Text(tr(R.string.copy_mac)) }
            }
        }
    } else if (entered != null) {
        Address(tr(R.string.mac_label), entered)
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(tr(R.string.manual_mac_session), Modifier.weight(1f), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            TextButton(onClick = { editing = true }) { Text(tr(R.string.edit)) }
            TextButton(onClick = { onEntered(null) }) { Text(tr(R.string.clear_value)) }
        }
    } else {
        Text(tr(R.string.wifi_mac), fontWeight = FontWeight.Medium)
        Text(if (isXiaomi) tr(R.string.xiaomi_mac)
            else tr(R.string.about_mac),
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Row {
            TextButton(onClick = { context.openDeviceStatus() }) { Text(if (isXiaomi) tr(R.string.status_info) else tr(R.string.about_phone)) }
            TextButton(onClick = { editing = true }) { Text(tr(R.string.enter_and_copy)) }
        }
    }
}

@Composable
private fun Address(label: String, address: String) {
    val context = LocalContext.current
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(label, Modifier.weight(1f), fontWeight = FontWeight.Medium)
        TextButton(onClick = { context.copyAddress(label, address) }) { Text(tr(R.string.copy_label, label)) }
    }
    SelectionContainer { Text(address, fontFamily = FontFamily.Monospace, fontSize = 14.sp) }
}

@Composable
private fun Toggle(@DrawableRes icon: Int, label: String, hint: String, checked: Boolean,
                   enabled: Boolean = true, variants: List<String> = emptyList(), change: (Boolean) -> Unit) {
    Setting(icon, label, hint, Modifier.toggleable(checked, enabled, Role.Switch, onValueChange = change),
        enabled = enabled, variants = variants) {
        Box(Modifier.size(rowActionSize, 32.dp), contentAlignment = Alignment.Center) {
            BridgeSwitch(checked, enabled = enabled)
        }
    }
}

@Composable
private fun Setting(
    @DrawableRes icon: Int?, label: String, hint: String, modifier: Modifier = Modifier,
    enabled: Boolean = true, fullWidthSummary: Boolean = false, variants: List<String> = emptyList(),
    devicePalette: FolderPalette? = null,
    trailing: @Composable () -> Unit = {
        Icon(painterResource(R.drawable.chevron), null, Modifier.size(18.dp).rotate(-90f),
            tint = MaterialTheme.colorScheme.outline)
    }
) {
    val colors = MaterialTheme.colorScheme
    val iconColor = when {
        !enabled -> colors.outline
        devicePalette != null -> devicePalette.icon(LocalAppearance.current.isDark())
        else -> colors.onSurfaceVariant
    }
    val tint by animateColorAsState(iconColor,
        spring(dampingRatio = 1f, stiffness = 700f), label = "Settings icon")
    val row = modifier.fillMaxWidth().animateContentSize(settingsMotion)
        .heightIn(min = 64.dp).padding(horizontal = 16.dp, vertical = 10.dp)
    InfoRow(row, leading = { if (icon != null) LeadingIcon(icon, tint) }, fullWidthSummary = fullWidthSummary, title = {
        Text(label, style = MaterialTheme.typography.titleSmall.copy(fontSize = 15.sp, lineHeight = 20.sp,
            lineBreak = LineBreak.Heading), fontWeight = FontWeight.SemiBold,
            color = if (enabled) colors.onSurface else colors.onSurfaceVariant)
    }, summary = {
        if (fullWidthSummary && icon != null && showRowIcons) {
            BoxWithConstraints(Modifier.fillMaxWidth()) {
                val inset = if (maxWidth - listLeadingWidth >= 220.dp) listLeadingWidth else 0.dp
                SettingHint(hint, settingHintStyle, Modifier.padding(start = inset), variants)
            }
        } else SettingHint(hint, settingHintStyle, variants = variants)
    }, trailing = trailing)
}

@Composable
private fun DiagnosticSetting() {
    val app = LocalContext.current.applicationContext
    val scope = rememberCoroutineScope()
    var choosing by rememberSaveable { mutableStateOf(false) }
    var exporting by remember { mutableStateOf(false) }
    var result by remember { mutableStateOf<Int?>(null) }
    fun failure(error: Throwable) {
        Diagnostics.warn(LogEvent.EXPORT, error)
        result = R.string.diagnostics_failed
    }
    val save = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/x-ndjson")) { uri ->
        choosing = false
        if (uri == null) return@rememberLauncherForActivityResult
        exporting = true
        scope.launch {
            try {
                val partial = withContext(Dispatchers.IO) {
                    require(listOf(uri).pickedDocuments() != null)
                    checkNotNull(app.contentResolver.openOutputStream(uri, "wt")).use(Diagnostics::exportTo)
                }
                result = if (partial) R.string.diagnostics_partial else R.string.diagnostics_saved
            } catch (cancel: kotlinx.coroutines.CancellationException) {
                throw cancel
            } catch (e: Exception) {
                failure(e)
            } finally {
                exporting = false
            }
        }
    }
    Setting(R.drawable.ic_download,
        tr(if (exporting) R.string.diagnostics_saving else R.string.diagnostics_export),
        tr(R.string.diagnostics_hint), Modifier.clickable(enabled = !choosing && !exporting) {
            if (!choosing && !exporting) {
                choosing = true
                result = null
                try { save.launch(tr(R.string.diagnostics_name)) }
                catch (e: RuntimeException) { choosing = false; failure(e) }
            }
        }, fullWidthSummary = true)
    result?.let { message ->
        Text(tr(message),
            Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)
                .semantics { liveRegion = LiveRegionMode.Polite },
            color = if (message == R.string.diagnostics_saved) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error,
            style = MaterialTheme.typography.bodyMedium)
    }
}

@Composable
private fun LanguageSetting() {
    val context = LocalContext.current
    val current = AppText.preference
    var open by rememberSaveable { mutableStateOf(false) }
    Setting(R.drawable.ic_language, tr(R.string.language), tr(current.title),
        Modifier.clickable { open = true })
    if (open) SettingsSheet(tr(R.string.language), { open = false }) {
        SettingsGroup {
            Column(Modifier.selectableGroup()) {
                for (choice in AppLanguage.entries) {
                    val selected = choice == current
                    Row(Modifier.fillMaxWidth().heightIn(min = 56.dp)
                        .selectable(selected, role = Role.RadioButton) {
                            open = false
                            if (!AppText.select(context, choice)) {
                                Toast.makeText(context, tr(R.string.language_failed), Toast.LENGTH_LONG).show()
                            }
                        }.padding(horizontal = 16.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        Text(tr(choice.title), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal)
                        SettingRadio(selected)
                    }
                }
            }
        }
    }
}
