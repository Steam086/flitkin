package com.flitkin.bridge

import java.io.Closeable
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.IOException
import java.net.Socket
import java.nio.ByteBuffer
import java.util.concurrent.TimeUnit
import java.util.concurrent.locks.ReentrantLock
import java.util.function.LongSupplier
import kotlin.concurrent.thread
import kotlin.concurrent.withLock
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first

internal const val STREAM_FILE = 6
internal const val STREAM_BLOCK = 256 * 1024
private const val SLICE = 16 * 1024
private const val TLS_RECORD = 16 * 1024
internal const val SMALL_FRAME = 64 * 1024
private const val PLAYER_CHUNK = 128 * 1024
private const val TINY_CACHE = 2048
private const val MAX_TRACKS = 3
private const val SEEK_INTERVAL_MS = 750L
private const val PER_BLOCK = STREAM_BLOCK / SLICE
private const val PAGE = 64 * 1024
private const val PER_PAGE = PAGE / SLICE
private const val PAGES_PER_BLOCK = STREAM_BLOCK / PAGE
private const val MAX_PIPELINE = 8
private const val REQUEST_BYTES = 12

internal class StreamReadAhead(capacity: Int) {
    private val maximum = minOf(capacity - 6, 32) * STREAM_BLOCK
    private class Track {
        var limit = 0
        var ahead = 0
        var start = 0L
        var previous = -1L
        var end = -1L
        var readBytes = 0L
        var sampleRead = 0L
        var sampleTime = 0L
        var dragging = false
        var shortStart = false
        var age = 0L

        fun reset() {
            limit = 0
            ahead = 0
            start = 0L
            previous = -1L
            end = -1L
            readBytes = 0L
            sampleRead = 0L
            sampleTime = 0L
            dragging = false
            shortStart = false
            age = 0L
        }

        fun continues(offset: Long, length: Int): Boolean {
            if (end < 0) return false
            if (offset == end) return true
            if (offset > end && offset - end < SLICE) return true
            // Android's TinyCacheSource reads 2 KiB for small headers before a larger body read starts inside it.
            return end - previous <= TINY_CACHE && offset in previous until end && offset + length > end
        }
    }

    private val tracks = Array(MAX_TRACKS) { Track() }
    private var active = tracks[0]
    private var lastMatched = tracks[0]
    private var uses = 0L
    private var lastJump = -1L
    var restart = false
        private set
    var generation = 0L
        private set

    fun reset() {
        restart = false
        tracks.forEach(Track::reset)
        active = tracks[0]
        lastMatched = tracks[0]
        uses = 0L
        lastJump = -1L
        generation++
    }

    fun promoteLast() {
        active = lastMatched
    }

