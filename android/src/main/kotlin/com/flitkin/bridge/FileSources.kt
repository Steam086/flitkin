package com.flitkin.bridge

import android.net.Uri
import android.os.SystemClock
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleStartEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.*

@Composable
internal fun FileSources(state: BridgeState, peers: List<PeerStatus>, session: FolderSession,
                         shares: List<FolderGrant>, focusSearch: Boolean,
                         enable: () -> Unit, send: (SendSource.Document) -> Unit,
                         read: suspend (Computer) -> FolderPage, close: () -> Unit,
                         header: @Composable () -> Unit, favorites: @Composable () -> Unit,
                         locations: LazyListScope.() -> Unit) {
    val context = LocalContext.current
    val app = context.applicationContext
    val focus = LocalFocusManager.current
    val field = remember { FocusRequester() }
    val scroll = rememberLazyListState()
    var input by remember { mutableStateOf(TextFieldValue()) }
    var revision by remember { mutableIntStateOf(0) }
    val path = remember { mutableStateListOf<LocalDirectory>() }
    val folder = path.lastOrNull()
    var located by remember { mutableStateOf<LocalListing?>(null) }
    var resolving by remember { mutableStateOf<Job?>(null) }
    var problem by remember(input.text, folder, revision) { mutableStateOf<UiMessage?>(null) }
    var choosing by rememberSaveable { mutableStateOf(false) }
    var pending by remember { mutableStateOf<Uri?>(null) }
    var options by remember { mutableStateOf<Uri?>(null) }
    var removing by remember { mutableStateOf<Uri?>(null) }
    var saving by remember { mutableStateOf(false) }
    var started by remember { mutableStateOf(false) }
    var trimmed by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val query = input.text.trim().takeIf { it.removePrefix("?").isNotBlank() }.orEmpty()
    val requested = query.isNotEmpty()
    val trusted = peers.filter { it.peer.permanent }
    var selection by remember { mutableStateOf(FileSearchScope()) }
    val selected = trusted.filter { it.peer.pin in selection.pins }
    val active = selection.copy(pins = selected.map { it.peer.pin }.toSet())
    if (active != selection) SideEffect { selection = active }
    val tasks = remember { FileSearchTasks() }
    val results = remember(query, active) { FileResultState() }
    val roots by produceState<List<Uri>?>(null, revision) {
        val saved = withContext(Dispatchers.IO) { PrivateFolders.trees(app) }
        session.trees = saved
        value = saved
    }
    val trees = roots ?: session.trees.orEmpty()
    val display = rememberFolderDisplay()
    val viewerKey = folder to input.text
    val picker = remember(context, viewerKey, started) { FileAppPicker(context) }
    val player = rememberFolderPlayer(viewerKey, display)
    val currentDisplay = rememberUpdatedState(display)
    val viewer = remember(player, picker) { LocalViewer(context, picker, player, scope, currentDisplay) }
    DisposableEffect(viewer) { onDispose { viewer.cancel() } }
    val created = remember(trees, revision, requested) { SystemClock.elapsedRealtime() }
    fun overlap(tree: Uri) = shares.any { tree.overlapsTree(it.tree) }
    fun update(tree: Uri, remove: Boolean, allowOverlap: Boolean = false) {
        if (saving) return
        saving = true
        problem = null
        scope.launch {
            try {
                val saved = withContext(Dispatchers.IO) {
                    if (remove) {
                        PrivateFolders.forget(app, tree)
                        true
                    } else PrivateFolders.add(app, tree, allowOverlap)
                }
                if (saved) {
                    session.localThumbnails.evictAll()
                    if (!remove) session.localExpanded = true
                    revision++
                } else pending = tree
            } catch (e: Exception) {
                ensureActive()
                problem = (e as? FolderError)?.detail ?: msg(if (remove) R.string.local_save_failed else R.string.select_local)
            } finally { saving = false }
        }
    }
    if (choosing) ProtectActivity()
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
        choosing = false
        if (uri != null) update(uri, false)
    }
    fun choose() {
        choosing = true
        runCatching { launcher.launch(null) }.onFailure {
            choosing = false
            problem = msg(R.string.folder_picker_failed)
        }
    }
    fun back() {
        when {
            resolving != null -> resolving?.cancel()
            viewer.busy -> viewer.cancel()
            path.isNotEmpty() -> path.removeAt(path.lastIndex)
            else -> close()
        }
    }
    BackHandler(focusSearch || folder != null) { back() }
    val cache = remember(folder?.tree, session.localThumbnails) {
        folder?.let { LocalDirectoryCache(it.tree, thumbnails = session.localThumbnails) }
    }
    LifecycleStartEffect(Unit) {
        started = true
        onStopOrDispose { started = false; resolving?.cancel() }
    }
    ObserveFolderMemory {
        cache?.clear()
        if (requested) trimmed = true
    }
    LaunchedEffect(focusSearch) { if (focusSearch) field.requestFocus() }
    fun activate(tree: Uri, row: SearchName, action: SearchAction) {
        if (viewer.busy || resolving != null || folder != null) return
        problem = null
        focus.clearFocus()
        if (action == SearchAction.SEND) return viewer.send(LocalDocument(tree, row), send)
        val item = row.localItem(0)
        if (!row.directory && action != SearchAction.LOCATE && !item.inMediaStrip(true)) {
            val list = LocalListing(app, tree, row.parent, LocalSnapshot(listOf(item)))
            return viewer.openResult(list, action)
        }
        val job = scope.launch(start = CoroutineStart.LAZY) {
            try {
                val root = LocalDirectory(tree)
                val lookup = LocalSearchView(app, listOf(root), LocalDirectoryCache(tree, thumbnails = session.localThumbnails))
                val match = lookup.locate(row, display.order, showParent = action == SearchAction.LOCATE)
                ensureActive()
                viewer.openResult(match, action) {
                    located = it.listing
                    path.addAll(it.path)
                }
            } catch (e: Exception) {
                ensureActive()
                problem = msg(R.string.search_changed)
            } finally { resolving = null }
        }
        resolving = job
        job.start()
    }
    val history = remember(cache) { FolderHistory<LocalDirectory, LocalSearchView>(if (focusSearch) path.size else 0) }
    // Reopening the folder dialog on top of a paused movie would hide its controls.
    if (cache != null && (started || viewer.playing)) {
        LocalBrowser(path, display, viewer, started, cache, history, located, send, ::back)
        SideEffect { located = null }
    }
    viewer.Dialogs(started)
    picker.Sheet()
    if (folder != null && !focusSearch) return
    if (!focusSearch) header()
    problem?.let { SourceNotice(it.render()) }
    viewer.Notice()
    Column(Modifier.fillMaxSize().imePadding()) {
        if (focusSearch) BridgeSearchHeader(input, { next ->
            if (next.text.encodeToByteArray().size <= SEARCH_QUERY_BYTES) {
                if (next.text != input.text) {
                    resolving?.cancel()
                    viewer.cancel()
                    if (SystemClock.elapsedRealtime() - created >= SEARCH_TTL_MS) revision++
                    scroll.requestScrollToItem(0)
                }
                input = next
            }
        }, tr(R.string.search_files), field, ::back) {
            IconButton({ resolving?.cancel(); viewer.cancel(); trimmed = false; revision++ }) {
                Icon(painterResource(R.drawable.ic_refresh), tr(R.string.refresh_index))
            }
        }
        if (focusSearch) FileScopeButton(active, trusted, state, enable) {
            if (active != it) {
                resolving?.cancel()
                viewer.cancel()
                selection = it
                scroll.requestScrollToItem(0)
            }
        }
        if (saving || resolving != null) LinearProgressIndicator(Modifier.fillMaxWidth())
        if (!focusSearch) LazyColumn(Modifier.padding(bottom = actionClearance), state = session.scroll,
            contentPadding = PaddingValues(horizontal = 12.dp)) {
            item("local") {
                favorites()
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    FolderGroupTitle(tr(R.string.local_folders), trees.size, session.localExpanded,
                        Modifier.weight(1f), icon = R.drawable.ic_phone) {
                        session.localExpanded = !session.localExpanded
                    }
                    TextButton(::choose, enabled = !choosing && !saving,
                        contentPadding = PaddingValues(horizontal = if (showRowIcons) 12.dp else 2.dp, vertical = 8.dp)) {
                        if (showRowIcons) {
                            Icon(painterResource(R.drawable.ic_add), null, Modifier.size(18.dp))
                            Spacer(Modifier.width(4.dp))
                        }
                        Text(tr(R.string.add_local_folder))
                    }
                }
                FolderFold(session.localExpanded) {
                    if (trees.isEmpty() && (roots != null || session.trees != null)) {
                        val colors = MaterialTheme.colorScheme
                        if (showRowIcons) Surface(
                            Modifier.fillMaxWidth(),
                            shape = RoundedCornerShape(18.dp),
                            color = colors.surfaceContainer,
                            border = BorderStroke(0.75.dp, colors.outlineVariant)
                        ) {
                            Row(
                                Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                Icon(painterResource(R.drawable.ic_folder), null, Modifier.size(20.dp),
                                    tint = colors.onSurfaceVariant)
                                Text(
                                    tr(R.string.local_folders_hint),
                                    Modifier.weight(1f),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.onSurfaceVariant
                                )
                            }
                        } else Text(
                            tr(R.string.local_folders_hint),
                            Modifier.padding(horizontal = 6.dp),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant
                        )
                    }
                    if (trees.isNotEmpty()) Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp)) {
                        Column {
                            trees.forEachIndexed { index, tree ->
                                val name = tree.folderName()
                                if (index != 0) HorizontalDivider(
                                    Modifier.padding(start = folderDividerStart),
                                    color = MaterialTheme.colorScheme.outlineVariant
                                )
                                val enabled = !saving && roots != null
                                DirectoryRow(name, access = null, enabled = enabled, onLongClick = { options = tree }, detail = {
                                    Text(Destination.storageParentLabel(tree), style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1,
                                        overflow = TextOverflow.StartEllipsis)
                                    if (overlap(tree)) Text(tr(R.string.local_overlap), color = MaterialTheme.colorScheme.error)
                                }, trailing = {
                                    IconButton({ options = tree }, modifier = Modifier.size(48.dp), enabled = enabled) {
                                        Icon(painterResource(R.drawable.ic_more), tr(R.string.more_actions, name),
                                            Modifier.size(20.dp), tint = MaterialTheme.colorScheme.onSurfaceVariant)
                                    }
                                }) { path.add(LocalDirectory(tree)) }
                            }
                        }
                    }
                }
                Spacer(Modifier.height(8.dp))
            }
            locations()
        } else if (active.count == 0) {
            SourceNotice(tr(R.string.search_empty_scope))
        } else if (!requested) {
            SourceNotice(tr(if (active == FileSearchScope()) R.string.local_search_hint else R.string.search_selected_hint))
        } else if (trimmed) SourceNotice(tr(R.string.memory_index_cleared))
        else if (started && (!active.local || roots != null)) key(revision) {
            FileResults(state.enabled, selected, session, if (active.local) trees else emptyList(), active.history,
                query, results, scroll, tasks, read,
                folder != null, resolving != null || viewer.paused, ::activate)
        }
    }
    pending?.let { tree ->
        BridgeConfirmDialog({ pending = null }, tree.folderName(), tr(R.string.add_local_folder), {
            pending = null
            update(tree, false, allowOverlap = true)
        }) { Text(tr(R.string.local_overlap)) }
    }
    options?.let { tree ->
        TaskListSheet(tree.folderName(), { options = null }) {
            item {
                val colors = MaterialTheme.colorScheme
                Text(Destination.storageLabel(tree), Modifier.padding(bottom = 12.dp),
                    style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                Text(tr(R.string.access_value, FolderAccess.READ.label), style = MaterialTheme.typography.bodyMedium)
                if (overlap(tree)) Text(tr(R.string.local_overlap), color = colors.error)
                Button({ options = null; path.add(LocalDirectory(tree)) }, Modifier.fillMaxWidth().padding(vertical = 12.dp)) {
                    Text(tr(R.string.open_folder))
                }
                HorizontalDivider(color = colors.outlineVariant)
                SheetActionRow(R.drawable.ic_remove_circle, colors.onSurfaceVariant, tr(R.string.remove_from_list),
                    tr(R.string.remove_keeps_files), enabled = !saving) {
                    options = null
                    removing = tree
                }
            }
        }
    }
    removing?.let { tree ->
        BridgeConfirmDialog({ removing = null }, tr(R.string.remove_local_folder, tree.folderName()), tr(R.string.remove), {
            removing = null
            update(tree, true)
        }) { Text(tr(R.string.remove_local_details)) }
    }
}

