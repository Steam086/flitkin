package com.flitkin.bridge

import android.icu.lang.UCharacter
import android.os.SystemClock
import java.text.BreakIterator
import java.text.Normalizer
import java.util.BitSet
import java.util.Locale
import java.util.PriorityQueue
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*

internal const val SEARCH_TTL_MS = 120_000L
internal const val SEARCH_QUERY_BYTES = 220
internal const val SEARCH_RESULT_LIMIT = 256
internal const val SEARCH_BATCH_SIZE = 128
internal const val FOLDER_ACCESS_CHECK_MS = 5_000L

private fun String.nfc() = Normalizer.normalize(this, Normalizer.Form.NFC)
internal fun String.searchPattern() = trim().removePrefix("?").trim().foldName().points()
private fun String.foldName() = UCharacter.foldCase(nfc(), true)
private fun String.points(): IntArray {
    var offset = 0
    return IntArray(codePointCount(0, length)) {
        codePointAt(offset).also { offset += Character.charCount(it) }
    }
}

internal data class SearchName(val parent: String, val name: String, val directory: Boolean,
                               val size: Long = if (directory) -1 else 0, val modified: Long = 0) {
    constructor(path: String, directory: Boolean) : this(path.substringBeforeLast('/'), path.substringAfterLast('/'), directory)
    fun displayItem() = FolderItem("", name, size, modified)
    val path get() = "$parent/$name"
    private var folded: IntArray? = null
    val codes get() = folded ?: name.foldName().points().also { folded = it }

    fun highlights(pattern: IntArray): List<IntRange> {
        val positions = IntArray(pattern.size)
        fzfScore(codes, pattern, positions) ?: return emptyList()
        val result = mutableListOf<IntRange>()
        val iterator = BreakIterator.getCharacterInstance(Locale.ROOT)
        iterator.setText(name)
        var start = iterator.first()
        var count = 0
        var p = 0
        while (p < positions.size) {
            val end = iterator.next()
            if (end == BreakIterator.DONE) break
            val part = name.substring(start, end).foldName()
            count += part.codePointCount(0, part.length)
            if (positions[p] < count) {
                val last = result.lastOrNull()
                if (last != null && last.last + 1 == start) result[result.lastIndex] = last.first until end
                else result.add(start until end)
                while (p < positions.size && positions[p] < count) p++
            }
            start = end
        }
        return result
    }
}

internal data class SearchResults(val rows: List<SearchName>, val total: Int, val pattern: IntArray) {
    val more get() = total > rows.size
}

// Compare code points to match Go's UTF-8 ordering.
private fun pathOrder(a: String, b: String): Int {
    var i = 0
    while (i < minOf(a.length, b.length)) {
        val c = a.codePointAt(i)
        val d = b.codePointAt(i)
        if (c != d) return c.compareTo(d)
        i += Character.charCount(c)
    }
    return a.length.compareTo(b.length)
}

internal class NameRanking(query: String, previous: NameRanking? = null) {
    private val pattern = query.searchPattern()
    private val misses = previous?.missesFor(pattern) ?: BitSet()
    private var scanned = 0
    private val scratch = FzfScratch()
    private class Hit(var row: SearchName, var score: Int)
    private fun compare(a: SearchName, score: Int, b: Hit): Int {
        if (score != b.score) return b.score.compareTo(score)
        val other = b.row
        if (a.codes.size != other.codes.size) return a.codes.size.compareTo(other.codes.size)
        return if (a.parent == other.parent) pathOrder(a.name, other.name) else pathOrder(a.path, other.path)
    }
    private val order = Comparator<Hit> { a, b -> compare(a.row, a.score, b) }
    private val hits = PriorityQueue(SEARCH_RESULT_LIMIT, order.reversed())
    private var total = 0

