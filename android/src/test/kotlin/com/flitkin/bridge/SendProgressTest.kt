package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class SendProgressTest {
    private val file = SendState("Desktop", size = 64L shl 30, batchId = "a")
    private val meter = SendMeter()

    @Test fun beforeThePeerAcceptsAConnectionTheSendHasNotStarted() {
        val offered = SendState("Laptop", batchId = "offer")
        assertEquals(tr(R.string.connecting), offered.progressText(formatSpeed = ::formatSpeed))
        val notice = AppText.context.sendNotification(offered)
        assertFalse(notice.extras.getString(android.app.Notification.EXTRA_TITLE)!!.contains(tr(R.string.sending)))
    }

    @Test fun resumedTransfersDoNotReportStaleZeroSpeedsWhileMoving() {
        val paused = file.copy(sent = 37, size = 100, bytesPerSecond = 0)
        assertTrue(paused.progressText(formatSpeed = ::formatSpeed).contains(tr(R.string.transfer_paused)))
        val resumed = paused.copy(startedAt = 0L).progressed(56, 1000)
        assertEquals(56L, resumed.bytesPerSecond)
        assertFalse(resumed.progressText(formatSpeed = ::formatSpeed).contains(formatSpeed(0)))
        val rate = SendMeter()
        assertNull(rate.sample(paused.copy(startedAt = 0L), 250))
        assertEquals(19L, rate.sample(resumed, 1250))
    }

    @Test fun ratesUseElapsedTimeAndFallToZeroDuringStalls() {
        assertNull(meter.sample(file, 250))
        val first = file.copy(sent = 1500000)
        assertEquals(1000000L, meter.sample(first, 1750))
        assertEquals(0L, meter.sample(first, 2750))
        assertEquals(500000L, meter.sample(first.copy(sent = 1750000), 3250))
    }

    @Test fun largeFilesKeepFullPrecisionUntilConfirmation() {
        val halfway = file.copy(sent = 32L shl 30)
        meter.sample(file, 0)
        assertEquals(32L shl 30, meter.sample(halfway, 1000))
        assertEquals(50, halfway.percent)
        assertEquals(99, file.copy(sent = file.size - 1).percent)
        val waiting = file.copy(sent = file.size)
        assertEquals(100, waiting.percent)
        assertNull(meter.sample(waiting, 2000))
    }

    @Test fun veryLargeCountersNeverWrapOrRoundUpToComplete() {
        val almost = file.copy(size = Long.MAX_VALUE, sent = Long.MAX_VALUE - 1)
        assertEquals(99, almost.percent)
        assertEquals(99, ImportProgress(almost.sent, almost.size).percent)
        assertEquals(Long.MAX_VALUE, scaledBytes(Long.MAX_VALUE, 1000, 1))
        val history = TransferRecord("", "big", "test", Long.MAX_VALUE, 0, elapsedMillis = 2000)
        assertEquals(Long.MAX_VALUE / 2, history.averageBytesPerSecond)
        assertEquals(1000L, history.copy(elapsedMillis = Long.MAX_VALUE).averageBytesPerSecond)
    }

    @Test fun noRateAcrossFilesBatchesOrUnknownSizes() {
        val preparing = file.copy(size = -1)
        assertNull(preparing.percent)
        assertNull(meter.sample(preparing, 0))
        val empty = file.copy(size = 0)
        assertNull(empty.percent)
        assertNull(meter.sample(empty, 1000))
        assertNull(meter.sample(file.copy(number = 2, sent = 3000), 2000))
        assertNull(meter.sample(file.copy(number = 2, sent = 6000, batchId = "b"), 3000))
    }

    @Test fun firstSampleStartsAtAcceptanceAndNeverReusesPreviousFileBytes() {
        meter.sample(file.copy(size = -1), 0)
        val first = file.copy(startedAt = 250, sent = 1500000)
        assertEquals(2000000L, meter.sample(first, 1000))
        val next = first.copy(number = 2, startedAt = 1999, sent = 100000)
        assertNull(meter.sample(next, 2000))
        assertEquals(300000L, meter.sample(next.copy(sent = 400000), 3000))
        assertNull(meter.sample(next.copy(outcome = UiMessage { "已停止发送" }), 4000))
    }

    @Test fun onlyActiveTransfersShowTheSampledRate() {
        fun SendState.label() = progressText(showDirection = true) { "$it B/s" }
        val half = file.copy(size = 200, sent = 100)
        assertEquals("已发送 0%", file.label())
        assertEquals("已发送 <1%", file.copy(sent = 16 * 1024).label())
        assertEquals("已发送 50%", half.label())
        assertEquals("已发送 50% · 等待传输数据", half.copy(bytesPerSecond = 0).label())
        val live = half.copy(bytesPerSecond = 100)
        assertEquals("已发送 50% · 100 B/s", live.label())
        assertEquals("等待对方确认…", live.copy(sent = 200).label())
        assertEquals("正在准备文件…", live.copy(size = -1, preflight = SendStage.PREPARING).label())
        assertEquals("已停止发送", live.copy(outcome = UiMessage { "已停止发送" }).label())
    }
}
