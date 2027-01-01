package com.flitkin.bridge

import java.io.*
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test

class FolderSortTest {
    @Test fun namesAndTiesAreDeterministic() {
        val huge = "9".repeat(80)
        val names = listOf("A2", "a2", "A02", "a10", "a$huge", "a1" + "0".repeat(80), "照片2", "照片10")
        val files = names.reversed().map { FolderItem(it, it, 80, 100) }
        val single = FolderPage(HistoryValue.LAN.stored, files)
        for (field in SortField.entries) {
            assertEquals(names, single.sortedLocally(FolderOrder(field)).items.map { it.name })
            if (field != SortField.NAME)
                assertEquals(names, single.sortedLocally(FolderOrder(field, true)).items.map { it.name })
        }
        val a = SortRow(files.first(), "source0")
        val b = SortRow(files.first(), "source1")
        assertTrue(a.compare(b, FolderOrder(descending = true)) < 0)
        assertThrows(IllegalArgumentException::class.java) { single.copy(more = true).sortedLocally(FolderOrder()) }
    }

    @Test fun missingDatesAndUnknownSizesStayLastEvenInReverse() {
        val page = FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("d", "d", -1, 20), FolderItem("f", "f", 0, 0),
            FolderItem("a", "a", 20, -1), FolderItem("c", "c", 20, 10)))
        fun ids(field: SortField, desc: Boolean, first: Boolean = false) =
            page.sortedLocally(FolderOrder(field, desc, first)).items.joinToString("") { it.id }
        assertEquals("cdaf", ids(SortField.MODIFIED, false))
        assertEquals("dcaf", ids(SortField.MODIFIED, true))
        assertEquals("facd", ids(SortField.SIZE, false))
        assertEquals("acfd", ids(SortField.SIZE, true))
        assertEquals("dacf", ids(SortField.SIZE, true, true))
    }

    @Test fun queryAndResponseBounds() {
        fun input(vararg bytes: Int) = DataInputStream(ByteArray(bytes.size) { bytes[it].toByte() }.inputStream())
        for (flags in listOf(3, 7, 15, 16, 128))
            assertThrows(IllegalArgumentException::class.java) { SortedQuery.read(input(flags, 0), 0) }
        assertThrows(IllegalArgumentException::class.java) { SortedQuery.read(input(0, 0), 128) }
        assertThrows(IllegalArgumentException::class.java) { SortedQuery.read(input(0, 65), 0) }
        val query = SortedQuery(FolderOrder(), "A")
        assertThrows(IllegalArgumentException::class.java) { query.readPage(input(0, 1, 66), "LAN", 0) }
        assertThrows(IllegalArgumentException::class.java) { query.readPage(input(0, 1, 65, 0, 0, 127, 0), "LAN", 0) }
        assertThrows(IllegalArgumentException::class.java) { query.readPage(input(0, 1, 65, 0, 0, 0, 1, 2, 0, 0), "LAN", 0) }
        val bytes = ByteArrayOutputStream()
        FolderCall(Computer("pin", "peer"), "root", 128, sorted = query).sendRequest(DataOutputStream(bytes))
        assertArrayEquals(byteArrayOf(8, 4, 114, 111, 111, 116, 0, 0, 0, -128, 8, 1, 65), bytes.toByteArray())
    }

    @Test fun downloadUsesDisplayOrderAndReissuesEvictedHandles() = runBlocking {
        fun page(start: Int, prefix: String) = FolderPage(HistoryValue.LAN.stored, List(128) {
            FolderItem(prefix + (start + it), "条目" + (start + it), 10, 20)
        }, token = "T", total = 1024)
        val window = FolderWindow(page(0, "old"))
        val selected = listOf(7, 2).associateWith { window[it]!! }.toMutableMap()
        window.accept(768, page(768, "now"), 768)
        selected[800] = window[800]!!
        val requests = mutableListOf<Int>()
        val ids = mutableListOf<String>()
        DownloadSelection(window, selected).transfer({ requests.add(it); page(it, "fresh") }) { batch ->
            ids += batch.map { it.second.id }
        }
        assertEquals(listOf(0), requests)
        assertEquals(listOf("fresh2", "fresh7", "now800"), ids)
    }

    @Test fun windowDropsOldBatchesAndDoesNotPrefetchOnTail() {
        fun page(start: Int, route: String = HistoryValue.LAN.stored) = FolderPage(route, List(128) {
            FolderItem("id" + (start + it), "文件$it", 1, 1)
        }, more = true, token = "T", total = 8192)
        val remote = FolderWindow(page(0, "Tailscale"))
        assertNull(remote.missing(120, 127))
        assertEquals(128, remote.missing(122, 128))
        val window = FolderWindow(page(0))
        for (i in 1..40) {
            val offset = i * 128
            assertEquals(offset, window.missing(offset - 10, offset - 1))
            window.accept(offset, page(offset), offset - 10)
            assertTrue(window.loadedIds().size <= 384)
        }
        assertNull(window[0])
        assertEquals(0, window.missing(0, 10))
        assertThrows(IllegalArgumentException::class.java) { window.accept(0, page(0).copy(token = "new"), 0) }
    }
}
