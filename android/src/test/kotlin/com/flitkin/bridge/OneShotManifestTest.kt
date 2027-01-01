package com.flitkin.bridge

import java.io.*
import org.junit.Assert.*
import org.junit.Test

class OneShotManifestTest {
    private val limit = 64L shl 30

    private fun encode(offer: OneShotManifest): ByteArray {
        val out = ByteArrayOutputStream()
        OneShotWire(DataInputStream(byteArrayOf().inputStream()), DataOutputStream(out)).offer(offer)
        return out.toByteArray()
    }

    private fun decode(frame: ByteArray) =
        OneShotWire(DataInputStream(frame.inputStream()), DataOutputStream(ByteArrayOutputStream())).manifest()

    private fun frame(name: ByteArray, size: Long): ByteArray {
        val bytes = ByteArrayOutputStream()
        DataOutputStream(bytes).use {
            it.writeShort(0)
            it.writeInt(1)
            it.writeShort(name.size)
            it.write(name)
            it.writeLong(size)
        }
        return bytes.toByteArray()
    }

    @Test fun offerAndWireUseNfcWithoutChangingTheSource() {
        val source = FileMetadata("e\u0301".repeat(74), 4)
        val nfc = FileMetadata("é".repeat(74), 4)
        val offer = OneShotManifest("", listOf(source))
        assertEquals(222, source.name.encodeToByteArray().size)
        assertEquals(nfc, offer.files.single())
        assertEquals(source.normalized(SHOT_LIMIT), offer.files.single())
        assertEquals(OneShotManifest("", listOf(nfc)), offer)
        assertArrayEquals(frame(nfc.name.encodeToByteArray(), 4), encode(offer))
        assertEquals(offer, decode(encode(offer)))
        assertEquals(FileMetadata("é", 0), decode(frame("e\u0301".encodeToByteArray(), 0)).files.single())
    }

    @Test fun perFileSizeAndNameBoundsUseTheExistingFkt1Layout() {
        val offer = OneShotManifest("A", listOf(FileMetadata("e\u0301", 0), FileMetadata("图", limit)))
        assertEquals(limit, offer.total)
        assertEquals("000141000000020002c3a900000000000000000003e59bbe0000001000000000", encode(offer).toHexString())
        assertEquals(offer, decode(encode(offer)))
        for (size in listOf(0L, 1L, limit - 1, limit)) {
            val file = FileMetadata("é".repeat(110), size)
            val boundary = OneShotManifest("", listOf(file))
            assertEquals(file, decode(encode(boundary)).files.single())
        }
        for (size in listOf(-1L, limit + 1, 1L shl 50)) {
            assertThrows(IllegalArgumentException::class.java) { OneShotManifest("", listOf(FileMetadata("a", size))) }
            assertThrows(IllegalArgumentException::class.java) { decode(frame(byteArrayOf(97), size)) }
        }
    }

    @Test fun invalidNamesAreRejectedBeforeOfferingOrDisplaying() {
        for (name in listOf("", ".hidden", "a/b", "a\u202e", "é".repeat(110) + "a", "b".repeat(217) + "\u0958")) {
            assertThrows(IOException::class.java) { OneShotManifest("", listOf(FileMetadata(name, 0))) }
            assertThrows(Exception::class.java) { decode(frame(name.encodeToByteArray(), 0)) }
        }
        assertThrows(IOException::class.java) { OneShotManifest("", listOf(FileMetadata("\ud800", 0))) }
        assertThrows(IOException::class.java) { decode(frame(byteArrayOf(0xc3.toByte(), 0x28), 0)) }
    }
}
