package com.flitkin.bridge

import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive

internal fun FolderItem.inMediaStrip(media: Boolean): Boolean =
    if (photo) previewable || (media && hasThumbnail && size <= 64L shl 20)
    else videoType != null

internal data class MediaStrip(
    val start: Int, val items: List<FolderItem>, val media: Boolean, val before: Boolean, val after: Boolean
) {
    val entries = items.withIndex().filter { it.value.inMediaStrip(media) }
    val first = if (before) 1 else 0
    val last = first + entries.lastIndex
    val count = last + 1 + if (after) 1 else 0
    operator fun get(page: Int) = entries.getOrNull(page - first)?.value

    suspend fun neighbors(page: Int, step: Int, limit: Int,
                          edge: suspend (Boolean) -> MediaNavigator.Edge): List<FolderItem> {
        val result = ArrayList<FolderItem>(limit)
        var pos = page + step
        while (result.size < limit && pos in first..last) {
            result.add(checkNotNull(get(pos)))
            pos += step
        }
        if (result.size == limit || pos !in 0 until count) return result
        val next = edge(step > 0).strip ?: return result
        pos = if (step > 0) next.first else next.last
        while (result.size < limit && pos in next.first..next.last) {
            result.add(checkNotNull(next[pos]))
            pos += step
        }
        return result
    }

    fun position(page: Int, total: Int): String {
        val row = entries.getOrNull(page - first) ?: return ""
        return if (total <= FOLDER_PAGE_SIZE) "${page + 1} / ${entries.size}"
        else tr(R.string.directory_position, start + row.index + 1, total)
    }
}

internal class MediaNavigator(private val window: FolderWindow) {
    private val pages = mutableMapOf<Int, MediaStrip>()
    data class Edge(val strip: MediaStrip? = null, val resume: Int? = null)

    private fun strip(start: Int, items: List<FolderItem>) = MediaStrip(start, items, window.media,
        start > 0, start + items.size < window.total)

    fun initial(index: Int): Pair<MediaStrip, Int> {
        val start = batchStart(index)
        val section = strip(start, checkNotNull(window.batch(start)))
        val pos = section.entries.indexOfFirst { start + it.index == index }
        check(pos >= 0)
        return section to (section.first + pos)
    }

    fun retain(section: MediaStrip): Set<String> {
        pages.keys.removeAll { kotlin.math.abs(it - section.start) > 2 * FOLDER_PAGE_SIZE }
        pages[section.start] = section
        window.previewStrip = section
        return window.loadedIds() + pages.values.flatMap { page -> page.items.map { it.id } }
    }

    fun cachedNeighbor(section: MediaStrip, forward: Boolean): MediaStrip? {
        if (forward && !section.after || !forward && !section.before) return null
        val step = if (forward) FOLDER_PAGE_SIZE else -FOLDER_PAGE_SIZE
        var offset = section.start + step
        repeat(2) {
            val next = pages[offset] ?: return null
            if (next.entries.isNotEmpty()) return next
            offset += step
        }
        return null
    }

    suspend fun adjacent(section: MediaStrip, forward: Boolean, resume: Int? = null,
                         read: suspend (Int) -> FolderPage): Edge {
        val step = if (forward) FOLDER_PAGE_SIZE else -FOLDER_PAGE_SIZE
        var offset = resume ?: section.start + step
        repeat(2) {
            currentCoroutineContext().ensureActive()
            if (offset !in 0 until window.total || window.token.isEmpty()) return Edge()
            val next = pages[offset] ?: run {
                val items = window.batch(offset) ?: run {
                    val page = read(offset)
                    currentCoroutineContext().ensureActive()
                    if (page.token != window.token || page.total != window.total || page.route != window.route ||
                        page.media != window.media || page.items.size != minOf(FOLDER_PAGE_SIZE, window.total - offset))
                        throw DirectoryUnavailable(SORT_EXPIRED)
                    page.items
                }
                strip(offset, items).also { pages[offset] = it }
            }
            if (next.entries.isNotEmpty()) return Edge(next)
            offset += step
        }
        return Edge(resume = offset.takeIf { it in 0 until window.total })
    }
}
