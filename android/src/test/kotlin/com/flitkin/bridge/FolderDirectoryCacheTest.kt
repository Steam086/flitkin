package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import kotlin.time.Duration.Companion.seconds
import kotlin.time.TimeSource
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class FolderDirectoryCacheTest {
    private val location = FolderLocation("id", "目录", index = 140, scrollOffset = 17, tail = true, token = "old")
    private fun batch(token: String, start: Int = 0, total: Int = 300) = FolderPage("Tailscale",
        List(minOf(128, total - start)) { FolderItem("$token-${start + it}", "文件 ${start + it}", 1, 10) },
        more = start + 128 < total, token = token, total = total)

    @Test fun cacheBoundsAndScope() {
        val cache = FolderDirectoryCache()
        val window = FolderWindow(batch("old", 128), 128)
        cache.save(location, window)
        assertSame(window, cache.restore(location))
        assertNull(cache.restore(location.copy(tail = false)))
        assertNull(cache.restore(location.copy(token = "new")))
        assertNull(cache.restore(location.copy(legacy = true)))
        assertNull(cache.restore(location.copy(index = 0)))
        repeat(15) { cache.save(location.copy(id = "other$it"), window) }
        assertSame(window, cache.restore(location))
        cache.save(location.copy(id = "last"), window)
        assertNull(cache.restore(location))
        cache.save(location, FolderWindow(batch("old", 128), 128, TimeSource.Monotonic.markNow() - 121.seconds))
        assertNull(cache.restore(location))
        cache.save(location, window)
        window.expired = true
        assertNull(cache.restore(location))
        cache.clear()
        assertNull(cache.find("last", true))
    }

    @Test fun onlyBackCanDisplayAnOldWindowWhileRefreshing() {
        val cache = FolderDirectoryCache()
        val old = FolderWindow(batch("old", 128), 128, TimeSource.Monotonic.markNow() - 600.seconds)
        val back = location.copy(recheck = true)
        cache.save(back, old)
        assertSame(old, cache.restore(back))
        assertNull(cache.restore(location))
        assertNull(cache.find(location.id, true))
        assertNull(cache.restore(back.copy(tail = false)))
        assertNull(cache.restore(back.copy(token = "other")))
        old.expired = true
        assertSame(old, cache.restore(back))
        old.failure = msg(R.string.cached_directory)
        assertNull(cache.restore(back))
        cache.clear()
        assertNull(cache.restore(back))
    }

    @Test fun countOnlyCompleteListings() {
        assertEquals(300, FolderWindow(batch("t", 128), 128).itemCount(0))
        val last = FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("id", "file", 1, 0)))
        assertEquals(1, FolderWindow(last).itemCount(0))
        assertNull(FolderWindow(last).itemCount(128))
        assertNull(FolderWindow(last.copy(more = true)).itemCount(0))
        assertEquals(0, FolderWindow(FolderPage(HistoryValue.LAN.stored)).itemCount(0))
    }

    @Test fun expiredTokenRebuildsAtAnchorWithoutMixingRows() = runBlocking {
        val reads = mutableListOf<Pair<Int, String>>()
        val reader = FolderReader(true, FolderOrder(), { _, start, query, tail ->
            assertEquals(true, tail)
            reads += start to query.token
            if (query.token == "old") throw DirectoryUnavailable(SORT_EXPIRED)
            batch("new", start)
        }) { _, _, _ -> error("no downgrade") }
        val previous = FolderWindow(batch("old", 128), 128)
        val now = reader.check(location, previous, 140)
        assertEquals(listOf(128 to "old", 0 to "", 128 to "new"), reads)
        assertEquals("new-140", now[140]?.id)
        assertEquals("old-140", previous[140]?.id)
        val row = previous.row(140)
        assertTrue(previous.renew(now))
        assertSame(row, previous.row(140))
        assertEquals("new-140", row?.item?.id)
        assertEquals("new", previous.token)
        assertEquals("new-140", previous.filesAt(140)[140]?.id)
        assertEquals(row?.display, previous.artworkKey(checkNotNull(previous[140])))
    }

    @Test fun rescanRebindsEveryRetainedBatchOrNone() = runBlocking {
        val old = FolderWindow(batch("old"), received = TimeSource.Monotonic.markNow() - 90.seconds)
        old.accept(128, batch("old", 128), 128)
        old.accept(256, batch("old", 256), 128)
        val cache = FolderDirectoryCache()
        cache.save(location, old)
        var change = true
        val reader = FolderReader(true, FolderOrder(), { _, start, query, tail ->
            assertEquals(true, tail)
            assertEquals(if (start == 0) "" else "new", query.token)
            val page = batch("new", start)
            if (change && start == 256) page.copy(items = page.items.reversed()) else page
        }) { _, _, _ -> error("no downgrade") }
        assertFalse(old.renew(reader.check(location, old, 140)))
        assertEquals("old", old.token)
        assertEquals("old-140", old[140]?.id)
        assertFalse(old.fresh)
        change = false
        assertTrue(old.renew(reader.check(location, old, 140)))
        assertTrue(old.fresh)
        assertEquals("new", cache.find(location.id, true)?.location?.token)
        assertSame(old, cache.restore(location.copy(token = "new")))
        for (index in 0 until 300) assertEquals("new-$index", old[index]?.id)
    }

    @Test fun legacyRenewalKeepsRowsButRefreshesHandlesAndChecksCapabilities() {
        fun page(id: String, modified: Long = 5) = FolderWindow(FolderPage(HistoryValue.LAN.stored,
            listOf(FolderItem(id, "photo.jpg", 200, modified))))
        val old = page("FKT1first")
        val row = old.row(0)
        assertTrue(old.renew(page("FKT1second")))
        assertSame(row, old.row(0))
        assertEquals("FKT1second", old.singlePage().items.single().id)
        assertFalse(old.renew(page("FKT1third", 6)))
        assertFalse(old.renew(page("noThumbnail")))
        assertEquals("FKT1second", row?.item?.id)
    }

    @Test fun staleCheckSkipsOldTokenAndHandlesShrinkingDirectory() = runBlocking {
        val old = FolderWindow(batch("old", 128), 128, TimeSource.Monotonic.markNow() - 20.seconds)
        val reader = FolderReader(true, FolderOrder(), { _, start, query, _ ->
            assertEquals(0, start)
            assertEquals("", query.token)
            batch("new", total = 1)
        }) { _, _, _ -> error("no downgrade") }
        val now = reader.check(location, old, 140)
        assertEquals(1, now.total)
        assertEquals("new-0", now[0]?.id)
    }

    @Test fun uncachedExpiredTokenRestartsOnceWithTheSameOrderAndRoute() = runBlocking {
        val reads = mutableListOf<Pair<Int, String>>()
        val order = FolderOrder(SortField.MODIFIED, descending = true)
        val reader = FolderReader(true, order, { id, start, query, tail ->
            assertEquals(location.id, id)
            assertEquals(true, tail)
            assertEquals(order, query.order)
            reads += start to query.token
            if (query.token == "old") throw DirectoryUnavailable(SORT_EXPIRED)
            batch("new", start)
        }) { _, _, _ -> error("no downgrade") }
        val now = reader.load(location)
        assertEquals(listOf(128 to "old", 0 to "", 128 to "new"), reads)
        assertEquals("new-140", now[140]?.id)
    }

    @Test fun retryIsBoundedAndOnlyForExpiry() = runBlocking {
        for (status in listOf(SORT_EXPIRED, SORT_LIMIT)) {
            val reads = mutableListOf<Pair<Int, String>>()
            val reader = FolderReader(true, FolderOrder(), { _, start, query, _ ->
                reads += start to query.token
                throw DirectoryUnavailable(status)
            }) { _, _, _ -> error("no downgrade") }
            val error = runCatching { reader.load(location.copy(recheck = true)) }.exceptionOrNull()
            assertTrue(error is DirectoryUnavailable && error.status == status)
            assertEquals(List(if (status == SORT_EXPIRED) 2 else 1) { 0 to "" }, reads)
        }
    }

    @Test fun legacyReaderPinsRouteAndRejectsRouteChange() = runBlocking {
        val reader = FolderReader(false, FolderOrder(), { _, _, _, _ -> error("no sorting") }) { _, _, tail ->
            assertEquals(true, tail)
            FolderPage(HistoryValue.LAN.stored)
        }
        val error = runCatching { reader.load(location) }.exceptionOrNull()
        assertTrue(error is FolderError && error.invalidated)
    }
}
