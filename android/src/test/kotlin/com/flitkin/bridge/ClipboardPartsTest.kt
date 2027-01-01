package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test

class ClipboardPartsTest {
    private val limit = 128 * 1024

    private fun checkParts(text: String, vararg sizes: Int) {
        val parts = clipboardParts(text)
        assertEquals(sizes.toList(), parts.map { it.encodeToByteArray(throwOnInvalidSequence = true).size })
        assertEquals(text, parts.joinToString(""))
    }

    @Test fun asciiUsesTheFullByteBudget() {
        checkParts("")
        checkParts("a".repeat(limit), limit)
        checkParts("a".repeat(limit + 1), limit, 1)
        checkParts("x".repeat(1 shl 20), *IntArray(8) { limit })
    }

    @Test fun multiByteCharactersStayIntactAcrossTheBoundary() {
        for ((index, character) in listOf("é", "汉", "🌙").withIndex()) {
            val width = index + 2
            val prefix = "a".repeat(limit - width)
            checkParts(prefix + character + "b", limit, 1)
            checkParts(prefix + "b" + character, limit - width + 1, width)
        }
        checkParts("汉".repeat(limit / 3) + "é🌙", limit, 4)
        checkParts("🌙".repeat(1 shl 18), *IntArray(8) { limit })
    }

    @Test fun preservesWindowsLineEndingsAcrossParts() {
        checkParts("a".repeat(limit - 1) + "\r\n汉", limit - 1, 5)
        checkParts("a".repeat(limit - 2) + "\r\n汉", limit, 3)
        checkParts("a".repeat(limit - 1) + "\rX", limit, 1)
    }
}
