package com.flitkin.bridge

import android.content.ComponentCallbacks2
import android.content.res.Configuration
import android.os.SystemClock
import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

@Composable
internal fun searchHitLabel(hit: SearchName, pattern: IntArray): AnnotatedString {
    val colors = MaterialTheme.colorScheme
    val marks by key(hit, pattern) {
        produceState(emptyList<IntRange>()) {
            value = withContext(Dispatchers.Default) { hit.highlights(pattern) }
        }
    }
    return remember(hit.name, marks, colors) {
        val style = SpanStyle(color = colors.onTertiaryContainer, background = colors.tertiaryContainer,
            fontWeight = FontWeight.SemiBold)
        buildAnnotatedString {
            append(hit.name)
            for (range in marks) addStyle(style, range.first, range.last + 1)
        }
    }
}

internal enum class SearchAction { DEFAULT, LOCATE, PREVIEW, PLAY, OPEN_WITH, DOWNLOAD, GALLERY, SEND }

internal fun SearchName.primaryLabel(local: Boolean): Int = when {
    directory -> R.string.enter_folder
    displayItem().playableVideo -> R.string.play
    displayItem().previewable || local && localItem(0).inMediaStrip(true) -> R.string.preview
    local -> R.string.open_file
    else -> R.string.show_in_folder
}

@Composable
internal fun ResultPath(path: String, enabled: Boolean, locate: () -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp)
        .clickable(enabled, onClickLabel = tr(R.string.show_in_folder), role = Role.Button, onClick = locate),
        verticalAlignment = Alignment.CenterVertically) {
        Icon(painterResource(R.drawable.ic_folder), null, Modifier.padding(end = 4.dp).size(16.dp), tint = folderColor)
        Text(path.ifEmpty { tr(R.string.root_directory) }, maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
            style = MaterialTheme.typography.bodySmall, color = folderColor)
    }
}

@Composable
internal fun SearchResultMenu(hit: SearchName, enabled: Boolean, local: Boolean, canPreview: Boolean,
                              choose: (SearchAction) -> Unit) {
    var menu by remember(hit, enabled) { mutableStateOf(false) }
    val item = hit.displayItem()
    Box {
        IconButton({ menu = true }, enabled = enabled) {
            Icon(painterResource(R.drawable.ic_more), tr(R.string.more_actions, hit.name))
        }
        BridgeDropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            fun select(action: SearchAction) { menu = false; choose(action) }
            DropdownMenuItem({ Text(tr(R.string.show_in_folder)) }, { select(SearchAction.LOCATE) })
            if (hit.directory) return@BridgeDropdownMenu
            if (item.playableVideo) DropdownMenuItem({ Text(tr(R.string.play)) }, { select(SearchAction.PLAY) })
            if (canPreview) DropdownMenuItem({ Text(tr(R.string.preview)) }, { select(SearchAction.PREVIEW) })
            if (local || item.externalType != null) {
                DropdownMenuItem({ Text(tr(R.string.open_with)) }, { select(SearchAction.OPEN_WITH) })
            }
            HorizontalDivider()
            if (local) DropdownMenuItem({ Text(tr(R.string.send_local_file, hit.name)) }, { select(SearchAction.SEND) })
            else {
                if (item.canSaveToGallery) DropdownMenuItem({ Text(tr(R.string.save_gallery)) }, { select(SearchAction.GALLERY) })
                DropdownMenuItem({ Text(tr(R.string.download_to_phone)) }, { select(SearchAction.DOWNLOAD) })
            }
        }
    }
}

internal data class SearchDisplay(val request: Any, val query: String, val progress: ScanState, val results: SearchResults,
                                  val created: Long)

internal abstract class BrowserSearch<Location>(private val directory: ThumbnailDirectory, protected val pool: FolderThumbnailPool) {
    val route get() = directory.route
    open val perQuery = false
    abstract fun expired(): Boolean
    abstract suspend fun request(query: String, refresh: Boolean, publish: (NameIndex) -> Unit)
    abstract suspend fun validate()
    abstract suspend fun locate(hit: SearchName, order: FolderOrder, showParent: Boolean = false): Location
    open fun relativeParent(hit: SearchName) = hit.parent
    open fun canPreview(hit: SearchName) = hit.displayItem().previewable
    open fun failure(locating: Boolean) = msg(if (locating) R.string.locate_failed else R.string.refresh_search)

    val channel = Mutex()
    var input by mutableStateOf(TextFieldValue())
    val list = LazyListState()
    var trimmed by mutableStateOf(false)
    var focusOnOpen = true
    var lastOpened by mutableStateOf<SearchName?>(null)
    var display by mutableStateOf<SearchDisplay?>(null)
    protected val loaded = mutableStateMapOf<SearchName, FolderThumbnailPool.Image>()

