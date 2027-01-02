package com.flitkin.bridge

import androidx.activity.compose.BackHandler
import androidx.annotation.DrawableRes
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineBreak
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import kotlin.math.roundToInt
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first

internal data class LocalFolders(
    val grants: List<FolderGrant>, val mode: FolderMode, val minutes: Long,
    val serving: Boolean = true, val lan: Boolean = true, val remote: Boolean = false
) {
    private val paused get() = mode == FolderMode.PAUSED && minutes == 0L

    private fun blocked(grant: FolderGrant): Int? = when {
        !grant.active(System.currentTimeMillis()) -> R.string.grant_expired
        paused && grant.frozen -> R.string.both_paused
        paused -> R.string.paused
        grant.frozen -> R.string.folder_paused
        !serving -> R.string.sharing_not_running
        !lan && !(remote && grant.tail) -> R.string.no_share_route
        else -> null
    }

    fun effective(grant: FolderGrant): String = tr(blocked(grant) ?: R.string.share_available)

    fun summary(compact: Boolean): String {
        if (grants.isEmpty()) return modeSummary(compact)
        val open = grants.count { blocked(it) == null }
        if (open == 0) {
            val reasons = grants.map(::blocked).distinct()
            return if (reasons.size == 1) effective(grants.first()) else
                tr(if (paused) R.string.paused else R.string.no_open_folders)
        }
        val status = if (open == grants.size) tr(R.string.share_available) else qty(R.plurals.open_folder_count, grants.size, open)
        return tr(R.string.detail_pair, status, modeSummary(compact))
    }

    val modeLabel get() = if (minutes > 0) qty(R.plurals.temporary_access_left, minutes) else mode.label
}

@Composable
internal fun FolderScreen(state: BridgeState, session: FolderSession, enable: () -> Unit, home: () -> Unit,
                         send: (SendSource.Document) -> Unit = {}) {
    val computers by Computers.all.collectAsStateWithLifecycle()
    val accepting by Outbox.ready.collectAsStateWithLifecycle()
    val browsing by Outbox.folderPeers.collectAsStateWithLifecycle()
    val peers = remember(computers, state, accepting, browsing) {
        state.copy(online = state.online + browsing).pairedStatuses(computers, accepting).filter { it.peer.permanent }
    }.inHomeOrder()
    val presence by Outbox.folderPresence.collectAsStateWithLifecycle()
    FolderWorkspace(state, peers, session, enable, home, presence, send)
}

internal fun nextFolderUpdate(temporary: Long, grants: List<FolderGrant>, now: Long): Long {
    var next = if (temporary > 0L) (temporary - 1L) % 60_000L + 1L else Long.MAX_VALUE
    for (grant in grants) if (grant.until > 0L) next = minOf(next, (grant.until - now).coerceAtLeast(1L))
    return next
}

private data class LocalFolderSnapshot(val rows: Map<String, LocalFolders>, val failed: Boolean = false)

@Composable
private fun localFolders(peers: List<PeerStatus>, revision: Int, enabled: Boolean,
                         session: FolderSession): LocalFolderSnapshot {
    val app = LocalContext.current.applicationContext
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val devices = peers.map { it.peer }
    val initial = remember { devices.mapNotNull { peer -> session.local[peer]?.let { peer.pin to it } }.toMap() }
    val folders by produceState(LocalFolderSnapshot(initial), devices, revision, lifecycle, enabled) {
        if (devices.isEmpty()) {
            session.local.clear()
            value = LocalFolderSnapshot(emptyMap())
            return@produceState
        }
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (isActive) {
                var next = Long.MAX_VALUE
                value = withContext(Dispatchers.IO) {
                    val rows = devices.mapNotNull { peer ->
                        val pin = peer.pin
                        try {
                            val grants = FolderShares.grants(app, pin)
                            val remaining = FolderShares.remainingMillis(pin)
                            next = minOf(next, nextFolderUpdate(remaining, grants, System.currentTimeMillis()))
                            pin to LocalFolders(grants, FolderShares.mode(app, pin), (remaining + 59_999L) / 60_000L)
                        } catch (e: CancellationException) {
                            throw e
                        } catch (e: Exception) {
                            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                            null
                        }
                    }.toMap()
                    LocalFolderSnapshot(rows, failed = rows.size != devices.size)
                }
                session.local.clear()
                for (peer in devices) {
                    val info = value.rows[peer.pin] ?: continue
                    if (info.minutes == 0L && info.grants.none { it.until > 0 }) session.local[peer] = info
                }
                if (next == Long.MAX_VALUE) break
                delay(next)
            }
        }
    }
    return folders
}