    fun next(offset: Long, length: Int, nowMillis: Long, window: StreamWindow, promote: Boolean = true): Int {
        restart = false
        var match: Track? = null
        for (track in tracks) {
            if (track.continues(offset, length) && (match == null || track.age > match.age)) match = track
        }
        val track = if (match != null) {
            val elapsed = nowMillis - match.sampleTime
            if (elapsed >= 500) {
                val units = (match.readBytes - match.sampleRead) * 750 / elapsed / SMALL_FRAME
                match.limit = units.coerceIn(1L, (maximum / SMALL_FRAME).toLong()).toInt() * SMALL_FRAME
                match.sampleRead = match.readBytes
                match.sampleTime = nowMillis
            }
            val consumed = match.readBytes
            if (match.shortStart && consumed < 4 * STREAM_BLOCK && window.frame >= PLAYER_CHUNK &&
                window.budget == 2 * window.frame && (consumed >= SMALL_FRAME || length >= consumed)) {
                match.ahead = 3 * SMALL_FRAME
            } else if (consumed >= (if (match.dragging) SMALL_FRAME else SLICE)) {
                if (consumed < SMALL_FRAME) match.ahead = SMALL_FRAME
                else if (match.ahead < STREAM_BLOCK)
                    match.ahead = if (length >= SMALL_FRAME) 2 * STREAM_BLOCK else STREAM_BLOCK
                else if (offset / STREAM_BLOCK != match.previous / STREAM_BLOCK) match.ahead *= 2
            }
            match.ahead = minOf(match.ahead, match.limit)
            if (match.dragging && consumed <= MAX_PIPELINE * STREAM_BLOCK)
                match.ahead = minOf(match.ahead, 3 * STREAM_BLOCK)
            val advance = (offset + length - match.end).coerceAtLeast(0L)
            match.readBytes += minOf(length.toLong(), advance)
            match.previous = offset
            match.end = maxOf(match.end, offset + length)
            match.age = ++uses
            if (promote) active = match
            match
        } else {
            val prev = active
            val far = prev.end >= 0 && kotlin.math.abs(offset - prev.end) >= STREAM_BLOCK
            val fullChunk = length == PLAYER_CHUNK || length == SMALL_FRAME
            restart = far && window.canOverlap && fullChunk && prev.end - prev.previous == length.toLong() &&
                prev.readBytes >= 2 * STREAM_BLOCK && nowMillis - prev.sampleTime < SEEK_INTERVAL_MS
            val dragging = far && lastJump >= 0 && nowMillis - lastJump < SEEK_INTERVAL_MS
            val shortStart = dragging && length > SMALL_FRAME / 2 && length < SMALL_FRAME &&
                prev.readBytes < 4L * STREAM_BLOCK
            if (far) lastJump = nowMillis
            generation++
            val slot = tracks.firstOrNull { it.end < 0 } ?: tracks.minBy { it.age }
            slot.start = offset
            slot.previous = offset
            slot.end = offset + length
            slot.readBytes = length.toLong()
            slot.sampleRead = 0L
            slot.sampleTime = nowMillis
            slot.ahead = 0
            slot.limit = minOf(maximum, 4 * STREAM_BLOCK)
            slot.dragging = dragging
            slot.shortStart = shortStart
            slot.age = ++uses
            active = slot
            slot
        }
        lastMatched = track
        if (window.canOverlap && window.budget <= 3 * STREAM_BLOCK &&
            lastJump >= 0 && nowMillis - lastJump < SEEK_INTERVAL_MS)
            return minOf(track.ahead, 2 * STREAM_BLOCK)
        return track.ahead
    }
}

internal class StreamWindow {
    private var baseNanos = Long.MAX_VALUE
    private var bytesPerSecond = 0L
    private var coalescingFloor = SMALL_FRAME
    private var observations = 0
    private var stallNanos = 0L
    private var payloadNanos = 0L
    private var deliveryNanos = 0L

    private fun observeGaps(bytes: Int, body: Long, interval: Long) {
        if (interval <= 0L) {
            coalescingFloor = SMALL_FRAME
        } else if (bytes == frame && body > 0L && frame < STREAM_BLOCK) {
            val record = body * TLS_RECORD / (bytes - TLS_RECORD)
            stallNanos += (interval - body - record).coerceIn(0, body / 2)
            payloadNanos += body
            deliveryNanos += interval
            if (++observations < 8) return
            if (stallNanos > payloadNanos / 16 && deliveryNanos <= 8 * 40_000_000L) coalescingFloor = 2 * frame
        } else return
        observations = 0
        stallNanos = 0L
        payloadNanos = 0L
        deliveryNanos = 0L
    }

    var frame = STREAM_BLOCK
        private set
    var budget = 2 * STREAM_BLOCK
        private set

    var canOverlap = false
        private set

    fun received(bytes: Int, unqueued: Boolean, headerNanos: Long, bodyNanos: Long, intervalNanos: Long = 0L) {
        if (unqueued) baseNanos = minOf(baseNanos, headerNanos.coerceAtLeast(1))
        observeGaps(bytes, bodyNanos, if (unqueued) 0L else intervalNanos)
        if (bytes < 32 * 1024 || bodyNanos <= 0) return
        val elapsed = if (!unqueued && intervalNanos in bodyNanos..2 * bodyNanos) intervalNanos else bodyNanos
        val rate = (bytes * 1_000_000_000L / elapsed).coerceIn(1L, 1_000_000_000L)
        bytesPerSecond = if (bytesPerSecond == 0L || rate < bytesPerSecond) rate
            else (3 * bytesPerSecond + minOf(rate, 2 * bytesPerSecond)) / 4
        val bdp = if (baseNanos == Long.MAX_VALUE) 0L
            else bytesPerSecond * minOf(baseNanos, 1_000_000_000L) / 1_000_000_000L
        canOverlap = bdp >= PLAYER_CHUNK && bytesPerSecond >= 8L * 1024 * 1024
        if (bytesPerSecond < 10 * coalescingFloor) coalescingFloor = SMALL_FRAME
        val target = maxOf(bytesPerSecond / 125, (bdp + 5) / 6, coalescingFloor.toLong())
        frame = when {
            target <= SMALL_FRAME -> SMALL_FRAME
            target <= 2 * SMALL_FRAME -> 2 * SMALL_FRAME
            else -> STREAM_BLOCK
        }
        val depth = (1 + (bdp + frame - 1) / frame).coerceIn(2L, MAX_PIPELINE.toLong())
        budget = depth.toInt() * frame
    }
}

