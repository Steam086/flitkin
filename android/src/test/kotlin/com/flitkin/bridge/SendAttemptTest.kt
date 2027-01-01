package com.flitkin.bridge

import java.io.*
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import org.junit.Assert.*
import org.junit.Test

class SendAttemptTest {
    @Test fun approvalAndDataTransferUseDifferentDeadlines() {
        Socket().use {
            val attempt = SendAttempt(it)
            attempt.lastProgress = 1000
            attempt.waitingForApproval = true
            assertFalse(attempt.stalled(75_999))
            assertTrue(attempt.stalled(76_000))
            attempt.waitingForApproval = false
            assertFalse(attempt.stalled(45_999))
            assertTrue(attempt.stalled(46_000))
        }
    }

    @Test fun stopDoesNotWaitForSocketCloseAndDoesNotCancelTheNextFile() {
        val closing = CountDownLatch(1)
        val release = CountDownLatch(1)
        val cancelled = CountDownLatch(1)
        val inputClosed = CountDownLatch(1)
        val transport = object : Socket() {
            override fun close() {
                closing.countDown()
                release.await(3, TimeUnit.SECONDS)
                super.close()
            }
        }
        val attempt = SendAttempt(transport) {
            if (transport.isClosed) cancelled.countDown()
        }
        attempt.attach(object : ByteArrayInputStream(byteArrayOf()) {
            override fun close() = inputClosed.countDown()
        })
        try {
            attempt.abort()
            assertTrue(closing.await(1, TimeUnit.SECONDS))
            assertFalse(transport.isClosed)
            assertEquals(1L, cancelled.count)
            assertThrows(InterruptedIOException::class.java) { attempt.beginDigest() }
            assertThrows(InterruptedIOException::class.java) { attempt.attach(byteArrayOf().inputStream()) }
            Socket().use { next ->
                SendAttempt(next).checkRunning()
                attempt.abort()
                assertFalse(next.isClosed)
            }
        } finally { release.countDown() }
        assertTrue(cancelled.await(1, TimeUnit.SECONDS))
        assertTrue(inputClosed.await(1, TimeUnit.SECONDS))
    }

    @Test fun cancellationWhileReadingCannotWriteAnotherBlockOrDigest() {
        val attempt = SendAttempt(Socket())
        val wire = ByteArrayOutputStream()
        val source = object : ByteArrayInputStream(ByteArray(300000)) {
            override fun read(b: ByteArray, off: Int, len: Int): Int {
                attempt.abort()
                return super.read(b, off, len)
            }
        }
        assertThrows(InterruptedIOException::class.java) {
            sendDocument(DataInputStream(byteArrayOf(1).inputStream()), DataOutputStream(wire),
                source, "x", 300000, attempt) {}
        }
        assertEquals(14, wire.size())
        assertFalse(attempt.digestStarted)
    }

    @Test fun cancellationAfterBodyStopsBeforeDigest() {
        val attempt = SendAttempt(Socket())
        val wire = ByteArrayOutputStream()
        val bytes = ByteArray(131072)
        val progress = mutableListOf<Long>()
        assertThrows(InterruptedIOException::class.java) {
            sendDocument(DataInputStream(byteArrayOf(1).inputStream()), DataOutputStream(wire),
                bytes.inputStream(), "x", bytes.size.toLong(), attempt) {
                progress.add(it)
                if (it == bytes.size.toLong()) attempt.abort()
            }
        }
        assertEquals(16384L, progress[1])
        assertEquals(14 + bytes.size, wire.size())
        assertFalse(attempt.digestStarted)
    }

    @Test fun onlyAnAlreadyVerifiedReceiptSurvivesCancellation() {
        for (confirmed in listOf(false, true)) {
            val attempt = SendAttempt(Socket())
            attempt.beginDigest()
            if (confirmed) attempt.confirmed("saved.bin")
            attempt.abort()
            assertTrue(attempt.digestStarted)
            assertThrows(InterruptedIOException::class.java) { attempt.confirmed("late.bin") }
            assertEquals(if (confirmed) "saved.bin" else null, attempt.receipt)
        }
    }

    @Test fun timeoutCountsOnlyUninterruptedStalls() {
        val attempt = SendAttempt(Socket())
        assertFalse(attempt.stalled(500))
        assertFalse(attempt.stalled(45000))
        attempt.lastProgress = 44000
        assertFalse(attempt.stalled(88999))
        assertTrue(attempt.stalled(89000))
        attempt.abort()
    }
}
