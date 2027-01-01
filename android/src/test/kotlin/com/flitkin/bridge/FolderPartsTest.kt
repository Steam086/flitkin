package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.security.MessageDigest
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class FolderPartsTest {
    @Test fun preserveExtensionAndBoundNumberedOrPrivateNames() {
        val name = "📷".repeat(54) + ".jpg"
        val numbered = folderFileName(name, setOf(name), false)
        assertTrue(numbered.endsWith(" (1).jpg"))
        val deposit = folderFileName(name, emptySet(), true)
        assertTrue(deposit.endsWith(".jpg"))
        assertNotEquals(name, deposit)
        for (actual in listOf(numbered, deposit)) assertEquals(actual, validFileName(actual.encodeToByteArray()))
    }

    @Test fun sweepOnlyExpiredParts() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val dir = File(app.noBackupFilesDir, "folder-parts").apply { mkdirs() }
        val fresh = File(dir, "new-test").apply { writeText("new") }
        val stale = File(dir, "old-test").apply { writeText("old"); setLastModified(System.currentTimeMillis() - 86401000) }
        FolderParts.expire(app)
        assertTrue(fresh.exists())
        assertFalse(stale.exists())
        fresh.delete()
        FolderParts.expire(app)
    }

    @Test fun stoppingDuringAProgressCallbackRetainsTheActualPrefixAndResumesAtThatOffset() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val bytes = ByteArray(RESUME_MIN.toInt()) { (it % 197).toByte() }
        val hash = MessageDigest.getInstance("SHA-256").digest(bytes)
        val meta = FileMetadata("archive.bin", RESUME_MIN)
        val response = ByteArrayOutputStream()
        var retained = 0
        assertThrows(java.util.concurrent.CancellationException::class.java) {
            FolderParts.receive(app, BatchSocket(), DataInputStream(bytes.inputStream()), DataOutputStream(response),
                "peer", false, "version", meta, { done ->
                    if (done > 250_000L) {
                        retained = done.toInt()
                        throw java.util.concurrent.CancellationException()
                    }
                }) { _, _ -> fail() }
        }
        assertTrue(retained > 0)
        val proof = MessageDigest.getInstance("SHA-256").digest(bytes.copyOf(retained))
        val reply = ByteArrayOutputStream()
        val input = proof + bytes.copyOfRange(retained, bytes.size) + hash
        try {
            FolderParts.receive(app, BatchSocket(), DataInputStream(input.inputStream()), DataOutputStream(reply),
                "peer", false, "version", meta, {}) { file, actual ->
                assertArrayEquals(hash, actual)
                assertArrayEquals(bytes, file.readBytes())
            }
        } finally {
            DataInputStream(reply.toByteArray().inputStream()).use {
                assertEquals(1, it.read())
                assertEquals(retained.toLong(), it.readLong())
            }
        }
    }

    @Test fun directPendingInterruptionReportsOnlyRealBytesAndExpiredRetryStartsOver() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val meta = FileMetadata("movie.mp4", RESUME_MIN)
        val all = ByteArray(RESUME_MIN.toInt()) { (it % 179).toByte() }
        val hash = MessageDigest.getInstance("SHA-256").digest(all)
        val prefix = all.copyOf(480001)
        fun run(wire: ByteArray, expected: Long, stop: Boolean = false): ByteArray {
            val media = ByteArrayOutputStream()
            val pending = FolderParts.Pending(media) { media.toByteArray().inputStream() }
            val reply = ByteArrayOutputStream()
            var sent = -1L
            try {
                FolderParts.receive(app, BatchSocket(), DataInputStream(wire.inputStream()), DataOutputStream(reply),
                    "peer", false, "42", meta, { if (stop) throw java.util.concurrent.CancellationException() },
                    pending, offsetSent = { sent = it }) { _, _ -> fail() }
            } finally {
                assertEquals(expected, sent)
                assertEquals(expected, DataInputStream(reply.toByteArray().inputStream()).run { readByte(); readLong() })
            }
            return media.toByteArray()
        }
        fun retained() = FolderParts.retainedBytes(app, "peer", "42", meta)
        assertThrows(EOFException::class.java) { run(prefix, 0L) }
        assertEquals(prefix.size.toLong(), retained())
        val proof = MessageDigest.getInstance("SHA-256").digest(prefix)
        assertArrayEquals(all, run(proof + all.copyOfRange(prefix.size, all.size) + hash, retained()))
        assertEquals(0L, retained())
        assertThrows(java.util.concurrent.CancellationException::class.java) { run(prefix, 0L, stop = true) }
        assertTrue(retained() in 1..prefix.size.toLong())
        val part = File(app.noBackupFilesDir, "folder-parts").listFiles()!!.single()
        assertTrue(part.setLastModified(System.currentTimeMillis() - 86_400_001))
        assertEquals(0L, retained())
        assertArrayEquals(all, run(all + hash, 0))
        assertEquals(0L, retained())
    }

    @Test fun resumeOnlyMatchingTransfersAndValidateWholeDigest() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val bytes = ByteArray(RESUME_MIN.toInt()) { (it % 211).toByte() }
        val hash = MessageDigest.getInstance("SHA-256").digest(bytes)
        val meta = FileMetadata("测试.bin", RESUME_MIN)
        var saved = false
        fun receive(scope: String, offset: Long, wire: ByteArray) {
            val reply = ByteArrayOutputStream()
            try {
                FolderParts.receive(app, null, DataInputStream(wire.inputStream()), DataOutputStream(reply), "a", true, scope, meta, {}) { f, digest ->
                    assertArrayEquals(hash, digest)
                    assertArrayEquals(bytes, f.readBytes())
                    saved = true
                }
            } finally {
                val ack = DataInputStream(reply.toByteArray().inputStream())
                assertEquals(1, ack.read())
                assertEquals(offset, ack.readLong())
            }
        }
        val prefix = bytes.copyOf(321001)
        val suffix = bytes.copyOfRange(prefix.size, bytes.size)
        assertThrows(EOFException::class.java) { receive("a", 0, prefix) }
        assertThrows(EOFException::class.java) { receive("b", 0, prefix) }
        assertThrows(IOException::class.java) { receive("b", prefix.size.toLong(), suffix + ByteArray(32)) }
        assertFalse(saved)
        assertThrows(EOFException::class.java) { receive("b", 0, prefix) }
        receive("b", prefix.size.toLong(), suffix + hash)
        assertTrue(saved)
    }
}
