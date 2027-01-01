package com.flitkin.bridge

import android.content.Context
import android.os.SystemClock
import kotlinx.coroutines.*

internal class LocalMatch(val path: List<LocalDirectory>, val listing: LocalListing?)

internal class LocalSearchView(private val app: Context, val origin: List<LocalDirectory>,
                               private val directories: LocalDirectoryCache) :
    BrowserSearch<LocalMatch>(ThumbnailDirectory("local", "", origin.last().tree), directories.thumbnails) {
    private val folder = origin.last()
    private val base = folder.row?.path.orEmpty()
    @Volatile private var index: NameIndex? = null
    @Volatile private var until = 0L

    override fun relativeParent(hit: SearchName) = hit.parent.removePrefix(base)
    override fun canPreview(hit: SearchName) = super.canPreview(hit) || hit.localItem(0).inMediaStrip(true)
    override fun failure(locating: Boolean) = msg(if (locating) R.string.search_changed else R.string.local_unavailable)

    fun document(hit: SearchName): LocalDocument {
        require(hit.path.startsWith("$base/"))
        return LocalDocument(folder.tree, hit)
    }

    override fun expired() = SystemClock.elapsedRealtime() >= until

    override fun invalidate() {
        index = null
        until = 0L
        super.invalidate()
    }

    override suspend fun validate() {
        localQuery { signal -> checkLocalDirectory(app, folder.tree, folder.row, signal) }
    }

    override suspend fun request(query: String, refresh: Boolean, publish: (NameIndex) -> Unit) {
        if (refresh) withContext(Dispatchers.Main.immediate) { directories.clear() }
        val saved = index
        if (!refresh && saved != null && saved.state.value.done && !expired()) {
            validate()
            if (saved === index) publish(saved)
            return
        }
        val next = NameIndex()
        index = next
        try {
            if (!refresh) publish(next)
            val complete = scanLocalFolder(app, folder.tree, folder.row, LocalScanBudget(), next::append)
            validate()
            if (index !== next) return
            until = SystemClock.elapsedRealtime() + SEARCH_TTL_MS
            next.finish(if (complete) null else msg(R.string.scan_incomplete))
            if (refresh) publish(next)
        } finally {
            val state = next.state.value
            if (index === next && (!state.done || state.failure != null)) index = null
        }
    }

    override suspend fun loadGroup(group: List<SearchName>, order: FolderOrder) {
        val directory = parent(group.first())
        val items = group.mapIndexed { index, row -> row.localItem(index) }
        val files = items.zip(group).toMap()
        val cache = FolderArtwork(thumbnails = pool, directory = directory,
            media = localMediaLoader(app) { document(files.getValue(it)) })
        cache.load(items, null)
        for ((item, row) in files) pool.get(directory.key(item))?.let { loaded[row] = it }
    }

    override suspend fun locate(hit: SearchName, order: FolderOrder, showParent: Boolean): LocalMatch {
        val file = document(hit)
        localQuery { signal -> file.verify(app, signal) }
        val path = origin.toMutableList()
        var parent = base
        for (name in relativeParent(hit).split('/').drop(1)) {
            val row = SearchName(parent, name, true)
            path.add(LocalDirectory(folder.tree, row))
            parent = row.path
        }
        if (hit.directory && !showParent) {
            path.add(LocalDirectory(folder.tree, hit))
            return LocalMatch(path, null)
        }
        val target = LocalDirectory(folder.tree, path.last().row)
        path[path.lastIndex] = target
        val snapshot = target.read(app, order)
        val at = withContext(Dispatchers.Default) {
            val items = snapshot.items
            val pos = items.indices.singleOrNull { items[it].name == hit.name }
            if (pos == null || items[pos].directory != hit.directory ||
                !hit.directory && items[pos].copy(id = "") != hit.displayItem()) throw FolderError(msg(R.string.search_changed))
            pos
        }
        val listing = LocalListing(app, folder.tree, target.location.id, snapshot, at, pool)
        target.order = order
        target.index = listing.first
        return LocalMatch(path, listing)
    }
}
