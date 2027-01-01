package com.flitkin.bridge

import android.graphics.Bitmap
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import java.io.File
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.collectLatest

private const val PREVIEW_PREFETCH_DELAY_MS = 60L
private const val VIDEO_PREVIEW_DELAY_MS = 450L
private const val PREVIEWS_BEHIND = 1
private const val LEGACY_PREVIEWS_AHEAD = 1

internal suspend fun loadFolderPhoto(cache: File, fetch: suspend (File) -> Unit): Bitmap =
    withContext(Dispatchers.IO) {
        val file = PreviewCache.create(cache)
        try {
            fetch(file)
            ensureActive()
            renderFolderFile(file, false, 0).first
        } finally {
            file.delete()
        }
    }

internal class PreviewWork {
    var job: Job? = null
    var generation by mutableIntStateOf(0)
        private set

    fun cancel() {
        if (job?.isActive != true) return
        job?.cancel()
        // Resume previews if opening a player fails without ever pausing the viewer.
        generation++
    }
}

private class MediaLane(private val scope: CoroutineScope) {
    private var key: Any? = null
    private var work: Deferred<Result<Unit>>? = null
    private var frames = emptyMap<FolderItem, CompletableDeferred<Unit>>()

    fun pending(item: FolderItem) = key == item && work?.isActive == true || frames[item]?.isActive == true

    suspend fun prefetch(items: List<FolderItem>, artwork: FolderArtwork) {
        val missing = items.filter(artwork::needsPreview)
        if (missing.isEmpty()) return
        run(missing) {
            frames = missing.associateWith { CompletableDeferred() }
            try {
                artwork.prefetchPreviews(missing) { frames[it]?.complete(Unit) }
            } finally {
                frames.values.forEach { it.complete(Unit) }
                frames = emptyMap()
            }
        }
    }

    suspend fun finishBatch() {
        if (key is List<*>) work?.await()
    }

    suspend fun keep(needed: FolderItem) {
        // A selected frame can be shown before the rest of its batch arrives.
        frames[needed]?.let { it.await(); return }
        if (key != needed && key != (needed to MediaVariant.DETAIL)) cancelWork()
    }

    private suspend fun cancelWork() {
        work?.cancelAndJoin()
        work = null
        key = null
    }

    suspend fun run(needed: Any, action: suspend () -> Unit) {
        if (key != needed || work?.isCancelled == true) cancelWork()
        val task = work ?: scope.async {
            try { Result.success(action()) }
            catch (e: CancellationException) { throw e }
            catch (e: Exception) { Result.failure(e) }
        }.also { work = it; key = needed }
        val result = task.await()
        work = null
        key = null
        result.getOrThrow()
    }
}

private fun MediaStatus.message(): UiMessage? = when (this) {
    MediaStatus.OK -> null
    MediaStatus.STALE -> msg(R.string.preview_file_changed)
    MediaStatus.NOT_LOCAL -> msg(R.string.file_not_local)
    MediaStatus.TOO_LARGE -> msg(R.string.preview_limit)
    MediaStatus.UNSUPPORTED -> msg(R.string.unsupported_media)
    MediaStatus.BUSY -> msg(R.string.sharing_busy)
    MediaStatus.DECODE_FAILED -> msg(R.string.preview_generation_failed)
}