@Composable
internal fun FolderWorkspace(
    state: BridgeState, peers: List<PeerStatus>, session: FolderSession, enable: () -> Unit, home: () -> Unit,
    presence: Set<String> = emptySet(), send: (SendSource.Document) -> Unit = {},
    read: suspend (Computer) -> FolderPage = { FolderCall(it).run() }
) {
    val memory = session.memory
    val showingLocal = session.showingLocal
    var choosing by remember { mutableStateOf(false) }
    var edit by remember { mutableStateOf<FolderAction?>(null) }
    var revision by remember { mutableIntStateOf(0) }
    val pins = peers.map { it.peer.pin }
    val snapshot = localFolders(peers, revision, state.enabled, session)
    val serving by FolderShares.serviceEnabled.collectAsStateWithLifecycle()
    val local = snapshot.rows.mapValues { (pin, info) ->
        val peer = peers.firstOrNull { it.peer.pin == pin }?.peer
        info.copy(serving = state.enabled && serving, lan = peer?.lanAllowed == true,
            remote = peer?.route?.run { enabled && receive } == true && !peer.mobile)
    }
    var search by rememberSaveable { mutableStateOf(false) }
    var opened by remember { mutableStateOf<OpenFolder?>(null) }
    val current = opened?.let { selected -> peers.firstOrNull { it.peer.pin == selected.peer.pin && it.peer.route == selected.peer.route } }
    LaunchedEffect(current) { if (current == null) opened = null }
    SideEffect {
        val activePins = pins.toSet()
        session.summaries.keys.retainAll(activePins)
        session.folded.keys.removeAll { it !in activePins && !session.memory.isFolded(it) }
    }
    fun manage(action: FolderAction) {
        if (!showingLocal) memory.select(action.pin)
        edit = action
    }
    fun goBack() { session.showingLocal = false }
    BackHandler(showingLocal) { goBack() }
    LaunchedEffect(showingLocal, pins) {
        if (!showingLocal && session.shortcut && pins.isNotEmpty()) {
            val index = pins.indexOf(memory.read())
            session.shortcut = false
            if (index >= 0) session.scroll.scrollToItem(index + 2)
        }
    }
    val displayed = if (presence.isEmpty()) peers else peers.map { device ->
        if (state.hasFolderPresence(device.peer, presence) && device.connectedVia != state.localRoute)
            device.copy(online = true, connectedVia = state.localRoute)
        else device
    }
    val shared = if (showingLocal) displayed.mapNotNull { device ->
        local[device.peer.pin]?.takeIf { it.grants.isNotEmpty() }?.let { device to it }
    } else emptyList()
    val playing by VideoPlayback.active.collectAsStateWithLifecycle()
    val standby by VideoPlayback.standby.collectAsStateWithLifecycle()
    @Composable fun streamAction() {
        if (opened == null && playing == null) standby?.let { FolderStreamMenu(it, active = false) }
    }
    if (showingLocal) {
        BridgeHeader(tr(R.string.local_shares), onBack = ::goBack) {
            streamAction()
            if (shared.isNotEmpty()) {
                FilledTonalButton(onClick = { choosing = true }, contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                    colors = ButtonDefaults.filledTonalButtonColors(containerColor = folderContainerColor,
                        contentColor = folderColor)) {
                    Icon(painterResource(R.drawable.ic_add), tr(R.string.choose_access_device), Modifier.size(20.dp))
                    if (showRowIcons) {
                        Spacer(Modifier.width(6.dp))
                        Text(tr(R.string.add))
                    }
                }
            }
        }
        playing?.let { FolderStreamBar(it) }
        DownloadPanel()
        LocalShares(session.localScroll, shared, peers.isNotEmpty(),
            loaded = peers.all { it.peer.pin in local }, failed = snapshot.failed, retry = { revision++ },
            home = home, add = { choosing = true }, select = session::select, manage = ::manage)
    } else key(search) {
        val app = LocalContext.current.applicationContext
        val browsing = opened != null || LocalFolderDialog.current?.value == true
        val atTop by remember(session) { derivedStateOf { session.scroll.firstVisibleItemIndex == 0 } }
        val showFavorites = !search && !browsing && atTop
        val monitors = mutableMapOf<String, RemoteFolders>()
        val favorites = mutableListOf<SharedFavorite>()
        var pendingFavorites = 0
        displayed.forEachIndexed { index, device ->
            val peer = device.peer
            key(peer.pin) {
                val saved = if (showFavorites) FolderPlaces.rememberSavedPlaces(app, peer) else emptyList()
                if (saved.isNotEmpty()) {
                    val remote = rememberRemote(peers[index], device.online || device.canSend, state.enabled,
                        session, read, favorites = saved)
                    monitors[peer.pin] = remote
                    if (remote.loading && state.enabled && (peers[index].online || peers[index].canSend)) {
                        pendingFavorites += saved.size
                    }
                    remote.roots?.let { page ->
                        val roots = page.items.associateBy { it.id }
                        for (place in saved) {
                            val root = roots[place.grant] ?: continue
                            if (root.access != FolderAccess.DROP) {
                                favorites.add(SharedFavorite(peer, device.nameTag, root, page.route, place))
                            }
                        }
                    }
                }
            }
        }
        // Reserve geometry only. Favorite names and actions need freshly verified roots.
        val checking = browsing || pendingFavorites > 0
        val deviceProgress by foldProgress(session.devicesExpanded)
        val showDevices by remember(session) { derivedStateOf { session.devicesExpanded || deviceProgress > 0f } }
        // Keep lazy item heights stable so folding never starts reads for off-screen peers.
        val deviceMotion = Modifier.clipToBounds().graphicsLayer {
            alpha = deviceProgress
            translationY = (deviceProgress - 1f) * 12.dp.toPx()
        }
        FileSources(state, peers, session, snapshot.rows.values.flatMap { it.grants }, search, enable, send, read,
            close = { search = false }, favorites = {
                val total = pendingFavorites + favorites.size
                val minHeight = when {
                    !checking -> 0.dp
                    session.favoriteHeight >= 0 -> with(LocalDensity.current) { session.favoriteHeight.toDp() }
                    pendingFavorites > 0 && !session.favoritesExpanded -> 48.dp + favoriteSectionGap
                    pendingFavorites > 0 -> {
                        val slots = minOf(3, total)
                        val footer = if (total > 3) favoriteFooterHeight + DividerDefaults.Thickness else 0.dp
                        48.dp + 64.dp * slots + DividerDefaults.Thickness * (slots - 1) + footer + favoriteSectionGap
                    }
                    else -> 0.dp
                }
                Column(Modifier.heightIn(min = minHeight).onSizeChanged { session.favoriteHeight = it.height }) {
                    if (!browsing) key(favorites.isEmpty()) {
                        SharedFavorites(favorites, pendingFavorites, minHeight, session.favoritesExpanded,
                            toggle = { session.favoritesExpanded = !session.favoritesExpanded }) { item, start ->
                            memory.select(item.peer.pin)
                            opened = OpenFolder(item.peer, item.root, item.route, start)
                        }
                    }
                }
            }, header = {
                BridgeHeader(tr(R.string.shared)) {
                    streamAction()
                    IconButton({ search = true }) {
                        Icon(painterResource(R.drawable.ic_search), tr(R.string.search_all_files))
                    }
                    if (showRowIcons) Surface(
                        onClick = { session.showingLocal = true },
                        shape = CircleShape,
                        color = folderContainerColor,
                        contentColor = folderColor
                    ) {
                        Row(
                            Modifier.heightIn(min = 36.dp).padding(start = 12.dp, end = 8.dp, top = 6.dp, bottom = 6.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(tr(R.string.my_shares), style = MaterialTheme.typography.labelLarge,
                                fontWeight = FontWeight.Medium, maxLines = 1)
                            Icon(painterResource(R.drawable.chevron), null,
                                Modifier.padding(start = 2.dp).size(15.dp).rotate(-90f))
                        }
                    } else TextButton(
                        onClick = { session.showingLocal = true },
                        colors = ButtonDefaults.textButtonColors(contentColor = folderColor),
                        contentPadding = PaddingValues(start = 6.dp)
                    ) {
                        Text(tr(R.string.my_shares))
                        Icon(painterResource(R.drawable.chevron), null,
                            Modifier.padding(start = 4.dp).size(16.dp).rotate(-90f))
                    }
                }
                if (opened == null) {
                    playing?.let { FolderStreamBar(it) }
                    DownloadPanel()
                }
                if (snapshot.failed) ShareLoadError { revision++ }
            }) {
            item("devices") {
                FolderGroupTitle(tr(R.string.other_devices), peers.size, session.devicesExpanded,
                    Modifier.fillMaxWidth(), icon = R.drawable.ic_devices) {
                    session.devicesExpanded = !session.devicesExpanded
                }
            }
            if (!showDevices) return@FileSources
            if (peers.isEmpty()) item("no-peers") {
                val colors = MaterialTheme.colorScheme
                Surface(
                    Modifier.fillMaxWidth().then(deviceMotion),
                    shape = RoundedCornerShape(18.dp),
                    color = colors.surfaceContainer,
                    border = BorderStroke(0.75.dp, colors.outlineVariant)
                ) {
                    HeaderRow(Modifier.fillMaxWidth().padding(start = 14.dp, end = 6.dp, top = 6.dp, bottom = 6.dp), leading = {
                        Text(tr(R.string.no_trusted_devices), style = MaterialTheme.typography.bodyMedium,
                            color = colors.onSurfaceVariant)
                    }) { TextButton(home) { Text(tr(R.string.go_to_devices)) } }
                }
            }
            itemsIndexed(displayed, key = { _, device -> device.peer.pin }) { index, device ->
                val pin = device.peer.pin
                Box(Modifier.padding(top = if (index == 0) 0.dp else 8.dp).then(deviceMotion)) {
                    val remote = monitors[pin] ?: rememberRemote(peers[index], device.online || device.canSend,
                        state.enabled, session, read, paused = browsing)
                    CompositionLocalProvider(LocalFolderPalette provides device.peer.folderPalette) {
                        FolderDetails(device, state, local[pin], remote, enable,
                            expanded = !session.isDeviceFolded(pin),
                            toggle = { session.toggleDeviceFolded(pin) },
                            refresh = { session.setDeviceFolded(pin, false); memory.select(pin); remote.refresh() },
                            open = { item ->
                                memory.select(pin)
                                opened = OpenFolder(device.peer, item, remote.roots?.route)
                            }, manage = ::manage)
                    }
                }
            }
        }
    }
    if (choosing) FolderDeviceSheet(displayed, local, dismiss = { choosing = false }) { pin ->
        choosing = false
        manage(FolderAction(pin, FolderTool.Add))
    }
    edit?.let { action ->
        val status = peers.firstOrNull { it.peer.pin == action.pin }
        val peer = status?.peer
        if (peer == null) LaunchedEffect(action) { edit = null }
        else key(action) {
            FolderSharing(peer, state.enabled, action, local = local[peer.pin], nameTag = status.nameTag, onChanged = {
                if (!showingLocal) memory.select(peer.pin)
                session.local.remove(peer)
                revision++
                edit = null
            }, close = { edit = null })
        }
    }
    if (current != null) opened?.let { selected ->
        key(current.peer.pin, current.peer.route, selected.item.id) {
            FolderBrowser(current.peer, state.enabled, selected.item, { memory.select(current.peer.pin) },
                initialRoute = selected.route, start = selected.start) { opened = null }
        }
    }
}

private data class OpenFolder(val peer: Computer, val item: FolderItem, val route: String?, val start: SearchDestination? = null)

@Composable
private fun ShareLoadError(retry: () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = rowInset), verticalAlignment = Alignment.CenterVertically) {
        Text(tr(R.string.share_settings_read_failed), Modifier.weight(1f), color = MaterialTheme.colorScheme.error)
        TextButton(retry) { Text(tr(R.string.retry)) }
    }
}

