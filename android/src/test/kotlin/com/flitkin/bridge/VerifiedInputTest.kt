package com.flitkin.bridge

import java.io.*
import java.net.Socket
import java.security.MessageDigest
import org.junit.Assert.*
import org.junit.Test

class VerifiedInputTest {
    private fun version(bytes: ByteArray) = DocumentVersion(FileMetadata("a", bytes.size.toLong()), bytes.inputStream()) {}

    @Test fun changeDuringReadReleasesOnlyTheAlreadyVerifiedPrefixAndNoDigest() {
        val bytes = ByteArray(CHECKPOINT + 23) { it.toByte() }
        val checked = version(bytes).verified(bytes.inputStream()) {}
        val output = ByteArrayOutputStream()
        val attempt = SendAttempt(Socket())
        assertThrows(SourceChanged::class.java) {
            sendDocument(DataInputStream(byteArrayOf(1).inputStream()), DataOutputStream(output), checked,
                "a", bytes.size.toLong(), attempt) { sent ->
                if (sent == CHECKPOINT.toLong()) bytes[CHECKPOINT]++
            }
        }
        assertEquals(14 + CHECKPOINT, output.size())
        assertFalse(attempt.digestStarted)
        assertNull(attempt.receipt)
    }

    @Test fun readAheadPropagatesTheMismatchBeforePublishingTheChangedBlock() {
        val bytes = ByteArray(RESUME_MIN.toInt() + 1)
        val saved = version(bytes)
        bytes[CHECKPOINT]++
        var received = 0
        assertThrows(SourceChanged::class.java) {
            saved.verified(bytes.inputStream()) {}.use { input ->
                readBlocks(input, bytes.size.toLong(), null) { _, n -> received += n }
            }
        }
        assertEquals(CHECKPOINT, received)
    }

    @Test fun shortReadsAndResumeVerifyTheSameBlocksWithoutReplayingThePrefix() {
        val bytes = ByteArray(CHECKPOINT + 31) { it.toByte() }
        val split = CHECKPOINT - 1
        val saved = version(bytes)
        val input = object : ByteArrayInputStream(bytes) {
            override fun read(b: ByteArray, off: Int, len: Int) = super.read(b, off, minOf(len, 6543))
        }
        saved.verified(input) {}.use { stream ->
            val digest = MessageDigest.getInstance("SHA-256")
            val proof = readPrefix(stream, ByteArray(8192), digest, split.toLong(), true) {}
            assertArrayEquals(MessageDigest.getInstance("SHA-256").digest(bytes.copyOf(split)), proof)
            assertArrayEquals(bytes.copyOfRange(split, bytes.size), stream.readBytes())
        }
        bytes[0]++
        assertThrows(SourceChanged::class.java) {
            readPrefix(saved.verified(bytes.inputStream()) {}, ByteArray(8192),
                MessageDigest.getInstance("SHA-256"), split.toLong(), true) {}
        }
    }

    @Test fun exactLengthIncludesEmptyAndRejectsTruncationAndGrowth() {
        for (size in listOf(0, 1, CHECKPOINT)) {
            val bytes = ByteArray(size) { 42 }
            val saved = version(bytes)
            assertArrayEquals(bytes, saved.verified(bytes.inputStream()) {}.readBytes())
            for (changed in listOf(size - 1, size + 1).filter { it >= 0 }) {
                val body = bytes.copyOf(changed)
                assertThrows(SourceChanged::class.java) { saved.verified(body.inputStream()) {}.readBytes() }
                assertThrows(SourceChanged::class.java) { DocumentVersion(saved.file, body.inputStream()) {} }
            }
        }
    }

    @Test fun cancellationCanInterruptPreparationAndVerificationInsideABlock() {
        val bytes = ByteArray(DISK_BLOCK + 1)
        var reads = 0
        assertThrows(InterruptedIOException::class.java) {
            DocumentVersion(FileMetadata("a", bytes.size.toLong()), bytes.inputStream()) {
                if (++reads > 1) throw InterruptedIOException()
            }
        }
        val saved = version(bytes)
        reads = 0
        assertThrows(InterruptedIOException::class.java) {
            saved.verified(bytes.inputStream()) { if (++reads > 1) throw InterruptedIOException() }.read()
        }
    }
}
