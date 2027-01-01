package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class OutboxCancelTest {
    private val peer = Computer("pin", "Mac", route = TailRoute("100.64.0.9", RouteMode.TAIL))
    private val files = listOf(SendSource.Text("first"), SendSource.Text("second"))

    @Test fun cancelReleasesBatchBeforeWorkerExitsAndStaleEventsCannotStopRetry() {
        val connections = LinkedBlockingQueue<Pair<Socket, Thread>>()
        val release = CountDownLatch(1)
        val sender = TailSender { _, socket ->
            connections.put(socket to Thread.currentThread())
            release.await(5, TimeUnit.SECONDS)
        }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            val first = SendBatch(peer, files)
            assertTrue(Outbox.start(first))
            val (socket, worker) = checkNotNull(connections.poll(1, TimeUnit.SECONDS))
            val old = checkNotNull(Outbox.state.value)
            Outbox.cancel(first.id)
            assertNull(Outbox.state.value?.activeBatchId)
            assertEquals("已确认 0/2 · 已停止发送", Outbox.state.value?.result)
            assertTrue(worker.isAlive)
            val retry = SendBatch(peer, files)
            assertTrue(Outbox.start(retry))
            val (next, secondWorker) = checkNotNull(connections.poll(1, TimeUnit.SECONDS))
            Outbox.cancel(first.id)
            Outbox.updateSpeed(old, 12345)
            val state = checkNotNull(Outbox.state.value)
            assertEquals(retry.id, state.activeBatchId)
            assertEquals("Tailscale", state.route)
            assertNull(state.bytesPerSecond)
            assertFalse(next.isClosed)
            Outbox.checkStalled(123)
            Outbox.checkStalled(45123)
            val timedOut = checkNotNull(Outbox.state.value)
            assertNull(timedOut.activeBatchId)
            assertTrue(timedOut.result.orEmpty().contains("超时"))
            release.countDown()
            worker.join(1000)
            secondWorker.join(1000)
            assertTrue(socket.isClosed && next.isClosed)
            assertEquals(timedOut, Outbox.state.value)
            assertTrue(connections.isEmpty())
        } finally {
            release.countDown()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
        }
    }
}