@Composable
private fun SourceNotice(message: String) {
    Text(message, Modifier.padding(horizontal = rowInset, vertical = 12.dp),
        style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
private fun FileResult(row: SearchName, pattern: IntArray, location: String, local: Boolean, enabled: Boolean,
                       highlighted: Boolean, choose: (SearchAction) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val kind = remember(row.name) { historyFileKind(row.name) }
    val action = tr(row.primaryLabel(local))
    val open = { choose(SearchAction.DEFAULT) }
    var info by remember(row, location) { mutableStateOf(false) }
    val background = if (highlighted) colors.secondaryContainer else colors.surface
    Row(Modifier.fillMaxWidth().background(background)
        .combinedClickable(enabled = enabled, role = Role.Button, onClickLabel = action, onClick = open,
            onLongClickLabel = tr(R.string.view_details), onLongClick = { info = true })
        .heightIn(min = 64.dp).padding(start = 12.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        if (showRowIcons) Icon(painterResource(if (row.directory) R.drawable.ic_folder else kind.icon), null,
            Modifier.padding(end = 10.dp).size(22.dp),
            tint = if (row.directory) folderColor else kind.palette.icon(LocalAppearance.current.isDark()))
        Column(Modifier.weight(1f).padding(horizontal = 4.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(searchHitLabel(row, pattern), Modifier.heightIn(min = 52.dp).wrapContentHeight(),
                maxLines = 2, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.bodyLarge,
                fontWeight = FontWeight.Medium)
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.weight(1f)) {
                    ResultPath(row.parent.removePrefix("/"), enabled) { choose(SearchAction.LOCATE) }
                }
                if (!row.directory) Text(formatSize(row.size), style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant)
            }
        }
        if (!row.directory && local) IconButton({ choose(SearchAction.SEND) }, Modifier.size(48.dp), enabled = enabled) {
            Icon(painterResource(R.drawable.ic_send), tr(R.string.send_local_file, row.name),
                Modifier.size(20.dp), tint = folderColor)
        }
        SearchResultMenu(row, enabled, local, row.displayItem().previewable || local && row.localItem(0).inMediaStrip(true), choose)
    }
    if (info) EntryDetails(row, location + row.parent, action, { info = false }, open)
}

private const val COLLAPSED_RESULTS = 5

private class FileResultState {
    val expanded = mutableStateMapOf<Any, Boolean>()
    var lastOpened by mutableStateOf<Pair<Any, SearchName>?>(null)
}

private data class RemoteHit(val source: RemoteFileResults, val row: SearchName, val action: SearchAction)

private class DeviceSearch {
    var results by mutableStateOf<DeviceResults?>(null)
    var error by mutableStateOf<UiMessage?>(null)
    var locating by mutableStateOf<RemoteHit?>(null)
    var destination by mutableStateOf<Pair<RemoteFileResults, SearchDestination>?>(null)
    var retry by mutableIntStateOf(0)
}

@Composable
private fun rememberDeviceSearch(peer: Computer, available: Boolean, query: String, tasks: FileSearchTasks,
                                 read: suspend (Computer) -> FolderPage, session: FolderSession,
                                 order: FolderOrder): DeviceSearch {
    val search = remember(peer, available, query) { DeviceSearch() }
    LaunchedEffect(search, search.retry) {
        if (!available) return@LaunchedEffect
        try {
            search.results = tasks.search(peer, query, read)
        } catch (e: Exception) {
            ensureActive()
            search.error = (e as? FolderError)?.detail ?: msg(R.string.refresh_search)
        }
    }
    val results = search.results
    LaunchedEffect(search, results, search.locating, search.destination) {
        if (results == null || search.destination != null) return@LaunchedEffect
        try {
            val hit = search.locating
            if (hit != null) {
                val place = withContext(Dispatchers.Default) { hit.source.resolve(hit.row, order, hit.action) }
                ensureActive()
                session.memory.select(peer.pin)
                search.destination = hit.source to place
                search.locating = null
            } else while (isActive && results.folders.isNotEmpty()) {
                delay(FOLDER_ACCESS_CHECK_MS)
                results.validate(peer)
            }
        } catch (e: Exception) {
            ensureActive()
            search.locating = null
            search.results = null
            search.error = (e as? FolderError)?.detail ?: msg(R.string.refresh_search)
        }
    }
    return search
}

@Composable
private fun FileResults(enabled: Boolean, selected: List<PeerStatus>, session: FolderSession, trees: List<Uri>,
                        includeHistory: Boolean, query: String, resultState: FileResultState, scroll: LazyListState,
                        tasks: FileSearchTasks, read: suspend (Computer) -> FolderPage, covered: Boolean, busy: Boolean,
                        activate: (Uri, SearchName, SearchAction) -> Unit) {
    val app = LocalContext.current.applicationContext
    val focus = LocalFocusManager.current
    val local = remember(trees) { LocalFileIndex(trees) }
    if (trees.isNotEmpty()) LaunchedEffect(local) {
        delay(150)
        local.build(app)
        while (isActive) {
            delay(FOLDER_ACCESS_CHECK_MS)
            local.validate(app)
        }
    }
    val matches = local.sources.mapValues { (_, source) ->
        val index by source.collectAsStateWithLifecycle()
        val active = index
        key(active, query) {
            val result by produceState<Pair<ScanState, SearchResults>?>(null) {
                if (active != null) withContext(Dispatchers.Default) {
                    delay(100)
                    active.match(query) { progress, hits ->
                        ensureActive()
                        value = progress to hits
                    }
                }
            }
            if (active == null) null else result ?: (ScanState() to SearchResults(emptyList(), 0, IntArray(0)))
        }
    }
    val history = if (includeHistory) {
        var settled by remember(query) { mutableStateOf(false) }
        LaunchedEffect(query) { delay(150); settled = true }
        if (settled) historyLoad(TransferHistory.get(app), HistoryQuery(search = query), 0) else null
    } else null
    val order = rememberFolderDisplay().order
    val searches = selected.associateWith { device ->
        key(device.peer.pin) {
            rememberDeviceSearch(device.peer, enabled && device.searchable, query, tasks, read, session, order)
        }
    }
    var notice by remember(resultState) { mutableStateOf<UiMessage?>(null) }
    val expanded = resultState.expanded
    if (covered) return
    notice?.let { FolderNotice(it.render(), false) { notice = null } }
    val locating = searches.values.firstOrNull { it.locating != null }
    val ready = !busy && locating == null && searches.values.none { it.destination != null }
    val last = resultState.lastOpened
    LaunchedEffect(ready, last) {
        if (ready && last != null) {
            delay(900)
            resultState.lastOpened = null
        }
    }
    BackHandler(locating != null) { locating?.locating = null }
    val nameCounts = remember(trees) { trees.groupingBy { it.folderName() }.eachCount() }
    val pattern = remember(query) { query.searchPattern() }
    val page = history?.page
    val searching = locating != null || (includeHistory && history == null) ||
        matches.values.any { it?.first?.done == false } || searches.any { (device, search) ->
            enabled && device.searchable && search.results == null && search.error == null
        }
    val empty = !searching && (!includeHistory || page != null && page.rows.isEmpty()) &&
        matches.values.all { it != null && it.first.failure == null && it.second.total == 0 } &&
        searches.values.all { search ->
            val results = search.results
            results != null && !results.partial && results.folders.isNotEmpty() && results.folders.all { it.rows.isEmpty() }
        }
    fun <T> LazyListScope.section(id: Any, icon: Int, title: String, rows: List<T>, total: Int,
                                  notice: String? = null, content: @Composable (T) -> Unit) {
        if (rows.isEmpty() && notice == null) return
        val showAll = expanded[id] == true
        val visible = if (showAll) rows else rows.take(COLLAPSED_RESULTS)
        item {
            val colors = MaterialTheme.colorScheme
            Column(Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 4.dp, start = 6.dp, end = 6.dp)) {
                Row(Modifier.heightIn(min = 40.dp), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (showRowIcons) Icon(painterResource(icon), null, Modifier.size(18.dp), tint = colors.onSurfaceVariant)
                    Text(title, Modifier.weight(1f).semantics { heading() }, style = MaterialTheme.typography.titleSmall,
                        maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                    if (total > 0) Text(qty(R.plurals.found_items, total),
                        style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                    if (showAll) IconButton({ expanded.remove(id) }) {
                        Icon(painterResource(R.drawable.chevron), tr(R.string.collapse), Modifier.size(18.dp).rotate(180f))
                    }
                }
                if (notice != null) Text(notice, style = MaterialTheme.typography.bodySmall, color = colors.error)
                if (total > rows.size) Text(tr(R.string.search_partial), style = MaterialTheme.typography.bodySmall)
            }
        }
        val remaining = rows.size - visible.size
        val groupSize = visible.size + if (remaining > 0) 1 else 0
        itemsIndexed(visible) { index, row ->
            Surface(Modifier.fillMaxWidth(), shape = cardGroupShape(index, groupSize, 18.dp)) {
                Column {
                    if (index > 0) HorizontalDivider(Modifier.padding(start = if (showRowIcons) 48.dp else 16.dp, end = 12.dp))
                    content(row)
                }
            }
        }
        if (remaining > 0) item {
            Surface(Modifier.fillMaxWidth(), shape = cardGroupShape(visible.size, groupSize, 18.dp)) {
                TextButton({ expanded[id] = true }, modifier = Modifier.heightIn(min = 48.dp)) {
                    Text(qty(R.plurals.show_more_matches, remaining))
                    Icon(painterResource(R.drawable.chevron), null, Modifier.padding(start = 6.dp).size(16.dp))
                }
            }
        }
    }
    Box(Modifier.fillMaxWidth().height(4.dp)) {
        if (searching) FolderReadProgress(Modifier.align(Alignment.Center))
    }
    val clock = if (includeHistory) historyClock() else null
    val saveGallery = rememberGalleryExport()
    LazyColumn(Modifier.padding(bottom = actionClearance), state = scroll,
        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 4.dp)) {
        if (empty) item {
            Column(Modifier.fillMaxWidth().padding(vertical = 36.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                Icon(painterResource(R.drawable.ic_search), null, Modifier.size(32.dp), tint = MaterialTheme.colorScheme.secondary)
                SourceNotice(tr(R.string.no_history_matches))
            }
        }
        for ((tree, match) in matches) {
            val label = Destination.storageLabel(tree)
            val hits = match?.second
            val notice = if (match == null) tr(R.string.local_unavailable) else match.first.failure?.render()
            val name = tree.folderName()
            val title = if (nameCounts[name] == 1) name else label
            val source = if (selected.isEmpty()) title else tr(R.string.detail_pair, tr(R.string.local_folders), title)
            section(tree, R.drawable.ic_phone, source, hits?.rows.orEmpty(), hits?.total ?: 0, notice) { row ->
                FileResult(row, pattern, label, true, ready, ready && last == (tree to row)) {
                    resultState.lastOpened = tree to row
                    activate(tree, row, it)
                }
            }
        }
        if (clock != null) {
            val (now, refresh) = clock
            section(Unit, R.drawable.ic_history, tr(R.string.transfer_history), page?.rows.orEmpty(), page?.range?.count ?: 0,
                if (history != null && page == null) tr(R.string.history_failed) else null) { record ->
                TransferRow(record, now, refresh, selecting = false, checked = false, saveGallery = saveGallery, toggle = null)
            }
        }
        for ((device, search) in searches) {
            val peer = device.peer
            val results = search.results
            val failure = search.error
            val status = when {
                !enabled || !device.searchable -> tr(R.string.offline)
                failure != null -> failure.render()
                results == null -> tr(R.string.search_pending)
                results.folders.isEmpty() -> tr(R.string.no_search_shares)
                results.partial -> tr(R.string.scan_incomplete)
                !empty && results.folders.all { it.rows.isEmpty() } -> tr(R.string.no_history_matches)
                else -> null
            }
            if (status != null) item(peer.pin) {
                Row(Modifier.fillMaxWidth().padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        DeviceTitle(device)
                        Text(status, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    if (failure != null) TextButton({ search.error = null; search.retry++ }) { Text(tr(R.string.retry)) }
                }
            }
            for (source in results?.folders.orEmpty()) {
                val id = peer.pin to source.root.id
                val title = tr(R.string.detail_pair, device.searchName, source.root.name)
                section(id, peer.icon, title, source.rows, source.rows.size) { row ->
                    FileResult(row, pattern, title, false, ready, ready && last == (id to row)) {
                        focus.clearFocus()
                        resultState.lastOpened = id to row
                        search.locating = RemoteHit(source, row, it)
                    }
                }
            }
        }
    }
    for ((device, search) in searches) search.destination?.let { (source, place) ->
        val peer = device.peer
        FolderBrowser(peer, enabled, source.root, { session.memory.select(peer.pin) },
            initialRoute = source.route, start = place, fromResults = true, report = { notice = it }) { search.destination = null }
    }
}
