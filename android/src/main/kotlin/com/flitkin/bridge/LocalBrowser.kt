package com.flitkin.bridge

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.media.MediaDataSource
import android.media.MediaPlayer
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.lifecycle.compose.LifecycleStartEffect
import kotlinx.coroutines.*

internal fun Uri.folderName() = DocumentsContract.getTreeDocumentId(this).substringAfter(':').substringAfterLast('/')

internal fun SearchName.localItem(index: Int) = FolderItem("local:$index", name, size, modified)

internal class LocalListing(app: Context, private val tree: Uri, private val parent: String,
                            val snapshot: LocalSnapshot, val first: Int = 0, thumbnails: FolderThumbnailPool = FolderThumbnailPool()) {
    val items get() = snapshot.items
    fun batch(start: Int) = FolderPage("local", items.subList(start, minOf(start + FOLDER_PAGE_SIZE, items.size)),
        token = "local", total = items.size, media = true)
    private val start = batchStart(first.coerceAtMost(items.lastIndex.coerceAtLeast(0)))
    val window = FolderWindow(batch(start), start, localItems = items)
    private val power = app.getSystemService(android.os.PowerManager::class.java)
    val artwork = FolderArtwork(media = localMediaLoader(app, ::document),
        conserve = { power.conserveFolderWork },
        thumbnails = thumbnails, directory = ThumbnailDirectory("local", parent, tree))

    fun document(item: FolderItem) = LocalDocument(tree, SearchName(parent, item.name, item.directory, item.size, item.modified))
}

private inline fun <T> LocalDocument.withDescriptor(app: Context, read: (ParcelFileDescriptor) -> T): T {
    val uri = verify(app)
    return checkNotNull(app.contentResolver.openFileDescriptor(uri, "r")).use { fd ->
        check(fd.statSize == row.size && verify(app) == uri)
        read(fd)
    }
}

private class LocalMovie(private val app: Context, val listing: LocalListing, override val item: FolderItem,
                         override val saveChoice: Boolean) : MovieSession {
    override val ended = CompletableDeferred<Unit>()
    override var accessVerified by mutableStateOf(true)
    override fun close() { ended.complete(Unit) }
    override fun bind(player: MediaPlayer): MediaDataSource? {
        listing.document(item).withDescriptor(app) { fd ->
            check(!ended.isCompleted)
            player.setDataSource(fd.fileDescriptor)
        }
        return null
    }
}