internal class StreamBuffer(val item: FolderItem, capacity: Int = 80,
                            private val trace: Boolean = false,
                            val startup: DiagnosticTask? = null,
                            private val nanoTime: LongSupplier = LongSupplier(System::nanoTime)) : Closeable {
    private val lock = ReentrantLock()
    private val dataReady = lock.newCondition()
    private val workReady = lock.newCondition()
    private class Page {
        val bytes = ByteArray(PAGE)
        var present = 0
    }
    private val pageLimit = capacity * PAGES_PER_BLOCK
    private val cache = LinkedHashMap<Int, Page>(pageLimit, 0.75f, true)
    private fun ready(index: Int) = cache[index / PER_PAGE]?.takeIf {
        it.present and (1 shl (index % PER_PAGE)) != 0
    }
    private val last = ((item.size - 1) / SLICE).toInt()
    private val edgePages = minOf(16, pageLimit / 8)
    private val jumps = IntArray(6) { -PAGES_PER_BLOCK }
    private val prefetch = StreamReadAhead(capacity)
    private var primeBytes = 0
    private var started = false
    private val starting get() = !started && primeBytes > 0 && prefetch.generation <= jumps.size
    private var window = StreamWindow()
    private var completedRanges = 0
    private var completedBytes = 0L

    private class Demand {
        var first = -1
        var end = -1
        fun covers(page: Int) = first >= 0 && page in first / PER_PAGE..end / PER_PAGE
    }
    private val waiting = ArrayList<Demand>(8)
    private var current = Demand()
    private var through = -1
    private var next = 0
    private var discardBefore = 0L
    private var socket: Socket? = null
    private var pendingSince: Long? = null
    private val watchdog = Channel<Unit>(Channel.CONFLATED)
    private val demand = MutableStateFlow(false)
    private var closed = false
    @Volatile var connectedOnce = false
        private set

    init {
        require(item.size in 1..(64L shl 30) && capacity >= 8)
    }

    fun prime(bytes: Int = STREAM_BLOCK) = lock.withLock {
        primeBytes = bytes.coerceIn(SLICE, STREAM_BLOCK)
        current.first = 0
        current.end = minOf(last, (primeBytes - 1) / SLICE)
        through = current.end
        demand.value = true
    }

    fun markStarted() = lock.withLock { started = true }

    fun transferStats(): Pair<Int, Long> = lock.withLock { completedRanges to completedBytes }

    suspend fun awaitDemand() { demand.first { it } }

    fun stopPrefetch() = lock.withLock { resetWindow() }

    private fun resetWindow() {
        started = true
        current = Demand()
        through = -1
        next = 0
        prefetch.reset()
        discardBefore = prefetch.generation
    }

    private fun needed(page: Int) = current.covers(page) || waiting.any { it.covers(page) }

    fun trimCache() = lock.withLock {
        cache.keys.removeAll { !needed(it) }
        resetWindow()
    }

    private fun awaitData(nanos: Long): Long {
        if (!trace) return dataReady.awaitNanos(nanos)
        return traceStream("FlitKin.wait") { dataReady.awaitNanos(nanos) }
    }

    fun read(offset: Long, size: Int, data: ByteArray, dstOffset: Int = 0): Int {
        require(offset >= 0 && dstOffset >= 0 && size >= 0 && size <= data.size - dstOffset)
        if (size == 0 || offset >= item.size) return 0
        val length = minOf(size.toLong(), item.size - offset).toInt()
        var copied = 0
        lock.withLock {
            var remaining = TimeUnit.SECONDS.toNanos(20)
            val now = TimeUnit.NANOSECONDS.toMillis(nanoTime.asLong)
            val first = (offset / SLICE).toInt()
            val end = ((offset + length - 1) / SLICE).toInt()
            var allCached = socket?.isClosed == false
            if (allCached) {
                for (i in first..end) {
                    if (ready(i) == null) {
                        allCached = false
                        break
                    }
                }
            }
            val generation = prefetch.generation
            val normalAhead = prefetch.next(offset, length, now, window, promote = !allCached)
            val jumped = prefetch.generation != generation
            val startupJump = jumped && starting
            val ahead = if (startupJump) minOf(window.frame, primeBytes) else normalAhead
            if (jumped) {
                val page = (offset / PAGE).toInt()
                val previous = jumps.indexOf(page)
                if (previous != 0) {
                    jumps.copyInto(jumps, 1, 0, if (previous < 0) jumps.lastIndex else previous)
                    jumps[0] = page
                }
            }
            if (allCached) {
                val needsPrefetch = if (ahead == 0) false else {
                    val quantum = if (ahead < STREAM_BLOCK) SMALL_FRAME / SLICE else PER_BLOCK
                    val limit = if (startupJump) maxOf(end, minOf(last, first + (ahead - 1) / SLICE))
                    else maxOf(end, minOf(last, (first / quantum + 1) * quantum - 1 + ahead / SLICE))
                    (end + 1..limit).any { ready(it) == null }
                }
                if (!needsPrefetch) {
                    // Cache hits with no new prefetch demand must not clobber another track's frontier.
                    while (copied < length) {
                        val position = offset + copied
                        val index = (position / SLICE).toInt()
                        val page = checkNotNull(ready(index))
                        val start = (position % PAGE).toInt()
                        val contiguous = (page.present ushr (index % PER_PAGE)).inv().countTrailingZeroBits()
                        val n = minOf(length - copied, contiguous * SLICE - start % SLICE)
                        page.bytes.copyInto(data, dstOffset + copied, start, start + n)
                        copied += n
                    }
                    return copied
                }
                prefetch.promoteLast()
            }
            if (current in waiting) current = Demand()
            val read = current
            val restart = prefetch.restart && ready(first) == null
            while (copied < length) {
                val position = offset + copied
                val index = (position / SLICE).toInt()
                var page = if (socket?.isClosed == false) ready(index) else null
                read.end = minOf(end, index + 2 * PER_BLOCK - 1)
                if (read === current) {
                    val quantum = if (ahead < STREAM_BLOCK) SMALL_FRAME / SLICE else PER_BLOCK
                    val limit = when {
                        restart -> minOf(last, ((end + length / SLICE) / PER_BLOCK + 1) * PER_BLOCK - 1)
                        // Count the foreground in the startup frame so the first probe reuses the prime.
                        startupJump -> maxOf(read.end, minOf(last, first + (ahead - 1) / SLICE))
                        ahead == 0 -> read.end
                        else -> maxOf(read.end, minOf(last, (index / quantum + 1) * quantum - 1 + ahead / SLICE))
                    }
                    next = if (page == null || ahead == 0 || index < read.first || index > through || limit < through)
                        index else maxOf(next, index)
                    through = limit
                    if (next <= through && ahead > 0) workReady.signal()
                }
                read.first = index
                if (page == null) {
                    waiting.add(read)
                    try {
                        workReady.signal()
                        while (!closed && page == null) {
                            if (remaining <= 0) throw FolderError(msg(R.string.stream_read_timeout))
                            if (socket == null) demand.value = true
                            remaining = awaitData(remaining)
                            // Reauthorize the handle and version after reconnect, even on a cache hit.
                            if (socket?.isClosed == false) page = ready(index)
                        }
                    } finally { waiting.remove(read) }
                }
                if (closed || page == null) throw IOException(tr(R.string.stream_ended))
                val start = (position % PAGE).toInt()
                val contiguous = (page.present ushr (index % PER_PAGE)).inv().countTrailingZeroBits()
                val n = minOf(length - copied, contiguous * SLICE - start % SLICE)
                page.bytes.copyInto(data, dstOffset + copied, start, start + n)
                copied += n
            }
        }
        return copied
    }

    private class Range(val first: Int, val count: Int, val bytes: Int,
                        val generation: Long, val sent: Long, val unqueued: Boolean) {
        val firstPage = first / PER_PAGE
        val lastPage = (first + count - 1) / PER_PAGE
        val mask = ((1 shl count) - 1) shl (first % PER_PAGE)
    }

    private fun enqueue(pending: ArrayDeque<Range>, out: ByteBuffer) {
        fun missing(index: Int) = ready(index) == null && pending.none { index in it.first until it.first + it.count }

        fun queue(index: Int, until: Int): Int {
            val boundary = minOf(until, (index / PER_BLOCK + 1) * PER_BLOCK)
            var end = index + 1
            while (end < boundary && missing(end)) end++
            val offset = index.toLong() * SLICE
            val length = minOf(item.size - offset, ((end - index) * SLICE).toLong()).toInt()
            val sent = nanoTime.asLong
            if (pending.isEmpty()) {
                pendingSince = sent
                watchdog.trySend(Unit)
            }
            pending.addLast(Range(index, end - index, length, prefetch.generation, sent, pending.isEmpty()))
            out.putLong(offset).putInt(length)
            return end
        }

        for (read in waiting) {
            if (read === current) continue
            var index = read.first
            while (index <= read.end && pending.size < MAX_PIPELINE)
                index = if (missing(index)) queue(index, read.end + 1) else index + 1
        }
        val foreground = current.end
        var outstanding = pending.sumOf { it.bytes }
        val draining = pending.any { it.generation != prefetch.generation }
        while (next <= through && pending.size < MAX_PIPELINE) {
            val index = next
            if (!missing(index)) { next++; continue }
            val frame = window.frame / SLICE
            val frameEnd = (index / frame + 1) * frame
            val cost = if (prefetch.restart) (frameEnd - index) * SLICE else window.frame
            val speculate = (!draining || prefetch.restart || starting) && outstanding + cost <= window.budget
            if (index > foreground && !speculate) break
            val separate = prefetch.restart && index <= foreground
            val until = if (speculate && !separate) maxOf(foreground + 1, frameEnd) else foreground + 1
            next = queue(index, minOf(through + 1, until))
            outstanding += pending.last().bytes
        }
    }

    private fun allocate(range: Range): Page {
        if (cache.size < pageLimit) return Page()
        var victim = -1
        var best = Int.MAX_VALUE
        candidates@ for (page in cache.keys) {
            if (page in range.firstPage..range.lastPage) continue
            var foreground = current.covers(page)
            for (i in waiting.indices) {
                val read = waiting[i]
                if (read.first / PER_PAGE == page) continue@candidates
                if (read.covers(page)) foreground = true
            }
            val priority = when {
                foreground -> 4
                through >= 0 && page in current.first / PER_PAGE..through / PER_PAGE -> 3
                page == 0 || page == last / PER_PAGE -> 2
                page < edgePages || page > last / PER_PAGE - 2 * edgePages ||
                    jumps.any { page - it in 0 until PAGES_PER_BLOCK } -> 1
                else -> 0
            }
            if (priority < best) {
                victim = page
                best = priority
                if (best == 0) break
            }
        }
        return checkNotNull(cache.remove(victim)).apply { present = 0 }
    }

    fun exchange(connection: Socket, input: DataInputStream, output: DataOutputStream,
                 primeBytes: Int? = null, progress: () -> Unit) {
        if (input.readLong() != item.size || input.readLong() != item.modified) {
            lock.withLock { cache.clear() }
            throw FolderError(msg(R.string.stream_changed))
        }
        connection.soTimeout = 360_000
        val pending = ArrayDeque<Range>()
        val requests = ByteBuffer.allocate(REQUEST_BYTES * MAX_PIPELINE)
        fun writeRequests() = traceStream("FlitKin.range.write", trace) {
            output.write(requests.array(), 0, requests.position())
            output.flush()
        }
        var firstRange = !connectedOnce
        var lastReceived = 0L
        lock.withLock {
            check(!closed && socket == null)
            window = StreamWindow()
            socket = connection
            demand.value = false
            if (firstRange) {
                startup?.checkpoint(LanStage.STREAM_HEADER)
                if (primeBytes != null && this.primeBytes > 0) {
                    val sized = primeBytes.coerceIn(SLICE, STREAM_BLOCK)
                    this.primeBytes = sized
                    if (starting && current.first >= 0) {
                        val startupEnd = minOf(last, current.first + (sized - 1) / SLICE)
                        if (prefetch.generation == 0L && waiting.isEmpty() && current.first == 0) {
                            current.end = startupEnd
                            through = startupEnd
                        } else if (current.end >= 0) {
                            through = maxOf(current.end, startupEnd)
                        }
                    }
                }
            }
            connectedOnce = true
            next = current.first.coerceAtLeast(0)
            enqueue(pending, requests)
            dataReady.signalAll()
        }
        var writer: Thread? = null
        try {
            if (requests.position() > 0) writeRequests()
            writer = thread(name = "flitkin-stream-ranges") {
                try {
                    while (true) {
                        requests.clear()
                        lock.withLock {
                            while (socket === connection) {
                                enqueue(pending, requests)
                                if (requests.position() > 0) break
                                workReady.await()
                            }
                            if (socket !== connection) return@thread
                        }
                        writeRequests()
                    }
                } catch (_: Exception) {
                    connection.closeQuietly()
                }
            }

            // A short frame invalidates every page in it.
            val pages = arrayOfNulls<Page>(PAGES_PER_BLOCK)
            while (true) {
                val count = traceStream("FlitKin.range.header", trace) { input.readInt() }
                val header = nanoTime.asLong
                val range: Range
                lock.withLock {
                    if (closed) return
                    range = pending.firstOrNull() ?: throw FolderError(msg(R.string.unexpected_stream_data))
                    if (count != range.bytes) throw FolderError(msg(R.string.stream_length_mismatch))
                    for (id in range.firstPage..range.lastPage) {
                        if (range.generation >= discardBefore || needed(id))
                            pages[id - range.firstPage] = cache.getOrPut(id) { allocate(range) }
                    }
                }
                traceStream("FlitKin.range.body", trace) {
                    var start = (range.first % PER_PAGE) * SLICE
                    var remaining = count
                    for (i in 0..range.lastPage - range.firstPage) {
                        val n = minOf(remaining, PAGE - start)
                        val page = pages[i]
                        if (page != null) input.readFully(page.bytes, start, n)
                        else {
                            var left = n
                            while (left > 0) {
                                val skipped = input.skipBytes(left)
                                if (skipped == 0) input.readByte()
                                left -= maxOf(1, skipped)
                            }
                        }
                        remaining -= n
                        start = 0
                    }
                }
                val received = nanoTime.asLong
                lock.withLock {
                    if (closed) return
                    if (firstRange) {
                        firstRange = false
                        startup?.checkpoint(LanStage.FIRST_RANGE)
                    }
                    pending.removeFirst()
                    completedRanges++
                    completedBytes += count
                    pendingSince = if (pending.isEmpty()) null else received
                    if (range.generation == prefetch.generation) {
                        window.received(count, range.unqueued, header - range.sent, received - header,
                            if (lastReceived == 0L) 0L else received - lastReceived)
                        lastReceived = received
                    } else {
                        // A primed initial block still gives a valid RTT and rate sample after the first decoder read.
                        if (range.generation == 0L && range.first == 0) {
                            window.received(count, range.unqueued, header - range.sent, received - header, 0L)
                        }
                        lastReceived = 0L
                    }
                    for (id in range.firstPage..range.lastPage) {
                        val i = id - range.firstPage
                        val page = pages[i]
                        if (page == null) {
                            // A reader may have skipped this pending range while its body drained.
                            if (current.covers(id)) next = minOf(next, current.first)
                            continue
                        }
                        pages[i] = null
                        if (range.generation >= discardBefore || needed(id)) {
                            val mask = (range.mask ushr (i * PER_PAGE)) and ((1 shl PER_PAGE) - 1)
                            page.present = page.present or mask
                            cache[id] = page
                        } else if (page.present == 0) cache.remove(id)
                    }
                    if (waiting.any { it.first in range.first until range.first + range.count }) dataReady.signalAll()
                    if (next <= through || waiting.isNotEmpty()) workReady.signal()
                }
                progress()
            }
        } finally {
            lock.withLock {
                socket = null
                pendingSince = null
                if (item.modified <= 0) cache.clear()
                else cache.values.removeAll { it.present == 0 }
                resetWindow()
                dataReady.signalAll()
                workReady.signalAll()
            }
            connection.closeQuietly()
            writer?.join()
        }
    }

    suspend fun watchStalls() {
        val timeout = TimeUnit.SECONDS.toNanos(6)
        for (ignored in watchdog) {
            while (true) {
                var stalled: Socket? = null
                val wait = lock.withLock {
                    val start = pendingSince ?: return@withLock 0L
                    (timeout - (nanoTime.asLong - start)).also { if (it <= 0) stalled = socket }
                }
                if (wait <= 0) {
                    stalled?.closeQuietly()
                    break
                }
                delay(TimeUnit.NANOSECONDS.toMillis(wait) + 1)
            }
        }
    }

    fun detach(): Closeable? = lock.withLock {
        closed = true
        cache.clear()
        pendingSince = null
        watchdog.close()
        dataReady.signalAll()
        workReady.signalAll()
        socket.also { socket = null }
    }

    override fun close() { detach()?.closeQuietly() }
}
