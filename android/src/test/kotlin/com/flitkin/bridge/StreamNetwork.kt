package com.flitkin.bridge

import java.io.*
import java.net.Socket
import java.nio.ByteBuffer
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.locks.LockSupport
import kotlin.concurrent.thread

internal class StreamNetwork(
    private val rttMs: Int,
    private val mbps: Int,
    private val sendBuffer: Int = 64 * 1024,
    private val profile: (index: Int, offset: Long) -> Conditions = { _, _ -> Conditions() }
) {
    data class Conditions(
        val rate: Int? = null, val jitterMs: Int = 0, val storageMs: Int = 0,
        val blockedMs: Int = 0, val outageMs: Int = 0, val disconnectAt: Int? = null
    )

    class Frame(val offset: Long, val size: Int, val sent: Long, val received: Long, val readDone: Long,
                val writeDone: Long, val start: Long, val end: Long, val disconnectAt: Int?) {
        fun arrival(byte: Int) = start + (end - start) * (5 + byte) / (size + 4)
        fun remaining(now: Long): Int = when {
            now <= start -> size
            now >= end -> 0
            else -> minOf(size.toLong(), (end - now) * (size + 4) / (end - start)).toInt()
        }
        fun contains(position: Long) = position >= offset && position - offset < size
    }

    private var sequence = 0
    private var up = Long.MIN_VALUE
    private var server = Long.MIN_VALUE
    private var down = Long.MIN_VALUE
    private val oneWay = rttMs * 500_000L
    private fun duration(bytes: Int, rate: Int) = (8_000L * bytes + rate - 1) / rate

    fun schedule(sent: Long, offset: Long, size: Int): Frame {
        val conditions = profile(sequence++, offset)
        val rate = conditions.rate ?: mbps
        up = maxOf(sent, up) + duration(12, mbps)
        val received = up + oneWay
        val readDone = maxOf(server, received) + conditions.storageMs * 1_000_000L
        val ready = readDone + conditions.blockedMs * 1_000_000L
        val start = maxOf(ready, down) + (conditions.outageMs + conditions.jitterMs) * 1_000_000L
        down = start + duration(size + 4, rate)
        server = maxOf(ready, down - duration(sendBuffer, rate))
        return Frame(offset, size, sent, received, readDone, server, start + oneWay, down + oneWay, conditions.disconnectAt)
    }
}

internal class StreamLink(private val stream: StreamBuffer, private val network: StreamNetwork,
                          private val virtualTime: AtomicLong? = null,
                          private val beforeBody: (Long) -> Unit = {},
                          private val beforeReply: (Long) -> Unit = {}) : Closeable {
    private val queue = ArrayBlockingQueue<StreamNetwork.Frame>(16)
    private val item = stream.item
    private val history = mutableListOf<StreamNetwork.Frame>()
    private val buffers = mutableMapOf<Int, Int>()
    val frames get() = synchronized(history) { history.toList() }
    val arrays get() = synchronized(buffers) { buffers.size }
    val allocatedBytes get() = synchronized(buffers) { buffers.values.sum() }
    var peakBytes = 0
        private set
    var peakRanges = 0
        private set
    private val socket: Socket = object : Socket() {
        override fun close() {
            if (isClosed) return
            super.close()
            if (Thread.currentThread() !== receiver) receiver.interrupt()
        }
    }
    private val requests = object : OutputStream() {
        override fun write(b: Int) = error("Expected a binary request")
        override fun write(bytes: ByteArray, off: Int, len: Int) {
            val requests = ByteBuffer.wrap(bytes, off, len)
            val now = virtualTime?.get() ?: System.nanoTime()
            synchronized(history) {
                var count = 0
                var pending = 0
                for (i in history.indices.reversed()) {
                    val old = history[i]
                    if (old.end <= now) break
                    pending += old.size
                    count++
                }
                while (requests.hasRemaining()) {
                    val offset = requests.long
                    val size = requests.int
                    check(size in 1..STREAM_BLOCK && offset in 0..item.size - size)
                    val frame = network.schedule(now, offset, size)
                    peakBytes = maxOf(peakBytes, pending + size)
                    peakRanges = maxOf(peakRanges, ++count)
                    pending += size
                    history.add(frame)
                    check(queue.offer(frame))
                }
            }
        }
    }
    private val responses = object : InputStream() {
        private val header = ByteBuffer.allocate(16).putLong(item.size).putLong(item.modified).apply { flip() }
        private val payload = ByteArray(16 * 1024 + 251) { (it % 251).toByte() }
        private var current: StreamNetwork.Frame? = null
        private var position = 0
        private fun until(at: Long) {
            virtualTime?.let {
                if (socket.isClosed) throw EOFException()
                it.set(maxOf(it.get(), at))
                return
            }
            while (true) {
                if (socket.isClosed) throw EOFException()
                val wait = at - System.nanoTime()
                if (wait <= 0) return
                LockSupport.parkNanos(wait)
            }
        }

        override fun read(): Int {
            if (header.hasRemaining()) return header.get().toInt() and 255
            val frame = current ?: queue.take().also {
                current = it
                position = -4
                beforeReply(it.offset)
                until(it.arrival(-1))
            }
            check(position < 0)
            return (frame.size ushr (-8 * ++position)) and 255
        }

        override fun read(b: ByteArray, off: Int, len: Int): Int {
            if (header.hasRemaining()) {
                val count = minOf(len, header.remaining())
                header.get(b, off, count)
                return count
            }
            if (current == null || position < 0) {
                val count = minOf(len, if (current == null) 4 else -position)
                repeat(count) { b[off + it] = read().toByte() }
                return count
            }
            return consume(b, off, len)
        }

        override fun skip(n: Long): Long {
            if (n <= 0 || current == null || position < 0) return 0
            return consume(null, 0, minOf(n, STREAM_BLOCK.toLong()).toInt()).toLong()
        }

        private fun consume(b: ByteArray?, off: Int, len: Int): Int {
            val frame = checkNotNull(current)
            if (position == 0) beforeBody(frame.offset)
            val limit = frame.disconnectAt ?: frame.size
            if (position >= limit) throw EOFException("simulated connection loss")
            val count = minOf(len, limit - position, 16 * 1024)
            until(frame.arrival(position + count - 1))
            if (b != null) {
                synchronized(buffers) { buffers[System.identityHashCode(b)] = b.size }
                val base = ((frame.offset + position) % 251).toInt()
                payload.copyInto(b, off, base, base + count)
            }
            position += count
            if (position == frame.size) current = null
            return count
        }
    }

    private val task = FutureTask {
        try {
            stream.exchange(socket, DataInputStream(responses), DataOutputStream(requests)) {}
        } catch (e: InterruptedException) {
            check(socket.isClosed)
        } catch (e: EOFException) {
            check(socket.isClosed)
            throw e
        }
    }
    private val receiver: Thread = thread(start = false, name = "test-stream-reader") { task.run() }
    init { receiver.start() }

    fun awaitExit() {
        try {
            task.get(3, TimeUnit.SECONDS)
        } catch (e: java.util.concurrent.ExecutionException) {
            if (e.cause !is EOFException) throw e
        }
        receiver.join(3000)
        check(!receiver.isAlive)
    }

    override fun close() {
        socket.close()
        awaitExit()
    }
}
