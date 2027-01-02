package com.flitkin.bridge

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import java.util.zip.CRC32
import java.util.zip.DataFormatException
import java.util.zip.Inflater

private const val IHDR = 0x49484452
private const val IDAT = 0x49444154
private const val IEND = 0x49454e44

internal fun clipboardPng(bytes: ByteArray): ByteArray {
    require(bytes.size in 1..ClipWire.LIMIT)
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    val pixels = bounds.outWidth.toLong() * bounds.outHeight
    require(bounds.outWidth in 1..16384 && bounds.outHeight in 1..16384 && pixels <= 16_000_000 &&
        pixels * 4 < Runtime.getRuntime().maxMemory() / 3)
    if (reusableClipboardPng(bytes, bounds.outWidth, bounds.outHeight)) return bytes
    val bitmap = checkNotNull(BitmapFactory.decodeByteArray(bytes, 0, bytes.size))
    try {
        val out = object : ByteArrayOutputStream() {
            override fun write(b: ByteArray, off: Int, len: Int) {
                require(len <= ClipWire.LIMIT - count)
                super.write(b, off, len)
            }
        }
        check(bitmap.compress(Bitmap.CompressFormat.PNG, 100, out))
        return out.toByteArray()
    } finally { bitmap.recycle() }
}

// A false result selects normal bitmap conversion. Invalid streams must fail closed.
private fun reusableClipboardPng(bytes: ByteArray, width: Int, height: Int): Boolean {
    if (bytes.size < 33 || !ClipWire.valid(ClipWire.IMAGE, bytes)) return false
    val png = ByteBuffer.wrap(bytes)
    val depth = bytes[24].toInt()
    if (bytes[28].toInt() != 0 || depth < 8) return false
    val channels = when (bytes[25].toInt()) {
        0 -> 1
        2 -> 3
        3 -> return false
        4 -> 2
        6 -> 4
        else -> throw IllegalArgumentException()
    }
    require(png.getInt(8) == 13 && png.getInt(12) == IHDR &&
        png.getInt(16) == width && png.getInt(20) == height &&
        (depth == 8 || depth == 16) && bytes[26].toInt() == 0 && bytes[27].toInt() == 0)
    var end = 33
    while (end <= bytes.size - 12 && png.getInt(end + 4) == IDAT) {
        val length = png.getInt(end)
        require(length in 0..bytes.size - end - 12)
        end += length + 12
    }
    require(end <= bytes.size - 12)
    if (png.getInt(end + 4) != IEND || end != bytes.size - 12) return false
    require(png.getInt(end) == 0)
    val crc = CRC32()
    fun verify(pos: Int, length: Int) {
        crc.reset()
        crc.update(bytes, pos + 4, length + 4)
        require(crc.value.toInt() == png.getInt(pos + 8 + length))
    }
    verify(8, 13)
    verify(end, 0)

    // The caller has already checked the dimensions and the Android heap budget.
    val stride = 1 + width * channels * (depth / 8)
    val expected = stride * height
    val block = ByteArray(minOf(expected, 64 * 1024))
    val inflater = Inflater()
    try {
        var offset = 0
        var pos = 33
        while (pos < end) {
            val length = png.getInt(pos)
            verify(pos, length)
            require(length == 0 || !inflater.finished())
            inflater.setInput(bytes, pos + 8, length)
            while (!inflater.needsInput() && !inflater.finished()) {
                val n = inflater.inflate(block)
                require(n > 0 || inflater.finished() || inflater.needsInput())
                require(!inflater.needsDictionary() && offset + n <= expected)
                var i = (stride - offset % stride) % stride
                while (i < n) {
                    require(block[i].toInt() in 0..4)
                    i += stride
                }
                offset += n
            }
            require(inflater.remaining == 0)
            pos += length + 12
        }
        require(inflater.finished() && offset == expected)
        return true
    } catch (e: DataFormatException) {
        throw IllegalArgumentException(e)
    } finally {
        inflater.end()
    }
}
