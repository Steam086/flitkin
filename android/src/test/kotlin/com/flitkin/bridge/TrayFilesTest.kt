package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.ByteArrayOutputStream
import java.io.IOException
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class TrayFilesTest {
    private val first = TrayItem(1, "report.pdf", 5L shl 30)
    private val second = TrayItem(2, "report.pdf", 2L shl 30)
    private val original = TrayItem(3, "video.mp4", 64L shl 30, uri = "content://example/3")

    @Test fun trayPhotoLabelsNeverRenameTheTransfer() {
        val name = "Screenshot_2026-12-17-18-49-24-683_com.example.jpg"
        val shot = first.copy(name = name)
        assertEquals("JPG", shot.imageFormat)
        assertEquals("截图 · 2026-12-17 18:49", shot.imageTitle())
        assertEquals("截图 · 18:49\n2026-12-17", shot.imageTitle(compact = true))
        assertEquals(name, shot.name)
        val camera = original.copy(name = "IMG_20240229_091208.HEIC")
        assertEquals("照片 · 2024-02-29 09:12", camera.imageTitle())
        val opaque = first.copy(name = "0123456789abcdef0123456789abcdef.png")
        assertEquals("图片 · …abcdef", opaque.imageTitle())
        assertEquals(opaque.imageTitle(), opaque.imageTitle(compact = true))
    }

    @Test fun nonImagesAndUnrecognizedDatesKeepTheirOriginalName() {
        for (name in listOf("IMG_20260229_091208.jpg", "IMG_20250101_251001.jpg", "海边日落.webp",
            "Screenshot_20261217_184924.pdf", "IMG_20261217_184924.jpg.zip", "no extension")) {
            assertEquals(name, first.copy(name = name).imageTitle())
        }
        assertNull(first.imageFormat)
        assertNull(original.imageFormat)
    }

    @Test fun budgetCountsOnlyPrivateCopiesAndReservesSpaceBeforeWriting() {
        val batch = listOf(first, original, second)
        val plan = copyPlan(batch, 8L shl 30)
        assertEquals(7L shl 30, plan.bytes)
        assertEquals(2, plan.copies)
        assertTrue(plan.fits && plan.needsReview)
        assertEquals(batch.map { it.name }, plan.files.map { it.name })
        assertFalse(copyPlan(batch, 7L shl 30).fits)
        assertFalse(copyPlan(listOf(original), 0).needsReview)
        for (bad in listOf(-1L, (64L shl 30) + 1)) {
            assertThrows(IllegalArgumentException::class.java) { copyPlan(listOf(first.copy(size = bad)), Long.MAX_VALUE) }
        }
    }

    @Test fun onlyCombinedCopySizeAndSpaceShortagesTriggerConfirmation() {
        val small = first.copy(size = 50L shl 20)
        val items = listOf(original, small)
        assertFalse(copyPlan(items, 54L shl 20).needsReview)
        val short = copyPlan(items, (54L shl 20) - 1)
        assertTrue(short.needsReview && !short.fits)
        assertTrue(copyPlan(items + small, Long.MAX_VALUE).needsReview)
        assertFalse(copyPlan(items + small.copy(size = small.size - 1), Long.MAX_VALUE).needsReview)
    }

    @Test fun selectionsUseStableIdsAndKeepInsertionOrderAcrossNewShares() {
        val items = listOf(first, second, original, first.copy(id = 4))
        assertEquals(listOf(first, original), items.selection(linkedSetOf(3L, 1L)))
        assertEquals(listOf(second), items.selection(setOf(2L)))
        assertTrue(items.selection(setOf(5L)).isEmpty())
    }

    @Test fun copyRejectsShortOrGrowingSourcesAndReportsBytes() {
        val data = ByteArray(600123) { it.toByte() }
        val output = ByteArrayOutputStream()
        var last = 0L
        copyExact(data.inputStream(), output, data.size.toLong()) {
            assertTrue(it > last)
            last = it
        }
        assertArrayEquals(data, output.toByteArray())
        assertEquals(data.size.toLong(), last)
        for (size in listOf(last - 1, last + 1)) {
            assertThrows(IOException::class.java) {
                copyExact(data.inputStream(), ByteArrayOutputStream(), size) {}
            }
        }
        copyExact(byteArrayOf().inputStream(), ByteArrayOutputStream(), 0) { fail() }
    }
}