    open fun invalidate() = resetResults()

    fun resetResults(keepRows: Boolean = false) {
        loaded.clear()
        lastOpened = null
        if (!keepRows) display = null
    }

    protected fun parent(hit: SearchName) = directory.copy(path = directory.path + hit.parent)
    fun cover(hit: SearchName) = if (hit.modified <= 0) null
        else loaded[hit]?.bitmap ?: pool.get(parent(hit).key(hit.displayItem()))?.bitmap

    suspend fun loadCovers(visible: List<SearchName>, order: FolderOrder) {
        val missing = visible.filter { hit ->
            !hit.directory && hit.modified > 0 && cover(hit) == null &&
                hit.displayItem().let { it.photo || it.videoType != null }
        }
        for (group in missing.groupBy { it.parent }.values) loadGroup(group, order)
    }

    protected abstract suspend fun loadGroup(group: List<SearchName>, order: FolderOrder)
}

internal class SearchView(
    private val search: FolderSearch, directory: ThumbnailDirectory, pool: FolderThumbnailPool,
    private val peer: Computer, private val root: String, private val loader: ThumbnailLoader?
) : BrowserSearch<SearchLocation>(directory, pool) {
    override val perQuery = search.provider != null
    override fun expired() = search.expired()
    override suspend fun request(query: String, refresh: Boolean, publish: (NameIndex) -> Unit) =
        search.request(query, refresh, publish)
    override suspend fun validate() = search.validate()
    override suspend fun locate(hit: SearchName, order: FolderOrder, showParent: Boolean) =
        search.locate(hit, order, showParent = showParent)
    override fun invalidate() {
        search.invalidate()
        super.invalidate()
    }

    override suspend fun loadGroup(group: List<SearchName>, order: FolderOrder) {
        val tail = route == "Tailscale"
        val pending = group.associateBy { it.displayItem() }.toMutableMap()
        for (hit in group) {
            if (hit.displayItem() !in pending) continue
            val location = withContext(Dispatchers.Default) { search.locate(hit, order, artwork = true) }
            val page = location.page ?: continue
            val matches = page.items.mapNotNull { item ->
                val row = pending.remove(item.copy(id = "")) ?: return@mapNotNull null
                if (item.hasThumbnail) row to item else null
            }
            if (matches.isEmpty()) continue
            val id = location.directories.lastOrNull()?.id ?: root
            val directory = parent(hit)
            val cache = FolderArtwork(thumbnails = pool, directory = directory,
                media = if (page.media) mediaLoader(peer, id, tail) else null)
            cache.load(matches.map { it.second }, loader ?: thumbnailLoader(peer, id, tail))
            for ((row, item) in matches) pool.get(directory.key(item))?.let { loaded[row] = it }
        }
    }
}

@Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
@Composable
internal fun ObserveFolderMemory(release: () -> Unit) {
    val app = LocalContext.current.applicationContext
    val onRelease by rememberUpdatedState(release)
    DisposableEffect(app) {
        val callback = object : ComponentCallbacks2 {
            override fun onConfigurationChanged(newConfig: Configuration) {}
            override fun onLowMemory() = onRelease()
            override fun onTrimMemory(level: Int) {
                if (level >= ComponentCallbacks2.TRIM_MEMORY_RUNNING_LOW &&
                    level != ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN) onLowMemory()
            }
        }
        app.registerComponentCallbacks(callback)
        onDispose { app.unregisterComponentCallbacks(callback) }
    }
}