internal class LocalViewer(private val context: Context, private val picker: FileAppPicker,
                           private val player: FolderPlayer, private val scope: CoroutineScope,
                           private val display: State<FolderDisplay>) {
    private enum class Operation { OPEN, VIDEO, SEND }

    private val app = context.applicationContext
    private var work by mutableStateOf<Job?>(null)
    private var operation by mutableStateOf(Operation.OPEN)
    private var preview by mutableStateOf<Pair<LocalListing, Int>?>(null)
    private val previewWork = PreviewWork()
    var problem by mutableStateOf<UiMessage?>(null)
    val busy get() = work != null
    val playing get() = player.movie != null
    val paused get() = busy || preview != null || picker.showing || playing

    fun cancel() { work?.cancel(); work = null }

    private fun run(operation: Operation = Operation.OPEN, action: suspend () -> Unit) {
        if (busy) return
        problem = null
        this.operation = operation
        work = scope.launch(start = CoroutineStart.LAZY) {
            try { action() }
            catch (e: Exception) {
                ensureActive()
                problem = msg(if (e is ActivityNotFoundException) R.string.no_open_apps else R.string.search_changed)
            } finally { if (work === coroutineContext.job) work = null }
        }
        work?.start()
    }

    fun send(file: LocalDocument, send: (SendSource.Document) -> Unit) = run(Operation.SEND) { send(file.sendSource(app)) }

    fun preview(list: LocalListing, index: Int) {
        run {
            localQuery { signal -> list.document(list.items[index]).verify(app, signal) }
            preview = list to index
        }
    }

    fun openResult(match: LocalMatch, action: SearchAction, browse: (LocalMatch) -> Unit) {
        val list = match.listing
        if (list == null || action == SearchAction.LOCATE) return browse(match)
        openResult(list, action)
    }

    fun openResult(list: LocalListing, action: SearchAction) {
        val item = list.items[list.first]
        if (action == SearchAction.PREVIEW || action == SearchAction.DEFAULT && !item.playableVideo &&
            (item.previewable || item.inMediaStrip(true))) preview(list, list.first)
        else open(list, item, action == SearchAction.OPEN_WITH)
    }

    fun open(list: LocalListing, item: FolderItem, choose: Boolean = false) {
        val file = list.document(item)
        val video = item.playableVideo
        val ask = choose || video && display.value.choosePlayer
        val active = player.movie
        fun launch(choice: AppChoice?) = run(if (video) Operation.VIDEO else Operation.OPEN) {
            val uri = localQuery { signal -> file.verify(app, signal) }
            if (active !== player.movie) return@run
            if (choice?.builtIn == true) {
                play(list, item, choice.save)
            } else {
                val type = checkNotNull(ReceivedFile(uri, item.name).availableType(app.contentResolver, item.size))
                val view = Intent(Intent.ACTION_VIEW).setDataAndType(uri, item.videoType ?: fileMime(item.name, type))
                view.clipData = ClipData.newRawUri(item.name, uri)
                view.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
                localQuery { signal -> check(file.verify(app, signal) == uri) }
                if (active !== player.movie) return@run
                context.openInApp(view, choice, folderVideo = video)
                player.close()
            }
        }
        if (!ask && !video) launch(null)
        else {
            val probe = Intent(Intent.ACTION_VIEW).setDataAndType(file.tree, item.videoType ?: fileMime(item.name))
            picker.open(probe, ask, offerBuiltIn = video && active == null, launch = ::launch)
        }
    }

    private fun play(list: LocalListing, item: FolderItem, save: Boolean) {
        previewWork.cancel()
        player.play(LocalMovie(app, list, item, save), list.artwork.best(item))
    }

    @Composable fun Notice(inPreview: Boolean = false) {
        if (inPreview != (preview != null)) return
        problem?.let { FolderNotice(it.render(), false) { problem = null } }
        val job = work ?: return
        @Composable fun progress() {
            Row(Modifier.fillMaxWidth().padding(start = rowInset), verticalAlignment = Alignment.CenterVertically) {
                val label = if (operation == Operation.SEND) qty(R.plurals.reading_metadata, 1) else tr(R.string.locating)
                Text(label, Modifier.weight(1f))
                TextButton(::cancel) { Text(tr(R.string.cancel)) }
            }
        }
        if (operation != Operation.VIDEO) return progress()
        var slow by remember(job) { mutableStateOf(false) }
        LaunchedEffect(job) {
            delay(300)
            slow = true
        }
        if (slow) Popup(alignment = Alignment.BottomCenter) {
            Surface(Modifier.padding(12.dp), shape = MaterialTheme.shapes.medium, tonalElevation = 6.dp, shadowElevation = 4.dp) {
                progress()
            }
        }
    }

    @Composable fun Dialogs(started: Boolean) {
        preview?.let { (list, index) ->
            val item = list.items[index]
            fun close() { cancel(); preview = null }
            if (item.inMediaStrip(true)) FolderMediaViewer(list.window, index, readBatch = { list.batch(it) },
                artwork = list.artwork, covers = display.value.thumbnails, paused = busy || picker.showing || player.movie != null,
                play = { open(list, it) }, openWith = { open(list, it, true) }, notice = { Notice(inPreview = true) },
                videoPreview = { player.videoPreview = it }, previewWork = previewWork, close = ::close)
            else FolderPdfPages(item, { open(list, item, true) }, { Notice(inPreview = true) }, ::close) { page ->
                val file = list.document(item)
                file.withDescriptor(app) { fd ->
                    val header = ByteArray(5)
                    check(android.system.Os.pread(fd.fileDescriptor, header, 0, header.size, 0) == header.size)
                    require(header.contentEquals("%PDF-".encodeToByteArray()))
                    renderFolderPdf(fd, page).also { file.verify(app) }
                }
            }
        }
        val session = player.movie?.session as? LocalMovie ?: return
        val list = session.listing
        if (started) LifecycleStartEffect(session) {
            val checks = scope.launch {
                try {
                    while (!session.ended.isCompleted) {
                        if (session.accessVerified) delay(FOLDER_ACCESS_CHECK_MS)
                        localQuery { signal -> list.document(session.item).verify(app, signal) }
                        session.accessVerified = true
                    }
                } catch (e: Exception) {
                    ensureActive()
                    if (player.movie?.session === session) {
                        player.close()
                        problem = msg(R.string.search_changed)
                    }
                }
            }
            onStopOrDispose {
                checks.cancel()
                session.accessVerified = false
            }
        }
        player.Dialog(picker, list.artwork::best, list.window::videoNeighbors,
            select = { item, _ -> play(list, item, false) }, switch = { open(list, it, true) })
    }
}

