package com.flitkin.bridge

import androidx.compose.runtime.mutableStateListOf
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive

internal data class FolderLocation(
    val id: String, val name: String, val offset: Int = 0,
    val index: Int = 0, val scrollOffset: Int = 0,
    val token: String = "", val tail: Boolean? = null, val legacy: Boolean = false,
    val recheck: Boolean = false
)

internal class CachedDirectory(private val saved: FolderLocation, val window: FolderWindow) {
    val location get() = if (saved.token == window.token) saved else saved.copy(token = window.token)
}

internal val FolderWindow.fresh get() = age < 15.seconds

private fun FolderWindow.reusable(allowStale: Boolean) =
    failure == null && (allowStale || (!expired && age < 120.seconds))

internal class FolderDirectoryCache {
    private val recent = mutableStateListOf<CachedDirectory>()

    fun clear() = recent.clear()

    fun invalidate(id: String) {
        recent.removeAll { it.location.id == id }
    }

    fun save(location: FolderLocation, window: FolderWindow) {
        invalidate(location.id)
        if (!window.reusable(location.recheck) || batchStart(location.index) !in window.starts) return
        val saved = location.copy(token = window.token, tail = window.route == "Tailscale")
        recent.add(0, CachedDirectory(saved, window))
        if (recent.size > 16) recent.removeAt(recent.lastIndex)
    }

    fun find(id: String, tail: Boolean, allowStale: Boolean = false): CachedDirectory? = recent.firstOrNull {
        it.location.id == id && it.location.tail == tail && it.window.reusable(allowStale)
    }

    fun restore(location: FolderLocation): FolderWindow? {
        val saved = find(location.id, location.tail ?: return null, location.recheck) ?: return null
        if (saved.location.offset != location.offset || saved.location.legacy != location.legacy ||
            saved.window.token != location.token) return null
        return saved.window.takeIf { batchStart(location.index) in it.starts }
    }
}

internal class FolderReader(
    private val sorted: Boolean, private val order: FolderOrder,
    private val readSorted: ReadSorted,
    private val readPage: suspend (String, Int, Boolean?) -> FolderPage
) {
    suspend fun load(location: FolderLocation): FolderWindow =
        loadAt(location, if (location.recheck) "" else location.token)

    suspend fun check(location: FolderLocation, old: FolderWindow, anchor: Int, last: Int = anchor): FolderWindow {
        val pinned = location.copy(index = anchor, tail = old.route == "Tailscale")
        if (old.needsRefresh) return rebuild(pinned, last)
        val checked = loadAt(pinned, if (old.fresh) old.token else "")
        if (old.token != checked.token && old.sameBatch(checked, batchStart(anchor))) {
            for (start in old.starts) {
                if (start !in checked.starts) {
                    checked.accept(start, batch(pinned, start, checked.token), old.center)
                }
                if (!old.sameBatch(checked, start)) break
            }
        }
        return checked
    }

    private suspend fun loadAt(location: FolderLocation, token: String): FolderWindow {
        if (!sorted || location.legacy) {
            val page = readPage(location.id, location.offset, location.tail)
            verifyRoute(location, page)
            return FolderWindow(if (!page.more && location.offset == 0) page.sortedLocally(order) else page)
        }
        try {
            if (token.isEmpty()) return rebuild(location)
            val start = batchStart(location.index)
            return FolderWindow(batch(location, start, token), start)
        } catch (e: DirectoryUnavailable) {
            if (e.status != SORT_EXPIRED) throw e
            currentCoroutineContext().ensureActive()
            return rebuild(location)
        }
    }

    private suspend fun rebuild(location: FolderLocation, last: Int? = null): FolderWindow {
        val fresh = FolderWindow(batch(location, 0, ""))
        val pinned = location.copy(tail = fresh.route == "Tailscale")
        val first = fresh.clampIndex(location.index)
        suspend fun append(start: Int) {
            fresh.accept(start, batch(pinned, start, fresh.token), first)
        }
        val start = batchStart(first)
        if (start != 0) append(start)
        if (last != null) fresh.missing(first, last)?.let { append(it) }
        return fresh
    }

    private suspend fun batch(location: FolderLocation, start: Int, token: String): FolderPage {
        val page = readSorted(location.id, start, SortedQuery(order, token), location.tail)
        verifyRoute(location, page)
        return page
    }

    private suspend fun verifyRoute(location: FolderLocation, page: FolderPage) {
        currentCoroutineContext().ensureActive()
        if (location.tail != null && location.tail != (page.route == "Tailscale"))
            throw FolderError(msg(R.string.route_changed), invalidated = true)
    }
}
