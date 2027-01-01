package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class SendBatchTest {
    private val computer = Computer("pin-a", "电脑")
    private val files = listOf(SendSource.Text("first"), SendSource.Text("second"))

    @Test fun reviewedFilesAreBoundToTheManifestAndCheckedInOrder() {
        val preview = listOf(FileMetadata("a.pdf", 123), FileMetadata("b.pdf", 456))
        val batch = SendBatch(computer, files, reviewed = preview)
        assertEquals(preview, batch.manifest(preview.first()) { error("redundant query") }?.files)
        assertTrue(batch.advance(failed = false, cancelled = false))
        for (changed in listOf(preview.last().copy(size = 0), preview.last().copy(name = "other.pdf"))) {
            assertThrows(SourceChanged::class.java) { batch.manifest(changed) { null } }
        }
        assertEquals(1, batch.manifest(preview.last()) { null }?.index)
        assertThrows(IllegalArgumentException::class.java) { SendBatch(computer, files, reviewed = preview.take(1)) }
    }

    @Test fun repeatedSendsHaveSeparateCancellationTargets() {
        val first = SendBatch(computer, files)
        val second = SendBatch(computer, files)
        assertNotEquals(first.id, second.id)
        val state = SendState(computer.name, batchId = first.id, total = files.size)
        assertEquals(first.id, state.copy(number = 2).activeBatchId)
        assertNull(state.copy(outcome = UiMessage { "已停止发送" }, failed = true).activeBatchId)
        assertNull(state.copy(outcome = UiMessage { "电脑已接收" }).activeBatchId)
    }

    @Test fun eachOfferUsesTheSamePinnedComputer() {
        val batch = SendBatch(computer, files, "share")
        assertNull(batch.channel(mapOf(1 to "pin-b")))
        assertEquals(2, batch.channel(mapOf(1 to "pin-b", 2 to "pin-a")))
        assertSame(files.first(), batch.file)
        assertTrue(batch.advance(failed = false, cancelled = false))
        assertSame(files.last(), batch.file)
        assertNull(batch.channel(mapOf(1 to "pin-b")))
        assertEquals(3, batch.channel(mapOf(3 to "pin-a", 4 to "pin-b")))
        assertFalse(batch.advance(failed = false, cancelled = false))
        assertEquals("电脑已接收 2 个文件", batch.summary(UiMessage { "已送达" }, failed = false).render())
        batch.historyIncomplete = true
        assertEquals("电脑已接收 2 个文件（记录未完整保存）", batch.summary(UiMessage { "已送达" }, failed = false).render())
    }

    @Test fun cancellationAndUnconfirmedDeliveryStopTheBatch() {
        val batch = SendBatch(computer, files, "share")
        assertFalse(batch.advance(failed = false, cancelled = true))
        assertEquals("已确认 1/2 · 已停止发送", batch.summary(UiMessage { "已送达" }, failed = false).render())
        assertFalse(batch.advance(failed = true, cancelled = false))
        assertSame(files.first(), batch.file)
        assertEquals("已确认 0/2 · 未确认送达", batch.summary(UiMessage { "未确认送达" }, failed = true).render())
    }

    @Test fun interruptedSecondFileReportsOnlyConfirmedFiles() {
        val batch = SendBatch(computer, files, "share")
        assertTrue(batch.advance(failed = false, cancelled = false))
        assertEquals("已确认 1/2 · 等待电脑接收超时", batch.summary(UiMessage { "等待电脑接收超时" }, failed = true).render())
    }

    @Test fun singleSendPreservesActualNameAndWarnings() {
        val batch = SendBatch(computer, files.take(1))
        val receipt = "电脑已接收 · 文件 (1).txt"
        assertFalse(batch.advance(failed = false, cancelled = false))
        assertEquals(receipt, batch.summary(UiMessage { receipt }, failed = false).render())
        assertThrows(IllegalArgumentException::class.java) { SendBatch(computer, emptyList()) }
    }
}
