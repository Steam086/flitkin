package com.flitkin.bridge

import android.content.Context
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.test.core.app.ApplicationProvider
import kotlinx.coroutines.flow.*
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@Composable
internal fun TransferHistoryScreen(scroll: LazyListState, snapshot: ListSnapshot<TransferRecord>?) {
    HistoryPageScreen(scroll, snapshot) { query, index ->
        snapshot?.let {
            HistoryLoad(it.rows?.filter { row -> row.matches(query.direction, query.device) && row.name.contains(query.search, ignoreCase = true) }?.let { files ->
                HistoryPage(HistoryRange(query, files.size, files.maxOfOrNull { row -> row.id } ?: 0L, 0), index,
                    files.take((index + 1) * HISTORY_PAGE_SIZE))
            })
        }
    }
}

internal fun TransferHistory.files(): Flow<List<TransferRecord>?> = flow {
    val rows = mutableListOf<TransferRecord>()
    var index = 0
    while (true) {
        val page = page(HistoryQuery(), index).first() ?: return@flow emit(null)
        rows.addAll(page.rows)
        if (index++ >= page.lastIndex) break
    }
    emit(rows)
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35])
class HistoryPageTest {
    private val history get() = TransferHistory.get(ApplicationProvider.getApplicationContext<Context>())
    @Test fun literalFilenameSearchAppliesToEveryPageAndBulkActionsStayInsideTheFilters() = runBlocking {
        val sample = TransferRecord("", "预算_25%.PDF", "Laptop", 20, 1, sent = true, devicePin = "first")
        val exact = List(151) { sample.copy(completedAt = it.toLong()) }
        val others = listOf(sample.copy(devicePin = "second"), sample.copy(sent = false),
            sample.copy(name = "预算A25x.pdf"), sample.copy(name = "budget.pdf"))
        history.recordAll(exact + others)
        val query = HistoryQuery(1, "first", search = "预算_25%.pdf")
        val first = checkNotNull(history.timeline(query, 0).first())
        val all = checkNotNull(history.timeline(query, 1, first).first())
        assertEquals(151, all.range.count)
        assertEquals(151, all.rows.map { it.id }.toSet().size)
        assertEquals(exact.reversed().map { it.completedAt }, all.rows.map { it.completedAt })
        assertEquals(0, history.page(query.copy(search = "' OR 1=1"), 0).first()!!.range.count)
        history.remove(HistoryBatch(emptyList(), all.range))
        assertEquals(others.size, history.files().first()!!.size)
        assertEquals(2, history.page(query.copy(search = ""), 0).first()!!.range.count)
    }

    @Test fun sameTimestampPagesAlwaysStartWithTheLastInsertedRecord() = runBlocking {
        val sent = (1..33).map { TransferRecord("", "item-$it.pdf", "Laptop", 10, 1, sent = true, devicePin = "pc") }
        history.recordAll(sent)
        repeat(4) {
            val query = HistoryQuery(1, "pc")
            val result = checkNotNull(history.timeline(query, 0).first())
            assertEquals(33, result.range.count)
            assertEquals(sent.reversed().map { it.name }, result.rows.map { it.name })
            assertEquals(33, result.rows.distinctBy { it.id }.size)
        }
    }

    @After fun removeFixtures() = runBlocking {
        history.remove(history.files().first().orEmpty())
    }

    private fun row(i: Int) = TransferRecord("content://example.invalid/$i", "$i", "test", 1, i.toLong(),
        sent = true, devicePin = "a", batchId = "one")

    @Test fun homePreviewShowsThreeGroupsAndKeepsAllFilesInHistory() = runBlocking {
        val h = history
        h.remove(h.files().first().orEmpty())
        val singles = (1..3).map { row(it).copy(batchId = null) }
        h.recordAll(singles + listOf(row(4), row(5)))

        val recent = h.recent().first()!!
        assertEquals(listOf("5", "3", "2"), recent.map { it.latest.name })
        assertEquals(2, recent.first().count)
        val historyPage = h.page(HistoryQuery(), 0).first()!!
        assertEquals(listOf("5", "4", "3", "2", "1"), historyPage.rows.map { it.name })
    }

    @Test fun pagesFilterOrderAndSelectAllWithoutIncludingNewArrivals() = runBlocking {
        val h = history
        h.remove(h.files().first().orEmpty())
        h.recordAll(List(600) { row(it) } + row(600).copy(device = "renamed") + row(601).copy(sent = false) +
            row(602).copy(devicePin = null, device = "legacy"))
        val query = HistoryQuery(1, "a")
        val page = checkNotNull(h.page(query, 0).first())
        val last = checkNotNull(h.page(query, 99).first())
        assertEquals(601, page.range.count)
        assertEquals(HISTORY_PAGE_SIZE, page.rows.size)
        assertEquals(4, last.index)
        assertEquals("0", last.rows.last().name)
        assertEquals(listOf("legacy", "test"), h.devices().first()!!.map { it.device })
        assertEquals("legacy", h.page(HistoryQuery(device = "name:legacy"), 0).first()!!.rows.single().device)
        assertEquals(601, h.page(HistoryQuery(batch = row(0)), 0).first()!!.range.count)
        val selection = HistorySelection()
        selection.refresh(page.rows, page.range)
        selection.toggleAll(page.rows, page.range)
        assertTrue(last.rows.last() in selection)
        selection.toggle(last.rows.last())
        val delete = selection.freeze()
        assertEquals(600, delete.count)
        assertTrue(delete.rows.isEmpty())
        h.record(row(-1))
        h.remove(delete)
        assertEquals(listOf("602", "601", "0", "-1"), h.files().first()!!.map { it.name })
    }