    // A strict extension cannot revive a miss. Unseen rows always remain eligible.
    @Synchronized private fun missesFor(next: IntArray): BitSet? {
        if (pattern.isEmpty() || next.size <= pattern.size || pattern.indices.any { pattern[it] != next[it] })
            return null
        return misses.clone() as BitSet
    }

    suspend fun append(rows: List<SearchName>) {
        if (pattern.isEmpty()) return
        val context = currentCoroutineContext()
        synchronized(this) {
            val start = scanned
            val end = start + rows.size
            while (scanned < end) {
                context.ensureActive()
                if (misses[scanned]) {
                    scanned = minOf(end, misses.nextClearBit(scanned))
                    continue
                }
                val position = scanned++
                val row = rows[position - start]
                val score = fzfScore(row.codes, pattern, scratch = scratch)
                if (score == null) {
                    misses.set(position)
                    continue
                }
                total++
                if (hits.size < SEARCH_RESULT_LIMIT) hits.add(Hit(row, score))
                else if (compare(row, score, hits.element()) < 0) {
                    val last = hits.remove()
                    last.row = row
                    last.score = score
                    hits.add(last)
                }
            }
        }
    }

    fun result() = SearchResults(hits.sortedWith(order).map { it.row }, total, pattern)
}

internal suspend fun rankNames(rows: List<SearchName>, query: String) =
    NameRanking(query).apply { append(rows) }.result()

internal typealias SearchPage = suspend (String, Int) -> FolderPage
internal data class SearchLocation(val directories: List<FolderItem>, val offset: Int = 0, val index: Int = 0,
                                   val page: FolderPage? = null)

internal data class ScanState(val blocks: Int = 0, val scanned: Int = 0, val done: Boolean = false,
                              val failure: UiMessage? = null)

internal class NameIndex(private val matches: ProviderMatches? = null) {
    private val chunks = ArrayList<List<SearchName>>()
    private var bytes = 0L
    private var count = 0
    private val budget = minOf(48L shl 20, Runtime.getRuntime().maxMemory() / 4)
    val state = MutableStateFlow(ScanState())
    private var last = 0L
    private var previous: NameRanking? = null

    @Synchronized fun append(batch: List<SearchName>) {
        for (row in batch) {
            if (row.path.encodeToByteArray().size > TREE_PATH_BYTES) throw FolderError(msg(R.string.path_too_long))
            bytes += 144 + row.codes.size * 4 + row.name.length * 2 + if (row.directory) row.path.length * 2 else 0
            if (bytes > budget) throw IncompleteTree()
        }
        val runtime = Runtime.getRuntime()
        if (runtime.maxMemory() - runtime.totalMemory() + runtime.freeMemory() < (12L shl 20))
            throw IncompleteTree()
        chunks.add(batch)
        count += batch.size
        val now = System.nanoTime()
        if (chunks.size == 1 || now - last > 90_000_000L) {
            state.value = ScanState(chunks.size, count)
            last = now
        }
    }

    @Synchronized fun block(index: Int) = chunks[index]
    @Synchronized fun finish(error: UiMessage? = null) {
        state.value = ScanState(chunks.size, count, true, error)
    }

    suspend fun completed(query: String): ProviderMatches {
        matches?.let { check(it.query == query); return it }
        val progress = state.value
        check(progress.done)
        val rank = NameRanking(query)
        repeat(progress.blocks) { rank.append(block(it)) }
        return ProviderMatches(query, progress, rank.result())
    }

    suspend fun match(query: String, publish: (ScanState, SearchResults) -> Unit) {
        if (matches != null) {
            if (matches.query == query) publish(matches.progress, matches.results)
            return
        }
        val rank = synchronized(this) { NameRanking(query, previous).also { previous = it } }
        var next = 0
        state.collect { progress ->
            if (progress.blocks == 0 && progress.failure != null) {
                publish(progress, SearchResults(emptyList(), 0, IntArray(0)))
                return@collect
            }
            while (next < progress.blocks) rank.append(block(next++))
            currentCoroutineContext().ensureActive()
            publish(progress, rank.result())
        }
    }
}

