package com.flitkin.bridge

import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.junit.Assert.*
import org.junit.Test

class ManualJoinTest {
    @Test fun clipboard() {
        for ((text, ip) in listOf("192.168.1.2" to "192.168.1.2", "[2001:db8::2]" to "2001:db8::2")) {
            assertEquals(Triple(ip, "54321", ""), splitPairText("$text:54321"))
            val fields = checkNotNull(splitPairText(" $text:54321#012345\n"))
            val join = ManualJoin.parse(fields.first, fields.second, fields.third)
            assertEquals("012345", join.code)
            assertEquals(54321, join.port)
        }
        for (bad in listOf("localhost", "::1", "[::ffff:7f00:1]", "[fd00::1]", "127.0.0.1", "8.8.8.8", "10.0.01.2"))
            assertNull(splitPairText("$bad:1234#000001"))
        for (bad in listOf("0", "65536", "1234#", "1234#12345", "1234#000000#111111"))
            assertNull(splitPairText("10.0.0.2:$bad"))
    }

    @Test fun inputGuidanceWaitsForCompletionAndIgnoresNearbyAddressFields() {
        val ip = "192.168.1.2"
        assertNull(pairInputError("192.", "", "", false))
        assertEquals(PairInputError.ADDRESS, pairInputError("8.8.8.8", "54321", "012345", false))
        for (port in listOf("", "0", "65536", "+123", "000001")) {
            assertEquals(PairInputError.PORT, pairInputError(ip, port, "012345", true))
        }
        assertNull(pairInputError("2001:db8::2", "65535", "01234", false))
        assertEquals(PairInputError.CODE, pairInputError(ip, "1", "01234", true))
        for (code in listOf("1234567", "12a", "１２３４５６")) {
            assertEquals(PairInputError.CODE, pairInputError(null, "", code, false))
        }
        assertNull(pairInputError(null, "", "012345", true))
    }

    @Test fun proofFormat() {
        val proof = ManualProof(ByteArray(32) { it.toByte() })
        fun hex(value: String) = proof.tag(value).joinToString("") { "%02x".format(it) }
        assertEquals("46e8f74b3f43ef3637389247190a3eb6e43d12a762e738952073a7dc4391de5f", hex("join012345"))
        assertEquals("d4ae936069327f9115da7af4c0d8b623a2d67500a250674a58e2573f95f373d4", hex("invite012345"))
        assertEquals("498971", proof.checkCode())
    }

    @Test fun albumRequiresSingleCode() {
        val text = "FK3|TWFj|192.168.1.2|3000|${"aa".repeat(32)}|${"bb".repeat(32)}|1120"
        val qr = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, 512, 512)
        fun pixels(w: Int) = IntArray(w * 512) { if (qr[it % 512, it / w]) 0xff000000.toInt() else -1 }
        assertEquals(text, decodePairImage(512, 512, pixels(512)))
        assertNull(decodePairImage(1024, 512, pixels(1024)))
    }
}
