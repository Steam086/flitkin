package com.flitkin.bridge

import android.content.Context
import android.net.Uri
import android.os.SystemClock
import kotlinx.coroutines.*

internal class LocalDirectory(val tree: Uri, val row: SearchName? = null) {
    val location = FolderLocation(row?.path.orEmpty(), row?.name ?: tree.folderName())
    var order: FolderOrder? = null
    var index = 0
    var offset = 0

    suspend fun read(app: Context, order: FolderOrder): LocalSnapshot {
        val entries = mutableListOf<FolderItem>()
        val budget = LocalScanBudget()
        var modified = 0L
        val complete = withTimeoutOrNull(budget.remainingMillis) {
            localQuery { signal ->
                modified = checkLocalDirectory(app, tree, row, signal)
                val read = try {
                    readLocalChildren(app, tree, location.id, signal, budget, { "local:${entries.size}" }) { item ->
                        budget.accept(item.name)
                        entries.add(item)
                    }
                } catch (_: IncompleteTree) { false }
                PrivateFolders.checkAccess(app, tree, signal)
                read
            }
        } ?: run {
            entries.clear()
            false
        }
        return withContext(Dispatchers.Default) {
            val sorted = FolderPage("local", entries).sortedLocally(order).items
            LocalSnapshot(sorted, order, complete, modified)
        }
    }
}

internal class LocalSnapshot(val items: List<FolderItem>, val order: FolderOrder = FolderOrder(),
                            val complete: Boolean = true, val modified: Long = 0L, val created: Long = SystemClock.elapsedRealtime()) {
    val bytes = 256 + items.sumOf { 192 + it.name.length * 2 }

    fun sameRows(other: LocalSnapshot) = items.size == other.items.size && items.indices.all { i ->
        val a = items[i]
        val b = other.items[i]
        a.name == b.name && a.size == b.size && a.modified == b.modified
    }

    suspend fun sorted(order: FolderOrder): LocalSnapshot {
        if (order == this.order) return this
        return withContext(Dispatchers.Default) {
            LocalSnapshot(FolderPage("local", items).sortedLocally(order).items, order, complete, modified, created)
        }
    }
}

// Only immutable metadata is retained. A window, decoder or preview must not pin another directory.
internal class LocalDirectoryCache(private val tree: Uri,
                                   private val budget: Long = minOf(16L shl 20, Runtime.getRuntime().maxMemory() / 8),
                                   val thumbnails: FolderThumbnailPool = FolderThumbnailPool(localThumbnailBudget())) {
    private val recent = LinkedHashMap<String, LocalSnapshot>(16, .75f, true)

    fun clear() {
        recent.clear()
        thumbnails.evictAll()
    }

    fun discardListings() = recent.clear()

    fun save(folder: LocalDirectory, snapshot: LocalSnapshot) {
        require(tree == folder.tree)
        val path = folder.location.id
        recent.remove(path)
        if (!snapshot.complete || snapshot.bytes > budget) return
        recent[path] = snapshot
        while (recent.size > 16 || recent.values.sumOf { it.bytes.toLong() } > budget) recent.remove(recent.keys.first())
    }

    suspend fun load(app: Context, folder: LocalDirectory, order: FolderOrder, current: LocalSnapshot?,
                     publish: (LocalSnapshot) -> Unit) {
        require(tree == folder.tree)
        val path = folder.location.id
        val cached = current ?: recent[path]?.takeIf { SystemClock.elapsedRealtime() - it.created < 120_000L }
        var shown: LocalSnapshot? = null
        if (cached != null) {
            val modified = withTimeoutOrNull(LOCAL_SCAN_MS) {
                localQuery { signal -> checkLocalDirectory(app, tree, folder.row, signal) }
            } ?: error("Directory validation timed out")
            if (modified == cached.modified) {
                shown = cached.sorted(order)
                save(folder, shown)
                publish(shown)
                if (current != null || SystemClock.elapsedRealtime() - shown.created < 15_000L) return
            } else recent.remove(path)
        }
        val fresh = folder.read(app, order)
        save(folder, fresh)
        if (shown == null || !fresh.complete || withContext(Dispatchers.Default) { !shown.sameRows(fresh) }) publish(fresh)
    }
}
