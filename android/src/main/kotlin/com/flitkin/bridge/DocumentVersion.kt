package com.flitkin.bridge

import java.io.IOException
import java.io.InputStream
import java.security.MessageDigest
import kotlinx.coroutines.CancellationException

internal class SourceChanged(cause: Exception? = null) : IOException(null, cause)

// Provider failures invalidate the selection, unlike a network failure on one peer.
internal inline fun <T> readSource(read: () -> T): T = try {
    read()
} catch (e: CancellationException) {
    throw e
} catch (e: Exception) {
    throw SourceChanged(e)
}

internal class DocumentVersion(val file: FileMetadata, input: InputStream, checkRunning: () -> Unit) {
    private val hashes = withPayload { scratch ->
        val sha = MessageDigest.getInstance("SHA-256")
        Array(((file.size + CHECKPOINT - 1) / CHECKPOINT).toInt()) { index ->
            readBlock(input, index, sha, scratch, checkRunning, retain = false)
            sha.digest()
        }
    }

    init {
        if (readSource { input.read() } != -1) throw SourceChanged()
        checkRunning()
    }

    private fun readBlock(input: InputStream, index: Int, sha: MessageDigest, buffer: ByteArray,
                          checkRunning: () -> Unit, retain: Boolean): Int {
        val count = minOf(file.size - index.toLong() * CHECKPOINT, CHECKPOINT.toLong()).toInt()
        var done = 0
        while (done < count) {
            checkRunning()
            val offset = if (retain) done else 0
            val length = minOf(DISK_BLOCK, count - done)
            val n = readSource { input.read(buffer, offset, length) }
            if (n !in 1..length) throw SourceChanged()
            sha.update(buffer, offset, n)
            done += n
        }
        return count
    }

    // Release only bytes from the same buffer that passed verification.
    fun verified(input: InputStream, checkRunning: () -> Unit) = object : InputStream() {
        private val sha = MessageDigest.getInstance("SHA-256")
        private val buffer = ByteArray(minOf(file.size, CHECKPOINT.toLong()).toInt())
        private var block = 0
        private var offset = 0
        private var limit = 0

        private fun ready(): Boolean {
            if (offset < limit) return true
            if (block == hashes.size) {
                if (readSource { input.read() } != -1) throw SourceChanged()
                return false
            }
            val count = readBlock(input, block, sha, buffer, checkRunning, retain = true)
            if (!MessageDigest.isEqual(hashes[block], sha.digest())) throw SourceChanged()
            block++
            offset = 0
            limit = count
            return true
        }

        override fun read() = if (ready()) buffer[offset++].toInt() and 255 else -1

        override fun read(bytes: ByteArray, start: Int, length: Int): Int {
            if (start < 0 || length < 0 || length > bytes.size - start) throw IndexOutOfBoundsException()
            if (length == 0) return 0
            if (!ready()) return -1
            val n = minOf(length, limit - offset)
            buffer.copyInto(bytes, start, offset, offset + n)
            offset += n
            return n
        }

        override fun close() = input.close()
    }
}
