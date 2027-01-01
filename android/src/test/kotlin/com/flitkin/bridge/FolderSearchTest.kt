package com.flitkin.bridge

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import java.time.Duration
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowSystemClock

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class FolderSearchTest {
    @Test fun providerReturnsRankedNamesWithoutBuildingALocalTree() = runBlocking {
        val provider = FolderSearch("root", "LAN", stream = { _, _ -> error("full tree request") }, provider = { query ->
            assertTrue(query.refresh)
            val bytes = java.io.ByteArrayOutputStream()
            java.io.DataOutputStream(bytes).apply {
                writeByte(0)
                writeInt(40_000)
                writeInt(1)
                writeShort(1)
                writeUTF("/reports/annual.pdf")
                writeLong(100)
                writeLong(200)
            }
            readProviderMatches(java.io.DataInputStream(bytes.toByteArray().inputStream()), query.text)
        }) { _, _ -> error("page request") }
        lateinit var index: NameIndex
        provider.request("ap", true) { index = it }
        var published = false
        index.match("ap") { state, results ->
            assertEquals(40_000, state.scanned)
            assertEquals("/reports/annual.pdf", results.rows.single().path)
            assertEquals(100L, results.rows.single().size)
            published = true
        }
        assertTrue(published)
        index.match("apx") { _, _ -> fail("stale results") }
    }

    @Test fun providerRejectsInvalidPathsAndCounts() {
        for (path in listOf("/../escape", "relative", "/a//b", "/hidden/.file", "/a/", "/a".repeat(66))) {
            val bytes = java.io.ByteArrayOutputStream()
            java.io.DataOutputStream(bytes).apply {
                writeByte(0); writeInt(1); writeInt(1); writeShort(1)
                writeUTF(path); writeLong(1); writeLong(2)
            }
            assertThrows(Exception::class.java) {
                readProviderMatches(java.io.DataInputStream(bytes.toByteArray().inputStream()), "a")
            }
        }
        val counts = byteArrayOf(0, 0,0,0,1, 0,0,0,2, 0,2)
        assertThrows(IllegalArgumentException::class.java) { readProviderMatches(java.io.DataInputStream(counts.inputStream()), "a") }
    }

    @Test fun desktopScores() {
        fun check(name: String, query: String, expected: Int?) {
            assertEquals(name, expected, fzfScore(name.codePoints().toArray(), query.codePoints().toArray()))
        }
        check("年度报告.pdf", "年报", 49)
        check("年报.pdf", "年报", 62)
        check("a_b_cd", "abcd", 102)
        check("x:a2/b", "a2b", 81)
        check("a abba", "aba", 75)
        check("💡文档💡", "💡💡", 56)
        check("foo-bar baz", "b", 32)
        check("foo-bar baz", "fbz", 66)
        check("a12_a2", "a2", 56)
        check("a".repeat(180), "a".repeat(100), 2610)
        check("报告", "告报", null)
    }

    @Test fun foldAndRankBeforeLimit() = runBlocking {
        val rows = List(300) { SearchName("/a--b$it", false) } + listOf(
            SearchName("/z/ab", true), SearchName("/x/ab", false), SearchName("/Straße.café", false))
        val result = rankNames(rows, " ?AB ")
        assertTrue(result.more)
        assertEquals(256, result.rows.size)
        assertEquals(listOf("/x/ab", "/z/ab"), result.rows.take(2).map { it.path })
        assertEquals(256, rankNames(rows, "AB").rows.size)
        assertEquals(rows.last(), rankNames(rows, "STRASSE.CAFE\u0301").rows.single())
    }

    @Test fun recursiveLookupValidatesCacheAndRebinds() = runBlocking {
        var generation = 0
        var childCalls = 0
        var online = true
        val search = FolderSearch("root", "LAN") { id, offset ->
            if (!online) throw FolderError(UiMessage { "offline" })
            when {
                id != "root" -> {
                    assertEquals("child$generation", id)
                    childCalls++
                    FolderPage("LAN", listOf(FolderItem("f$generation", "年度报告.pdf", 1, 0)))
                }
                offset == 0 -> {
                    generation++
                    FolderPage("LAN", List(128) { FolderItem("f-$it", "$it", 1, 0) }, true)
                }
                else -> FolderPage("LAN", listOf(FolderItem("child$generation", "文档", -1, 0)))
            }
        }
        assertEquals(1, search.search("年报") {}.rows.size)
        val hit = search.search("?年报") {}.rows.single()
        assertEquals("/文档/年度报告.pdf", hit.path)
        assertEquals(1, childCalls)
        val location = search.locate(hit, FolderOrder())
        assertEquals("f3", location.page!!.items.single().id)
        online = false
        assertTrue(runCatching { search.search("?年报") {} }.exceptionOrNull() is FolderError)
    }

    @Test fun invalidationDuringScanCannotRestoreRetiredNames() = runBlocking {
        val entered = CompletableDeferred<Unit>()
        val resume = CompletableDeferred<Unit>()
        var reads = 0
        val search = FolderSearch("root", "LAN") { _, _ ->
            val version = ++reads
            if (version == 1) {
                entered.complete(Unit)
                resume.await()
            }
            FolderPage("LAN", listOf(FolderItem("file", "item$version", 0, 0)))
        }
        val old = async { search.search("item") {} }
        entered.await()
        search.invalidate()
        assertEquals("item2", search.search("item") {}.rows.single().name)
        resume.complete(Unit)
        old.await()
        assertEquals("item2", search.search("item") {}.rows.single().name)
        assertEquals(3, reads)
    }

    @Test fun refreshPublishesOnlyCompleteAuthorizedAndCurrentTrees() = runBlocking {
        var requests = 0
        lateinit var search: FolderSearch
        search = FolderSearch("root", "LAN", stream = { sink, accepted ->
            accepted(STREAM_TREE)
            sink(listOf(SearchName("/item${++requests}", false)))
            when (requests) {
                2 -> throw IncompleteTree()
                4 -> search.invalidate()
            }
            FolderPage("LAN", treeOp = STREAM_TREE)
        }, verify = {
            if (requests == 3) throw FolderError(msg(R.string.refresh_share_route))
        }) { _, _ -> error("unexpected pagination") }
        search.build {}
        ShadowSystemClock.advanceBy(Duration.ofSeconds(119))
        assertFalse(search.expired())
        ShadowSystemClock.advanceBy(Duration.ofSeconds(1))
        assertTrue(search.expired())
        repeat(2) {
            val error = runCatching { search.build(refresh = true) { fail("unsafe tree") } }.exceptionOrNull()
            assertTrue(error is FolderError)
            assertTrue(search.expired())
        }
        search.build(refresh = true) { fail("retired tree") }
        assertTrue(search.expired())
        search.build(refresh = true) { assertTrue(it.state.value.done) }
        assertFalse(search.expired())
        assertEquals("/item5", search.search("item") {}.rows.single().path)
        assertEquals(5, requests)
    }

    @Test fun locateChecksSizeEvenWhenTheOriginalTimeWasUnknown() = runBlocking {
        var item = FolderItem("new", "record.pdf", 456, 0)
        val search = FolderSearch("root", "LAN") { _, _ -> FolderPage("LAN", listOf(item)) }
        suspend fun locate(size: Long, modified: Long) =
            search.locate(SearchName("", item.name, false, size, modified), FolderOrder())
        suspend fun changed(size: Long, modified: Long) {
            val error = runCatching { locate(size, modified) }.exceptionOrNull()
            assertTrue(error is FolderError)
            assertEquals(tr(R.string.search_changed), error?.message)
        }
        changed(123, 0)
        changed(0, 0)
        changed(456, 17)
        item = item.copy(size = 0)
        assertEquals(item, locate(0, 0).page!!.items.single())
        item = item.copy(modified = 17)
        assertEquals(item, locate(0, 0).page!!.items.single())
        changed(0, 18)
    }

    @Test fun sortedLocationUsesAbsolutePositionAndSameSnapshot() = runBlocking {
        val order = FolderOrder(SortField.SIZE, descending = true)
        val search = FolderSearch("root", "Tailscale", sorted = { id, offset, query, tail ->
            assertEquals("root", id)
            assertEquals(true, tail)
            assertEquals(order, query.order)
            assertEquals(if (offset == 0) "" else "version", query.token)
            FolderPage("Tailscale", List(if (offset == 0) 128 else 2) {
                FolderItem("id${offset + it}", "file${offset + it}", 1, 0)
            }, more = offset == 0, token = "version", total = 130)
        }) { _, _ -> error("Unexpected legacy listing") }
        val found = search.locate(SearchName("", "file129", false, 1), order)
        assertEquals(129, found.index)
        assertEquals("id129", FolderWindow(found.page!!, batchStart(found.index))[found.index]?.id)
    }

    @Test fun desktopLookupVerifiesExactNameAndSkipsUnrelatedSortedPages() = runBlocking {
        val offsets = mutableListOf<Int>()
        val names = mutableListOf<String>()
        var modified = 42L
        val search = FolderSearch("root", "LAN", sorted = { _, start, query, tail ->
            assertEquals(false, tail)
            assertEquals(if (start == 0) "" else "v", query.token)
            offsets.add(start)
            FolderPage("LAN", List(128) { FolderItem("i${start + it}", "p${start + it}.jpg", 1250, 42) },
                more = start + 128 < 1024, token = "v", total = 1024, media = true)
        }, find = { _, name ->
            names.add(name)
            FolderPage("LAN", listOf(FolderItem("verified", name, 1250, modified)))
        }, provider = { ProviderMatches(it.text, ScanState(done = true), SearchResults(emptyList(), 0, intArrayOf())) }) {
            _, _ -> error("unexpected legacy listing")
        }
        search.request("jpg", false) {}
        suspend fun locate(i: Int) = search.locate(SearchName("", "p$i.jpg", false, 1250, 42), FolderOrder())
        assertEquals(0, locate(0).index)
        assertEquals(listOf(0), offsets)
        offsets.clear()
        assertEquals(999, locate(999).index)
        assertTrue(offsets.size <= 5)
        assertEquals(listOf("p0.jpg", "p999.jpg"), names)
        modified++
        assertTrue(runCatching { locate(0) }.exceptionOrNull() is FolderError)
    }

    @Test fun desktopLookupFallsBackWhenPeerSortsDifferentlyAndRejectsSnapshotChanges() = runBlocking {
        val offsets = mutableListOf<Int>()
        var token = "v"
        val search = FolderSearch("root", "LAN", sorted = { _, start, _, _ ->
            offsets.add(start)
            val rows = List(128) { i ->
                val name = if (start + i == 132) "z.jpg" else "a${start + i}.jpg"
                FolderItem("i${start + i}", name, 1250, 42)
            }
            FolderPage("LAN", rows, more = start + 128 < 512, token = if (start == 0) "v" else token, total = 512)
        }, find = { _, name -> FolderPage("LAN", listOf(FolderItem("exact", name, 1250, 42))) },
            provider = { ProviderMatches(it.text, ScanState(done = true), SearchResults(emptyList(), 0, intArrayOf())) }) {
            _, _ -> error("unexpected legacy listing")
        }
        search.request("jpg", false) {}
        suspend fun locate() = search.locate(SearchName("", "z.jpg", false, 1250, 42), FolderOrder())
        assertEquals(132, locate().index)
        assertEquals(listOf(0, 256, 384, 128), offsets)
        token = "new"
        assertTrue(runCatching { locate() }.isFailure)
    }

    @Test fun rebindEarlyHitOnSameSnapshotAfterLookingForDuplicates() = runBlocking {
        var reads = 0
        val search = FolderSearch("root", "LAN", sorted = { _, offset, query, _ ->
            assertEquals(if (reads++ == 0) "" else "version", query.token)
            FolderPage("LAN", List(if (offset == 0) 128 else 1) {
                FolderItem("read-$reads-$it", "item${offset + it}", 1, 2)
            }, more = offset == 0, token = "version", total = 129)
        }) { _, _ -> error("unexpected fallback") }
        val location = search.locate(SearchName("", "item3", false, 1, 2), FolderOrder())
        assertEquals(3, reads)
        assertEquals("read-3-3", location.page!!.items[location.index].id)
    }

    @Test fun rejectChangedRouteDuplicatesAndRunawayPages() = runBlocking {
        val file = FolderItem("a", "é", 1, 0)
        for (page in listOf(FolderPage("VPN"), FolderPage("LAN", listOf(file, file.copy(id = "b", name = "e\u0301"))),
            FolderPage("LAN", List(128) { file.copy(id = "$it", name = "$it") }, true))) {
            val search = FolderSearch("root", "LAN") { _, _ -> page }
            assertTrue(runCatching { search.search("?a") {} }.exceptionOrNull() is FolderError)
        }
    }
}
