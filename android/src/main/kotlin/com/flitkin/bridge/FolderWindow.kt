package com.flitkin.bridge

import androidx.compose.runtime.*
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlin.time.TimeMark
import kotlin.time.TimeSource
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.currentCoroutineContext

internal typealias ReadSorted = suspend (String, Int, SortedQuery, Boolean?) -> FolderPage

internal fun batchStart(index: Int) = index / FOLDER_PAGE_SIZE * FOLDER_PAGE_SIZE

internal class FolderWindow(first: FolderPage, start: Int = 0,
                            private var received: TimeMark = TimeSource.Monotonic.markNow(),
                            val localItems: List<FolderItem>? = null) {
    val age get() = received.elapsedNow()
    val thumbnailScope = Any()
    val media = first.media
    val providerSearch = first.providerSearch
    var token = first.token
        private set
    val total = first.total
    val route = first.route
    val legacyMore = token.isEmpty() && first.more

    internal class Row(val display: FolderItem) {
        var item = display
        // Counts can outlive a handle renewal, but never authorize a read.
        var countId = display.id
    }

    private val pages = mutableStateMapOf(start to first.items.map(::Row))
    private var artworkKeys = emptyMap<FolderItem, FolderItem>()
    var center = start
        private set
    var previewStrip: MediaStrip? = null
    val starts get() = pages.keys.toSet()

    var fetching by mutableStateOf(false)
    var failure by mutableStateOf<UiMessage?>(null)
    var expired by mutableStateOf(false)
    val needsRefresh get() = expired && failure == null

    private fun remoteRow(index: Int) = pages[batchStart(index)]?.getOrNull(index % FOLDER_PAGE_SIZE)
    fun row(index: Int) = if (localItems == null) remoteRow(index) else localItems.getOrNull(index)?.let(::Row)
    fun display(index: Int) = if (localItems == null) remoteRow(index)?.display else localItems.getOrNull(index)
    operator fun get(index: Int) = if (localItems == null) remoteRow(index)?.item else localItems.getOrNull(index)
    fun batch(start: Int): List<FolderItem>? {
        if (localItems == null) return pages[start]?.map { it.item }
        if (start !in localItems.indices) return null
        return localItems.subList(start, minOf(start + FOLDER_PAGE_SIZE, total))
    }
    fun artworkKey(item: FolderItem) = artworkKeys[item] ?: item

    fun clampIndex(index: Int) = index.coerceAtMost((total - 1).coerceAtLeast(0))

    fun itemCount(offset: Int): Int? = total.takeIf { token.isNotEmpty() || (offset == 0 && !legacyMore) }

    fun sameBatch(other: FolderWindow, start: Int): Boolean {
        if (token.isEmpty() != other.token.isEmpty() || total != other.total || legacyMore != other.legacyMore ||
            route != other.route || media != other.media || providerSearch != other.providerSearch) return false
        val before = pages[start] ?: return false
        val after = other.pages[start] ?: return false
        return before.size == after.size && before.indices.all { i ->
            val a = before[i].item
            val b = after[i].item
            a.name == b.name && a.size == b.size && a.modified == b.modified && a.hasThumbnail == b.hasThumbnail
        }
    }

    fun renew(other: FolderWindow): Boolean {
        if (expired || failure != null) return false
        val rescan = token.isEmpty() || token != other.token
        val starts = if (rescan) this.starts else other.starts
        if (!starts.all { sameBatch(other, it) }) return false
        for (start in starts) {
            val fresh = other.pages.getValue(start)
            pages.getValue(start).forEachIndexed { i, row -> row.item = fresh[i].item }
        }
        if (rescan) received = other.received
        previewStrip = null
        token = other.token
        updateArtworkKeys()
        return true
    }

    private fun updateArtworkKeys() {
        artworkKeys = buildMap {
            for (rows in pages.values) for (row in rows) {
                if (row.item != row.display) put(row.item, row.display)
            }
        }
    }

    fun singlePage(): FolderPage {
        check(token.isEmpty() && !legacyMore)
        return FolderPage(route, checkNotNull(batch(0)), media = media)
    }

    fun loadedIds(index: Int = center): Set<String> {
        if (localItems == null) return pages.values.flatMap { rows -> rows.map { it.display.id } }.toSet()
        val start = batchStart(clampIndex(index))
        return localItems.subList(maxOf(0, start - FOLDER_PAGE_SIZE), minOf(total, start + 2 * FOLDER_PAGE_SIZE))
            .mapTo(mutableSetOf()) { it.id }
    }

    fun filesAt(index: Int): Map<Int, FolderItem> {
        val start = batchStart(index)
        return batch(start).orEmpty().mapIndexedNotNull { i, item ->
            if (item.directory) null else (start + i) to item
        }.toMap()
    }

    fun missing(first: Int, last: Int): Int? {
        if (localItems != null || token.isEmpty() || expired || failure != null || first !in 0 until total) return null
        val head = batchStart(first)
        val tail = batchStart(last.coerceIn(first, total - 1))
        if (head !in pages) return head
        if (tail !in pages) return tail
        if (head == tail && route != "Tailscale") {
            if (last >= tail + FOLDER_PAGE_SIZE - 16 && tail + FOLDER_PAGE_SIZE < total &&
                tail + FOLDER_PAGE_SIZE !in pages) return tail + FOLDER_PAGE_SIZE
            if (first - head < 16 && head > 0 && head - FOLDER_PAGE_SIZE !in pages) return head - FOLDER_PAGE_SIZE
        }
        return null
    }

    fun accept(start: Int, page: FolderPage, first: Int) {
        require(page.token == token && page.total == total && page.route == route && page.media == media)
        val existing = pages.values.flatMap { rows -> rows.map { it.item.id } }.toSet()
        require(page.items.none { it.id in existing })
        val center = batchStart(first)
        if (kotlin.math.abs(start - center) > FOLDER_PAGE_SIZE) return
        pages.keys.toList().filter { kotlin.math.abs(it - center) > FOLDER_PAGE_SIZE }.forEach { pages.remove(it) }
        this.center = center
        pages[start] = page.items.map(::Row)
        if (artworkKeys.isNotEmpty()) updateArtworkKeys()
    }
}

