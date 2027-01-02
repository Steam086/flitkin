package com.flitkin.bridge

import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.util.zip.CRC32
import java.util.zip.DeflaterOutputStream
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ClipboardPngTest {
    private fun chunk(name: String, bytes: ByteArray) = ByteArrayOutputStream().apply {
        val type = name.toByteArray()
        val out = DataOutputStream(this)
        out.writeInt(bytes.size)
        out.write(type)
        out.write(bytes)
        out.writeInt(CRC32().apply { update(type); update(bytes) }.value.toInt())
    }.toByteArray()

    private fun compress(raw: ByteArray) = ByteArrayOutputStream().apply {
        DeflaterOutputStream(this).use { it.write(raw) }
    }.toByteArray()

    private fun png(chunks: ByteArray, width: Int = 1, height: Int = 1, depth: Int = 8): ByteArray {
        val header = ByteArrayOutputStream().apply {
            DataOutputStream(this).apply {
                writeInt(width)
                writeInt(height)
                write(byteArrayOf(depth.toByte(), 6, 0, 0, 0))
            }
        }
        return byteArrayOf(-119, 80, 78, 71, 13, 10, 26, 10) +
            chunk("IHDR", header.toByteArray()) + chunks + chunk("IEND", byteArrayOf())
    }

    @Test fun cleanAlphaAndSplitStreamKeepOriginalBytes() {
        for (depth in listOf(8, 16)) {
            val z = compress(ByteArray(1 + depth / 2) { it.toByte() })
            val data = png(chunk("IDAT", z.copyOf(1)) + chunk("IDAT", z.copyOfRange(1, z.size)), depth = depth)
            assertSame(data, clipboardPng(data))
        }
    }

    @Test fun damagedDataNeverPassesThrough() {
        val raw = ByteArray(5)
        val z = compress(raw)
        for (bad in listOf(z + 0.toByte(), z.copyOf(z.size - 1), z.clone().apply { this[lastIndex] = 0 },
                compress(raw.copyOf(4)), compress(raw.copyOf(6)), compress(byteArrayOf(5, 0, 0, 0, 0)))) {
            assertThrows(IllegalArgumentException::class.java) { clipboardPng(png(chunk("IDAT", bad))) }
        }
    }

    @Test fun metadataAndTrailingDataAreRemoved() {
        val idat = chunk("IDAT", compress(byteArrayOf(0, 20, 30, 40, -1)))
        val text = chunk("tEXt", "Label\u0000private".toByteArray())
        for (data in listOf(png(text + idat), png(idat + text), png(idat) + text)) {
            val result = clipboardPng(data)
            assertNotSame(data, result)
            assertFalse(result.decodeToString().contains("private"))
            val bitmap = android.graphics.BitmapFactory.decodeByteArray(result, 0, result.size)!!
            try {
                assertEquals(0xff141e28.toInt(), bitmap.getPixel(0, 0))
            } finally { bitmap.recycle() }
        }
    }

    @Test fun checksEveryRowAcrossInflateBlocksAndRequiresExactEnd() {
        val stride = 1 + 4 * 257
        val raw = ByteArray(stride * 130)
        fun frame() = png(chunk("IDAT", compress(raw)), 257, 130)
        val data = frame()
        assertSame(data, clipboardPng(data))
        raw[stride * 129] = -1
        assertThrows(IllegalArgumentException::class.java) { clipboardPng(frame()) }
        for (index in listOf(29, data.size - 13, data.lastIndex)) {
            val corrupt = data.clone().apply { this[index]++ }
            assertThrows(IllegalArgumentException::class.java) { clipboardPng(corrupt) }
        }
        assertThrows(IllegalArgumentException::class.java) { clipboardPng(data.copyOf(data.size - 1)) }
    }

    @Test fun keepsAndroidImageLimits() {
        val idat = chunk("IDAT", compress(ByteArray(5)))
        for (bytes in listOf(png(idat, 16385, 1), png(idat, 4000, 4001), ByteArray(ClipWire.LIMIT + 1))) {
            assertThrows(IllegalArgumentException::class.java) { clipboardPng(bytes) }
        }
    }
}