@Composable
private fun ShareFolderButton(add: () -> Unit) {
    val description = tr(R.string.choose_access_device)
    Button(onClick = add, modifier = Modifier.heightIn(min = 48.dp).semantics { contentDescription = description }) {
        Icon(painterResource(R.drawable.ic_add), null, Modifier.size(20.dp))
        Spacer(Modifier.width(8.dp))
        Text(tr(R.string.share_a_folder), textAlign = TextAlign.Center)
    }
}

@Composable
internal fun LocalShares(
    scroll: LazyListState, shared: List<Pair<PeerStatus, LocalFolders>>, trusted: Boolean,
    loaded: Boolean, failed: Boolean, retry: () -> Unit, home: () -> Unit, add: () -> Unit,
    select: (String) -> Unit, manage: (FolderAction) -> Unit
) {
    val colors = MaterialTheme.colorScheme
    val dark = LocalAppearance.current.isDark()
    val empty = loaded && !failed && shared.isEmpty()
    LazyColumn(Modifier.fillMaxSize(), state = scroll,
        verticalArrangement = if (empty) Arrangement.Center else Arrangement.Top,
        contentPadding = PaddingValues(start = 12.dp, end = 12.dp, bottom = actionClearance)) {
        if (failed) item("error") { ShareLoadError(retry) }
        else if (!loaded) item("loading") { FolderReadProgress(Modifier.padding(horizontal = 12.dp)) }
        else if (empty) item("empty") {
            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                Column(Modifier.widthIn(max = 380.dp).padding(horizontal = 22.dp, vertical = 16.dp),
                    horizontalAlignment = Alignment.CenterHorizontally) {
                    LocalFolderIllustration()
                    Spacer(Modifier.height(if (showRowIcons) 20.dp else 10.dp))
                    Text(tr(R.string.no_local_shares), Modifier.semantics { heading() },
                        style = MaterialTheme.typography.titleLarge.copy(lineBreak = LineBreak.Heading), fontWeight = FontWeight.SemiBold,
                        textAlign = TextAlign.Center)
                    Text(tr(if (trusted) R.string.local_share_hint else R.string.trust_to_share),
                        Modifier.padding(top = 10.dp, bottom = 24.dp),
                        style = MaterialTheme.typography.bodyMedium.copy(lineBreak = LineBreak.Heading),
                        color = colors.onSurfaceVariant, textAlign = TextAlign.Center)
                    if (trusted) ShareFolderButton(add) else Button(onClick = home, modifier = Modifier.heightIn(min = 48.dp)) {
                        Icon(painterResource(R.drawable.ic_devices), null, Modifier.size(20.dp))
                        Spacer(Modifier.width(8.dp))
                        Text(tr(R.string.go_to_devices), textAlign = TextAlign.Center)
                    }
                }
            }
        }
        shared.forEach { (device, info) ->
            val pin = device.peer.pin
            item("peer.$pin") {
                CompositionLocalProvider(LocalFolderPalette provides device.peer.folderPalette) {
                    Surface(Modifier.fillMaxWidth().padding(top = 10.dp), shape = cardGroupShape(0, 2),
                        color = folderContainerColor) {
                        Row(Modifier.clickable(role = Role.Button) { select(pin) }
                            .padding(horizontal = 14.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                            if (showRowIcons) RowBadge(device.peer.icon, folderColor, 36.dp,
                                container = colors.surface.copy(alpha = if (dark) .45f else .75f))
                            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                DeviceTitle(device, compact = true, fontWeight = FontWeight.SemiBold)
                                Text(tr(R.string.detail_pair, device.folderStatus, qty(R.plurals.folder_count, info.grants.size)),
                                    style = MaterialTheme.typography.bodySmall, color = folderColor)
                            }
                            Icon(painterResource(R.drawable.chevron), null, Modifier.size(18.dp).rotate(-90f), tint = folderColor)
                        }
                    }
                }
            }
            itemsIndexed(info.grants, key = { _, it -> "$pin.${it.id}" }) { index, grant ->
                CompositionLocalProvider(LocalFolderPalette provides device.peer.folderPalette) {
                    Surface(Modifier.fillMaxWidth(), color = colors.surface) {
                        Column(Modifier.padding(horizontal = 14.dp)) {
                            if (index > 0) HorizontalDivider(Modifier.padding(start = folderDividerStart), color = colors.outlineVariant)
                            GrantRow(grant, info) { manage(FolderAction(pin, FolderTool.Manage, grant)) }
                        }
                    }
                }
            }
            item("actions.$pin") {
                Surface(Modifier.fillMaxWidth(), shape = cardGroupShape(1, 2),
                    color = if (dark) colors.surfaceContainer else colors.surfaceContainerHigh) {
                    Column {
                        HorizontalDivider(color = colors.outlineVariant)
                        Box(Modifier.padding(horizontal = 14.dp, vertical = 2.dp)) {
                            AccessControls(pin, info, manage)
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun FolderDeviceSheet(peers: List<PeerStatus>, local: Map<String, LocalFolders>,
                               dismiss: () -> Unit, choose: (String) -> Unit) {
    val colors = MaterialTheme.colorScheme
    TaskListSheet(tr(R.string.choose_share_target), dismiss) {
        item {
            Text(if (peers.isEmpty()) tr(R.string.no_trusted_devices) else tr(R.string.choose_offline_device),
                Modifier.padding(bottom = 12.dp), style = MaterialTheme.typography.bodyMedium,
                color = colors.onSurfaceVariant)
        }
        items(peers, key = { it.peer.pin }) { device ->
            val peer = device.peer
            val count = local[peer.pin]?.grants?.size
            Row(Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = tr(R.string.choose_local_folder)) {
                choose(peer.pin)
            }.heightIn(min = 72.dp).padding(vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                val dark = LocalAppearance.current.isDark()
                val palette = peer.folderPalette
                LeadingBadge(peer.icon, palette.icon(dark), deviceIconSize, container = palette.container(dark))
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    DeviceTitle(device)
                    val shares = if (count == null) tr(R.string.loading_share_count) else qty(R.plurals.folder_count, count)
                    AdaptiveLabel(tr(R.string.detail_pair, device.folderStatus, shares),
                        tr(R.string.detail_lines, device.folderStatus, shares),
                        MaterialTheme.typography.bodySmall.copy(color = colors.onSurfaceVariant))
                }
                Icon(painterResource(R.drawable.chevron), null, Modifier.size(20.dp).rotate(-90f), tint = colors.secondary)
            }
        }
    }
}

private class RemoteFolders(previous: FolderSummary?, checkingFavorites: Boolean) {
    var summary by mutableStateOf(previous)
    var roots by mutableStateOf<FolderPage?>(null)
    var error by mutableStateOf<UiMessage?>(null)
    var loading by mutableStateOf(checkingFavorites)
    var revision by mutableIntStateOf(0)
    fun refresh() { revision++ }
}

@Composable
private fun rememberRemote(device: PeerStatus, present: Boolean, enabled: Boolean, session: FolderSession,
                           read: suspend (Computer) -> FolderPage, favorites: List<FolderPlace> = emptyList(),
                           paused: Boolean = false): RemoteFolders {
    val peer = device.peer
    val available by rememberUpdatedState(device.online || device.canSend)
    val remote = remember(peer.pin, peer.route, enabled, present) {
        RemoteFolders(session.summaries[peer.pin]?.takeIf { enabled && available && it.peer === peer },
            checkingFavorites = enabled && available && favorites.isNotEmpty())
    }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val suspended by rememberUpdatedState(paused)
    val currentFavorites by rememberUpdatedState(favorites)
    val hasFavorites = favorites.isNotEmpty()
    suspend fun load(refreshing: Boolean = false) {
        if (!refreshing) {
            remote.loading = true
            remote.roots = null
        }
        remote.error = null
        try {
            val result = read(peer)
            currentCoroutineContext().ensureActive()
            val roots = result.items.filter { it.directory }
            val message = when {
                roots.isNotEmpty() -> null
                result.route == "Tailscale" -> msg(R.string.no_remote_shares)
                else -> msg(R.string.no_available_shares)
            }
            val summary = FolderSummary(peer, roots.map { it.name to it.access }, message)
            remote.roots = result.copy(items = roots)
            remote.summary = summary
            session.summaries[peer.pin] = summary
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            currentCoroutineContext().ensureActive()
            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
            session.summaries.remove(peer.pin)
            remote.roots = null
            remote.summary = null
            remote.error = (e as? FolderError)?.detail ?: msg(R.string.shared_read_failed)
        } finally { remote.loading = false }
    }
    LaunchedEffect(remote, remote.revision, hasFavorites, lifecycle) {
        if (!enabled || !present) session.summaries.remove(peer.pin)
        if (!enabled) return@LaunchedEffect
        if (!available && remote.revision == 0) {
            snapshotFlow { available }.first { it }
        }
        if (suspended) snapshotFlow { suspended }.first { !it }
        if (!hasFavorites) load() else lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            try {
                load()
                while (isActive && present && remote.roots?.items?.any { root ->
                    root.access != FolderAccess.DROP && currentFavorites.any { it.grant == root.id }
                } == true) {
                    delay(FOLDER_ACCESS_CHECK_MS)
                    load(refreshing = true)
                }
            } finally { remote.roots = null }
        }
    }
    return remote
}

@Composable
internal fun FolderReadProgress(modifier: Modifier) {
    var slow by remember { mutableStateOf(false) }
    LaunchedEffect(Unit) {
        delay(300)
        slow = true
    }
    if (slow) LinearProgressIndicator(modifier.fillMaxWidth())
}

private val PeerStatus.folderStatus get() = when {
    online -> connectedVia?.let { tr(R.string.connected_by, it.historyLabel()) } ?: tr(R.string.online)
    canSend -> tr(R.string.on_demand)
    else -> tr(R.string.offline)
}

internal val folderRowIndent @Composable get() = if (showRowIcons) 12.dp else 8.dp
internal val folderIconWidth = 30.dp
internal val folderDividerStart @Composable get() = if (showRowIcons) folderRowIndent + folderIconWidth + 10.dp else folderRowIndent

@Composable
private fun foldProgress(expanded: Boolean) =
    animateFloatAsState(if (expanded) 1f else 0f, tween(200), label = "Folder disclosure")

@Composable
internal fun FolderFold(expanded: Boolean, content: @Composable ColumnScope.() -> Unit) {
    val progress by foldProgress(expanded)
    if (!expanded && progress == 0f) return
    Column(Modifier.clipToBounds().layout { measurable, constraints ->
        val body = measurable.measure(constraints)
        layout(body.width, (body.height * progress).roundToInt()) {
            body.placeWithLayer(0, 0) { alpha = progress }
        }
    }, content = content)
}

@Composable
internal fun FolderGroupTitle(
    title: String, count: Int, expanded: Boolean, modifier: Modifier = Modifier,
    @DrawableRes icon: Int? = null, iconTint: Color = MaterialTheme.colorScheme.onSurfaceVariant,
    toggle: () -> Unit
) {
    Row(modifier.clip(RoundedCornerShape(14.dp)).semantics {
        heading()
        stateDescription = tr(if (expanded) R.string.expanded else R.string.collapsed)
    }.clickable(interactionSource = null, indication = ripple(color = MaterialTheme.colorScheme.outline),
        role = Role.Button, onClickLabel = tr(if (expanded) R.string.collapse else R.string.expand),
        onClick = toggle).heightIn(min = 48.dp).padding(horizontal = 6.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        if (icon != null && showRowIcons) Icon(painterResource(icon), null, Modifier.size(18.dp), tint = iconTint)
        Text(title, Modifier.weight(1f, fill = false),
            style = if (showRowIcons) MaterialTheme.typography.titleMedium else MaterialTheme.typography.titleSmall)
        if (count > 0) Surface(shape = CircleShape, color = MaterialTheme.colorScheme.surfaceContainerHigh) {
            Text(count.toString(), Modifier.padding(horizontal = 7.dp, vertical = 1.dp),
                style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        FoldArrow(expanded)
    }
}

@Composable
private fun FoldArrow(expanded: Boolean) {
    val progress by foldProgress(expanded)
    Icon(painterResource(R.drawable.chevron), null, Modifier.size(16.dp).graphicsLayer { rotationZ = progress * 180f },
        tint = MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
private fun FolderDetails(device: PeerStatus, state: BridgeState, local: LocalFolders?, remote: RemoteFolders,
                          enable: () -> Unit, expanded: Boolean, toggle: () -> Unit,
                          refresh: () -> Unit, open: (FolderItem) -> Unit, manage: (FolderAction) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val labels = remote.summary?.labels.orEmpty()
    var deviceInfo by remember(device.peer) { mutableStateOf(false) }
    if (deviceInfo) TaskListSheet(tr(R.string.device_details), { deviceInfo = false }) {
        item { DeviceDetails(device.peer, changed = false) }
    }
    val compact = state.enabled && !device.online && !device.canSend && !remote.loading &&
        remote.summary == null && remote.error == null
    val background = if (compact) colors.surfaceContainer else colors.surface
    val route = if (showRowIcons && device.online) device.connectedVia?.historyLabel() else null
    Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = background,
        contentColor = if (compact) colors.onSurfaceVariant else colors.onSurface,
        border = if (compact) BorderStroke(0.75.dp, colors.outlineVariant) else null) {
        Column {
            Box {
                Row(Modifier.fillMaxWidth().heightIn(min = 66.dp).padding(start = folderRowIndent, top = 4.dp, bottom = 4.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    Row(Modifier.weight(1f).heightIn(min = 56.dp).clip(RoundedCornerShape(14.dp)).semantics {
                        if (!compact) {
                            val fold = tr(if (expanded) R.string.expanded else R.string.collapsed)
                            stateDescription = if (route == null) fold else tr(R.string.detail_pair, tr(R.string.connected), fold)
                        }
                    }.combinedClickable(interactionSource = null, indication = ripple(color = colors.outline),
                        role = Role.Button, onLongClickLabel = tr(R.string.device_details),
                        onLongClick = { deviceInfo = true }, onClickLabel = tr(when {
                            compact -> R.string.device_details
                            expanded -> R.string.collapse
                            else -> R.string.expand
                        }), onClick = { if (compact) deviceInfo = true else toggle() }),
                        verticalAlignment = Alignment.CenterVertically) {
                        if (showRowIcons) DeviceBadge(device, background, size = 36.dp)
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            DeviceTitle(device, compact = true, fontWeight = FontWeight.SemiBold)
                            val status = if (compact) tr(R.string.offline_manage) else route ?: device.folderStatus
                            val summary = if (!compact && !expanded && labels.isNotEmpty())
                                tr(R.string.detail_pair, status, qty(R.plurals.shared_folder_count, labels.size)) else status
                            Text(summary, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                        }
                        if (!compact) FoldArrow(expanded)
                    }
                    FolderDeviceActions(device, local, state.enabled && !remote.loading, refresh, manage)
                }
                if (remote.loading) key(remote) { FolderReadProgress(Modifier.align(Alignment.BottomCenter)) }
            }
            if (compact) return@Column
            FolderFold(expanded) {
                HorizontalDivider(Modifier.padding(horizontal = 12.dp), color = colors.outlineVariant)
                if (!state.enabled) {
                    Row(Modifier.padding(horizontal = folderRowIndent), verticalAlignment = Alignment.CenterVertically) {
                        Text(tr(R.string.enable_to_browse), Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
                        TextButton(enable, enabled = !state.busy) { Text(tr(R.string.enable_bridge)) }
                    }
                } else if (labels.isEmpty()) {
                    val status = remote.error ?: remote.summary?.message
                    Box(Modifier.heightIn(min = 50.dp).padding(horizontal = folderRowIndent), contentAlignment = Alignment.CenterStart) {
                        if (status != null) Text(status.render(), Modifier.padding(vertical = 8.dp),
                            style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                    }
                } else Column(Modifier.padding(start = folderRowIndent, end = 12.dp)) {
                    labels.forEachIndexed { index, (name, access) ->
                        if (index > 0) HorizontalDivider(Modifier.padding(start = folderDividerStart), color = colors.outlineVariant)
                        val item = remote.roots?.items?.getOrNull(index)
                        var info by remember(item) { mutableStateOf(false) }
                        DirectoryRow(name, access, enabled = item != null,
                            accessLabel = if (access == FolderAccess.ADD) tr(R.string.can_add) else access.label,
                            onLongClick = { info = true }) { item?.let(open) }
                        if (info && item != null) TaskListSheet(tr(R.string.folder_details), { info = false }) {
                            item {
                                val title = device.peer.name + device.nameTag?.let { " $it" }.orEmpty()
                                Text(name, style = MaterialTheme.typography.titleMedium)
                                Text(tr(R.string.device_value, title), Modifier.padding(top = 12.dp))
                                Text(tr(R.string.access_value, access.label), Modifier.padding(vertical = 8.dp))
                                Text(tr(when (access) {
                                    FolderAccess.READ -> R.string.read_description
                                    FolderAccess.ADD -> R.string.add_description
                                    FolderAccess.DROP -> R.string.drop_description
                                }), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                                Button({ info = false; open(item) }, Modifier.fillMaxWidth().padding(top = 16.dp)) {
                                    Text(tr(R.string.open_folder))
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun LocalFolders.modeSummary(compact: Boolean): String = when {
    minutes > 0 -> if (compact) qty(R.plurals.time_left, minutes) else modeLabel
    mode == FolderMode.PAUSED -> tr(if (compact) R.string.sharing_paused else R.string.paused)
    mode == FolderMode.RUNNING -> if (compact) tr(R.string.running_background) else tr(R.string.while_running_background)
    else -> if (compact) tr(R.string.foreground_only) else modeLabel
}

private enum class FolderPanel { Actions, Shares }

@Composable
internal fun FolderDeviceActions(device: PeerStatus, local: LocalFolders?, canRefresh: Boolean,
                                 refresh: () -> Unit, manage: (FolderAction) -> Unit) {
    val pin = device.peer.pin
    val title = device.nameTag?.let { "${device.peer.name} $it" } ?: device.peer.name
    var panel by remember(pin) { mutableStateOf<FolderPanel?>(null) }
    val colors = MaterialTheme.colorScheme
    IconButton({ panel = FolderPanel.Actions }, modifier = Modifier.size(48.dp)) {
        Icon(painterResource(R.drawable.ic_more), tr(R.string.more_for_named, title),
            Modifier.size(20.dp), tint = colors.onSurfaceVariant)
    }
    if (panel == FolderPanel.Actions) TaskListSheet(title, { panel = null }) {
        item {
            Text(if (!device.online && !device.canSend) tr(R.string.offline_grant) else device.folderStatus,
                Modifier.padding(bottom = 12.dp), style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
            HorizontalDivider(color = colors.outlineVariant)
            SheetActionRow(R.drawable.ic_refresh, colors.secondary, tr(R.string.refresh_shared),
                tr(R.string.refresh_shared_hint), enabled = canRefresh) {
                panel = null
                refresh()
            }
            HorizontalDivider(color = colors.outlineVariant)
            SheetActionRow(R.drawable.ic_share_direction, folderColor, tr(R.string.shared_by_me),
                tr(R.string.shared_by_me_hint), enabled = local != null) { panel = FolderPanel.Shares }
        }
    }
    if (panel != FolderPanel.Shares || local == null) return
    TaskListSheet(title, { panel = null }) {
        item {
            Text(tr(R.string.local_access), style = MaterialTheme.typography.titleMedium)
            Text(local.summary(compact = false), style = MaterialTheme.typography.bodyMedium)
            AccessControls(pin, local, manage)
            FilledTonalButton({ manage(FolderAction(pin, FolderTool.Add)) }) {
                Icon(painterResource(R.drawable.ic_add), null, Modifier.size(18.dp))
                Text(tr(R.string.add))
            }
        }
        items(local.grants, key = { it.id }) { grant ->
            GrantRow(grant, local) { manage(FolderAction(pin, FolderTool.Manage, grant)) }
        }
    }
}

@Composable
private fun AccessControls(pin: String, local: LocalFolders, manage: (FolderAction) -> Unit) {
    val colors = MaterialTheme.colorScheme
    HeaderRow(Modifier.fillMaxWidth(), leading = {
        Row(Modifier.clickable(role = Role.Button, onClickLabel = tr(R.string.change_availability)) {
            manage(FolderAction(pin, FolderTool.Mode))
        }.heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (showRowIcons) Icon(painterResource(R.drawable.ic_settings), null, Modifier.size(18.dp), tint = colors.secondary)
            Text(local.modeSummary(compact = true), Modifier.weight(1f, fill = false), style = MaterialTheme.typography.labelMedium)
            Icon(painterResource(R.drawable.chevron), null, Modifier.size(14.dp), tint = colors.secondary)
        }
    }) {
        TextButton({ manage(FolderAction(pin, FolderTool.Log)) }) {
            if (showRowIcons) {
                Icon(painterResource(R.drawable.ic_history), null, Modifier.size(16.dp))
                Spacer(Modifier.width(4.dp))
            }
            Text(tr(R.string.access_history), style = MaterialTheme.typography.labelMedium)
        }
    }
}

@Composable
private fun GrantRow(grant: FolderGrant, local: LocalFolders, onClick: () -> Unit) {
    DirectoryRow(grant.name, grant.access, detail = {
        val status = local.effective(grant)
        val scope = grant.summary()
        AdaptiveLabel(tr(R.string.detail_pair, status, scope), tr(R.string.detail_lines, status, scope),
            MaterialTheme.typography.bodySmall.copy(color = MaterialTheme.colorScheme.onSurfaceVariant))
    }, onClick = onClick)
}

@Composable
internal fun DirectoryRow(name: String, access: FolderAccess?, enabled: Boolean = true,
                         accessLabel: String = access?.label.orEmpty(), onLongClick: (() -> Unit)? = null,
                         detail: @Composable () -> Unit = {}, trailing: (@Composable () -> Unit)? = null, onClick: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    @Composable fun label() {
        Text(name, Modifier.padding(end = 6.dp), style = MaterialTheme.typography.bodyLarge.copy(fontSize = 15.sp),
            fontWeight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
    @Composable fun chevron() {
        Icon(painterResource(R.drawable.chevron), null, Modifier.size(16.dp).rotate(-90f), tint = colors.secondary)
    }
    Row(Modifier.fillMaxWidth().combinedClickable(enabled = enabled, role = Role.Button,
        onLongClickLabel = tr(R.string.view_folder_details), onLongClick = onLongClick, onClick = onClick).heightIn(min = 52.dp)
        .padding(start = folderRowIndent, top = 7.dp, bottom = 7.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        if (showRowIcons) Icon(painterResource(R.drawable.ic_folder), null,
            Modifier.width(folderIconWidth).height(20.dp), tint = folderColor)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            if (access == null) label() else FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween,
                verticalArrangement = Arrangement.spacedBy(4.dp), itemVerticalAlignment = Alignment.CenterVertically) {
                label()
                AccessBadge(access, accessLabel)
            }
            detail()
        }
        if (trailing != null) trailing() else chevron()
    }
}

@Composable
private fun AccessBadge(access: FolderAccess, label: String) {
    val colors = MaterialTheme.colorScheme
    val tint = when (access) {
        FolderAccess.READ -> colors.secondary
        FolderAccess.ADD -> colors.tertiary
        FolderAccess.DROP -> if (LocalAppearance.current.isDark()) androidx.compose.ui.graphics.Color(0xffffca7a)
            else androidx.compose.ui.graphics.Color(0xff92400e)
    }
    Surface(shape = CircleShape, color = tint.copy(alpha = .09f), contentColor = tint) {
        Text(label, Modifier.padding(horizontal = 8.dp, vertical = 3.dp), style = MaterialTheme.typography.labelSmall)
    }
}