internal class FolderSearch(private val scope: String, private val route: String,
                            private val sorted: ReadSorted? = null,
                            private val stream: (suspend (TreeSink, (Int) -> Unit) -> FolderPage)? = null,
                            private val find: (suspend (String, String) -> FolderPage)? = null,
                            private val verify: (suspend () -> Unit)? = null,
                            val provider: (suspend (ProviderQuery) -> ProviderMatches)? = null,
                            private val read: SearchPage) {
    @Volatile private var canFind = false
    private var cache: NameIndex? = null
    private var until = 0L
    private var generation = 0L

    @Synchronized fun invalidate() {
        generation++
        cache = null
        until = 0L
    }

    @Synchronized fun expired() = SystemClock.elapsedRealtime() >= until

    private inner class Scan {
        suspend fun page(id: String, offset: Int): FolderPage {
            currentCoroutineContext().ensureActive()
            return checkPage(read(id, offset))
        }

        fun checkPage(result: FolderPage): FolderPage {
            if (result.route != route) throw FolderError(msg(R.string.route_changed))
            require(!result.more || result.items.size == FOLDER_PAGE_SIZE)
            return result
        }

        suspend fun each(id: String, first: FolderPage? = null, visit: suspend (FolderItem) -> Unit) {
            val names = hashSetOf<String>()
            var page = first ?: page(id, 0)
            var offset = 0
            var bytes = 0
            while (true) {
                for (item in page.items) {
                    bytes += 96 + item.name.length * 2
                    if (bytes > 48 shl 20) throw IncompleteTree()
                    if (!names.add(item.name.nfc())) throw FolderError(msg(R.string.duplicate_names))
                    visit(item)
                }
                if (!page.more) return
                offset += page.items.size
                page = page(id, offset)
            }
        }
    }

    suspend fun validate() {
        if (verify != null) verify.invoke() else Scan().page(scope, 0)
    }

    suspend fun request(query: String, refresh: Boolean, publish: (NameIndex) -> Unit) {
        if (provider == null) return build(refresh = refresh, publish = publish)
        val result = provider(ProviderQuery(query, refresh))
        currentCoroutineContext().ensureActive()
        canFind = find != null
        publish(NameIndex(result))
    }

    suspend fun build(refresh: Boolean = false, publish: (NameIndex) -> Unit) {
        val version: Long
        val saved = synchronized(this) {
            version = ++generation
            cache?.takeUnless { expired() }.also {
                if (it == null) {
                    cache = null
                    canFind = false
                }
            }
        }
        if (saved != null) {
            validate()
            currentCoroutineContext().ensureActive()
            if (synchronized(this) { generation == version }) publish(saved)
            else throw CancellationException("Search retired")
            return
        }
        val index = NameIndex()
        if (!refresh) publish(index)
        val scan = Scan()
        try {
            val first = scan.checkPage(stream?.invoke(index::append) { op ->
                synchronized(this) {
                    if (generation == version) canFind = op == STREAM_TREE && find != null
                }
            } ?: scan.page(scope, 0))
            if (first.treeOp == 0) {
                val active = hashSetOf(scope)
                suspend fun visit(id: String, parent: String, depth: Int) {
                    if (depth > TREE_DEPTH) throw IncompleteTree()
                    var batch = ArrayList<SearchName>(SEARCH_BATCH_SIZE)
                    scan.each(id, if (depth == 0) first else null) { item ->
                        val row = SearchName(parent, item.name, item.directory, item.size, item.modified)
                        batch.add(row)
                        if (batch.size == SEARCH_BATCH_SIZE || item.directory) {
                            index.append(batch)
                            batch = ArrayList(SEARCH_BATCH_SIZE)
                        }
                        if (item.directory) {
                            if (!active.add(item.id)) throw FolderError(msg(R.string.folder_cycle))
                            visit(item.id, row.path, depth + 1)
                            active.remove(item.id)
                        }
                    }
                    if (batch.isNotEmpty()) index.append(batch)
                }
                visit(scope, "", 0)
            }
        } catch (e: java.io.IOException) {
            currentCoroutineContext().ensureActive()
            val reason = when (e) {
                is IncompleteTree -> msg(R.string.scan_incomplete)
                is java.net.SocketException, is java.net.SocketTimeoutException, is java.io.EOFException ->
                    msg(R.string.interrupted_partial)
                else -> throw e
            }
            index.state.value = ScanState(failure = msg(R.string.rechecking_access))
            validate()
            if (refresh) throw FolderError(reason)
            synchronized(this) {
                if (generation == version) until = SystemClock.elapsedRealtime() + SEARCH_TTL_MS
            }
            index.finish(reason)
            return
        }
        if (refresh) validate()
        currentCoroutineContext().ensureActive()
        index.finish()
        synchronized(this) {
            if (generation == version) {
                until = SystemClock.elapsedRealtime() + SEARCH_TTL_MS
                cache = index
                if (refresh) publish(index)
            }
        }
    }

    suspend fun search(query: String, progress: (Int) -> Unit): SearchResults {
        lateinit var index: NameIndex
        build { index = it }
        val matches = index.completed(query)
        progress(matches.progress.scanned)
        return matches.results
    }

    suspend fun locate(hit: SearchName, order: FolderOrder, artwork: Boolean = false,
                       showParent: Boolean = false): SearchLocation {
        val location = resolve(hit, order, artwork, showParent)
        if (!hit.directory) {
            val item = location.page?.items?.getOrNull(location.index % FOLDER_PAGE_SIZE)
            if (item == null || item.size != hit.size || hit.modified != 0L && item.modified != hit.modified)
                throw FolderError(msg(R.string.search_changed))
        }
        return location
    }

    private suspend fun Scan.locateSorted(hit: SearchName, parent: String, dirs: List<FolderItem>,
                                           first: FolderPage, order: FolderOrder): SearchLocation {
        // The desktop's exact lookup checks NFC ambiguity across the entire directory.
        val name = hit.name.nfc()
        val target = checkPage(checkNotNull(find)(parent, name)).items.single()
        if (target.directory || target.name.nfc() != name || target.size != hit.size ||
            hit.modified != 0L && target.modified != hit.modified) throw FolderError(msg(R.string.search_changed))
        val needle = SortRow(target, name)
        val query = SortedQuery(order, first.token)
        val seen = BooleanArray((first.total + FOLDER_PAGE_SIZE - 1) / FOLDER_PAGE_SIZE)
        var low = 1
        var high = seen.lastIndex
        var number = 0
        while (number >= 0) {
            currentCoroutineContext().ensureActive()
            seen[number] = true
            val offset = number * FOLDER_PAGE_SIZE
            val page = if (number == 0) first else checkPage(checkNotNull(sorted)(parent, offset, query, route == "Tailscale"))
            require(page.token == first.token && page.total == first.total && page.media == first.media &&
                page.items.size == minOf(FOLDER_PAGE_SIZE, first.total - offset))
            val matches = page.items.indices.filter { page.items[it].name.nfc() == name }
            if (matches.isNotEmpty()) {
                if (matches.size != 1) throw FolderError(msg(R.string.name_changed))
                val index = matches.single()
                val item = page.items[index]
                if (item.size != target.size || item.modified != target.modified) throw FolderError(msg(R.string.search_changed))
                return SearchLocation(dirs, 0, offset + index, page)
            }
            // Ordering is only a hint: peers may use different Unicode case tables.
            if (number != 0 && low <= high) {
                val row = page.items.first()
                if (needle.compare(SortRow(row, row.name), order) < 0) high = number - 1 else low = number + 1
            }
            number = if (low <= high) (low + high) / 2 else seen.indexOf(false)
        }
        throw FolderError(msg(R.string.search_again))
    }

    private suspend fun resolve(hit: SearchName, order: FolderOrder, artwork: Boolean, showParent: Boolean): SearchLocation {
        val scan = Scan()
        val dirs = mutableListOf<FolderItem>()
        val parts = hit.path.removePrefix("/").split('/')
        val enter = hit.directory && !showParent
        for (name in if (enter) parts else parts.dropLast(1)) {
            var item: FolderItem? = null
            val parent = dirs.lastOrNull()?.id ?: scope
            if (canFind) {
                item = scan.checkPage(checkNotNull(find)(parent, name.nfc())).items.single().takeIf { it.directory }
            } else scan.each(parent) {
                if (it.name.nfc() == name.nfc() && it.directory) item = it
            }
            dirs.add(item ?: throw FolderError(msg(R.string.search_again)))
        }
        if (enter) return SearchLocation(dirs)

        val parent = dirs.lastOrNull()?.id ?: scope
        var found: SearchLocation? = null
        var offset = 0
        var token = ""
        var ordered = sorted.takeUnless { artwork && canFind }
        while (true) {
            val page = if (ordered != null) {
                try {
                    scan.checkPage(ordered.invoke(parent, offset, SortedQuery(order, token), route == "Tailscale"))
                } catch (e: DirectoryUnavailable) {
                    if (e.status != SORT_LIMIT || offset != 0) throw e
                    ordered = null
                    continue
                }
            } else {
                if (canFind) {
                    val fresh = scan.checkPage(checkNotNull(find)(parent, hit.name.nfc()))
                    val raw = scan.page(parent, fresh.foundOffset)
                    val page = if (fresh.foundOffset == 0 && !raw.more) raw.sortedLocally(order) else raw
                    val target = fresh.items.single()
                    val at = page.items.indexOfFirst { it.copy(id = target.id) == target }
                    if (at < 0 || target.directory != hit.directory) throw FolderError(msg(R.string.search_again))
                    return SearchLocation(dirs, fresh.foundOffset, at, page)
                }
                val raw = scan.page(parent, offset)
                if (offset == 0 && !raw.more) raw.sortedLocally(order) else raw
            }
            if (!hit.directory && offset == 0 && page.more && ordered != null && canFind && provider != null) {
                require(page.token.isNotEmpty() && page.total in (FOLDER_PAGE_SIZE + 1)..DIRECTORY_LIMIT)
                return scan.locateSorted(hit, parent, dirs, page, order)
            }
            token = page.token
            for ((index, item) in page.items.withIndex()) {
                if (item.name.nfc() != hit.name.nfc()) continue
                if (found != null || item.directory != hit.directory) throw FolderError(msg(R.string.name_changed))
                found = if (ordered == null) SearchLocation(dirs, offset, index, page)
                    else SearchLocation(dirs, 0, offset + index, page)
            }
            if (!page.more) break
            offset += page.items.size
            if (offset > Int.MAX_VALUE - FOLDER_PAGE_SIZE) throw IncompleteTree()
        }
        val location = found ?: throw FolderError(msg(R.string.search_again))
        val start = location.offset + batchStart(location.index)
        if (offset == start) return location
        val original = checkNotNull(location.page)
        val fresh = if (ordered == null) scan.page(parent, start) else {
            val page = scan.checkPage(ordered.invoke(parent, start, SortedQuery(order, original.token), route == "Tailscale"))
            require(page.token == original.token && page.total == original.total)
            page
        }
        val index = location.index % FOLDER_PAGE_SIZE
        val item = original.items[index]
        if (fresh.items.getOrNull(index)?.copy(id = item.id) != item)
            throw FolderError(msg(R.string.search_again))
        return location.copy(page = fresh)
    }
}
