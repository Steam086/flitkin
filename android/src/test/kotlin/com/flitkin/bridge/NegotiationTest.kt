package com.flitkin.bridge

import java.io.*
import org.junit.Assert.*
import org.junit.Test

class NegotiationTest {
    @Test fun payloadFormatsAreRequired() {
        for (op in listOf(TAIL_UPLOAD, TAIL_STANDBY, TAIL_BROWSE, CONTROL, ClipWire.CHANNEL)) {
            val caps = allowedCaps(op, false)
            val f = ControlFrame(OPEN, op, caps)
            assertEquals(caps, f.selectCaps(caps))
            assertNull(f.selectCaps(caps and 63L))
        }
    }

    @Test fun boundedFrames() {
        fun read(vararg bytes: Int) = DataInputStream(bytes.map(Int::toByte).toByteArray().inputStream())
        assertEquals(1, read(1, 0, 4, 0, 9, 0, 0).offerKind())
        assertThrows(IOException::class.java) { read(1, 0, 4, 128, 9, 0, 0).offerKind() }
        assertThrows(IOException::class.java) { read(19, 0, 1, 9).standbyFrame() }
        assertThrows(IOException::class.java) { read(16, 0, 1, 0).standbyFrame() }
        assertEquals(TAIL_BROWSE, read(19, 0, 1, 3).standbyFrame().code)
    }

    @Test fun vectors() {
        File("../desktop/internal/core/testdata/negotiation.txt").forEachLine { line ->
            val (kind, hex) = line.split(" ")
            val bytes = hex.chunked(2).map { it.toInt(16).toByte() }.toByteArray()
            fun read() = ControlFrame.read(DataInputStream(bytes.inputStream()))
            if (kind == "reject") assertThrows(IOException::class.java) { read() }
            else {
                val expected = when (kind) {
                    "open" -> ControlFrame(1, 2, 31, 1, os = 2)
                    "wake" -> ControlFrame(1, 2, 31, 1, wake = true)
                    "ready" -> ControlFrame(2, caps = 7, os = 3)
                    else -> ControlFrame(3, 1)
                }
                assertEquals(expected, read())
                if (kind != "skip") assertArrayEquals(bytes, expected.encode())
            }
        }
        for (n in 32..33) {
            val b = ByteArray(4 + 4 * n)
            b[0] = 3
            b[2] = (1 + 4 * n).toByte()
            b[3] = 1
            repeat(n) { b[5 + 4 * it] = (4 + it).toByte() }
            fun read() = ControlFrame.read(DataInputStream(b.inputStream()))
            if (n == 32) read() else assertThrows(IOException::class.java) { read() }
        }
    }

    @Test fun intersection() {
        val f = ControlFrame(1, 0, Long.MIN_VALUE or 31, 1)
        assertEquals(7L, f.selectCaps(7))
        for (r in listOf(8L, Long.MIN_VALUE, 32L)) assertNull(f.copy(required = r).selectCaps(7))
        for (s in listOf(0L, 5L, 17L, 33L, Long.MIN_VALUE or 1)) assertFalse(f.validSelection(s, 31))
    }
}