    @Test fun timelineAppendsOnlyMatchingSnapshotsAndKeepsSelectionAcrossTheBoundary() = runBlocking {
        val h = history
        h.remove(h.files().first().orEmpty())
        h.recordAll(List(131) { row(it) })
        val query = HistoryQuery()
        val first = h.timeline(query, 0).first()!!
        assertEquals(HISTORY_PAGE_SIZE, first.rows.size)
        val selection = HistorySelection()
        selection.toggleAll(first.rows, first.range)
        val all = h.timeline(query, 1, first).first()!!
        assertEquals((130 downTo 0).map { it.toString() }, all.rows.map { it.name })
        selection.toggle(all.rows.last())
        selection.toggleAll(all.rows, all.range)
        assertEquals(131, selection.freeze().count)
        selection.toggleAll(all.rows, all.range)
        assertEquals(0, selection.size)
        h.record(row(131))
        val refreshed = h.timeline(query, 1, first).first()!!
        assertEquals((131 downTo 0).map { it.toString() }, refreshed.rows.map { it.name })
    }

    @Test fun aStaleManualAdditionRollsBackTheWholeRange() = runBlocking {
        val h = history
        h.remove(h.files().first().orEmpty())
        h.recordAll(List(260) { row(it) })
        val page = h.page(HistoryQuery(), 0).first()!!
        val selection = HistorySelection()
        selection.refresh(page.rows, page.range)
        selection.toggleAll(page.rows, page.range)
        h.record(row(999))
        val arrival = h.page(HistoryQuery(), 0).first()!!.rows.first()
        assertFalse(arrival in selection)
        selection.toggle(arrival)
        val delete = selection.freeze()
        assertEquals(261, delete.count)
        assertThrows(IllegalStateException::class.java) {
            h.remove(delete.copy(rows = listOf(arrival.copy(uri = "changed"))))
        }
        assertEquals(261, h.page(HistoryQuery(), 0).first()!!.range.count)
        h.remove(delete)
        assertEquals(0, h.page(HistoryQuery(), 0).first()!!.range.count)
    }

    @Test fun gallerySelectionIncludesUnloadedMediaButNotExcludedRowsOrNewArrivals() = runBlocking {
        val h = history
        h.remove(h.files().first().orEmpty())
        fun photo(i: Int) = row(i).copy(name = "$i.jpg", sent = false)
        h.recordAll(List(260, ::photo) + row(300).copy(name = "sent.mp4") +
            photo(301).copy(name = "notes.txt") + photo(302).copy(devicePin = "b"))
        val page = checkNotNull(h.page(HistoryQuery(device = "a"), 0).first())
        val selection = HistorySelection()
        selection.toggleAll(page.rows, page.range)
        selection.toggle(page.rows.first { it.name == "259.jpg" })
        h.record(photo(400))
        val batch = selection.freeze()
        assertEquals((0..258).map { "$it.jpg" }.toSet(), h.galleryRows(batch).map { it.name }.toSet())
        h.remove(listOf(page.rows.first()))
        assertThrows(IllegalStateException::class.java) { h.galleryRows(batch) }
        Unit
    }

    @Test fun forwardingRespectsTheFrozenSearchAcrossPagesAndRejectsReusedIds() = runBlocking {
        fun incoming(i: Int) = row(i).copy(sent = false, name = "note-$i.txt")
        history.recordAll(List(HISTORY_PAGE_SIZE + 5, ::incoming) + row(500).copy(name = "note-sent.txt") +
            incoming(600).copy(name = "other.txt") + incoming(700).copy(devicePin = "b"))
        val page = history.page(HistoryQuery(device = "a", search = "note-"), 0).first()!!
        val selection = HistorySelection()
        selection.toggleAll(page.rows, page.range)
        selection.toggle(page.rows.first { it.name == "note-35.txt" })
        val frozen = selection.freeze()
        history.record(incoming(900))
        val files = history.receivedRows(frozen)
        assertEquals(frozen.count - 1, files.size)
        assertEquals((HISTORY_PAGE_SIZE + 4 downTo 0).filterNot { it == 35 }.map { incoming(it).name }, files.map { it.name })
        history.remove(listOf(files.first()))
        assertThrows(IllegalStateException::class.java) { history.receivedRows(frozen) }
        Unit
    }

    @Test fun staleRangeCannotDeleteReusedRowId() = runBlocking {
        val h = history
        h.remove(h.files().first().orEmpty())
        h.recordAll(List(140) { row(it) })
        val page = h.page(HistoryQuery(), 0).first()!!
        val selection = HistorySelection()
        selection.refresh(page.rows, page.range)
        selection.toggleAll(page.rows, page.range)
        val stale = selection.freeze()
        h.remove(listOf(page.rows.first()))
        h.record(row(999))
        assertThrows(IllegalStateException::class.java) { h.remove(stale) }
        val replaced = h.page(HistoryQuery(), 0).first()!!
        assertEquals(page.rows.first().id, replaced.rows.first().id)
        assertEquals("999", replaced.rows.first().name)
        selection.refresh(replaced.rows, replaced.range)
        assertEquals(0, selection.size)
    }
}
