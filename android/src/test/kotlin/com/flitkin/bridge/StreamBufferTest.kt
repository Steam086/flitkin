package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.*
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import kotlin.concurrent.thread
import kotlin.random.Random
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class StreamBufferTest {
    private val movie = FolderItem("abc", "video.mp4", (5L shl 30) + 37, 123456L)

    private class Request(val offset: Long, val size: Int)
    private class Traffic {
        val requests = CopyOnWriteArrayList<Request>()
        val writes = AtomicInteger()
        val stopped = AtomicBoolean()
        val pending = AtomicInteger()
        val peak = AtomicInteger()
        fun stop(stream: StreamBuffer) {
            stopped.set(true)
            stream.close()
        }
        val bytes get() = requests.sumOf { it.size.toLong() }
    }

    private fun transfer(capacity: Int = 8, delayMillis: Long = 0, beforeReply: () -> Unit = {},
                         action: (StreamBuffer, Traffic) -> Unit) {
        val loopback = InetAddress.getLoopbackAddress()
        ServerSocket(0, 1, loopback).use { listener ->
            Socket(loopback, listener.localPort).use { phone ->
                listener.accept().use { server ->
                    val trace = Traffic()
                    val stream = StreamBuffer(movie, capacity)
                    val delayed = if (delayMillis > 0) Executors.newSingleThreadScheduledExecutor() else null
                    phone.tcpNoDelay = true
                    server.tcpNoDelay = true
                    server.soTimeout = 10_000
                    val publisher = FutureTask {
                        val input = DataInputStream(server.inputStream)
                        val out = DataOutputStream(BufferedOutputStream(server.outputStream))
                        val payload = ByteArray(STREAM_BLOCK + 251) { (it % 251).toByte() }
                        out.writeLong(movie.size)
                        out.writeLong(movie.modified)
                        out.flush()
                        try {
                            while (true) {
                                val offset = input.readLong()
                                val size = input.readInt()
                                check(size in 1..STREAM_BLOCK && offset in 0..movie.size - size)
                                trace.requests.add(Request(offset, size))
                                beforeReply()
                                fun reply() {
                                    out.writeInt(size)
                                    out.write(payload, (offset % 251).toInt(), size)
                                    out.flush()
                                }
                                if (delayed == null) reply() else {
                                    trace.peak.accumulateAndGet(trace.pending.incrementAndGet(), ::maxOf)
                                    delayed.schedule({
                                        trace.pending.decrementAndGet()
                                        try { reply() } catch (_: IOException) { server.close() }
                                    }, delayMillis, TimeUnit.MILLISECONDS)
                                }
                            }
                        } catch (e: IOException) {
                            if (!trace.stopped.get()) throw e
                        }
                    }
                    val receiver = FutureTask {
                        val requests = object : OutputStream() {
                            override fun write(b: Int) = error("Expected binary frames")
                            override fun write(bytes: ByteArray, off: Int, len: Int) {
                                trace.writes.incrementAndGet()
                                phone.outputStream.write(bytes, off, len)
                            }
                        }
                        try {
                            stream.exchange(phone, DataInputStream(phone.inputStream), DataOutputStream(requests)) {}
                        } catch (e: Exception) {
                            if (!trace.stopped.get()) throw e
                        }
                    }
                    thread { publisher.run() }
                    thread { receiver.run() }
                    try {
                        action(stream, trace)
                    } finally {
                        trace.stop(stream)
                        try {
                            receiver.get(5, TimeUnit.SECONDS)
                            publisher.get(5, TimeUnit.SECONDS)
                        } finally {
                            delayed?.shutdownNow()
                        }
                    }
                }
            }
        }
    }

    private fun StreamBuffer.verify(offset: Long, bytes: ByteArray) {
        val actual = read(offset, bytes.size, bytes)
        assertEquals((item.size - offset).coerceIn(0L, bytes.size.toLong()).toInt(), actual)
        for (i in 0 until actual) if (bytes[i] != ((offset + i) % 251).toByte())
            fail("Wrong byte at ${offset + i}")
    }

    @Test fun readAheadFollowsConsumptionAndResetsOnSeekOrRelease() {
        val buffer = StreamReadAhead(80)
        val window = StreamWindow()
        val chunk = 128 * 1024
        assertEquals(0, buffer.next(0, chunk, 0, window))
        for (i in 1..8) assertEquals(192 * 1024, buffer.next(i.toLong() * chunk, chunk, i * 500L, window))
        var ahead = 0
        for (i in 9..128) ahead = buffer.next(i.toLong() * chunk, chunk, 4_000 + (i - 8) * 5L, window)
        assertEquals(32 * STREAM_BLOCK, ahead)
        assertEquals(64 * 1024, buffer.next(129L * chunk, chunk, 65_000, window))
        buffer.reset()
        assertEquals(0, buffer.next(130L * chunk, chunk, 65_001, window))
        assertEquals(0, buffer.next(0, 1, 65_002, window))
        assertEquals(0, buffer.next(1, 1, 65_003, window))
    }

    @Test fun adjacentReadsAfterRepeatedJumpsRequireMoreEvidenceBeforeSpeculation() {
        val buffer = StreamReadAhead(80)
        val window = StreamWindow()
        val chunk = 32 * 1024
        assertEquals(0, buffer.next(0, chunk, 0, window))
        assertTrue(buffer.next(chunk.toLong(), chunk, 50, window) > 0)
        val at = 1L shl 32
        assertEquals(0, buffer.next(at, chunk, 100, window))
        assertEquals(0, buffer.next(0, chunk, 200, window))
        val last = buffer.generation
        assertEquals(0, buffer.next(chunk.toLong(), chunk, 250, window))
        assertTrue(buffer.next(2L * chunk, chunk, 300, window) > 0)
        assertEquals(last, buffer.generation)
        assertEquals(0, buffer.next(3L * chunk - 1, 12, 310, window))
        assertNotEquals(last, buffer.generation)
    }

    @Test fun shortProxyBurstsStartOnGrowthAndReleaseTheCapAfterOneMiB() {
        val window = StreamWindow().apply { received(128 * 1024, true, 5_000_000, 7_000_000) }
        val buffer = StreamReadAhead(80)
        val first = 48 * 1024
        val chunk = 128 * 1024
        val at = 2L shl 30
        buffer.next(0, chunk, 0, window)
        buffer.next(1L shl 30, first, 10, window)
        assertEquals(64 * 1024, buffer.next((1L shl 30) + first, chunk, 20, window))
        assertEquals(0, buffer.next(at, first, 30, window))
        repeat(8) { i ->
            assertEquals(192 * 1024, buffer.next(at + first + i * chunk, chunk, 40L + i, window))
        }
        assertTrue(buffer.next(at + first + 8 * chunk, chunk, 50, window) > 192 * 1024)
        assertEquals(0, buffer.next(0, first, 60, window))
        assertEquals(0, buffer.next(first.toLong(), chunk, 70, window))
        assertEquals(0, buffer.next(at, first, 80, window))
        assertEquals(0, buffer.next(at + first, 4096, 90, window))
        assertEquals(0, buffer.next(0, 64 * 1024, 100, window))
        assertEquals(2 * STREAM_BLOCK, buffer.next(64L * 1024, chunk, 110, window))
    }

    @Test fun shortProxyBurstsLeaveSmallFramesAndDeepPipelinesAlone() {
        for (window in listOf(
            StreamWindow().apply { received(128 * 1024, true, 5_000_000, 50_000_000) },
            StreamWindow().apply { received(128 * 1024, true, 50_000_000, 7_000_000) },
        )) {
            val buffer = StreamReadAhead(80)
            val at = 2L shl 30
            buffer.next(0, 4096, 0, window)
            buffer.next(1L shl 30, 4096, 10, window)
            assertEquals(0, buffer.next(at, 48 * 1024, 20, window))
            assertEquals(0, buffer.next(at + 48 * 1024, 64 * 1024, 30, window))
            assertEquals(2 * STREAM_BLOCK, buffer.next(at + 112 * 1024, 128 * 1024, 40, window))
        }
    }

    @Test fun overlapRequiresBothBandwidthAndEnoughLatencyToHide() {
        val chunk = 128 * 1024
        val local = StreamWindow()
        assertFalse(local.canOverlap)
        local.received(chunk, true, 5_000_000L, 10_485_760L)
        assertFalse(local.canOverlap)
        val fast = StreamWindow()
        fast.received(chunk, true, 20_000_000L, 10_485_760L)
        assertTrue(fast.canOverlap)
        val slow = StreamWindow()
        slow.received(chunk, true, 200_000_000L, 104_857_600L)
        assertFalse(slow.canOverlap)
        fast.received(chunk, false, 1L, 104_857_600L)
        assertFalse(fast.canOverlap)
    }

    @Test fun restartDoesNotCarryOverToProbesPausesOrSubsequentScrubs() {
        val window = StreamWindow()
        val chunk = 128 * 1024
        window.received(chunk, true, 20_000_000L, 10_485_760L)
        val buffer = StreamReadAhead(80)
        val target = 4L shl 30
        fun jump(length: Int = chunk, time: Long = 100) {
            buffer.reset()
            repeat(4) { buffer.next(it.toLong() * chunk, chunk, it * 10L, window) }
            assertEquals(0, buffer.next(target, length, time, window))
        }
        jump(4096)
        assertFalse(buffer.restart)
        jump(time = 5000)
        assertFalse(buffer.restart)
        jump()
        assertTrue(buffer.restart)
        buffer.next(0, chunk, 120, window)
        assertFalse(buffer.restart)
        jump()
        repeat(12) {
            assertEquals(2 * STREAM_BLOCK, buffer.next(target + (it + 1L) * chunk, chunk, 110 + it * 10L, window))
            assertFalse(buffer.restart)
        }
        assertTrue(buffer.next(target + 13L * chunk, chunk, 900, window) > 2 * STREAM_BLOCK)
        buffer.reset()
        buffer.next(0, chunk, 910, window)
        assertFalse(buffer.restart)
    }

    @Test fun decoderRestartSeparatesForegroundAndReusesUnalignedFollowUp() {
        val chunk = ByteArray(128 * 1024)
        val target = (3L shl 30) + 17
        val suffix = (3L shl 30) + chunk.size + 16 * 1024
        val queued = CountDownLatch(1)
        val release = CountDownLatch(1)
        val network = StreamNetwork(20, 200) { _, offset ->
            if (offset == suffix) queued.countDown()
            StreamNetwork.Conditions()
        }
        val virtualTime = AtomicLong(1L)
        StreamBuffer(movie, nanoTime = virtualTime::get).use { stream ->
            StreamLink(stream, network, virtualTime) { offset ->
                if (offset == suffix) check(release.await(5, TimeUnit.SECONDS))
            }.use { wire ->
                repeat(6) { stream.verify(it.toLong() * chunk.size, chunk) }
                try {
                    stream.verify(target, chunk)
                    assertTrue(queued.await(2, TimeUnit.SECONDS))
                    assertEquals(144 * 1024, wire.frames.single { it.contains(target) }.size)
                } finally { release.countDown() }
                repeat(5) { stream.verify(target + (it + 1L) * chunk.size, chunk) }
                assertEquals(1, wire.frames.count { it.contains(suffix) })
                val mark = wire.frames.size
                stream.verify(0, chunk)
                val cold = 1L shl 30
                stream.verify(cold, chunk)
                assertEquals(listOf(cold), wire.frames.drop(mark).filter { it.offset < target - STREAM_BLOCK }.map { it.offset })
                assertTrue(wire.peakRanges <= 8)
            }
        }
    }

    @Test fun budgetUsesUnqueuedLatencyAndBodyRateInsteadOfPlayerSpeed() {
        val local = StreamWindow()
        local.received(128 * 1024, true, 5_000_000L, 10_485_760L)
        assertEquals(128 * 1024, local.frame)
        assertEquals(2 * local.frame, local.budget)
        val window = StreamWindow()
        window.received(128 * 1024, true, 100_000_000L, 10_485_760L)
        assertEquals(6 * STREAM_BLOCK, window.budget)
        window.received(128 * 1024, false, 900_000_000L, 10_485_760L)
        assertEquals(6 * STREAM_BLOCK, window.budget)
        window.received(128 * 1024, false, 900_000_000L, 209_715_200L)
        assertEquals(64 * 1024, window.frame)
        assertEquals(2 * window.frame, window.budget)
        window.received(16 * 1024, false, 1L, 1L)
        assertEquals(2 * window.frame, window.budget)
        window.received(STREAM_BLOCK, false, 1L, 1L)
        assertEquals(64 * 1024, window.frame)
        val fast = StreamWindow()
        fast.received(STREAM_BLOCK, true, 200_000_000L, 1_000_000L)
        assertEquals(8 * STREAM_BLOCK, fast.budget)
    }

    @Test fun sustainedProviderGapsCoalesceOnlyUntilThePipelineDrainsOrBandwidthFalls() {
        val window = StreamWindow()
        val small = 64 * 1024
        val body = 10_485_760L
        window.received(small, true, 35_000_000L, body)
        assertEquals(small, window.frame)
        repeat(8) { window.received(small, false, 1L, body, body + 15_000_000L) }
        assertEquals(2 * small, window.frame)
        repeat(8) { window.received(2 * small, false, 1L, 2 * body, 2 * body + 15_000_000L) }
        assertEquals(STREAM_BLOCK, window.frame)
        window.received(small, true, 35_000_000L, body)
        assertEquals(small, window.frame)
        repeat(8) { window.received(small, false, 1L, body, body + 15_000_000L) }
        assertEquals(2 * small, window.frame)
        window.received(2 * small, false, 1L, 20 * body, 20 * body)
        assertEquals(small, window.frame)
    }

    @Test fun aBufferedTlsRecordOrOneStalledHeaderDoesNotIncreaseTheFrameSize() {
        val window = StreamWindow()
        val small = 64 * 1024
        val record = 2_621_440L
        window.received(small, true, 20_000_000L, 4 * record)
        repeat(8) {
            window.received(small, false, 1L, 3 * record, if (it == 3) 500_000_000L else 4 * record)
        }
        assertEquals(small, window.frame)
    }

    @Test fun alternatingTlsBurstsOnASlowPathDoNotOscillateBetweenFrameSizes() {
        val window = StreamWindow()
        val small = 64 * 1024
        window.received(small, true, 110_000_000L, 52_500_000L)
        repeat(64) {
            val body = if (it % 2 == 0) 26_600_000L else 25_800_000L
            window.received(small, false, 1L, body, 52_500_000L)
            assertEquals(small, window.frame)
        }
    }

    @Test fun exchangeFlushesThePrimedRangeOnTheCallingThreadBeforeReadingAReply() {
        val caller = Thread.currentThread()
        val output = object : ByteArrayOutputStream() {
            var flushedBy: Thread? = null
            override fun flush() { flushedBy = Thread.currentThread() }
        }
        val meta = java.nio.ByteBuffer.allocate(16).putLong(movie.size).putLong(movie.modified).array()
        StreamBuffer(movie).use { stream ->
            stream.prime()
            Socket().use { socket ->
                assertThrows(EOFException::class.java) {
                    stream.exchange(socket, DataInputStream(meta.inputStream()), DataOutputStream(output)) {}
                }
            }
        }
        assertSame(caller, output.flushedBy)
        DataInputStream(output.toByteArray().inputStream()).use {
            assertEquals(0L, it.readLong())
            assertEquals(STREAM_BLOCK, it.readInt())
            assertEquals(-1, it.read())
        }
    }

    @Test fun failedInitialFlushClosesTheConnectionAndAllowsARevalidatedRead() {
        val meta = java.nio.ByteBuffer.allocate(16).putLong(movie.size).putLong(movie.modified).array()
        val failure = IOException("initial flush")
        val output = object : ByteArrayOutputStream() {
            override fun flush(): Unit = throw failure
        }
        StreamBuffer(movie).use { stream ->
            stream.prime()
            Socket().use { socket ->
                assertSame(failure, assertThrows(IOException::class.java) {
                    stream.exchange(socket, DataInputStream(meta.inputStream()), DataOutputStream(output)) {}
                })
                assertTrue(socket.isClosed)
            }
            StreamLink(stream, StreamNetwork(1, 500)).use { wire ->
                stream.verify(0, ByteArray(32))
                assertEquals(16 * 1024, wire.frames.single().size)
            }
        }
    }

    @Test fun primingRespectsTheRequestedFrameAndFileBounds() {
        fun checkPrime(bytes: Int, expected: Int, item: FolderItem = movie) {
            StreamBuffer(item).use { stream ->
                stream.prime(bytes)
                val sent = CountDownLatch(1)
                StreamLink(stream, StreamNetwork(1, 500)) { sent.countDown() }.use { wire ->
                    assertTrue(sent.await(2, TimeUnit.SECONDS))
                    assertEquals(0L, wire.frames.single().offset)
                    assertEquals(expected, wire.frames.single().size)
                    stream.verify(0, ByteArray(expected))
                }
            }
        }
        checkPrime(STREAM_BLOCK, STREAM_BLOCK)
        checkPrime(SMALL_FRAME, SMALL_FRAME)
        checkPrime(0, 16 * 1024)
        checkPrime(Int.MAX_VALUE, STREAM_BLOCK)
        checkPrime(STREAM_BLOCK, SMALL_FRAME + 37, movie.copy(size = SMALL_FRAME + 37L))
        checkPrime(SMALL_FRAME, 37, movie.copy(size = 37L))
    }

    @Test fun startupPipelinesTailAndReturnJumpsButRenderedPlaybackOnlyProbesOneSlice() {
        val tail = movie.size - 37 - STREAM_BLOCK
        val media = 2L * STREAM_BLOCK
        val scrub = 1L shl 30
        val probe = ByteArray(32)
        for (bytes in listOf(STREAM_BLOCK, SMALL_FRAME)) {
            val time = AtomicLong(1)
            StreamBuffer(movie, nanoTime = time::get).use { stream ->
                stream.prime(bytes)
                StreamLink(stream, StreamNetwork(1, 500), time).use { wire ->
                    stream.verify(0, probe)
                    stream.verify(tail, probe)
                    stream.verify(media, probe)
                    stream.markStarted()
                    stream.verify(scrub, probe)
                    assertEquals(listOf(0L, tail, media, scrub), wire.frames.map { it.offset })
                    assertEquals(listOf(bytes, bytes, bytes, 16 * 1024), wire.frames.map { it.size })
                }
            }
        }
    }

    @Test fun firstDecoderJumpCanPipelineAFrameWhileThePrimeIsInFlight() {
        val held = CountDownLatch(1)
        val release = CountDownLatch(1)
        val sent = CountDownLatch(1)
        val tail = movie.size - 37 - STREAM_BLOCK
        val network = StreamNetwork(20, 50) { _, offset ->
            if (offset == tail) sent.countDown()
            StreamNetwork.Conditions()
        }
        StreamBuffer(movie).use { stream ->
            stream.prime()
            StreamLink(stream, network) { offset ->
                if (offset == 0L) {
                    held.countDown()
                    check(release.await(5, TimeUnit.SECONDS))
                }
            }.use { wire ->
                val read = FutureTask { stream.verify(tail, ByteArray(32)) }
                try {
                    assertTrue(held.await(2, TimeUnit.SECONDS))
                    thread { read.run() }
                    assertTrue(sent.await(2, TimeUnit.SECONDS))
                    assertEquals(listOf(STREAM_BLOCK, STREAM_BLOCK), wire.frames.map { it.size })
                } finally { release.countDown() }
                read.get(2, TimeUnit.SECONDS)
            }
        }
    }

    @Test fun startupSpeculationExpiresEvenWithoutARenderCallbackAndStopsOnRelease() {
        for (stop in listOf(false, true)) {
            StreamBuffer(movie).use { stream ->
                stream.prime()
                StreamLink(stream, StreamNetwork(1, 500)).use { wire ->
                    val probe = ByteArray(32)
                    stream.verify(0, probe)
                    if (stop) stream.stopPrefetch()
                    else repeat(16) { stream.verify((it + 1L) shl 24, probe) }
                    stream.verify(1L shl 30, probe)
                    assertEquals(16 * 1024, wire.frames.last().size)
                }
            }
        }
    }

    @Test fun readHonorsDestinationBoundsAcrossPagesAndAtEof() = transfer { stream, _ ->
        val size = STREAM_BLOCK + 37
        val data = ByteArray(size + 13) { -1 }
        val start = STREAM_BLOCK - 17L
        assertEquals(size, stream.read(start, size, data, dstOffset = 7))
        assertArrayEquals(ByteArray(data.size) {
            if (it in 7 until 7 + size) ((start + it - 7) % 251).toByte() else -1
        }, data)
        data.fill(-1)
        assertEquals(3, stream.read(movie.size - 3, size, data, 13))
        assertArrayEquals(ByteArray(data.size) {
            if (it in 13..15) ((movie.size - 3 + it - 13) % 251).toByte() else -1
        }, data)
        assertEquals(0, stream.read(0, 0, data, data.size))
        assertThrows(IllegalArgumentException::class.java) { stream.read(-1, 1, data, 0) }
        assertThrows(IllegalArgumentException::class.java) { stream.read(0, -1, data, 0) }
        assertThrows(IllegalArgumentException::class.java) { stream.read(0, 1, data, -1) }
        assertThrows(IllegalArgumentException::class.java) { stream.read(0, 0, data, data.size + 1) }
        assertThrows(IllegalArgumentException::class.java) { stream.read(0, size, data, 14) }
        assertThrows(IllegalArgumentException::class.java) { stream.read(0, size, data, Int.MAX_VALUE) }
    }

    @Test fun interleavedAudioAndVideoTracksKeepReadAheadWithoutTriggeringDragging() {
        val videoStart = 2L * STREAM_BLOCK
        val audioStart = 8L * STREAM_BLOCK
        val videoFrame = ByteArray(32 * 1024)
        val audioFrame = ByteArray(2 * 1024)
        val time = AtomicLong(1L)
        StreamBuffer(movie, nanoTime = time::get).use { stream ->
            stream.prime(STREAM_BLOCK)
            StreamLink(stream, StreamNetwork(20, 200), time).use { wire ->
                stream.verify(0, ByteArray(32))
                stream.markStarted()
                val beforeFrames = wire.frames.size
                val startTime = time.get()
                var videoOffset = videoStart
                var audioOffset = audioStart
                repeat(32) { frame ->
                    stream.verify(videoOffset, videoFrame)
                    videoOffset += videoFrame.size
                    if (frame % 2 == 0) {
                        stream.verify(audioOffset, audioFrame)
                        audioOffset += audioFrame.size
                    }
                }
                val elapsedMs = (time.get() - startTime) / 1_000_000L
                val added = wire.frames.drop(beforeFrames)
                val videoFrames = added.filter { it.offset in videoStart until audioStart }
                assertTrue("Expected coalesced video ranges instead of per-frame RTTs: sizes=${videoFrames.map { it.size }}",
                    videoFrames.size <= 10 && videoFrames.any { it.size == STREAM_BLOCK })
                assertTrue("Expected pipelined dual-track playback under 250 ms virtual time, got ${elapsedMs}ms",
                    elapsedMs < 250L)
            }
        }
    }

    @Test fun startupDualTrackWithTinyCacheOverlapsAvoidsPerFrameRoundTrips() {
        val tail = movie.size - 37 - 2L * STREAM_BLOCK
        val videoStart = 2L * STREAM_BLOCK
        val audioStart = 8L * STREAM_BLOCK
        val tiny = ByteArray(2048)
        val box = ByteArray(24 * 1024)
        val videoFrame = ByteArray(32 * 1024)
        val time = AtomicLong(1L)
        StreamBuffer(movie, nanoTime = time::get).use { stream ->
            stream.prime(STREAM_BLOCK)
            StreamLink(stream, StreamNetwork(25, 200), time).use { wire ->
                val startTime = time.get()
                // Header probe at 0, then moov parsing at tail with repeated 2 KiB TinyCacheSource overlaps.
                stream.verify(0, tiny)
                var moov = tail
                repeat(8) {
                    stream.verify(moov, tiny)
                    stream.verify(moov + 8, box)
                    moov += 8 + box.size
                }
                // Pre-roll alternating video and audio tracks before the first frame renders.
                var videoOffset = videoStart
                var audioOffset = audioStart
                repeat(32) { frame ->
                    stream.verify(videoOffset, tiny)
                    stream.verify(videoOffset + 12, videoFrame)
                    videoOffset += 12 + videoFrame.size
                    if (frame % 2 == 0) {
                        stream.verify(audioOffset, tiny)
                        audioOffset += tiny.size
                    }
                }
                stream.markStarted()
                val elapsedMs = (time.get() - startTime) / 1_000_000L
                assertTrue("Expected startup with moov + dual-track pre-roll <= 14 ranges, got ${wire.frames.size}: ${wire.frames.map { it.size }}",
                    wire.frames.size <= 14)
                assertTrue("Expected startup under 350 ms virtual time at 25 ms RTT, got ${elapsedMs}ms",
                    elapsedMs < 350L)
            }
        }
    }

    @Test fun tinyCacheOverlapAndSmallForwardGapsPreserveReadAhead() {
        val window = StreamWindow()
        val buffer = StreamReadAhead(80)
        var pos = 4L * STREAM_BLOCK
        assertEquals(0, buffer.next(pos, 2048, 0, window))
        val generation = buffer.generation
        assertEquals(0, buffer.next(pos + 12, 32 * 1024, 5, window))
        assertEquals(generation, buffer.generation)
        pos += 12 + 32 * 1024
        assertTrue(buffer.next(pos + 16, 32 * 1024, 10, window) >= SMALL_FRAME)
        assertEquals(generation, buffer.generation)
        pos += 16 + 32 * 1024
        assertTrue(buffer.next(pos, 2048, 15, window) >= SMALL_FRAME)
        assertEquals(generation, buffer.generation)
        assertTrue(buffer.next(pos + 8, 32 * 1024, 20, window) >= STREAM_BLOCK)
        assertEquals(generation, buffer.generation)
    }

    @Test fun mediaDataSource64KiBChunksCanTriggerDecoderRestart() {
        val window = StreamWindow().apply { received(128 * 1024, true, 20_000_000L, 10_485_760L) }
        val buffer = StreamReadAhead(80)
        val chunk = SMALL_FRAME
        val target = 4L shl 30
        repeat(8) { buffer.next(it.toLong() * chunk, chunk, it * 10L, window) }
        assertEquals(0, buffer.next(target, chunk, 100, window))
        assertTrue(buffer.restart)
        buffer.reset()
        repeat(8) { buffer.next(it.toLong() * chunk, chunk, it * 10L, window) }
        assertEquals(0, buffer.next(target, 32 * 1024, 100, window))
        assertFalse(buffer.restart)
    }

    @Test fun primedFirstRangeStillFeedsWindowEvenAfterEarlyDecoderRead() {
        val held = CountDownLatch(1)
        val release = CountDownLatch(1)
        val time = AtomicLong(1L)
        val network = StreamNetwork(25, 200)
        StreamBuffer(movie, nanoTime = time::get).use { stream ->
            stream.prime(STREAM_BLOCK)
            StreamLink(stream, network, time) { offset ->
                if (offset == 0L) {
                    held.countDown()
                    check(release.await(5, TimeUnit.SECONDS))
                }
            }.use { _ ->
                val read = FutureTask { stream.verify(0, ByteArray(32)) }
                try {
                    assertTrue(held.await(2, TimeUnit.SECONDS))
                    thread { read.run() }
                    val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(2)
                    while (System.nanoTime() < deadline) {
                        val field = StreamBuffer::class.java.getDeclaredField("prefetch").apply { isAccessible = true }
                        val prefetch = field.get(stream) as StreamReadAhead
                        if (prefetch.generation > 0L) break
                        Thread.yield()
                    }
                } finally { release.countDown() }
                read.get(3, TimeUnit.SECONDS)
                val windowField = StreamBuffer::class.java.getDeclaredField("window").apply { isAccessible = true }
                val window = windowField.get(stream) as StreamWindow
                assertTrue("Expected primed 256 KiB reply to seed StreamWindow", window.canOverlap)
            }
        }
    }

    @Test fun probesAndSeeksReadOnlyTheRequestedSlices() = transfer { stream, trace ->
        val probe = ByteArray(32)
        stream.verify(Long.MAX_VALUE, probe)
        stream.verify(0, ByteArray(0))
        assertEquals(0L, trace.bytes)
        stream.verify(0, probe)
        assertEquals(16L * 1024, trace.bytes)
        stream.verify(movie.size - 12, probe)
        stream.verify(1L shl 31, probe)
        stream.verify((1L shl 30) + 17, probe)
        stream.verify(0, probe)
        stream.verify(movie.size - 12, probe)
        assertEquals(listOf(0L, 5L shl 30, 1L shl 31, 1L shl 30), trace.requests.map { it.offset })
        assertEquals(3L * 16 * 1024 + 37, trace.bytes)
        println("Four cold probes plus two cache hits: ${trace.bytes} payload bytes, ${trace.writes.get()} writes")
    }

    @Test fun memoryPressureReleasesOldBlocksWithoutInterruptingTheCurrentReadWindow() = transfer { stream, trace ->
        val probe = ByteArray(32)
        val far = 1L shl 31
        stream.verify(0, probe)
        stream.verify(far, probe)
        stream.trimCache()
        stream.verify(far, probe)
        stream.verify(0, probe)
        assertEquals(listOf(0L, far, 0L), trace.requests.map { it.offset })
    }

    @Test fun linearPlaybackCoalescesWritesAndReusesTheBoundedCache() = transfer { stream, trace ->
        val chunk = ByteArray(128 * 1024)
        val start = System.nanoTime()
        repeat(384) { stream.verify(it.toLong() * chunk.size, chunk) }
        val end = System.nanoTime()
        val size = 48L shl 20
        assertTrue("Unexpected payload: ${trace.bytes}", trace.bytes in size..(size + 2L * STREAM_BLOCK))
        assertTrue(trace.requests.size in 193..195)
        assertTrue(trace.writes.get() < trace.requests.size)
        println("48 MiB, 2 MiB cache: ${trace.bytes} payload bytes, ${trace.requests.size} frames, " +
            "${trace.writes.get()} writes, ${(end - start) / 1e6} ms incl. byte checks")
        stream.verify(0, chunk)
        stream.verify(movie.size - 73, chunk)
        stream.verify(5L shl 30, chunk)
    }

    @Test fun delayedPlaybackBoundsOutstandingRangesAndRemainsSeekable() =
        transfer(capacity = 80, delayMillis = 30) { stream, trace ->
            val chunk = ByteArray(128 * 1024)
            val start = System.nanoTime()
            repeat(384) { stream.verify(it.toLong() * chunk.size, chunk) }
            val end = System.nanoTime()
            assertTrue(trace.peak.get() in 1..8)
            println("48 MiB, 30 ms response delay: ${(end - start) / 1e6} ms incl. byte checks, " +
                "${trace.writes.get()} writes, peak ${trace.peak.get()} ranges in flight")
            stream.verify(movie.size - 8, chunk)
            stream.verify(0, chunk)
        }

    @Test fun partialBlocksMayBeFilledOutOfOrderWithoutExposingHoles() = transfer { stream, _ ->
        val slice = 64L * 1024
        val small = ByteArray(11)
        val big = ByteArray(6 * STREAM_BLOCK + 117)
        for (i in 0..12) {
            val base = i.toLong() * 8 * STREAM_BLOCK
            stream.verify(base + 3 * slice + 16, small)
            stream.verify(base + slice, small)
            stream.verify(base + 2 * slice - 8, small)
            stream.verify(base, big)
            stream.stopPrefetch()
            stream.verify(base + 17, small)
        }
    }

    @Test fun mixedSeeksWhilePrefetchingNeverServeRecycledBytes() = transfer { stream, _ ->
        val random = Random(614)
        val chunk = ByteArray(128 * 1024)
        repeat(60) {
            var offset = random.nextLong(movie.size)
            repeat(6) {
                stream.verify(offset, chunk)
                offset += chunk.size
            }
        }
    }

    @Test fun simulatorSeparatesPropagationSerializationAndBackpressure() {
        val link = StreamNetwork(100, 8, sendBuffer = 10_000)
        val one = link.schedule(0, 0, 99_996)
        val two = link.schedule(0, 99_996, 99_996)
        assertEquals(50_012_000L, one.received)
        assertEquals(100_012_000L, one.start)
        assertEquals(200_012_000L, one.end)
        assertEquals(140_012_000L, one.writeDone)
        assertTrue(two.received < one.start)
        assertEquals(one.writeDone, two.readDone)
        assertEquals(one.end, two.start)
        assertEquals(100_000_000L, two.end - one.end)
        assertEquals(50_000, one.remaining(one.end - 50_000_000L))
    }

    @Test fun bandwidthDropJitterStorageAndBlockedSenderStillDeliverOrderedBytes() {
        val link = StreamNetwork(3, 500, sendBuffer = 8192) { index, _ ->
            StreamNetwork.Conditions(rate = if (index < 4) 500 else 80, jitterMs = index % 3,
                storageMs = if (index == 3) 8 else 0, blockedMs = if (index == 6) 10 else 0,
                outageMs = if (index == 8) 30 else 0)
        }
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, link).use { wire ->
                val chunk = ByteArray(128 * 1024)
                repeat(24) { stream.verify(it.toLong() * chunk.size, chunk) }
                stream.verify(4L shl 30, chunk)
                val frames = wire.frames
                assertTrue(frames.size > 9)
                assertTrue(frames.zipWithNext().all { (a, b) -> a.end <= b.start })
                assertTrue(wire.peakBytes <= 8 * STREAM_BLOCK)
                assertTrue(wire.allocatedBytes <= 8 * STREAM_BLOCK)
            }
        }
    }

    @Test fun hotRewindsAndMetadataSurviveEvictionAtTheFileLimit() {
        val max = 64L shl 30
        assertThrows(IllegalArgumentException::class.java) { StreamBuffer(movie.copy(size = max + 1)) }
        StreamBuffer(movie.copy(size = max), 8).use { stream ->
            StreamLink(stream, StreamNetwork(1, 1000)).use { wire ->
                val probe = ByteArray(1024)
                val chunk = ByteArray(128 * 1024)
                val base = 6L shl 30
                val tenSeconds = 10L * 1024 * 1024
                stream.verify(0, probe)
                stream.verify(max - 7, probe)
                stream.verify(base, probe)
                stream.verify(base + tenSeconds, probe)
                repeat(30) { stream.verify(base + tenSeconds + it * chunk.size, chunk) }
                stream.stopPrefetch()
                val count = wire.frames.size
                repeat(12) {
                    stream.verify(base, probe)
                    stream.verify(base + tenSeconds, probe)
                    stream.verify(base, probe)
                    stream.verify(0, probe)
                    stream.verify(max - 7, probe)
                }
                stream.verify(max, probe)
                assertEquals(count, wire.frames.size)
                assertTrue(wire.allocatedBytes <= 8 * STREAM_BLOCK)
                repeat(16) { stream.verify(max - (it + 1L) * 17003, probe) }
            }
        }
    }

    @Test fun sparseProbesFitFourTimesAsManyPositionsWithoutGrowingTheCache() {
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, StreamNetwork(1, 1000)).use { wire ->
                val probe = ByteArray(17)
                val points = List(32) { (it + 1L) shl 24 }
                repeat(2) { for (at in points) stream.verify(at + 19, probe) }
                assertEquals(points, wire.frames.map { it.offset })
                assertEquals(32, wire.arrays)
                assertEquals(8 * STREAM_BLOCK, wire.allocatedBytes)
                repeat(64) { stream.verify(it * 65536L, probe) }
                assertEquals(8 * STREAM_BLOCK, wire.allocatedBytes)
            }
        }
    }

    @Test fun cachedIndexPagesAndSixJumpPointsSurviveSustainedPlayback() = transfer(capacity = 32) { stream, trace ->
        val probe = ByteArray(1024)
        val edges = listOf(896L shl 10, movie.size - (1536L shl 10))
        val jumps = List(6) { ((it + 1L) shl 26) - 17 }
        val chunk = ByteArray(128 * 1024)
        for (at in edges) stream.verify(at, probe)
        for (at in jumps) stream.verify(at, chunk)
        repeat(96) { stream.verify(jumps.last() + (it + 1L) * chunk.size, chunk) }
        stream.stopPrefetch()
        for (at in edges + jumps) {
            val bytes = if (at in jumps) chunk else probe
            val before = trace.requests.size
            stream.verify(at, bytes)
            assertFalse(trace.requests.drop(before).any { it.offset < at + bytes.size && it.offset + it.size > at })
        }
    }

    @Test fun stoppedPrefetchCannotEvictJumpPointsAfterIndexReads() {
        val probe = ByteArray(1024)
        val chunk = ByteArray(128 * 1024)
        val edges = listOf(896L shl 10, movie.size - (1536L shl 10))
        val jumps = List(6) { (it + 1L) shl 26 }
        val late = jumps.last() + 96L * chunk.size
        val held = CountDownLatch(1)
        val release = CountDownLatch(1)
        val drained = CountDownLatch(1)
        val time = AtomicLong(1)
        StreamBuffer(movie, 32, nanoTime = time::get).use { stream ->
            StreamLink(stream, StreamNetwork(1, 1000), time) { offset ->
                when (offset) {
                    late -> {
                        held.countDown()
                        check(release.await(5, TimeUnit.SECONDS))
                    }
                    late + STREAM_BLOCK -> drained.countDown()
                }
            }.use { wire ->
                try {
                    for (at in edges) stream.verify(at, probe)
                    for (at in jumps) stream.verify(at, chunk)
                    for (i in 1L..95L) stream.verify(jumps.last() + i * chunk.size, chunk)
                    assertTrue(held.await(2, TimeUnit.SECONDS))
                    stream.stopPrefetch()
                    for (at in edges) stream.verify(at, probe)
                } finally { release.countDown() }
                assertTrue(drained.await(2, TimeUnit.SECONDS))
                val before = wire.frames.size
                for (at in jumps) stream.verify(at, chunk)
                assertEquals(before, wire.frames.size)
                assertTrue(wire.allocatedBytes <= 32 * STREAM_BLOCK)
            }
        }
    }

    @Test fun readStartingWhileAnOldBodyDrainsRequeuesOnlyMissingData() {
        val header = CountDownLatch(1)
        val stop = CountDownLatch(1)
        val body = CountDownLatch(1)
        val resume = CountDownLatch(1)
        val suffix = CountDownLatch(1)
        val network = StreamNetwork(1, 1000) { _, offset ->
            if (offset == 3L * STREAM_BLOCK) suffix.countDown()
            StreamNetwork.Conditions()
        }
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, network, beforeBody = { offset ->
                if (offset == STREAM_BLOCK.toLong()) {
                    body.countDown()
                    check(resume.await(5, TimeUnit.SECONDS))
                }
            }) { offset ->
                if (offset == STREAM_BLOCK.toLong()) {
                    header.countDown()
                    check(stop.await(5, TimeUnit.SECONDS))
                }
            }.use { wire ->
                val chunk = ByteArray(128 * 1024)
                val target = STREAM_BLOCK + 16L * 1024
                val seek = FutureTask { stream.verify(target, ByteArray(2 * STREAM_BLOCK)) }
                try {
                    stream.verify(0, chunk)
                    stream.verify(chunk.size.toLong(), chunk)
                    assertTrue(header.await(2, TimeUnit.SECONDS))
                    stream.stopPrefetch()
                    stop.countDown()
                    assertTrue(body.await(2, TimeUnit.SECONDS))
                    thread { seek.run() }
                    assertTrue(suffix.await(2, TimeUnit.SECONDS))
                } finally {
                    stop.countDown()
                    resume.countDown()
                }
                seek.get(3, TimeUnit.SECONDS)
                assertEquals(1, wire.frames.count { it.contains(2L * STREAM_BLOCK) })
                assertEquals(1, wire.frames.count { it.contains(3L * STREAM_BLOCK) })
            }
        }
    }

    @Test fun concurrentMissesSharePendingSlicesAndKeepAllReadersThroughTrim() {
        val held = CountDownLatch(1)
        val resume = CountDownLatch(1)
        val queued = CountDownLatch(7)
        val network = StreamNetwork(2, 500) { _, offset ->
            if (offset != 0L) queued.countDown()
            StreamNetwork.Conditions()
        }
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, network) { at ->
                if (at == 0L) {
                    held.countDown()
                    check(resume.await(6, TimeUnit.SECONDS))
                }
            }.use { wire ->
                fun read(offset: Long, size: Int) = FutureTask { stream.verify(offset, ByteArray(size)) }
                    .also { thread { it.run() } }
                val first = read(0, 128 * 1024)
                assertTrue(held.await(2, TimeUnit.SECONDS))
                val readers = List(6) { read((it + 1L) shl 28, 128 * 1024) }
                val overlap = read(64L * 1024, 128 * 1024)
                try {
                    assertTrue(queued.await(3, TimeUnit.SECONDS))
                    assertTrue(wire.frames.any { it.offset == 128L * 1024 && it.size == 64 * 1024 })
                    stream.trimCache()
                    assertFalse(overlap.isDone)
                } finally { resume.countDown() }
                for (job in readers + first + overlap) job.get(3, TimeUnit.SECONDS)
                assertEquals(8, wire.frames.size)
                assertTrue(wire.allocatedBytes <= 8 * STREAM_BLOCK)
            }
        }
    }

    @Test fun concurrentLargeUnalignedReadsMakeProgressWithTheSmallestCache() = transfer { stream, _ ->
        val jobs = List(8) { reader ->
            FutureTask {
                val data = ByteArray(3 * STREAM_BLOCK + 17)
                repeat(3) { stream.verify(((reader + 1L) shl 28) + it * data.size + 31, data) }
            }.also { thread { it.run() } }
        }
        for (job in jobs) job.get(10, TimeUnit.SECONDS)
    }

    @Test fun disconnectedHitWaitsForRevalidationAndUnknownTimestampForcesRefetch() {
        for (modified in listOf(movie.modified, 0L)) {
            StreamBuffer(movie.copy(modified = modified), 8).use { stream ->
                StreamLink(stream, StreamNetwork(1, 500)).use { stream.verify(0, ByteArray(128)) }
                val data = ByteArray(128) { 73 }
                val read = FutureTask { stream.verify(0, data) }
                thread { read.run() }
                runBlocking { withTimeout(2000) { stream.awaitDemand() } }
                assertFalse(read.isDone)
                assertTrue(data.all { it == 73.toByte() })
                StreamLink(stream, StreamNetwork(1, 500)).use { fresh ->
                    read.get(2, TimeUnit.SECONDS)
                    assertEquals(if (modified == 0L) 1 else 0, fresh.frames.size)
                }
            }
        }
    }

    @Test fun changedVersionCannotUnlockACachedReadOnReconnect() {
        val stream = StreamBuffer(movie, 8)
        StreamLink(stream, StreamNetwork(1, 500)).use { stream.verify(0, ByteArray(128)) }
        val data = ByteArray(128) { 73 }
        val read = FutureTask { assertThrows(IOException::class.java) { stream.read(0, data.size, data) } }
        thread { read.run() }
        try {
            runBlocking { withTimeout(2000) { stream.awaitDemand() } }
            val meta = java.nio.ByteBuffer.allocate(16).putLong(movie.size).putLong(movie.modified + 1).array()
            Socket().use {
                assertThrows(FolderError::class.java) {
                    stream.exchange(it, DataInputStream(meta.inputStream()), DataOutputStream(ByteArrayOutputStream())) {}
                }
            }
        } finally { stream.close() }
        read.get(2, TimeUnit.SECONDS)
        assertTrue(data.all { it == 73.toByte() })
    }

    @Test fun disconnectInTheMiddleOfAFrameRequiresADemandDrivenFreshExchange() {
        StreamBuffer(movie, 8).use { stream ->
            val start = 4L shl 30
            val link = StreamNetwork(1, 500) { index, _ ->
                StreamNetwork.Conditions(disconnectAt = if (index == 1) 72 * 1024 else null)
            }
            val reading = FutureTask { stream.verify(start, ByteArray(128 * 1024)) }
            StreamLink(stream, link).use { broken ->
                stream.verify(0, ByteArray(100))
                thread { reading.run() }
                broken.awaitExit()
                assertFalse(reading.isDone)
                runBlocking { withTimeout(2000) { stream.awaitDemand() } }
            }
            StreamLink(stream, StreamNetwork(1, 500)).use { fresh ->
                reading.get(2, TimeUnit.SECONDS)
                assertEquals(start, fresh.frames.single().offset)
                assertEquals(128 * 1024, fresh.frames.single().size)
                stream.verify(0, ByteArray(100))
                assertEquals(1, fresh.frames.size)
            }
            runBlocking { assertNull(withTimeoutOrNull(25) { stream.awaitDemand() }) }
        }
    }

    @Test fun idlePlaybackStopsAtTheDemandWindowAndResumesFromCache() {
        val initial = CountDownLatch(4)
        val extra = CountDownLatch(1)
        val network = StreamNetwork(1, 1000) { index, _ ->
            if (index < 4) initial.countDown() else extra.countDown()
            StreamNetwork.Conditions()
        }
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, network).use { wire ->
                val chunk = ByteArray(128 * 1024)
                stream.verify(0, chunk)
                stream.verify(chunk.size.toLong(), chunk)
                assertTrue(initial.await(2, TimeUnit.SECONDS))
                assertFalse(extra.await(40, TimeUnit.MILLISECONDS))
                assertEquals(3L * STREAM_BLOCK, wire.frames.sumOf { it.size.toLong() })
                stream.stopPrefetch()
                stream.verify(STREAM_BLOCK.toLong(), chunk)
                assertEquals(4, wire.frames.size)
                stream.verify(4L shl 30, chunk)
                assertEquals(5, wire.frames.size)
            }
        }
    }

    @Test fun seekBypassesSpeculationButDrainsEqualSizedResponsesInOrder() {
        jumpWithOutstandingData(3L shl 30, STREAM_BLOCK, 3L shl 30, STREAM_BLOCK)
    }

    @Test fun jumpIntoAPendingRangeRequestsOnlyTheMissingSuffix() {
        val boundary = 3L * STREAM_BLOCK
        jumpWithOutstandingData(boundary - 17, 32, boundary, 16 * 1024)
    }

    private fun jumpWithOutstandingData(target: Long, length: Int, missing: Long, size: Int) {
        val held = CountDownLatch(1)
        val secondQueued = CountDownLatch(1)
        val resume = CountDownLatch(1)
        val sent = CountDownLatch(1)
        val network = StreamNetwork(1, 1000) { _, offset ->
            if (offset == missing) sent.countDown()
            if (offset == 2L * STREAM_BLOCK) secondQueued.countDown()
            StreamNetwork.Conditions()
        }
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, network) { offset ->
                if (offset == STREAM_BLOCK.toLong()) {
                    held.countDown()
                    check(resume.await(5, TimeUnit.SECONDS))
                }
            }.use { wire ->
                val chunk = ByteArray(128 * 1024)
                stream.verify(0, chunk)
                stream.verify(chunk.size.toLong(), chunk)
                assertTrue(held.await(2, TimeUnit.SECONDS))
                assertTrue(secondQueued.await(2, TimeUnit.SECONDS))
                val seek = FutureTask { stream.verify(target, ByteArray(length)) }
                thread { seek.run() }
                try {
                    assertTrue("target not written while old response blocked", sent.await(2, TimeUnit.SECONDS))
                    assertFalse(seek.isDone)
                } finally { resume.countDown() }
                seek.get(2, TimeUnit.SECONDS)
                assertEquals(listOf(0L, chunk.size.toLong(), STREAM_BLOCK.toLong(), 2L * STREAM_BLOCK, missing),
                    wire.frames.map { it.offset })
                assertEquals(listOf(STREAM_BLOCK, STREAM_BLOCK, size), wire.frames.takeLast(3).map { it.size })
            }
        }
    }

    @Test fun closingBeforeFirstReplyReleasesTheBlockedRead() {
        val reading = CountDownLatch(1)
        val release = CountDownLatch(1)
        transfer(beforeReply = {
            reading.countDown()
            check(release.await(4, TimeUnit.SECONDS))
        }) { stream, trace ->
            val blocked = FutureTask { assertThrows(IOException::class.java) { stream.read(0, 8, ByteArray(8)) } }
            thread { blocked.run() }
            try {
                assertTrue(reading.await(3, TimeUnit.SECONDS))
                trace.stop(stream)
                blocked.get(2, TimeUnit.SECONDS)
            } finally { release.countDown() }
        }
    }

    @Test fun unsolicitedRangeIsRejectedWithoutReadingAnUnboundedPayload() {
        val stream = StreamBuffer(movie)
        val input = ByteArrayOutputStream()
        DataOutputStream(input).apply {
            writeLong(movie.size)
            writeLong(movie.modified)
            writeInt(Int.MAX_VALUE)
        }
        val reply = ByteArrayOutputStream()
        Socket().use { socket ->
            assertThrows(FolderError::class.java) {
                stream.exchange(socket, DataInputStream(input.toByteArray().inputStream()), DataOutputStream(reply)) {}
            }
        }
        assertEquals(0, reply.size())
    }

    @Test fun wrongLengthForAPendingRangeCannotPublishOrConsumeItsBody() {
        val requested = CountDownLatch(1)
        val data = ByteArray(4096) { 73 }
        val at = 4L shl 30
        val wire = java.nio.ByteBuffer.allocate(28).putLong(movie.size).putLong(movie.modified)
            .putInt(4096).putLong(123).apply { flip() }
        val input = object : InputStream() {
            override fun read(): Int {
                if (wire.position() == 16) check(requested.await(2, TimeUnit.SECONDS))
                return wire.get().toInt() and 255
            }
        }
        val request = object : OutputStream() {
            override fun write(b: Int) = error("expected one request")
            override fun write(b: ByteArray, off: Int, len: Int) {
                val range = java.nio.ByteBuffer.wrap(b, off, len)
                check(range.long == at && range.int == 16 * 1024)
                requested.countDown()
            }
        }
        val stream = StreamBuffer(movie)
        val read = FutureTask { assertThrows(IOException::class.java) { stream.read(at, data.size, data) } }
        thread { read.run() }
        try {
            Socket().use { socket ->
                assertThrows(FolderError::class.java) {
                    stream.exchange(socket, DataInputStream(input), DataOutputStream(request)) {}
                }
            }
            assertEquals(8, wire.remaining())
        } finally {
            stream.close()
            read.get(3, TimeUnit.SECONDS)
        }
        assertTrue(data.all { it == 73.toByte() })
    }

    @Test fun wrongVersionOrSizeIsRejectedBeforeAnyRangeRequest() {
        for (item in listOf(movie.copy(size = movie.size - 1), movie.copy(modified = movie.modified + 1))) {
            val metadata = ByteArrayOutputStream()
            DataOutputStream(metadata).apply { writeLong(item.size); writeLong(item.modified) }
            val out = ByteArrayOutputStream()
            val stream = StreamBuffer(movie)
            Socket().use {
                assertThrows(FolderError::class.java) {
                    stream.exchange(it, DataInputStream(metadata.toByteArray().inputStream()), DataOutputStream(out)) {}
                }
            }
            assertEquals(0, out.size())
            assertFalse(stream.connectedOnce)
        }
    }

    @Test fun exchangeAppliesActualTransportPrimeEvenAfterEarlyDecoderRead() {
        val cases = listOf(
            Triple(STREAM_BLOCK, 32, SMALL_FRAME) to SMALL_FRAME,
            Triple(STREAM_BLOCK, 128 * 1024, SMALL_FRAME) to 128 * 1024,
            Triple(SMALL_FRAME, 32, STREAM_BLOCK) to STREAM_BLOCK,
        )
        for ((inputCase, expectedSize) in cases) {
            val (initialPrime, readSize, transportPrime) = inputCase
            val loopback = InetAddress.getLoopbackAddress()
            ServerSocket(0, 1, loopback).use { listener ->
                Socket(loopback, listener.localPort).use { phone ->
                    listener.accept().use { server ->
                        val stream = StreamBuffer(movie)
                        stream.prime(initialPrime)
                        val data = ByteArray(readSize)
                        val read = FutureTask { stream.read(0, data.size, data) }
                        val reader = thread { read.run() }
                        val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(3)
                        while (reader.state != Thread.State.TIMED_WAITING && System.nanoTime() < deadline) {
                            Thread.yield()
                        }
                        assertEquals(Thread.State.TIMED_WAITING, reader.state)
                        val exchanged = FutureTask {
                            try {
                                stream.exchange(phone, DataInputStream(phone.inputStream),
                                    DataOutputStream(phone.outputStream), primeBytes = transportPrime) {}
                            } catch (_: IOException) { }
                        }
                        thread { exchanged.run() }
                        try {
                            val input = DataInputStream(server.inputStream)
                            val output = DataOutputStream(server.outputStream)
                            output.writeLong(movie.size)
                            output.writeLong(movie.modified)
                            output.flush()
                            assertEquals(0L, input.readLong())
                            assertEquals(expectedSize, input.readInt())
                            output.writeInt(expectedSize)
                            output.write(ByteArray(expectedSize) { (it % 251).toByte() })
                            output.flush()
                            assertEquals(readSize, read.get(3, TimeUnit.SECONDS))
                        } finally {
                            stream.close()
                            server.close()
                            exchanged.get(3, TimeUnit.SECONDS)
                            reader.join(3000)
                        }
                    }
                }
            }
        }
    }
}
