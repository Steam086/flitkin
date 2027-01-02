package com.flitkin.bridge

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.runtime.snapshots.Snapshot
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import java.io.File
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.collectLatest

private class FolderListing(val window: FolderWindow, val scroll: LazyGridState, val source: DownloadSource,
                            val artwork: FolderArtwork?, val path: List<FolderLocation>)

private data class LocatedPage(val page: FolderPage, val action: SearchAction, val name: String)

@Composable
internal fun FolderBrowser(peer: Computer, enabled: Boolean, root: FolderItem, onAction: () -> Unit,
                           readPage: (suspend (String, Int) -> FolderPage)? = null,
                           loadArtwork: ThumbnailLoader? = null,
                           readSorted: ReadSorted = { id, offset, query, tail ->
                               FolderCall(peer, id, offset, sorted = query, listingTail = tail).run()
                           }, readSearch: (suspend (String, Int, Boolean) -> FolderPage)? = null,
                           initialRoute: String? = null, start: SearchDestination? = null,
                           fromResults: Boolean = false, pool: FolderThumbnailPool? = null,
                           report: (UiMessage) -> Unit = {}, close: () -> Unit) {
    val context = LocalContext.current
    val places = remember(peer.pin, peer.route, root) { FolderPlaces.open(context, peer, root) }
    if (places != null && !places.paired.collectAsState().value) {
        LaunchedEffect(places) { close() }
        return
    }
    val scope = rememberCoroutineScope()
    var path by remember(peer.pin, peer.route, root) { mutableStateOf(start?.path ?: listOf(FolderLocation(root.id, root.name))) }
    val here = path.last()
    val display = rememberFolderDisplay()
    val supportsSort = root.id.startsWith(SORT_PREFIX)
    val indexed = supportsSort && !here.legacy
    val directories = remember(peer.pin, peer.route, root, enabled, display.order) { FolderDirectoryCache() }
    val thumbnails = remember(peer.pin, peer.route, root, enabled) { pool ?: FolderThumbnailPool() }
    val relativePath = remember(path) { path.drop(1).joinToString("") { "/" + it.name } }
    val source = remember(peer.pin, root.id, relativePath) { DownloadSource(peer.pin, root.id, relativePath) }
    val reader = FolderReader(supportsSort, display.order, readSorted) { id, offset, tail ->
        readPage?.invoke(id, offset) ?: FolderCall(peer, id, offset, listingTail = tail).run()
    }
    var revision by remember { mutableIntStateOf(0) }
    val scroll = remember(here, revision, display.order) { LazyGridState(here.index, here.scrollOffset) }
    val history = remember(peer, root, enabled) {
        FolderHistory<FolderLocation, SearchView>(if (fromResults) start?.path?.size ?: 0 else 0)
    }
    val searching = history.searching
    val session = history.search
    val overlay = fromResults && start != null && start.action != SearchAction.LOCATE
    var direct by remember(session, searching) { mutableStateOf<SearchDestination?>(null) }
    var previous by remember(directories) { mutableStateOf<FolderListing?>(null) }
    ObserveFolderMemory {
        previous = null
        directories.clear()
        thumbnails.evictAll()
        session?.let {
            it.invalidate()
            it.trimmed = true
        }
    }
    LaunchedEffect(session, searching) {
        if (!searching) {
            delay(SEARCH_TTL_MS)
            session?.invalidate()
        }
    }
    var displaySheet by remember { mutableStateOf(false) }
    var anchor by remember(scroll) { mutableIntStateOf(0) }
    val access = root.access
    var located by remember(peer, root, enabled) {
        mutableStateOf(start?.page?.let { LocatedPage(it, start.action, start.name) })
    }
    var pending by remember(scroll, directories) { mutableStateOf(located?.action) }
    var page by remember(scroll, directories) {
        mutableStateOf(if (located == null && enabled && access != FolderAccess.DROP) directories.restore(here) else null)
    }
    val checkPending = remember(scroll, directories) {
        mutableStateOf(page?.let { here.recheck || !it.fresh } == true)
    }
    var inspecting by remember(scroll, directories) { mutableStateOf<FolderItem?>(null) }
    var highlight by remember(scroll, enabled) { mutableStateOf<String?>(null) }
    var localReorder by remember(here.id, revision, enabled) { mutableStateOf<FolderPage?>(null) }
    var limited by remember(scroll) { mutableStateOf(false) }
    var selection by remember { mutableStateOf(mapOf<Int, FolderItem>()) }
    var loading by remember(scroll, directories) { mutableStateOf(page == null && enabled && access != FolderAccess.DROP) }
    var message by remember { mutableStateOf<UiMessage?>(null) }
    var notice by remember { mutableStateOf<UiMessage?>(null) }
    var upload by remember { mutableStateOf<FolderUploadTask?>(null) }
    var localJob by remember { mutableStateOf<Job?>(null) }
    var progress by remember { mutableFloatStateOf(0f) }
    var writing by remember { mutableStateOf(false) }
    var previewing by remember { mutableStateOf(false) }
    var preview by remember { mutableStateOf<Pair<FolderItem, File>?>(null) }
    var mediaIndex by remember(page) { mutableStateOf<Int?>(null) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val previewWork = remember(page) { PreviewWork() }
    val player = rememberFolderPlayer(page, display)
    val movie = player.movie
    PreservePlaybackScroll(scroll, movie != null)
    val showingPreview = preview != null || mediaIndex != null || movie != null
    var confirmStop by remember { mutableStateOf(false) }
    val playing by VideoPlayback.active.collectAsState()
    val standby by VideoPlayback.standby.collectAsState()
    val opening by VideoPlayback.opening.collectAsState()
    val blocking = opening && standby == null
    val reserved = blocking || (opening && standby?.peer?.pin == peer.pin)
    val busy = localJob != null
    LaunchedEffect(peer.pin) {
        VideoPlayback.failures.collect { failure ->
            if (failure.peer.pin == peer.pin && localJob == null) message = failure.message
        }
    }

    fun leave(window: FolderWindow): FolderLocation {
        val position = here.copy(index = scroll.firstVisibleItemIndex, scrollOffset = scroll.firstVisibleItemScrollOffset,
            token = window.token, tail = window.route == "Tailscale", recheck = true)
        directories.save(position, window)
        return position
    }
    fun navigate(item: FolderItem) {
        val window = page ?: return
        onAction()
        inspecting = null
        val tail = window.route == "Tailscale"
        val target = directories.find(item.id, tail)?.location?.copy(recheck = false)
            ?: FolderLocation(item.id, item.name, tail = tail)
        path = path.dropLast(1) + leave(window) + target
    }
    fun invalidated(reason: UiMessage) {
        previous = null
        directories.clear()
        thumbnails.evictAll()
        session?.invalidate()
        selection = emptyMap()
        inspecting = null
        checkPending.value = false
        page = null
        message = reason
    }
    fun up(index: Int) {
        if (busy || index !in 0 until path.lastIndex) return
        page?.let(::leave)
        path = path.take(index + 1)
        history.up(path.size)
    }
    fun back() {
        when {
            searching -> history.exitSearch()
            previewing -> localJob?.cancel()
            busy -> confirmStop = true
            selection.isNotEmpty() -> selection = emptyMap()
            history.atResult(path.size) -> if (session == null) close() else Snapshot.withMutableSnapshot {
                message = null
                path = history.resume()
                revision += 1
            }
            path.size > 1 -> up(path.lastIndex - 1)
            else -> close()
        }
    }
    fun jump(by: Int) {
        onAction()
        path = path.dropLast(1) + FolderLocation(here.id, here.name, here.offset + by,
            tail = page?.let { it.route == "Tailscale" } ?: here.tail, legacy = here.legacy)
    }
    fun refresh(legacy: Boolean = false, result: UiMessage? = null) {
        onAction()
        session?.invalidate()
        directories.invalidate(here.id)
        Snapshot.withMutableSnapshot {
            notice = result
            path = path.dropLast(1) + FolderLocation(here.id, here.name,
                tail = page?.let { it.route == "Tailscale" } ?: here.tail, legacy = legacy)
            revision++
        }
    }
    LaunchedEffect(scroll, directories, searching) {
        if (searching) return@LaunchedEffect
        message = notice
        notice = null
        if (page != null) return@LaunchedEffect
        selection = emptyMap()
        if (!enabled) {
            localJob?.cancel()
            preview = null
            loading = false
            return@LaunchedEffect
        }
        if (access == FolderAccess.DROP) {
            loading = false
            return@LaunchedEffect
        }
        loading = true
        try {
            val found = located
            located = null
            if (found != null) {
                page = FolderWindow(found.page, batchStart(here.index))
                if (!overlay) {
                    highlight = page?.get(here.index)?.id
                    message = msg(R.string.located, found.name)
                }
            } else {
                val local = localReorder
                localReorder = null
                val loaded = if (local != null) FolderWindow(local.sortedLocally(display.order)) else reader.load(here)
                val target = loaded.clampIndex(here.index)
                if (target != here.index) scroll.requestScrollToItem(target)
                page = loaded
            }
        } catch (e: DirectoryUnavailable) {
            ensureActive()
            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
            limited = e.status == SORT_LIMIT
            message = if (limited) msg(R.string.directory_sort_limit) else msg(R.string.index_expired)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            ensureActive()
            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
            if (e is FolderError && e.invalidated) invalidated(e.detail)
            else message = (e as? FolderError)?.detail ?: msg(R.string.directory_read_failed)
        } finally { loading = false }
    }

    fun write(transfer: FolderUploadTask?, task: suspend (FolderProgress) -> UiMessage) {
        upload = transfer
        onAction()
        writing = true
        localJob = scope.launch {
            try {
                val saved = task { status, value -> message = status; progress = value }
                if (access == FolderAccess.ADD) {
                    refresh(result = saved)
                } else message = saved
            } catch (e: CancellationException) {
                message = msg(R.string.stopped_verify)
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.SHARE_WRITE, e)
                message = msg(R.string.unconfirmed_save)
            } finally {
                upload = null
                writing = false
                confirmStop = false
                localJob = null
            }
        }
    }

    fun show(index: Int, item: FolderItem) {
        onAction()
        if (item.photo || item.videoType != null) {
            message = null
            mediaIndex = index
            return
        }
        localJob = scope.launch {
            var temp: File? = null
            try {
                progress = 0f
                previewing = true
                message = msg(R.string.previewing, item.name)
                withContext(Dispatchers.IO) {
                    temp = PreviewCache.create(context.cacheDir)
                    FolderCall(peer, file = item, preview = checkNotNull(temp)) { bytes ->
                        progress = bytes.toFloat() / item.size
                    }.run()
                }
                preview = item to checkNotNull(temp)
                temp = null
                message = null
            } catch (e: CancellationException) {
                message = msg(R.string.preview_stopped)
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.FILE_OPEN, e)
                message = msg(R.string.preview_failed)
            } finally {
                temp?.let(PreviewCache::discard)
                previewing = false
                confirmStop = false
                localJob = null
            }
        }
    }

    val current = page
    var showPlaces by remember(places, current) { mutableStateOf(false) }
    val visited = !overlay && !searching && current != null && !checkPending.value && !current.expired && current.failure == null
    LaunchedEffect(places, relativePath, visited) {
        if (visited) places?.visit(relativePath)
    }
    fun favorite(item: FolderItem? = null): FolderFavorite? {
        if (places == null || current == null) return null
        return FolderFavorite(places, relativePath, item) { onAction(); message = it }
    }
    fun openLocation(base: List<FolderLocation>, location: SearchLocation, action: SearchAction,
                     name: String, route: String, fromSearch: Boolean) {
        onAction()
        val target = location.destination(root, route, name, action, base)
        Snapshot.withMutableSnapshot {
            path = target.path
            located = target.page?.let { LocatedPage(it, action, name) }
            revision++
            if (fromSearch || history.fromResult) history.enter(path.size)
            showPlaces = false
        }
    }
    val power = remember(context) { context.getSystemService(android.os.PowerManager::class.java) }
    val artwork = remember(peer, root, relativePath, here.id, current) {
        if (current == null) null else FolderArtwork(
            media = if (current.media) mediaLoader(peer, here.id, current.route == "Tailscale") else null,
            thumbnails = thumbnails, scope = current.thumbnailScope,
            conserve = { peer.mobile || power.conserveFolderWork },
            directory = ThumbnailDirectory(current.route, relativePath), artworkKey = current::artworkKey)
    }
    val covers = display.loadsArtwork(current?.route == "Tailscale")
    fun cover(item: FolderItem) = if (covers) artwork?.best(item) else null

    val activePage = rememberUpdatedState(page)
    val picker = rememberFileAppPicker(scroll to page)
    fun openFile(item: FolderItem, choose: Boolean, switchAtNanos: Long? = null) {
        val tappedAt = switchAtNanos ?: System.nanoTime()
        onAction()
        message = null
        val mime = item.externalType ?: return
        val ask = switchAtNanos == null && (choose || (display.choosePlayer && item.videoType != null))
        fun launch(choice: AppChoice?) {
            if (activePage.value !== current) return
            try {
                if (choice?.builtIn == true) previewWork.cancel()
                // Opening a stream can synchronously close the previous dialog.
                val previous = player.movie
                val session = VideoPlayback.play(context, peer, item, choice = choice,
                    selectedAtNanos = if (ask) System.nanoTime() else tappedAt,
                    neighbors = if (choice?.builtIn == true) emptyList() else page?.videoNeighbors(item).orEmpty())
                player.play(session, cover(item), previous)
            } catch (e: ActivityNotFoundException) {
                player.close()
                Diagnostics.warn(LogEvent.FILE_OPEN, e)
                message = if (item.videoType != null) msg(R.string.install_video_player)
                    else msg(R.string.no_viewer)
            } catch (e: SecurityException) {
                Diagnostics.denied(LogEvent.DOCUMENT_DENIED, e)
                message = msg(R.string.access_denied_open)
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.FILE_OPEN, e)
                message = msg(R.string.open_failed)
            }
        }
        if (switchAtNanos != null) {
            launch(AppChoice(null, false, builtIn = true))
            return
        }
        val probe = Uri.Builder().scheme("content").authority(videoAuthority).appendPath("preview").build()
        picker.open(Intent(Intent.ACTION_VIEW).setDataAndType(probe, mime), ask,
            offerBuiltIn = player.movie == null, launch = ::launch)
    }

    val stream = (playing ?: standby)?.takeIf { it.peer.pin == peer.pin }
    @Composable fun streamMenu() {
        if (stream != null) FolderStreamMenu(stream, active = playing != null) { openFile(stream.item, true) }
    }
    @Composable fun writeControls() {
        key(here.id) {
            FolderWriteControls(peer, here.id, here.name, access, busy, loading, { message = it }, ::write)
        }
    }
    @Composable fun noticeBar() {
        if (enabled) message?.let { FolderNotice(it.render(), busy) { message = null; highlight = null } }
    }

    fun save(chosen: Map<Int, FolderItem> = selection, gallery: Boolean = false) {
        val window = page ?: return
        if (!enabled || busy || chosen.isEmpty() || gallery && chosen.values.any { !it.canSaveToGallery }) return
        onAction()
        val request = FolderDownload(peer, here.id, display.order, DownloadSelection(window, chosen), root.resume, gallery, source)
        if (FolderDownloads.submit(context, request)) {
            selection = selection - chosen.keys
            message = null
        } else message = msg(if (Bridge.state.value.enabled) R.string.already_downloading else R.string.turn_on_first)
    }

    fun saveGallery(index: Int, item: FolderItem) = save(mapOf(index to item), gallery = true)

    val listing = remember(current, scroll, source, artwork, covers) {
        current?.let { FolderListing(it, scroll, source, artwork.takeIf { covers }, path) }
    }
    // Only the loaded page owns actions. Keep the last grid in place until the read completes.
    if (!loading) SideEffect { previous = listing }
    val visible = if (loading) previous else listing
    val shownPath = visible?.path ?: path
    val route = visible?.window?.route ?: initialRoute?.takeIf { loading }
    val loader = remember(here.id, peer, current, loadArtwork) {
        loadArtwork ?: thumbnailLoader(peer, here.id, current?.route == "Tailscale")
    }
    LaunchedEffect(current) {
        val action = pending ?: return@LaunchedEffect
        val target = current?.get(here.index) ?: return@LaunchedEffect
        pending = null
        when (action) {
            SearchAction.PREVIEW -> if (target.previewable || target.inMediaStrip(current.media)) {
                show(here.index, target)
            }
            SearchAction.PLAY -> if (target.videoType != null) openFile(target, false)
            SearchAction.DOWNLOAD -> {
                selection = mapOf(here.index to target)
                save()
            }
            SearchAction.GALLERY -> saveGallery(here.index, target)
            SearchAction.OPEN_WITH -> openFile(target, true)
            SearchAction.LOCATE -> Unit
            SearchAction.DEFAULT, SearchAction.SEND -> error("Unresolved search action")
        }
    }
    fun dismissPreview() {
        preview = null
        mediaIndex = null
    }
    if (overlay) {
        LaunchedEffect(enabled, pending, showingPreview, busy, picker.showing) {
            if (!enabled || pending == null && !showingPreview && !busy && !picker.showing) {
                message?.let(report)
                close()
            }
        }
        if (busy) AlertDialog(onDismissRequest = { localJob?.cancel() },
            text = { Column { message?.let { Text(it.render()) }; LinearProgressIndicator({ progress }) } },
            confirmButton = { TextButton({ localJob?.cancel() }) { Text(tr(R.string.cancel)) } })
    }
    val selected = selection.isNotEmpty()
    val gallerySelection = remember(selection) { selected && selection.values.all { it.canSaveToGallery } }
    val selectedSize = remember(selection) {
        if (selected) formatSize(selection.values.sumOf { it.size }) else ""
    }
    val legacyOrder = current?.legacyMore == true || here.offset > 0
    val legacyHint = if (here.legacy) tr(R.string.sort_by_page) else tr(R.string.update_for_sort)
    val paused = displaySheet || showPlaces || picker.showing || busy || blocking || showingPreview || playing?.peer?.pin == peer.pin || inspecting != null
    val recovery = current?.needsRefresh == true
    val canCheck = !paused && !selected && !searching
    LaunchedEffect(scroll, directories, current, recovery, canCheck, lifecycle) {
        if (!canCheck || current == null || (!recovery && !checkPending.value)) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            snapshotFlow { scroll.isScrollInProgress }.collectLatest { scrolling ->
                if (scrolling || (!recovery && !checkPending.value)) return@collectLatest
                delay(100)
                val first = scroll.firstVisibleItemIndex
                try {
                    val last = scroll.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: first
                    val checked = reader.check(here, current, first, last)
                    ensureActive()
                    if (selection.isNotEmpty()) return@collectLatest
                    if (!current.renew(checked)) {
                        directories.invalidate(here.id)
                        val target = checked.clampIndex(first)
                        scroll.requestScrollToItem(target, if (target == first) scroll.firstVisibleItemScrollOffset else 0)
                        page = checked
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    ensureActive()
                    Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                    if (e is FolderError && e.invalidated) invalidated(e.detail)
                    else {
                        directories.invalidate(here.id)
                        current.failure = msg(R.string.cached_directory)
                        current.expired = true
                    }
                }
                checkPending.value = false
            }
        }
    }
    if (!overlay && current != null && !searching) LoadFolderWindow(current, scroll, here.id, display.order,
        paused || recovery, checkPending.takeUnless { selected }, readSorted, ::invalidated) { start, result ->
        if (selection.isNotEmpty()) selection = selection.mapValues { (index, old) ->
            result.items.getOrNull(index - start) ?: old
        }
    }
    if (!overlay) FolderBrowserDialog(display, ::back, peer.folderPalette) { gridWidth, layout ->
        inspecting?.let { item ->
            if (current != null) FolderInfoSheet(item, path.joinToString(" / ") { it.name }, peer.name,
                access, current.route == "Tailscale", directories, reader, { inspecting = null },
                ::invalidated, favorite(item)) { navigate(item) }
        }
        if (showPlaces && current != null && places != null) {
            val tail = current.route == "Tailscale"
            val lookup = remember(places, current, display.order) {
                FolderPlaceReader(places, current.route, display.order, if (supportsSort) readSorted else null) { id, offset ->
                    readPage?.invoke(id, offset) ?: FolderCall(peer, id, offset, listingTail = tail).run()
                }
            }
            FolderPlacesSheet(lookup, checkNotNull(favorite()), { showPlaces = false }, failed = { error ->
                showPlaces = false
                if (error.invalidated) invalidated(error.detail) else message = error.detail
            }) { place, location, action ->
                directories.clear()
                openLocation(listOf(FolderLocation(root.id, root.name, tail = tail)), location,
                    action, place.name, current.route, fromSearch = false)
            }
        }
        if (displaySheet) {
            val hint = when {
                selected -> tr(R.string.sort_after_selection)
                busy || loading || playing?.peer?.pin == peer.pin || blocking -> tr(R.string.sort_when_done)
                legacyOrder -> legacyHint
                current == null -> tr(R.string.load_folder_first)
                else -> null
            }
            BrowserDisplaySheet(display, layout, scroll, anchor, hint, { displaySheet = false }) {
                onAction()
                checkNotNull(current)
                if (!indexed) localReorder = current.singlePage()
                path = path.dropLast(1).map { FolderLocation(it.id, it.name, tail = it.tail) } +
                    FolderLocation(here.id, here.name, token = current.token,
                        tail = current.route == "Tailscale", legacy = here.legacy)
            }
        }
        val activeSearch = session
        if (searching && activeSearch != null) {
            Column(Modifier.widthIn(max = 760.dp).fillMaxSize()) {
                noticeBar()
                FolderSearchPanel(activeSearch, here.name, display.order,
                    display.loadsArtwork(activeSearch.route == "Tailscale"), ::back, busy = direct != null) { hit, location, requested ->
                    val action = if (requested == SearchAction.DEFAULT) location.placeAction() else requested
                    if (action == SearchAction.LOCATE) {
                        openLocation(path, location, action, hit.name, activeSearch.route, fromSearch = true)
                    } else {
                        direct = location.destination(root, activeSearch.route, hit.name, action, path)
                    }
                }
            }
            direct?.let { target ->
                FolderBrowser(peer, enabled, root, onAction, readPage, loadArtwork, readSorted, readSearch,
                    activeSearch.route, target, fromResults = true, pool = thumbnails, report = { message = it }) { direct = null }
            }
            return@FolderBrowserDialog
        }
        Column(Modifier.widthIn(max = if (display.grid) gridWidth else 760.dp).fillMaxSize()) {
            FolderBrowserHeader(
                title = if (!selected) shownPath.last().name else if (showRowIcons) tr(R.string.selected_count, selection.size)
                    else tr(R.string.selected_short, selection.size),
                path = shownPath, up = ::up,
                subtitle = if (selected) tr(R.string.total_size, selectedSize) else peer.name,
                access, display, selected, busy || !enabled, loading, ::back,
                exit = close, transferring = busy, width = gridWidth, route = route?.historyLabel(),
                addAction = { if (enabled && access == FolderAccess.ADD) writeControls() },
                refresh = { refresh() },
                places = if (places == null || current == null && !loading) null else ({
                    onAction()
                    showPlaces = true
                }),
                showDisplay = {
                    anchor = scroll.displayAnchor(anchor, display, layout)
                    displaySheet = true
                },
                search = if (current == null) null else ({
                    onAction()
                    val search = remoteFolderSearch(peer, root, here.id, current.route, current.providerSearch,
                        if (indexed) readSorted else null, readSearch)
                    val view = SearchView(search, ThumbnailDirectory(current.route, relativePath),
                        thumbnails, peer, here.id, loadArtwork)
                    message = null
                    history.begin(path.dropLast(1) + leave(current), view)
                }),
                selectLabel = if (indexed) tr(R.string.select_batch) else tr(R.string.select_page),
                orderLabel = if (legacyOrder) legacyHint else display.order.label,
                streamAction = { if (mediaIndex == null && playing == null) streamMenu() },
                selectPage = {
                    onAction()
                    val all = selection + current?.filesAt(scroll.firstVisibleItemIndex).orEmpty()
                    if (all.size <= FOLDER_PAGE_SIZE) selection = all else message = msg(R.string.select_limit)
                }
            )
            if (busy) LinearProgressIndicator(progress = { progress }, modifier = Modifier.fillMaxWidth())
            if (mediaIndex == null) DownloadPanel()
            if (mediaIndex == null && playing != null && stream != null) {
                FolderStreamBar(stream) { openFile(stream.item, true) }
            }
            if (current?.needsRefresh == true && selected && !busy) {
                Text(tr(R.string.refresh_after_selection), Modifier.padding(horizontal = 16.dp, vertical = 4.dp),
                    style = MaterialTheme.typography.bodyMedium)
            }
            if (current != null && current.failure != null && !busy) {
                Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(current.failure?.render().orEmpty(), Modifier.weight(1f), style = MaterialTheme.typography.bodyMedium)
                    TextButton({
                        if (current.expired) refresh() else current.failure = null
                    }, enabled = !selected || !current.expired) { Text(if (current.expired) tr(R.string.refresh) else tr(R.string.retry)) }
                }
            }
            if (mediaIndex == null) noticeBar()
            if (enabled && access == FolderAccess.DROP && !selected) {
                Column(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp)) {
                    writeControls()
                    Text(tr(R.string.drop_only_notice))
                }
            }
            PullToRefreshBox(isRefreshing = false, onRefresh = { refresh() },
                modifier = Modifier.fillMaxWidth().weight(1f), contentAlignment = Alignment.Center,
                enabled = enabled && !loading && !selected && current != null && !paused) {
                when {
                    !enabled -> Text(tr(R.string.enable_home))
                    visible != null && visible.window.total > 0 -> {
                        FolderFiles(visible.window, visible.scroll, display, layout, selection, visible.source,
                            busy, loading, highlight,
                            displaySheet || showPlaces || picker.showing || reserved || showingPreview || visible.window.fetching || recovery || inspecting != null, checkPending,
                            visible.artwork, loader, navigate = ::navigate,
                            inspect = { onAction(); inspecting = it }, directories = directories, favorite = ::favorite,
                            preview = ::show, open = { item, choose -> openFile(item, choose) }, saveGallery = ::saveGallery,
                            download = { index, item -> save(mapOf(index to item)) }, toggle = { index, item ->
                                onAction()
                                when {
                                    index in selection -> selection = selection - index
                                    selection.size == FOLDER_PAGE_SIZE -> message = msg(R.string.select_limit)
                                    else -> selection = selection + (index to item)
                                }
                            })
                    }
                    !loading && access != FolderAccess.DROP -> FolderEmptyState(
                        tr(if (current == null) R.string.cannot_read_folder else R.string.folder_empty), busy, { refresh() }) {
                        if (limited) Button({ refresh(legacy = true) }) { Text(tr(R.string.browse_legacy)) }
                    }
                }
                if (loading || current?.fetching == true) key(scroll, current) {
                    FolderReadProgress(Modifier.align(Alignment.TopCenter))
                }
            }
            if (legacyOrder && !selected && !busy) Text(tr(R.string.page_only_sort),
                Modifier.padding(horizontal = 16.dp, vertical = 4.dp), style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (busy || selected || current?.legacyMore == true || here.offset > 0) {
                Surface(shadowElevation = 2.dp) {
                    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
                        when {
                            busy -> TextButton(onClick = { if (previewing) localJob?.cancel() else confirmStop = true }) {
                                Text(if (previewing) tr(R.string.stop_preview) else tr(R.string.stop_upload))
                            }
                            selected -> {
                                TextButton(onClick = { selection = emptyMap() }) { Text(tr(R.string.deselect)) }
                                if (gallerySelection) {
                                    IconButton({ save(gallery = true) }, enabled = enabled) {
                                        Icon(painterResource(R.drawable.ic_photo), tr(R.string.save_gallery))
                                    }
                                }
                                Button(onClick = { save() }, enabled = enabled, contentPadding = if (showRowIcons)
                                    ButtonDefaults.ContentPadding else PaddingValues(horizontal = 12.dp, vertical = 8.dp)) {
                                    if (showRowIcons) {
                                        Icon(painterResource(R.drawable.ic_download), null, Modifier.size(18.dp))
                                        Spacer(Modifier.width(8.dp))
                                    }
                                    Text(tr(R.string.download_selection, selection.size))
                                }
                            }
                            else -> {
                                PageButton(false, enabled && !loading && here.offset > 0) { jump(-FOLDER_PAGE_SIZE) }
                                Text(tr(R.string.page_number, here.offset / FOLDER_PAGE_SIZE + 1))
                                PageButton(true, enabled && current?.legacyMore == true) { jump(FOLDER_PAGE_SIZE) }
                            }
                        }
                    }
                }
            }
        }
    }
    preview?.let { (item, file) ->
        FolderPdfPreview(item, file, { openFile(item, true) }, { noticeBar() }, ::dismissPreview)
    }
    if (current != null && artwork != null) mediaIndex?.let { index ->
        val tail = current.route == "Tailscale"
        FolderMediaViewer(current, index, readBatch = { start ->
            readSorted(here.id, start, SortedQuery(display.order, current.token), tail)
        }, load = { item, progress ->
            loadFolderPhoto(context.cacheDir) { file ->
                FolderCall(peer, file = item, preview = file, listingTail = tail, onProgress = progress).run()
            }
        }, artwork = artwork, legacy = loader, covers = covers, paused = busy || picker.showing || movie != null || reserved || playing?.peer?.pin == peer.pin,
            saveGallery = ::saveGallery, saving = busy, videoPreview = { player.videoPreview = it }, previewWork = previewWork,
            play = { openFile(it, false) }, openWith = { openFile(it, true) },
            streamAction = { streamMenu() },
            notice = {
                DownloadPanel()
                noticeBar()
            }, close = ::dismissPreview)
    }
    player.Dialog(picker, ::cover, neighbors = { page?.videoNeighbors(it).orEmpty() },
        select = { item, time -> openFile(item, false, time) }, switch = { openFile(it, true) })
    if (confirmStop && writing) BridgeConfirmDialog(
        onDismiss = { confirmStop = false },
        title = tr(R.string.stop_upload_title),
        confirmLabel = tr(R.string.stop_transfer),
        onConfirm = { upload?.cancel() ?: localJob?.cancel() },
        dismissLabel = tr(R.string.continue_transfer),
        destructive = true
    ) { Text(tr(R.string.resume_notice)) }
}

@Composable
private fun PageButton(forward: Boolean, enabled: Boolean, action: () -> Unit) {
    val label = if (forward) tr(R.string.next_page) else tr(R.string.previous_page)
    if (showRowIcons) TextButton(onClick = action, enabled = enabled) { Text(label) }
    else IconButton(onClick = action, enabled = enabled) {
        Icon(painterResource(R.drawable.ic_back), label, Modifier.rotate(if (forward) 180f else 0f))
    }
}