@Composable
internal fun <Location> FolderSearchPanel(view: BrowserSearch<Location>, title: String, order: FolderOrder, covers: Boolean,
                                         close: () -> Unit, busy: Boolean = false, send: ((SearchName) -> Unit)? = null,
                                         open: (SearchName, Location, SearchAction) -> Unit) {
    var retry by remember { mutableIntStateOf(0) }
    var action by remember { mutableStateOf(SearchAction.LOCATE) }
    var selected by remember(view, retry, view.trimmed) { mutableStateOf<SearchName?>(null) }
    val query = view.input.text.trim()
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val field = remember { FocusRequester() }
    val trimmed = view.trimmed
    val locating = selected != null
    val requested = query.removePrefix("?").isNotBlank()
    var revision by remember(view) { mutableIntStateOf(0) }
    val searchKey = if (view.perQuery) query else if (requested) "local" else ""
    var forceRefresh by remember(view) { mutableStateOf(false) }
    var index by remember(view, retry, trimmed, locating, revision, searchKey) { mutableStateOf<NameIndex?>(null) }
    var failure by remember(view, retry, trimmed) {
        mutableStateOf(if (trimmed) msg(R.string.memory_index_cleared) else null)
    }
    fun failed(e: Exception, locating: Boolean = false) {
        Diagnostics.warn(LogEvent.SHARE_LOAD, e)
        view.invalidate()
        failure = (e as? FolderError)?.detail ?: view.failure(locating)
    }
    LaunchedEffect(view) {
        if (view.focusOnOpen) {
            view.focusOnOpen = false
            field.requestFocus()
            keyboard?.show()
        }
    }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LaunchedEffect(view, retry, lifecycle, locating, trimmed, failure, revision, searchKey) {
        if (!requested || trimmed || locating || failure != null) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            try {
                val cached = view.display?.takeIf {
                    view.perQuery && !forceRefresh && it.query == query && it.progress.done && it.progress.failure == null &&
                        SystemClock.elapsedRealtime() - it.created < SEARCH_TTL_MS
                }
                if (cached == null && (view.perQuery || view.display == null)) delay(300)
                withContext(Dispatchers.Default) {
                    view.channel.withLock {
                        val refresh = forceRefresh || (!view.perQuery && view.display != null && view.expired())
                        if (cached != null) {
                            view.validate()
                            ensureActive()
                            if (view.display === cached) {
                                index = NameIndex(ProviderMatches(query, cached.progress, cached.results))
                            }
                        } else view.request(view.input.text.trim(), refresh) { index = it }
                        forceRefresh = false
                    }
                }
                awaitCancellation()
            } catch (e: Exception) {
                ensureActive()
                failed(e)
            } finally {
                index = null
            }
        }
    }
    LaunchedEffect(view, retry, lifecycle, locating, trimmed, failure, requested) {
        if (!requested || trimmed || locating || failure != null) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            try {
                while (isActive) {
                    delay(FOLDER_ACCESS_CHECK_MS)
                    withContext(Dispatchers.Default) { view.channel.withLock { view.validate() } }
                }
            } catch (e: Exception) {
                ensureActive()
                failed(e)
            }
        }
    }
    val active = index
    val initialQuery = remember(active) { query }
    val request = remember(active, query) { Any() }
    val current by rememberUpdatedState(request)
    LaunchedEffect(request) {
        if (!requested) view.display = null
        if (active != null) withContext(Dispatchers.Default) {
            if (query != initialQuery && !view.perQuery) delay(300)
            active.match(query) { state, rows ->
                ensureActive()
                if (current !== request || active !== index || view.input.text.trim() != query) return@match
                if (!state.done && state.failure == null && rows.total == 0 && (view.display?.results?.total ?: 0) > 0)
                    return@match
                val created = view.display?.takeIf { view.perQuery && it.results === rows }?.created
                view.display = SearchDisplay(request, query, state, rows, created ?: SystemClock.elapsedRealtime())
            }
        }
    }
    val shown = view.display?.takeIf { query.isNotEmpty() || it.request === request }
    val hits = shown?.results
    val progress = shown?.progress ?: ScanState()
    val ready = shown?.request === request && active != null && !locating && !busy && failure == null
    LaunchedEffect(view.lastOpened, ready) {
        if (ready && view.lastOpened != null) {
            delay(900)
            view.lastOpened = null
        }
    }
    LaunchedEffect(view, hits, progress.done, covers, request, ready, lifecycle) {
        if (!covers || hits == null || !progress.done || !ready) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            snapshotFlow {
                if (view.list.isScrollInProgress) emptyList()
                else view.list.layoutInfo.visibleItemsInfo.mapNotNull { hits.rows.getOrNull(it.index) }
            }.collectLatest { visible ->
                if (visible.isEmpty()) return@collectLatest
                delay(120)
                try {
                    view.channel.withLock {
                        if (current === request && active === index && view.input.text.trim() == query)
                            view.loadCovers(visible, order)
                    }
                } catch (e: Exception) {
                    ensureActive()
                    if (e is FolderError && e.invalidated) {
                        view.invalidate()
                        failure = e.detail
                    } else Diagnostics.warn(LogEvent.PREVIEW, e)
                }
            }
        }
    }
    LaunchedEffect(selected) {
        val hit = selected ?: return@LaunchedEffect
        try {
            val location = withContext(Dispatchers.Default) {
                view.channel.withLock { view.locate(hit, order, showParent = action == SearchAction.LOCATE) }
            }
            ensureActive()
            view.lastOpened = hit
            open(hit, location, action)
            selected = null
        } catch (e: Exception) {
            ensureActive()
            selected = null
            failed(e, locating = true)
        }
    }
    LaunchedEffect(view.list.isScrollInProgress) {
        if (view.list.isScrollInProgress) keyboard?.hide()
    }
    Column(Modifier.widthIn(max = 760.dp).fillMaxSize().imePadding()) {
        BridgeSearchHeader(view.input, {
            if (it.text.encodeToByteArray().size <= SEARCH_QUERY_BYTES) {
                if (it.text != view.input.text) {
                    selected = null
                    if (!view.perQuery && progress.done && view.expired()) revision++
                    view.resetResults(keepRows = it.text.isNotBlank())
                    view.list.requestScrollToItem(0)
                }
                view.input = it
            }
        }, tr(R.string.search_files), field, close, onClear = {
            selected = null
            view.resetResults()
            view.input = TextFieldValue()
            field.requestFocus()
            keyboard?.show()
        }) {
            IconButton({ selected = null; view.trimmed = false; view.invalidate(); forceRefresh = true; retry++ }) {
                Icon(painterResource(R.drawable.ic_refresh), tr(R.string.refresh_index))
            }
        }
        val status = when {
            failure != null -> failure?.render().orEmpty()
            selected != null -> tr(R.string.locating)
            !requested -> title
            active == null && shown == null -> tr(R.string.indexing)
            else -> listOfNotNull(progress.failure?.render(), if (!progress.done) tr(R.string.indexing) else null,
                qty(R.plurals.scanned_items, progress.scanned), if (query.isNotEmpty()) qty(R.plurals.found_items, hits?.total ?: 0) else title,
                if (hits?.more == true) tr(R.string.top_results) else null).joinToString(" · ")
        }
        Text(status, Modifier.padding(horizontal = 16.dp, vertical = 8.dp), style = MaterialTheme.typography.bodySmall)
        if (requested && failure == null && (!progress.done || selected != null)) LinearProgressIndicator(Modifier.fillMaxWidth())
        if (hits != null && failure == null) LazyColumn(state = view.list) {
            items(hits.rows, key = { it.path }) { hit ->
                val label = searchHitLabel(hit, hits.pattern)
                val item = remember(hit) { hit.displayItem() }
                val video = remember(item) { item.playableVideo }
                val canPreview = remember(view, hit) { view.canPreview(hit) }
                val preview = canPreview || video
                val image = if (covers) view.cover(hit) else null
                val kind = remember(item) { historyFileKind(item.name) }
                fun canChoose() = ready && current === request && active === index && view.input.text.trim() == query &&
                    selected == null && failure == null
                fun choose(next: SearchAction) {
                    if (!canChoose()) return
                    focus.clearFocus()
                    action = next
                    selected = hit
                }
                ListItem(headlineContent = { Text(label, Modifier.heightIn(min = 52.dp).wrapContentHeight(),
                    maxLines = 2, overflow = TextOverflow.Ellipsis) },
                    supportingContent = {
                        ResultPath(view.relativeParent(hit), ready) { choose(SearchAction.LOCATE) }
                    }, leadingContent = {
                        val label = tr(if (video) R.string.play_named else R.string.preview_named, hit.name)
                        val action = if (preview) Modifier.semantics { contentDescription = label }
                            .clickable(enabled = ready, role = Role.Button) {
                                choose(SearchAction.DEFAULT)
                            } else Modifier
                        Column(action.widthIn(min = 48.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                            if (image != null) Image(image.asImageBitmap(), tr(R.string.thumbnail_named, hit.name),
                                Modifier.size(48.dp).clip(MaterialTheme.shapes.small), contentScale = ContentScale.Crop)
                            else Box(Modifier.size(48.dp), contentAlignment = Alignment.Center) {
                                Icon(painterResource(if (hit.directory) R.drawable.ic_folder else kind.icon),
                                    if (hit.directory) tr(R.string.folder) else null,
                                    tint = if (hit.directory) folderColor else kind.palette.icon(LocalAppearance.current.isDark()))
                            }
                        }
                    }, trailingContent = {
                        SearchResultMenu(hit, ready, send != null, canPreview) { next ->
                            if (next == SearchAction.SEND && send != null) {
                                if (canChoose()) { focus.clearFocus(); send(hit) }
                            } else choose(next)
                        }
                    }, colors = if (view.lastOpened == hit && ready) ListItemDefaults.colors(
                        containerColor = MaterialTheme.colorScheme.secondaryContainer) else ListItemDefaults.colors(),
                    modifier = Modifier.clickable(enabled = ready, onClickLabel = tr(hit.primaryLabel(send != null))) {
                        choose(SearchAction.DEFAULT)
                    })
            }
        }
    }
}
