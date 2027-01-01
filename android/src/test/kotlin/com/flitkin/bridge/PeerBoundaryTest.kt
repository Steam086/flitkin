package com.flitkin.bridge

import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.IOException
import org.junit.Assert.*
import org.junit.Test

class PeerBoundaryTest {
    @Test fun aGrantCannotSwitchOwnerOrImpersonateAnotherRecipient() {
        val peer = Computer("owner", "Test")
        val sessions = Sessions()
        val gate = ReceiveGate(sessions) { 0L }
        val socket = Closeable {}
        val file = Manifest(null, 1, 0, listOf(FileMetadata("report.txt", 0)))
        assertTrue(sessions.attach(socket, "other") { true })
        assertFalse(sessions.attach(socket, peer.pin) { true })
        assertThrows(OfferDeclined::class.java) { gate.approve(socket, peer, file, { fail() }) {} }
        sessions.detach(socket)
        assertTrue(sessions.attach(socket, peer.pin) { true })
        assertSame(file, gate.approve(socket, peer, file, { fail() }) {})
        sessions.revoke(peer.pin)
        assertThrows(IOException::class.java) { gate.approve(socket, peer, file, { fail() }) {} }
    }

    @Test fun aModelNameCannotBreakOutOfASingleLineOrSplitAnEmoji() {
        for (c in listOf("\u0000", "\u2028", "\u2029", "\u202E", "\uDB40\uDC01", "\uD800")) {
            assertFalse(validPairName("a${c}b"))
            assertEquals("ab", pairModel("a${c}b"))
        }
        assertEquals("Android", pairModel("  \r\n"))
        val token = ByteArray(32) { it.toByte() }
        val model = "a".repeat(31) + "📱"
        val output = ByteArrayOutputStream()
        sendPairHello(DataOutputStream(output), token, model + "extra")
        assertEquals(model, readScanner(DataInputStream(ByteArrayInputStream(output.toByteArray())), token))
        assertTrue(validPairName(pairModel("🐈".repeat(40))))
    }

    @Test fun providerNameNormalizationIsBoundedAndStillAcceptsNfc() {
        assertThrows(IllegalArgumentException::class.java) { FileMetadata("z".repeat(1025), 0).normalized() }
        assertThrows(IOException::class.java) { FileMetadata("line\n.txt", 0).normalized() }
        assertEquals("é.jpg", FileMetadata("e\u0301.jpg", 0).normalized().name)
        assertEquals(0L, FileMetadata("empty", 0).normalized().size)
    }

    @Test fun publishedNameIsValidatedBeforeSavingAReceiptOrWritingToTheNetwork() {
        val bytes = ByteArrayOutputStream()
        val output = DataOutputStream(bytes)
        val digest = ByteArray(32)
        val saved = mutableListOf<String>()
        val cached = mutableListOf<String>()
        for (providerName in listOf("x".repeat(65_536), "📎".repeat(64), "../memo.txt", "")) {
            assertThrows(IOException::class.java) {
                confirmDownload(output, digest, "memo.txt", { providerName }, saved::add, cached::add)
            }
        }
        assertEquals(List(4) { "memo.txt" }, saved)
        assertTrue(cached.isEmpty())
        assertThrows(IOException::class.java) { sendReceipt(output, ByteArray(31), "memo.txt") }
        assertEquals(0, bytes.size())
        val longest = "a".repeat(255)
        confirmDownload(output, digest, "memo.txt", { longest }, saved::add, cached::add)
        assertEquals(longest, cached.single())
        assertEquals(longest, saved.last())
        assertEquals(35 + 255, bytes.size())
    }
}
