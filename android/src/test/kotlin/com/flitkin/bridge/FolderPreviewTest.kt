package com.flitkin.bridge

import java.io.File
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class FolderPreviewTest {
    @get:Rule val folder = TemporaryFolder()

    @Test fun enforcePreviewLimitsBeforeRendering() {
        val item = FolderItem("id", "图片.PNG", 16L shl 20, 0)
        assertTrue(item.previewable)
        assertFalse(item.copy(size = item.size + 1).previewable)
        assertFalse(item.copy(name = "unknown.html").previewable)
        assertFalse(item.copy(size = 0).previewable)
        val file: File = folder.newFile("fake.pdf")
        file.writeText("<html>")
        assertThrows(IllegalArgumentException::class.java) { renderFolderFile(file, true, 0) }
    }

    @Test fun cancelledPhotoRemovesPartialFile() = runBlocking {
        val cache = folder.newFolder()
        val started = CompletableDeferred<File>()
        val job = launch {
            loadFolderPhoto(cache) { file ->
                file.writeText("partial")
                started.complete(file)
                awaitCancellation()
            }
        }
        val file = started.await()
        assertTrue(file.isFile)
        job.cancelAndJoin()
        assertFalse(file.exists())
    }

    @Test fun smallHeapsBoundPreviewMemoryAndRejectInvalidSourceHeaders() {
        val small = 64L shl 20
        assertEquals(1024 to 1024, previewSize(9000, 9000, false, previewEdge(small)))
        assertEquals(512 to 1024, previewSize(200, 400, true, previewEdge(small)))
        assertEquals(1280, previewEdge(128L shl 20))
        assertEquals(2048, previewEdge(192L shl 20))
        assertEquals(8 shl 20, previewBudget(32L shl 20))
        assertTrue(previewBudget(small) >= 1280 * 1280 * 4)
        assertEquals(36 shl 20, previewBudget(512L shl 20))
        assertEquals(2 shl 20, localThumbnailBudget(24L shl 20))
        assertEquals(16 shl 20, localThumbnailBudget(192L shl 20))
        assertEquals(32 shl 20, localThumbnailBudget(512L shl 20))
        assertThrows(IllegalArgumentException::class.java) { previewSize(32769, 1, false) }
        assertThrows(IllegalArgumentException::class.java) { previewSize(32000, 32000, false) }
    }

    @Test fun capBitmapDimensionsAndPreserveAspectRatio() {
        assertEquals(2048 to 64, previewSize(4096, 128, false))
        assertEquals(256 to 512, previewSize(256, 512, false))
        assertEquals(1024 to 2048, previewSize(256, 512, true))
        assertEquals(1 to 2048, previewSize(1, Int.MAX_VALUE, true))
        assertThrows(IllegalArgumentException::class.java) { previewSize(0, 0, true) }
    }
}
