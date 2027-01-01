package com.flitkin.bridge

import android.graphics.Bitmap
import android.net.Uri
import android.util.LruCache
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.runtime.*
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

private const val VISIBLE_COVER_DELAY_MS = 100L
private const val DESKTOP_COVER_DELAY_MS = 50L
private const val DESKTOP_COVER_BATCH = 6
private const val IDLE_COVER_DELAY_MS = 420L
private const val NEARBY_COVERS_PER_SIDE = 3
private const val RECENT_COVER_LIMIT = THUMBNAIL_BATCH - 2 * NEARBY_COVERS_PER_SIDE
private const val RECENT_COVER_RADIUS = 2 * THUMBNAIL_BATCH
private val retryDelaysMs = listOf(0L, 250L, 600L)

private const val ARGB_8888_BYTES_PER_PIXEL = 4
private const val THUMBNAIL_HEAP_DIVISOR = 24
private const val MIN_THUMBNAIL_CACHE_BYTES = 2L shl 20
private const val MAX_THUMBNAIL_CACHE_BYTES = 8L shl 20

private fun thumbnailBudget(): Int = (Runtime.getRuntime().maxMemory() / THUMBNAIL_HEAP_DIVISOR)
    .coerceIn(MIN_THUMBNAIL_CACHE_BYTES, MAX_THUMBNAIL_CACHE_BYTES).toInt()

internal fun localThumbnailBudget(heap: Long = Runtime.getRuntime().maxMemory()): Int =
    (heap / 12).coerceIn(MIN_THUMBNAIL_CACHE_BYTES, 32L shl 20).toInt()

private fun MediaVariant.prefetchCapacity(availableBytes: Int): Int =
    availableBytes.coerceAtLeast(0) / (edge * edge * ARGB_8888_BYTES_PER_PIXEL)

private enum class CoverLoad { STANDARD, VISIBLE, PREFETCH }

private fun Exception.transientCoverFailure() = when (this) {
    is FolderError -> retryable && !invalidated
    is DirectoryUnavailable, is javax.net.ssl.SSLException -> false
    else -> this is IOException
}

private data class Rendered(val variant: MediaVariant, val bitmap: Bitmap)

internal data class ThumbnailDirectory(val route: String, val path: String, val tree: Uri? = null) {
    fun key(item: FolderItem) = FolderThumbnailPool.Key(this, item.copy(id = ""))
}

internal class FolderThumbnailPool(
    budget: Int = thumbnailBudget()
) : LruCache<FolderThumbnailPool.Key, FolderThumbnailPool.Image>(budget) {
    data class Key(val scope: Any, val item: FolderItem)
    class Image(bitmap: Bitmap, val duration: Long) {
        var bitmap by mutableStateOf<Bitmap?>(bitmap)
    }

    override fun sizeOf(key: Key, value: Image) = checkNotNull(value.bitmap).allocationByteCount
    override fun entryRemoved(evicted: Boolean, key: Key, old: Image, replacement: Image?) {
        old.bitmap = null
    }
}