@Composable
internal fun FolderMediaViewer(
    window: FolderWindow, index: Int, readBatch: suspend (Int) -> FolderPage,
    load: (suspend (FolderItem, (Long) -> Unit) -> Bitmap)? = null,
    artwork: FolderArtwork, legacy: ThumbnailLoader? = null, covers: Boolean, paused: Boolean,
    play: (FolderItem) -> Unit, openWith: ((FolderItem) -> Unit)? = null,
    streamAction: @Composable () -> Unit = {}, notice: @Composable () -> Unit = {},
    saveGallery: ((Int, FolderItem) -> Unit)? = null, saving: Boolean = false,
    videoPreview: (Boolean) -> Unit = {}, previewWork: PreviewWork = remember { PreviewWork() }, close: () -> Unit
) {
    val navigator = remember(window) { MediaNavigator(window) }
    var section by remember(navigator, index) { mutableStateOf(navigator.initial(index)) }
    val (strip, initial) = section
    val pager = key(strip) { rememberPagerState(initialPage = initial) { strip.count } }
    val edges = remember(navigator, strip) {
        mutableStateMapOf<Boolean, MediaNavigator.Edge>().apply {
            for (forward in listOf(false, true)) {
                navigator.cachedNeighbor(strip, forward)?.let { put(forward, MediaNavigator.Edge(it)) }
            }
        }
    }
    // Keep the media lane alive when a page boundary replaces the pager.
    val activeStrip by rememberUpdatedState(strip)
    val activePager by rememberUpdatedState(pager)
    val activeEdges by rememberUpdatedState(edges)
    var filmstrip by remember(navigator, index) { mutableStateOf(emptyList<FolderItem>()) }
    var filmstripRadius by remember(navigator, index) { mutableIntStateOf(0) }
    var retry by remember { mutableIntStateOf(0) }
    var resume by remember(navigator, index) { mutableStateOf<Int?>(null) }
    var error by remember { mutableStateOf<UiMessage?>(null) }
    var zoomed by remember { mutableStateOf<FolderItem?>(null) }
    var progress by remember { mutableFloatStateOf(0f) }
    var direction by remember(navigator, index) { mutableStateOf<Int?>(null) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val remote = window.route == "Tailscale"
    DisposableEffect(artwork) { onDispose { artwork.selected = null } }

    LaunchedEffect(navigator, index, lifecycle, retry, paused, covers, artwork, previewWork.generation) {
        if (paused) return@LaunchedEffect
        previewWork.job = currentCoroutineContext().job
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            val stripWork = if (!covers) null else launch {
                var work: Job? = null
                var batch = emptyList<FolderItem>()
                val attempted = mutableSetOf<FolderItem>()
                snapshotFlow {
                    val selected = activeStrip[activePager.settledPage]
                    selected to filmstrip.filter { it != selected || error != null }
                }.collectLatest { (selected, visible) ->
                    // Keep a useful batch alive across pager changes and filmstrip drags.
                    work?.let { job ->
                        if (batch.none { it in visible && artwork.needsCover(it) }) job.cancel()
                        job.join()
                    }
                    attempted.retainAll(visible.toSet())
                    if (visible.isEmpty()) return@collectLatest
                    if (selected?.videoType != null && filmstrip.firstOrNull() == selected) delay(VIDEO_PREVIEW_DELAY_MS)
                    for (missing in visible.filter { it !in attempted && artwork.needsCover(it) }.chunked(THUMBNAIL_BATCH)) {
                        batch = missing
                        work = launch {
                            artwork.loadFilmstrip(missing, legacy) { it in filmstrip }
                            attempted.addAll(missing)
                        }
                        work?.join()
                    }
                }
            }
            val lane = MediaLane(this)
            var previousPager = activePager
            var previous = activePager.settledPage
            var sampled: FolderItem? = null
            var explicit = retry != 0
            suspend fun preview(item: FolderItem, foreground: Boolean) {
                if (foreground) lane.keep(item)
                if (!item.photo && (!covers || !item.hasThumbnail)) return
                if (!foreground && !item.photo && window.localItems != null) return
                val requested = when {
                    window.media -> MediaVariant.PREVIEW
                    item.photo -> MediaVariant.DETAIL
                    else -> MediaVariant.THUMB
                }
                if (!foreground && lane.pending(item)) lane.keep(item)
                if (artwork.cached(item, requested)) return
                val force = foreground && explicit
                if (foreground && !item.photo && !force && artwork.best(item) != null) {
                    delay(VIDEO_PREVIEW_DELAY_MS)
                }
                lane.run(item) {
                    if (window.media) {
                        var status = artwork.derived(item, requested, force)
                        if (status == MediaStatus.TOO_LARGE)
                            status = artwork.derived(item, MediaVariant.THUMB, force)
                        if (status != MediaStatus.OK) {
                            if (!item.photo && status != MediaStatus.STALE) {
                                if (foreground) error = status.message()
                            } else throw FolderError(checkNotNull(status.message()))
                        }
                    } else if (item.photo) {
                        val bitmap = checkNotNull(load)(item) { if (artwork.selected == item) progress = it.toFloat() / item.size }
                        ensureActive()
                        artwork.store(item, requested, bitmap)
                    } else artwork.load(listOf(item), legacy)
                }
            }

            suspend fun edge(forward: Boolean): MediaNavigator.Edge {
                val edges = activeEdges
                if (resume == null) edges[forward]?.let { return it }
                lane.run(forward) {
                    edges[forward] = navigator.adjacent(section.first, forward, resume, readBatch)
                }
                resume = null
                return checkNotNull(edges[forward])
            }

            snapshotFlow {
                val current = activePager
                current to Triple(current.settledPage, current.targetPage, zoomed)
            }.collectLatest { (source, position) ->
                val (page, target, zoom) = position
                val strip = section.first
                error = null
                progress = 0f
                if (source !== previousPager || page != previous) {
                    if (source === previousPager) direction = if (page > previous) 1 else -1
                    previousPager = source
                    previous = page
                    resume = null
                }
                val item = strip[page]
                artwork.selected = item
                artwork.retain(navigator.retain(strip))
                try {
                    if (item == null) {
                        val forward = page > strip.last
                        val boundary = edge(forward)
                        if (boundary.resume != null) return@collectLatest
                        val next = boundary.strip
                        if (next != null) {
                            val pos = if (forward) next.first else next.last
                            artwork.selected = next[pos]
                            section = next to pos
                        } else section = if (forward) strip.copy(after = false) to strip.last
                            else strip.copy(before = false) to 0
                        return@collectLatest
                    }
                    if (target != page) {
                        if (!remote && artwork.prefetch) try {
                            val next = strip[target] ?: edge(target > page).strip?.let { it[if (target > page) it.first else it.last] }
                            if (next != null && artwork.prefetch) preview(next, false)
                        } catch (e: CancellationException) { throw e }
                        catch (_: Exception) { /* Retry on selection. */ }
                        return@collectLatest
                    }
                    if (item.photo && item != sampled) {
                        sampled = item
                        Diagnostics.preview(when {
                            artwork.cached(item, MediaVariant.PREVIEW) -> PreviewSample.PREVIEW_HIT
                            artwork.best(item) != null -> PreviewSample.THUMBNAIL_HIT
                            lane.pending(item) -> PreviewSample.PREVIEW_PENDING
                            else -> PreviewSample.PREVIEW_MISS
                        })
                    }
                    preview(item, true)
                    explicit = false
                    if (window.media && artwork.needsDetail(item) && zoom == item) {
                        lane.run(item to MediaVariant.DETAIL) {
                            if (artwork.derived(item, MediaVariant.DETAIL) == MediaStatus.STALE)
                                throw DirectoryUnavailable(SORT_EXPIRED)
                        }
                    }
                } catch (e: CancellationException) { throw e }
                catch (e: DirectoryUnavailable) {
                    Diagnostics.warn(LogEvent.FILE_OPEN, e)
                    stripWork?.cancel()
                    artwork.retain(emptySet())
                    error = msg(R.string.preview_index_expired)
                    return@collectLatest
                }
                catch (e: Exception) {
                    Diagnostics.warn(LogEvent.FILE_OPEN, e)
                    if (item == null || !artwork.cached(item, MediaVariant.PREVIEW))
                        error = (e as? FolderError)?.detail ?: msg(R.string.preview_refresh)
                    return@collectLatest
                }
                if (remote || !artwork.prefetch) return@collectLatest
                lane.finishBatch()
                delay(if (item.photo) PREVIEW_PREFETCH_DELAY_MS else VIDEO_PREVIEW_DELAY_MS)
                if (!artwork.prefetch) return@collectLatest
                try {
                    val previewsAhead = if (window.media) MediaVariant.PREVIEW.count else LEGACY_PREVIEWS_AHEAD
                    val step = direction ?: 1
                    // Resolve enough entries for both sides of the strip without widening preview batches.
                    val ahead = strip.neighbors(page, step, maxOf(filmstripRadius, previewsAhead), ::edge)
                    val back = strip.neighbors(page, -step, maxOf(filmstripRadius, PREVIEWS_BEHIND), ::edge)
                    val forward = ahead.take(previewsAhead).filter { it.photo || covers }
                    val reverse = back.take(PREVIEWS_BEHIND).filter { it.photo || covers }
                    val batches = if (window.media && direction == null && reverse.isNotEmpty()) {
                        listOf(forward.take(1) + reverse, forward.drop(1))
                    } else listOf(forward, reverse)
                    var budget = artwork.previewWindow(previewsAhead + PREVIEWS_BEHIND)
                    for (items in batches) {
                        if (!artwork.prefetch) break
                        if (window.media) {
                            val batch = items.take(budget)
                            budget -= batch.size
                            lane.prefetch(batch, artwork)
                        } else items.firstOrNull()?.let { preview(it, false) }
                    }
                } catch (e: CancellationException) { throw e }
                catch (_: Exception) { /* Retry on selection. */ }
            }
        }
    }

    if (strip[pager.settledPage]?.videoType != null) {
        LifecycleResumeEffect(navigator) {
            videoPreview(true)
            onPauseOrDispose { videoPreview(false) }
        }
    }
    val active = pager.currentPage
    var controls by remember(navigator, index) { mutableStateOf(true) }
    val current = strip[active]
    val needsSearch = current == null && edges[active > strip.last]?.resume != null
    val visible = controls || current?.videoType != null || error != null || needsSearch
    PhotoDialog(visible, close, top = {
        FolderFileBar(current?.name ?: tr(R.string.media_preview), close, tr(R.string.close_preview),
            strip.position(active, window.total)) {
            Box(Modifier.size(48.dp), contentAlignment = Alignment.Center) { streamAction() }
            if (openWith != null && current?.externalType != null) {
                IconButton({ openWith(current) }, enabled = !saving && !pager.isScrollInProgress) {
                    Icon(painterResource(R.drawable.ic_open_with), tr(R.string.open_with))
                }
            }
            val entry = strip.entries.getOrNull(active - strip.first)
            if (saveGallery != null && entry != null) {
                val item = entry.value
                var menu by remember(item) { mutableStateOf(false) }
                Box {
                    IconButton({ menu = true }, enabled = !saving && !pager.isScrollInProgress) {
                        Icon(painterResource(R.drawable.ic_more), tr(R.string.more_actions, item.name))
                    }
                    BridgeDropdownMenu(menu, onDismissRequest = { menu = false }) {
                        DropdownMenuItem(text = { Text(tr(R.string.save_gallery)) }, enabled = !saving, onClick = {
                            menu = false
                            saveGallery(strip.start + entry.index, item)
                        })
                    }
                }
            }
        }
        Column(Modifier.padding(horizontal = 12.dp)) { notice() }
    }, bottom = {
        if (error != null) Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(error?.render().orEmpty(), Modifier.weight(1f, fill = false))
            TextButton({ retry++ }) { Text(tr(R.string.retry)) }
        }
        if (current?.videoType != null) Box(Modifier.fillMaxWidth()) {
            VideoDuration(artwork.duration(current), Modifier.align(Alignment.CenterEnd).padding(horizontal = 12.dp))
        }
        if (covers) PhotoFilmstrip(strip, edges[false]?.strip, edges[true]?.strip, pager, artwork, !saving,
            viewport = { items, radius ->
                filmstrip = items
                filmstripRadius = radius
            }) { next, page ->
            direction = if (next.start > strip.start) 1 else -1
            section = next to page
        }
    }) {
        HorizontalPager(pager, userScrollEnabled = !saving, modifier = Modifier.fillMaxSize(), beyondViewportPageCount = 1) { page ->
            val forward = page > strip.last
            val edge = if (strip[page] == null) edges[forward] else null
            val item = strip[page] ?: edge?.strip?.let { it[if (forward) it.first else it.last] }
            val bitmap = item?.let { artwork.best(it) }
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                when {
                    item != null && !item.photo -> VideoCover(item, bitmap) {
                        if (!saving) {
                            previewWork.cancel()
                            play(item)
                        }
                    }
                    bitmap != null -> key(item) {
                        ZoomablePhoto(bitmap.asImageBitmap(), item.name, item, onTap = { controls = !controls }) { zoomed = item }
                    }
                    page == pager.settledPage && edge?.resume != null -> TextButton({
                        resume = edge.resume
                        retry++
                    }) { Text(tr(R.string.find_more_media)) }
                    page == pager.settledPage && error != null -> Unit
                    page == pager.settledPage && progress > 0f -> CircularProgressIndicator(progress = { progress })
                    else -> CircularProgressIndicator()
                }
            }
        }
    }
}

@Composable
private fun VideoCover(item: FolderItem, bitmap: Bitmap?, play: () -> Unit) {
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        if (bitmap != null) Image(bitmap.asImageBitmap(), item.name, Modifier.fillMaxSize())
        IconButton(play, Modifier.size(72.dp).background(Color.Black.copy(alpha = .6f), CircleShape)) {
            Icon(painterResource(R.drawable.ic_play), tr(R.string.play_named, item.name), Modifier.size(44.dp), tint = Color.White)
        }
    }
}