private class LocalPage(val list: LocalListing, val scroll: LazyGridState, val path: List<FolderLocation>)

@Composable
internal fun LocalBrowser(path: MutableList<LocalDirectory>, display: FolderDisplay, viewer: LocalViewer, started: Boolean,
                          cache: LocalDirectoryCache, history: FolderHistory<LocalDirectory, LocalSearchView>,
                          initial: LocalListing?, send: (SendSource.Document) -> Unit, back: () -> Unit) {
    val app = LocalContext.current.applicationContext
    val folder = path.last()
    DisposableEffect(cache) { onDispose { cache.discardListings() } }
    var revision by remember { mutableIntStateOf(0) }
    val scroll = remember(folder, display.order) {
        if (display.order == folder.order) LazyGridState(folder.index, folder.offset) else LazyGridState()
    }
    PreservePlaybackScroll(scroll, viewer.playing)
    DisposableEffect(scroll) {
        onDispose {
            folder.order = display.order
            folder.index = scroll.firstVisibleItemIndex
            folder.offset = scroll.firstVisibleItemScrollOffset
        }
    }
    val session = history.search
    val searching = history.searching
    var located by remember { mutableStateOf(initial) }
    var previous by remember(cache, searching) { mutableStateOf<LocalPage?>(null) }
    ObserveFolderMemory {
        previous = null
        session?.let { it.invalidate(); it.trimmed = true }
    }
    LaunchedEffect(session, searching) {
        if (session != null && !searching) {
            delay(SEARCH_TTL_MS)
            session.invalidate()
        }
    }
    var sheet by remember { mutableStateOf(false) }
    var anchor by remember(scroll) { mutableIntStateOf(0) }
    var listing by remember(folder, revision, searching) { mutableStateOf<LocalListing?>(null) }
    var message by remember(scroll, revision, searching) { mutableStateOf<UiMessage?>(null) }
    var highlight by remember(scroll, revision, searching) { mutableStateOf<Int?>(null) }
    LaunchedEffect(scroll, revision, searching, started) {
        if (!started) {
            cache.discardListings()
            listing = null
            previous = null
            message = null
            highlight = null
            return@LaunchedEffect
        }
        if (searching) return@LaunchedEffect
        try {
            val found = located
            located = null
            if (found != null) {
                cache.save(folder, found.snapshot)
                listing = found
                highlight = found.first
                message = msg(R.string.located, found.items[found.first].name)
            } else cache.load(app, folder, display.order, listing?.snapshot) { snapshot ->
                listing = LocalListing(app, folder.tree, folder.location.id, snapshot, scroll.firstVisibleItemIndex, cache.thumbnails)
            }
            if (listing?.snapshot?.complete == false) message = msg(R.string.scan_incomplete)
        } catch (e: Exception) {
            ensureActive()
            cache.clear()
            listing = null
            message = msg(R.string.local_unavailable)
        }
    }
    val list = listing
    val loading = list == null && message == null
    val page = remember(list, scroll) { list?.let { LocalPage(it, scroll, path.map { entry -> entry.location }) } }
    if (!loading) SideEffect { previous = page }
    val visible = if (loading) previous else page
    val shownPath = visible?.path ?: path.map { it.location }
    val busy = viewer.busy
    fun up(index: Int) {
        if (busy || index !in 0 until path.lastIndex) return
        path.subList(index + 1, path.size).clear()
        history.up(path.size)
    }
    fun refresh() { viewer.problem = null; cache.clear(); session?.invalidate(); revision++ }
    fun replacePath(next: List<LocalDirectory>) {
        path.clear()
        path.addAll(next)
    }
    fun goBack() {
        when {
            viewer.busy -> viewer.cancel()
            searching -> { viewer.problem = null; history.exitSearch() }
            history.atResult(path.size) -> {
                if (session == null) path.clear() else replacePath(history.resume())
            }
            else -> back()
        }
    }
    BackHandler(searching || history.fromResult) { goBack() }
    FolderBrowserDialog(display, ::goBack) { width, layout ->
        if (!started) return@FolderBrowserDialog
        val search = session
        if (searching && search != null) {
            Column(Modifier.widthIn(max = 760.dp).fillMaxSize()) {
                viewer.Notice()
                FolderSearchPanel(search, folder.location.name, display.order, display.thumbnails, ::goBack,
                    busy = viewer.paused, send = { viewer.send(search.document(it), send) }) { _, match, action ->
                    viewer.openResult(match, action) {
                        located = it.listing
                        replacePath(it.path)
                        history.enter(it.path.size)
                    }
                }
            }
            return@FolderBrowserDialog
        }
        if (sheet) {
            val hint = when {
                busy || loading -> tr(R.string.sort_when_done)
                list == null -> tr(R.string.load_folder_first)
                else -> null
            }
            BrowserDisplaySheet(display, layout, scroll, anchor, hint, { sheet = false })
        }
        Column(Modifier.widthIn(max = if (display.grid) width else 760.dp).fillMaxSize()) {
            FolderBrowserHeader(shownPath.last().name, shownPath, ::up, Destination.storageParentLabel(folder.tree),
                access = null, display = display, busy = busy, loading = loading, back = ::goBack,
                exit = { path.clear() }, transferring = busy, width = width,
                refresh = ::refresh, showDisplay = { anchor = scroll.displayAnchor(anchor, display, layout); sheet = true },
                search = if (list == null) null else ({
                    viewer.problem = null
                    val origin = path.toList()
                    history.begin(origin, LocalSearchView(app, origin, cache))
                }))
            viewer.Notice()
            if (list != null) message?.let { FolderNotice(it.render(), false) { message = null; highlight = null } }
            PullToRefreshBox(isRefreshing = false, onRefresh = ::refresh, modifier = Modifier.fillMaxSize(),
                contentAlignment = Alignment.Center, enabled = !loading && !viewer.paused && list != null) {
                when {
                    visible == null || visible.list.items.isEmpty() -> if (!loading) FolderEmptyState(
                        if (list == null) tr(R.string.local_unavailable) else tr(R.string.folder_empty), busy, ::refresh)
                    else -> {
                        val shown = visible.list
                        val artwork = shown.artwork.takeIf { display.thumbnails }
                        LoadFolderArtwork(shown.window, visible.scroll, artwork, loading || sheet || viewer.paused)
                        FolderItems(shown.window, visible.scroll, display, layout, retaining = loading) { index, row, gridRow ->
                            val item = row.item
                            var details by remember(shown, item) { mutableStateOf(false) }
                            fun open() {
                                if (item.directory) path.add(LocalDirectory(folder.tree, shown.document(item).row))
                                else viewer.open(shown, item)
                            }
                            if (details && !loading && !busy) {
                                val entry = shown.document(item)
                                EntryDetails(entry.row, Destination.storageLabel(entry.tree) + entry.row.parent,
                                    tr(R.string.open_folder), { details = false }, ::open)
                            }
                            LocalFolderEntry(item, layout.takeIf { display.grid }, gridRow,
                                artwork?.takeIf { item.hasThumbnail }, busy || loading, highlight == index,
                                open = ::open, details = { details = true }, preview = { viewer.preview(shown, index) },
                                choose = { viewer.open(shown, item, true) },
                                send = { viewer.send(shown.document(item), send) })
                        }
                    }
                }
                if (loading) FolderReadProgress(Modifier.align(Alignment.TopCenter))
            }
        }
    }
}