internal class FolderArtwork(
    budget: Int = thumbnailBudget(),
    private val media: MediaLoader? = null,
    private val thumbnails: FolderThumbnailPool = FolderThumbnailPool(budget),
    private val scope: Any = Any(),
    private val directory: ThumbnailDirectory? = null,
    private val conserve: () -> Boolean = { false },
    private val artworkKey: (FolderItem) -> FolderItem = { it }
) {
    private class Slot(image: FolderThumbnailPool.Image?) {
        var thumbnail by mutableStateOf(image)
        var preview by mutableStateOf<Rendered?>(null)
        var duration by mutableLongStateOf(image?.duration ?: 0)
        var sourceEdge = 0
        val failed = mutableMapOf<MediaVariant, MediaStatus>()
    }

    private val local = directory?.route == "local"
    private val localDecoder = Mutex()
    private val slots = mutableMapOf<FolderItem, Slot>()
    private fun key(item: FolderItem) = if (directory != null && item.modified > 0 && item.hasThumbnail)
        directory.key(item) else FolderThumbnailPool.Key(scope, artworkKey(item))
    private fun slot(item: FolderItem) = slots.getOrPut(artworkKey(item)) { Slot(thumbnails.get(key(item))) }

    private inner class Images(bytes: Int) : LruCache<FolderItem, Rendered>(bytes) {
        override fun sizeOf(key: FolderItem, value: Rendered) = value.bitmap.allocationByteCount
        override fun entryRemoved(evicted: Boolean, key: FolderItem, old: Rendered, replacement: Rendered?) {
            if (replacement != null) return
            slots[key]?.preview = null
        }
    }
    private val previews = Images(previewBudget())
    private val largePreview = previewEdge() == MediaVariant.DETAIL.edge
    val prefetch get() = largePreview && !conserve()

    private fun thumbnail(item: FolderItem): Bitmap? {
        val slot = slot(item)
        val current = slot.thumbnail?.bitmap
        if (current != null) return current
        return thumbnails.get(key(item))?.bitmap
    }
    fun image(item: FolderItem): Bitmap? = thumbnail(item) ?: slot(item).preview?.bitmap
    fun best(item: FolderItem): Bitmap? = slot(item).preview?.bitmap ?: thumbnail(item)
    fun duration(item: FolderItem) = slot(item).duration
    fun needsDetail(item: FolderItem) = largePreview && item.photo && slot(item).sourceEdge > MediaVariant.PREVIEW.edge &&
        slot(item).preview?.variant == MediaVariant.PREVIEW

    fun retain(ids: Set<String>) {
        slots.keys.filterNot { it.id in ids }.forEach {
            if (!local || ids.isEmpty()) thumbnails.remove(key(it))
            previews.remove(it)
            slots.remove(it)
        }
    }

    var selected: FolderItem? = null

    fun store(item: FolderItem, variant: MediaVariant, bitmap: Bitmap) {
        val slot = slot(item)
        slot.failed.remove(variant)
        if (variant == MediaVariant.THUMB) {
            thumbnails.put(key(item), FolderThumbnailPool.Image(bitmap, slot.duration))
            slot.thumbnail = thumbnails.get(key(item))
            return
        }
        if (item != selected) {
            val pinned = selected?.let { previews.get(artworkKey(it)) }?.bitmap?.allocationByteCount ?: 0
            if (pinned + bitmap.allocationByteCount > previews.maxSize()) return
        }
        previews.put(artworkKey(item), Rendered(variant, bitmap))
        slot.preview = previews.get(artworkKey(item))
    }

    fun cached(item: FolderItem, variant: MediaVariant): Boolean =
        (variant == MediaVariant.THUMB && thumbnails.get(key(item)) != null) ||
            (previews.get(artworkKey(item))?.variant?.code ?: -1) >= variant.code

    private suspend fun request(items: List<FolderItem>, variant: MediaVariant, speculative: Boolean,
                                filmstrip: Boolean = false, received: (FolderItem, MediaStatus) -> Unit) {
        val task = currentCoroutineContext()
        val fetch = checkNotNull(media)
        val requested = items.associateWith(::slot)
        fun publish(item: FolderItem, header: MediaHeader, bitmap: Bitmap?) {
            task.ensureActive()
            val slot = requested.getValue(item)
            // An overlapping request can invalidate the file while this frame is in flight.
            if (slots[artworkKey(item)] !== slot) return received(item, MediaStatus.STALE)
            if (header.duration > 0) slot.duration = header.duration
            if (header.sourceWidth > 0) slot.sourceEdge = maxOf(header.sourceWidth, header.sourceHeight)
            val status = if (header.status == MediaStatus.OK && bitmap == null) MediaStatus.DECODE_FAILED else header.status
            when (status) {
                MediaStatus.OK -> store(item, variant, checkNotNull(bitmap))
                MediaStatus.BUSY -> Unit
                MediaStatus.STALE -> {
                    thumbnails.remove(key(item))
                    previews.remove(artworkKey(item))
                    slot.duration = 0
                    slots[artworkKey(item)] = Slot(null).apply {
                        MediaVariant.entries.forEach { failed[it] = MediaStatus.STALE }
                    }
                }
                MediaStatus.DECODE_FAILED -> if (!speculative && variant != MediaVariant.THUMB)
                    slot.failed[variant] = status
                MediaStatus.NOT_LOCAL -> if (!speculative) slot.failed[variant] = status
                MediaStatus.TOO_LARGE, MediaStatus.UNSUPPORTED -> slot.failed[variant] = status
            }
            received(item, status)
        }
        // Let the selected preview run between filmstrip files.
        if (local && (filmstrip || variant != MediaVariant.THUMB)) {
            for (item in items) localDecoder.withLock { fetch(listOf(item), variant, ::publish) }
        } else fetch(items, variant, ::publish)
    }

    suspend fun derived(item: FolderItem, variant: MediaVariant, retry: Boolean = false): MediaStatus {
        if (cached(item, variant)) return MediaStatus.OK
        if (!retry) slot(item).failed[variant]?.let { return it }
        var status = MediaStatus.BUSY
        for (wait in retryDelaysMs) {
            if (wait > 0) delay(wait)
            request(listOf(item), variant, speculative = false) { _, result -> status = result }
            if (status != MediaStatus.BUSY) break
        }
        return status
    }

    fun previewWindow(limit: Int): Int {
        val pinned = selected?.let { previews.get(artworkKey(it))?.bitmap?.allocationByteCount } ?: 0
        return MediaVariant.PREVIEW.prefetchCapacity(previews.maxSize() - pinned).coerceAtMost(limit)
    }

    fun needsPreview(item: FolderItem) = (!local || item.photo) && item.hasThumbnail &&
        !cached(item, MediaVariant.PREVIEW) && MediaVariant.PREVIEW !in slot(item).failed

    suspend fun prefetchPreviews(items: List<FolderItem>, received: (FolderItem) -> Unit) {
        if (!prefetch) return
        val batch = if (local) items.filter(::needsPreview) else items
        if (batch.isNotEmpty()) request(batch, MediaVariant.PREVIEW, speculative = true) { item, _ -> received(item) }
    }

    suspend fun loadFilmstrip(items: List<FolderItem>, fetch: ThumbnailLoader?, visible: (FolderItem) -> Boolean = { true }) {
        val pinned = selected?.let { thumbnails.get(key(it))?.bitmap?.allocationByteCount } ?: 0
        val count = MediaVariant.THUMB.prefetchCapacity(thumbnails.maxSize() - pinned)
        load(items.take(count), fetch, CoverLoad.VISIBLE, visible)
    }

    private var lastRange = IntRange.EMPTY
    private var previousRange = IntRange.EMPTY

    suspend fun loadWindow(page: FolderWindow, range: IntRange, visible: List<FolderItem>, fetch: ThumbnailLoader?) {
        val firstLocalWindow = local && lastRange.isEmpty()
        if (range != lastRange) {
            previousRange = lastRange
            lastRange = range
        }
        val parallel = !local && !conserve()
        // Let the directory page request claim the standby before its covers.
        val fastStart = parallel && page.missing(range.first, range.last) == null
        if (!firstLocalWindow) delay(if (fastStart) DESKTOP_COVER_DELAY_MS else VISIBLE_COVER_DELAY_MS)
        retain(page.loadedIds(range.first))
        if (!load(visible, fetch, CoverLoad.VISIBLE, parallel = parallel) || page.route == "Tailscale" || !prefetch) return
        delay(IDLE_COVER_DELAY_MS)
        if (!prefetch) return
        // Rebind indices to the current listing; never reuse a previous request's handles.
        val recent = (1..RECENT_COVER_RADIUS).flatMap { listOf(range.first - it, range.last + it) }
            .filter { it in previousRange }.mapNotNull { page[it] }.filter(::needsCover).take(RECENT_COVER_LIMIT)
        val nearby = (1..NEARBY_COVERS_PER_SIDE).flatMap { listOfNotNull(page[range.last + it], page[range.first - it]) }
        val candidates = (recent + nearby.filter(::needsCover)).distinct()
        val pinned = visible.sumOf { thumbnails.get(key(it))?.bitmap?.allocationByteCount ?: 0 }
        val count = MediaVariant.THUMB.prefetchCapacity(thumbnails.maxSize() - pinned)
        load(candidates.take(count), fetch, CoverLoad.PREFETCH)
    }

    fun needsCover(item: FolderItem) = item.hasThumbnail && !cached(item, MediaVariant.THUMB) &&
        MediaVariant.THUMB !in slot(item).failed

    suspend fun load(visible: List<FolderItem>, fetch: ThumbnailLoader?) {
        load(visible, fetch, CoverLoad.STANDARD)
    }

    private suspend fun load(items: List<FolderItem>, fetch: ThumbnailLoader?, mode: CoverLoad,
                             filmstripVisible: ((FolderItem) -> Boolean)? = null, parallel: Boolean = false): Boolean {
        val pending = items.filter(::needsCover).toMutableSet()
        val speculative = mode == CoverLoad.PREFETCH
        val lastAttempt = if (speculative || mode == CoverLoad.STANDARD && media == null) 0 else retryDelaysMs.lastIndex
        for (attempt in 0..lastAttempt) {
            if (pending.isEmpty() || speculative && !prefetch) break
            if (attempt > 0) {
                delay(retryDelaysMs[attempt])
                if (filmstripVisible != null) pending.removeAll { !filmstripVisible(it) || !needsCover(it) }
            }
            val retryDecode = mode == CoverLoad.VISIBLE && attempt < lastAttempt
            // A successful frame stays complete even if the LRU cannot hold the whole viewport.
            suspend fun loadBatch(batch: List<FolderItem>) {
                val task = currentCoroutineContext()
                task.ensureActive()
                try {
                    if (media != null) request(batch, MediaVariant.THUMB, speculative, filmstrip = filmstripVisible != null) { item, status ->
                        val retry = status == MediaStatus.BUSY ||
                            retryDecode && status == MediaStatus.DECODE_FAILED && (!local || item.photo)
                        if (!retry) pending.remove(item)
                    } else checkNotNull(fetch)(batch) { item, bitmap ->
                        task.ensureActive()
                        if (bitmap != null) store(item, MediaVariant.THUMB, bitmap)
                        else if (mode == CoverLoad.STANDARD) slot(item).failed[MediaVariant.THUMB] = MediaStatus.DECODE_FAILED
                        if (bitmap != null || !retryDecode) pending.remove(item)
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    task.ensureActive()
                    if (mode != CoverLoad.VISIBLE || !e.transientCoverFailure()) throw e
                    Diagnostics.warn(LogEvent.PREVIEW, e)
                }
            }
            try {
                if (parallel && pending.size > DESKTOP_COVER_BATCH) coroutineScope {
                    // Both collectors stay on the UI dispatcher; only I/O and JPEG decoding leave it.
                    val batches = pending.chunked(DESKTOP_COVER_BATCH).iterator()
                    val other = async { for (batch in batches) loadBatch(batch) }
                    for (batch in batches) loadBatch(batch)
                    other.await()
                } else for (batch in pending.chunked(THUMBNAIL_BATCH)) loadBatch(batch)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                currentCoroutineContext().ensureActive()
                Diagnostics.warn(LogEvent.PREVIEW, e)
                return false
            }
        }
        return pending.isEmpty()
    }
}

@Composable
internal fun LoadFolderArtwork(
    page: FolderWindow, state: LazyGridState, cache: FolderArtwork?, paused: Boolean, checking: State<Boolean>? = null, loader: ThumbnailLoader? = null
) {
    val life = LocalLifecycleOwner.current.lifecycle
    val fetch by rememberUpdatedState(loader)
    val blocked = paused || checking?.value == true
    LaunchedEffect(cache, life, state, blocked) {
        if (cache == null || blocked) return@LaunchedEffect
        life.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            snapshotFlow {
                val cells = state.layoutInfo.visibleItemsInfo
                val range = if (cells.isEmpty()) IntRange.EMPTY else cells.first().index..cells.last().index
                Triple(state.isScrollInProgress, range, range.mapNotNull { page[it] })
            }.collectLatest { (scrolling, range, visible) ->
                if (scrolling || visible.isEmpty()) return@collectLatest
                cache.loadWindow(page, range, visible, fetch)
            }
        }
    }
}
