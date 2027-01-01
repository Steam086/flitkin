package com.flitkin.bridge

import java.io.*
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.ArrayBlockingQueue

internal const val DISK_BLOCK = 128 * 1024
private val buffers = ArrayBlockingQueue<ByteArray>(6)
internal inline fun <T> withPayload(block: (ByteArray) -> T): T {
    val buf = takePayload()
    try { return block(buf) } finally { recyclePayload(buf) }
}
internal fun takePayload(): ByteArray = buffers.poll() ?: ByteArray(DISK_BLOCK)
internal fun recyclePayload(buf: ByteArray) { buffers.offer(buf) }

internal fun DataOutputStream.token(value: UUID) {
    writeLong(value.mostSignificantBits)
    writeLong(value.leastSignificantBits)
}

internal fun DataInputStream.token() = UUID(readLong(), readLong())

internal data class Proof(val token: UUID, val digest: ByteArray) {
    fun query(input: DataInputStream, output: DataOutputStream): String {
        val frame = ByteArrayOutputStream()
        DataOutputStream(frame).apply { writeByte(OFFER_RECEIPT); writeShort(0); token(token); write(digest) }
        frame.writeTo(output)
        output.flush()
        if (input.read() != 1 || !MessageDigest.isEqual(ByteArray(32).also(input::readFully), digest))
            throw MissingReceipt()
        val len = input.readUnsignedShort()
        if (len !in 1..255) throw MissingReceipt()
        return validFileName(ByteArray(len).also(input::readFully), 255)
    }
}

internal object SavedReceipts {
    private data class Saved(val proof: Proof, val name: String, val at: Long)
    private val rows = mutableMapOf<String, ArrayDeque<Saved>>()

    @Synchronized fun remember(pin: String, proof: Proof, name: String) {
        val list = rows.getOrPut(pin) { ArrayDeque() }
        if (list.size >= 16) list.removeFirst()
        list.addLast(Saved(proof, name, System.nanoTime()))
    }

    @Synchronized fun clear(pin: String) { rows.remove(pin) }

    fun answer(pin: String, input: DataInputStream, output: DataOutputStream) {
        val token = input.token()
        val digest = ByteArray(32).also(input::readFully)
        val saved = synchronized(this) {
            rows[pin]?.lastOrNull {
                it.proof.token == token && System.nanoTime() - it.at < 120_000_000_000L &&
                    MessageDigest.isEqual(digest, it.proof.digest)
            }
        }
        if (saved != null) sendReceipt(output, digest, saved.name)
        else { output.writeByte(0); output.flush() }
    }
}

private class PayloadBlock(val data: ByteArray, var count: Int = 0, var failure: Throwable? = null)

internal fun readBlocks(source: InputStream, remaining: Long, attempt: SendAttempt?,
                        consume: (ByteArray, Int) -> Unit) {
    if (remaining < RESUME_MIN) {
        withPayload { buffer ->
            var left = remaining
            while (left > 0) {
                attempt?.checkRunning()
                val n = source.read(buffer, 0, minOf(left, buffer.size.toLong()).toInt())
                if (n <= 0) throw EOFException()
                consume(buffer, n)
                left -= n
            }
        }
        return
    }

    val free = ArrayBlockingQueue<PayloadBlock>(2)
    val ready = ArrayBlockingQueue<PayloadBlock>(2)
    repeat(2) { free.add(PayloadBlock(takePayload())) }
    val reader = kotlin.concurrent.thread(name = "flitkin-read", isDaemon = true) {
        var left = remaining
        while (left > 0 && !Thread.currentThread().isInterrupted) {
            val block = try { free.take() } catch (_: InterruptedException) { return@thread }
            try {
                attempt?.checkRunning()
                block.count = source.read(block.data, 0, minOf(left, block.data.size.toLong()).toInt())
                if (block.count <= 0) throw EOFException()
                left -= block.count
            } catch (e: Throwable) {
                block.failure = e
                ready.add(block)
                return@thread
            }
            ready.add(block)
        }
    }
    try {
        var left = remaining
        while (left > 0) {
            val block = ready.take()
            block.failure?.let { throw it }
            consume(block.data, block.count)
            left -= block.count
            free.add(block)
        }
        reader.join()
        free.forEach { recyclePayload(it.data) }
    } finally {
        if (reader.isAlive) reader.interrupt()
    }
}

internal const val CHECKPOINT = 4 * 1024 * 1024
internal fun readPrefix(input: InputStream, buf: ByteArray, whole: MessageDigest, size: Long,
                        verify: Boolean, copy: OutputStream? = null, progress: (Long) -> Unit): ByteArray {
    require(size in 0..MAX_FILE_BYTES)
    val sums = ByteArrayOutputStream()
    val block = if (verify) MessageDigest.getInstance("SHA-256") else null
    var done = 0L
    while (done < size) {
        val left = minOf(size - done, CHECKPOINT - done % CHECKPOINT)
        val count = input.read(buf, 0, minOf(left, buf.size.toLong()).toInt())
        if (count <= 0) throw EOFException()
        whole.update(buf, 0, count)
        copy?.write(buf, 0, count)
        block?.update(buf, 0, count)
        done += count
        if (block != null && (done == size || done % CHECKPOINT == 0L)) sums.write(block.digest())
        progress(done)
    }
    return sums.toByteArray()
}
