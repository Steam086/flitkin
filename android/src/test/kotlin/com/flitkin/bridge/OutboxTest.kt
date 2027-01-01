package com.flitkin.bridge

import java.io.*
import java.security.MessageDigest
import org.junit.Assert.*
import org.junit.Test

class OutboxTest {
    private fun response(content: ByteArray, name: String): ByteArray {
        val bytes = ByteArrayOutputStream()
        val output = DataOutputStream(bytes)
        output.writeByte(1)
        output.writeByte(1)
        output.write(MessageDigest.getInstance("SHA-256").digest(content))
        val encoded = name.encodeToByteArray()
        output.writeShort(encoded.size)
        output.write(encoded)
        return bytes.toByteArray()
    }

    @Test fun uploadUsesActualNameAndChecksAcknowledgment() {
        val content = ByteArray(320001) { it.toByte() }
        val saved = "文件 (1).txt"
        val reply = response(content, saved)
        val wire = ByteArrayOutputStream()
        val samples = mutableListOf<Long>()
        assertEquals(saved, sendDocument(DataInputStream(reply.inputStream()), DataOutputStream(wire),
            content.inputStream(), "文件.txt", content.size.toLong()) { samples.add(it) })
        assertEquals(0L, samples.first())
        val sent = samples.last()
        assertEquals(content.size.toLong(), sent)
        val payload = DataInputStream(wire.toByteArray().inputStream())
        val sink = DataOutputStream(ByteArrayOutputStream())
        val metadata = readMetadata(payload, sink)
        assertEquals(FileMetadata("文件.txt", sent), metadata)
        val copy = ByteArrayOutputStream()
        readPayload(payload, sink, metadata.size, copy) {}
        assertArrayEquals(content, copy.toByteArray())
        for (bad in listOf(reply.copyOf(1), reply.copyOf(reply.size - 1),
            response(byteArrayOf(), saved), response(content, "../bad"))) {
            assertThrows(MissingReceipt::class.java) {
                sendDocument(DataInputStream(bad.inputStream()), sink, content.inputStream(), "文件.txt", sent) {}
            }
        }
    }

    @Test fun truncatedReceiptKeepsItsCauseWithoutExposingDestination() {
        val content = byteArrayOf(42)
        val reply = response(content, "private-receipt.txt").dropLast(1).toByteArray()
        val failure = assertThrows(MissingReceipt::class.java) {
            sendDocument(DataInputStream(reply.inputStream()), DataOutputStream(ByteArrayOutputStream()),
                content.inputStream(), "source.txt", 1L) {}
        }
        assertTrue(failure.cause is EOFException)
        assertNull(failure.message)
        assertEquals(listOf("ReceiptMissing", "EOFException"), LogFault.from(failure).causes)
    }

    @Test fun changedSizeCannotProduceADigest() {
        for (size in listOf(0L, 2L)) {
            val wire = ByteArrayOutputStream()
            assertThrows(IOException::class.java) {
                sendDocument(DataInputStream(byteArrayOf(1).inputStream()), DataOutputStream(wire),
                    byteArrayOf(42).inputStream(), "a", size) {}
            }
            assertTrue(wire.size() <= 15)
        }
    }

    @Test fun deletionRequiresAnIncomingFileWithDigest() {
        val old = TransferRecord("content://test/1", "keep", "computer", 0, 1)
        assertFalse(old.canDeleteFile)
        val received = old.copy(digest = "digest")
        assertTrue(received.canDeleteFile)
        assertFalse(received.copy(sent = true).canDeleteFile)
    }

    @Test fun directoryConflictsPreserveExtensionAndCase() {
        val taken = setOf("readme", "test.图.png", "test.图 (1).png")
        assertEquals("Readme (1)", uniqueName("Readme", taken))
        assertEquals("Test.图 (2).PNG", uniqueName("Test.图.PNG", taken))
        assertEquals("other", uniqueName("other", taken))
    }
}