// A queued selection must not follow later changes to the browser's page or sort order.
internal class DownloadSelection(window: FolderWindow, chosen: Map<Int, FolderItem>) {
    val token = window.token
    val route = window.route
    private val total = window.total
    private val media = window.media
    private val selected = chosen.toSortedMap()
    val files = selected.values.toList()
    private val batches = selected.keys.map(::batchStart).distinct().associateWith(window::batch)

    init {
        require(files.size in 1..FOLDER_PAGE_SIZE && files.none { it.directory })
    }

    suspend fun transfer(load: suspend (Int) -> FolderPage,
                         send: suspend (List<Pair<Int, FolderItem>>) -> Unit) {
        val pending = mutableListOf<Pair<Int, FolderItem>>()
        suspend fun flush() {
            if (pending.isNotEmpty()) send(pending.toList())
            pending.clear()
        }
        for ((start, entries) in selected.entries.groupBy { batchStart(it.key) }) {
            val items = batches[start] ?: run {
                flush()
                val page = load(start)
                require(page.token == token && page.total == total && page.route == route && page.media == media)
                page.items
            }
            for ((pos, original) in entries) {
                val item = items[pos - start]
                if (item.copy(id = original.id) != original || item.directory)
                    throw FolderError(msg(R.string.reselect_file))
                pending.add(pos to item)
            }
        }
        flush()
    }
}

@Composable
internal fun LoadFolderWindow(window: FolderWindow, scroll: LazyGridState, parent: String,
                              order: FolderOrder, paused: Boolean, checking: State<Boolean>?, read: ReadSorted,
                              invalidated: (UiMessage) -> Unit, loaded: (Int, FolderPage) -> Unit) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val reader by rememberUpdatedState(read)
    val onLoaded by rememberUpdatedState(loaded)
    val onInvalidated by rememberUpdatedState(invalidated)
    val blocked = paused || checking?.value == true
    LaunchedEffect(window, scroll, lifecycle, blocked) {
        if (blocked || window.token.isEmpty()) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            snapshotFlow {
                val visible = scroll.layoutInfo.visibleItemsInfo
                if (visible.isEmpty()) null
                else window.missing(scroll.firstVisibleItemIndex, visible.last().index)
            }.collectLatest { start ->
                if (start == null) return@collectLatest
                delay(90)
                window.fetching = true
                try {
                    val page = reader(parent, start, SortedQuery(order, window.token), window.route == "Tailscale")
                    currentCoroutineContext().ensureActive()
                    window.accept(start, page, scroll.firstVisibleItemIndex)
                    onLoaded(start, page)
                } catch (cancel: CancellationException) {
                    throw cancel
                } catch (e: DirectoryUnavailable) {
                    currentCoroutineContext().ensureActive()
                    window.expired = true
                    if (e.status != SORT_EXPIRED) {
                        Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                        window.failure = msg(R.string.directory_sort_limit)
                    }
                } catch (e: Exception) {
                    currentCoroutineContext().ensureActive()
                    Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                    if (e is FolderError && e.invalidated) onInvalidated(e.detail)
                    else window.failure = msg(R.string.load_more_failed)
                } finally {
                    window.fetching = false
                }
            }
        }
    }
}
