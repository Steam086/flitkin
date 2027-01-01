package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.util.concurrent.CountDownLatch
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class SendQueueTest {
    private val a = Computer("aaa1234", "电脑", route = TailRoute("100.64.0.7", RouteMode.TAIL))
    private val b = a.copy(pin = "bbb1234")
    private val c = a.copy(pin = "ccc1234")
    private val files = listOf(SendSource.Text("first"), SendSource.Text("second"))
    private val preview = files.map { it.metadata }

    @Test fun eachPeerHasItsOwnManifestAndRetrySkipsConfirmedFiles() {
        val first = SendBatch(a, files, reviewed = preview)
        val queue = SendQueue(first, listOf(a, b))
        assertEquals(2, queue.deliveries.map { it.name }.distinct().size)
        val manifest = first.manifest(preview.first()) { null }!!
        assertFalse(queue.canRetire(0))
        assertTrue(first.advance(false, false))
        val next = queue.finish(first, UiMessage { "未确认送达" }, true, false)!!
        assertSame(b, next.computer)
        assertEquals(first.id, next.id)
        assertNotEquals(manifest.id, next.manifest(preview.first()) { null }!!.id)
        assertTrue(queue.canRetire(0))
        assertTrue(next.advance(false, false))
        assertFalse(queue.canRetire(1))
        assertNull(queue.finish(next, UiMessage { "已送达" }, false, false))
        assertEquals(listOf(1, 2), queue.deliveries.map { it.confirmed })
        assertEquals(tr(R.string.partial_delivery, 1, 2), queue.summary().render())
        assertThrows(IllegalArgumentException::class.java) { queue.retry(b) }

        val retry = queue.retry(a)
        assertNotEquals(first.id, retry.id)
        assertEquals(listOf(files.last()), retry.files)
        assertEquals(listOf(preview.last()), retry.reviewed)
        assertTrue(queue.canRetire(0))
        assertNull(queue.finish(retry, UiMessage { "已送达" }, false, false))
        assertTrue(queue.allDelivered)
    }

    @Test fun interruptedPhotoKeepsRetryOnHome() {
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        val sender = TailSender { _, _ -> started.countDown(); release.await(5, TimeUnit.SECONDS) }
        val photo = SendSource.Document(android.net.Uri.parse("content://gallery/1"))
        val delivered = SendSource.Document(android.net.Uri.parse("content://gallery/2"))
        val remaining = FileMetadata("lake.jpg", 42)
        val batch = SendBatch(a, listOf(delivered, photo), reviewed = listOf(FileMetadata("hill.jpg", 20), remaining))
        assertTrue(batch.advance(failed = false, cancelled = false))
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            assertTrue(Outbox.start(batch))
            assertTrue(started.await(1, TimeUnit.SECONDS))
            Outbox.checkStalled(0)
            Outbox.checkStalled(45000)
            val failed = checkNotNull(Outbox.state.value)
            assertTrue(failed.failed)
            assertTrue(failed.canRetry)
            Outbox.dismiss()
            val pending = Outbox.pendingFiles.value.single { it.row.queueId == batch.id }
            assertEquals(1, pending.row.confirmed)
            assertEquals(listOf(remaining), pending.files)
            assertSame(photo, Outbox.retrySources(pending.row)!!.single())
            Outbox.removePending(pending.row)
            assertNull(Outbox.retrySources(pending.row))
        } finally {
            release.countDown()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
        }
    }

    @Test fun clipboardAndDuplicatePinsCannotBeQueued() {
        val clipboard = SendBatch(a, listOf(files.first()), clipboard = true)
        assertThrows(IllegalArgumentException::class.java) { SendQueue(clipboard, listOf(a, b)) }
        assertThrows(IllegalArgumentException::class.java) { SendQueue(SendBatch(a, files), listOf(a, a)) }
    }

    @Test fun timeoutAndSkipAdvanceOnlyOnePeerAndCancelStopsTheRest() {
        val started = LinkedBlockingQueue<String>()
        val release = CountDownLatch(1)
        val sender = TailSender { peer, _ ->
            started.put(peer.pin)
            release.await(5, TimeUnit.SECONDS)
        }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            val batch = SendBatch(b, files)
            val fourth = c.copy(pin = "fourth")
            assertTrue(Outbox.start(batch, listOf(b, a, c, fourth)))
            assertEquals(b.pin, started.poll(1, TimeUnit.SECONDS))
            assertTrue(started.isEmpty())
            Outbox.skip(batch.id, b.pin)
            assertEquals(a.pin, started.poll(1, TimeUnit.SECONDS))
            Outbox.skip(batch.id, b.pin)
            assertEquals(a.pin, Outbox.state.value?.pin)
            Outbox.checkStalled(0)
            Outbox.checkStalled(45000)
            assertEquals(c.pin, started.poll(1, TimeUnit.SECONDS))
            val active = checkNotNull(Outbox.state.value)
            assertEquals(batch.id, active.activeBatchId)
            assertTrue(active.holdsAccess)
            assertEquals(3, active.deviceNumber)
            assertTrue(active.deliveries[0].message!!.contains("跳过"))
            assertTrue(active.deliveries[1].message!!.contains("超时"))
            Outbox.cancel(batch.id)
            val ended = checkNotNull(Outbox.state.value)
            assertFalse(ended.holdsAccess)
            assertEquals("已取消", ended.deliveries.last().message)
            assertTrue(started.isEmpty())
        } finally {
            release.countDown()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
        }
    }

    @Test fun rateResetsAtRecipientBoundaryEvenForIdenticalFiles() {
        val meter = SendMeter()
        val one = SendState("电脑", pin = a.pin, batchId = "q", size = 1000, sent = 100, startedAt = 0)
        assertEquals(100L, meter.sample(one, 1000))
        assertEquals(200L, meter.sample(one.copy(pin = b.pin, startedAt = 1500), 2000))
    }
}
