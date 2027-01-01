package com.flitkin.bridge

import androidx.core.graphics.createBitmap
import java.io.*
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class MediaProtocolTest {
    private val movie = FolderItem("FKT1m", "movie.mp4", 1L shl 33, 12)
    private val photo = FolderItem("FKT1p", "photo.HEIC", 20L shl 20, 42)
    private val preview = MediaVariant.PREVIEW

    private fun wire(block: DataOutputStream.() -> Unit): DataInputStream {
        val buf = ByteArrayOutputStream()
        DataOutputStream(buf).use { it.block() }
        return DataInputStream(buf.toByteArray().inputStream())
    }

    @Test fun variantsUseBoundedHandlesAndDoNotWidenOriginalPreview() {
        for (format in listOf("heic", "heif", "AVIF", "gif", "jpg")) {
            val image = photo.copy(name = "image.$format")
            assertTrue(image.inMediaStrip(true))
            assertFalse(image.inMediaStrip(false))
            assertFalse(image.previewable)
        }
        assertFalse(photo.copy(size = 65L shl 20).inMediaStrip(true))
        assertTrue(movie.inMediaStrip(false))
        for (variant in MediaVariant.entries) {
            val items = List(variant.count) { photo.copy(id = "FKT1$it") }
            val batch = MediaBatch(items, false, variant) { _, _, _ -> fail() }
            val input = wire { batch.write(this) }
            assertEquals(variant, MediaVariant.read(input))
            assertEquals(items.map { it.id }, readThumbnailIds(input))
            assertEquals(-1, input.read())
            assertThrows(IllegalArgumentException::class.java) {
                MediaBatch(items + photo, false, variant) { _, _, _ -> }
            }
        }
        assertThrows(IllegalArgumentException::class.java) {
            MediaBatch(listOf(movie), false, MediaVariant.DETAIL) { _, _, _ -> }
        }
        assertEquals(1280 to 720, thumbnailSize(3840, 2160, preview))
        assertEquals(2048 to 1152, thumbnailSize(3840, 2160, MediaVariant.DETAIL))
    }

    @Test fun durationOnlyAndInvalidHeadersAreDistinct() {
        val slots = mutableListOf<MediaHeader>()
        val batch = MediaBatch(listOf(movie), false, preview) { _, info, bytes ->
            slots.add(info)
            assertNull(bytes)
        }
        val info = MediaHeader(MediaStatus.DECODE_FAILED, true, 1920, 1080, duration = 4_984_000)
        fun reply(header: MediaHeader, length: Int = 0) = wire {
            writeByte(1)
            header.write(this)
            writeInt(length)
        }
        batch.read(reply(info)) {}
        assertEquals(listOf(info), slots)
        assertEquals("1:23:04", formatDuration(info.duration))
        assertEquals("03:02", formatDuration(182999))
        assertNull(formatDuration(0))
        val ok = info.copy(status = MediaStatus.OK, width = 1280, height = 720)
        for (invalid in listOf(reply(info, 1), reply(info.copy(video = false)), reply(info.copy(duration = -1)),
            reply(info.copy(sourceWidth = 33000)), reply(info.copy(sourceWidth = 0)),
            reply(ok.copy(width = 1281), 4), reply(ok, -1), reply(ok), reply(ok, preview.bytes + 1),
            wire { writeByte(1); writeByte(77); write(ByteArray(22)) })) {
            assertThrows(IllegalStateException::class.java) { batch.read(invalid) {} }
        }
        assertThrows(IOException::class.java) { batch.read(reply(info)) { throw IOException() } }
        assertEquals(1, slots.size)
        val unknown = reply(info).readBytes().apply { this[1] = 77 }
        batch.read(DataInputStream(unknown.inputStream())) {}
        assertEquals(MediaStatus.UNSUPPORTED, slots.last().status)
        val invalid = reply(info, 1).readBytes().apply { this[1] = 77 }
        assertThrows(IllegalStateException::class.java) { batch.read(DataInputStream(invalid.inputStream())) {} }
        val unsupported = reply(ok, 4).readBytes().apply { this[19] = 2 }
        assertThrows(IllegalStateException::class.java) { batch.read(DataInputStream(unsupported.inputStream())) {} }
    }

    @Test fun gridAndViewerShareImagesAndMetadataButRetryOnlyBusySlots() = runBlocking {
        val small = createBitmap(32, 20)
        val large = createBitmap(640, 360)
        val calls = mutableListOf<List<FolderItem>>()
        val cache = FolderArtwork(media = { items, variant, publish ->
            calls.add(items)
            for (item in items) {
                if (item == movie && calls.size == 1) publish(item, MediaHeader(MediaStatus.BUSY, true), null)
                else if (variant == MediaVariant.THUMB)
                    publish(item, MediaHeader(MediaStatus.OK, item == movie, width = 32, height = 20), small)
                else publish(item, MediaHeader(MediaStatus.OK, true, width = 640, height = 360, duration = 12345), large)
            }
        })
        val legacy: ThumbnailLoader = { _, _ -> fail("unexpected legacy artwork request") }
        cache.load(listOf(movie, photo), legacy)
        assertEquals(listOf(listOf(movie, photo), listOf(movie)), calls)
        assertSame(small, cache.best(movie))
        repeat(2) { assertEquals(MediaStatus.OK, cache.derived(movie, preview)) }
        assertSame(large, cache.best(movie))
        assertEquals(12345L, cache.duration(movie))
        cache.load(listOf(movie, photo), legacy)
        assertEquals(3, calls.size)
        assertSame(small, cache.image(movie))
        assertNull(cache.best(movie.copy(modified = 13)))
        cache.retain(emptySet())
        assertNull(cache.best(movie))
        assertEquals(0L, cache.duration(movie))
    }

    @Test fun coverWindowKeepsSelectedFallbackWhenThePoolIsFull() = runBlocking {
        val frame = createBitmap(320, 320)
        val others = List(4) { photo.copy(id = "FKT1o$it", name = "other$it.jpg") }
        val cache = FolderArtwork(budget = frame.allocationByteCount * 2)
        cache.store(photo, MediaVariant.THUMB, frame)
        cache.store(others.last(), MediaVariant.THUMB, frame)
        cache.selected = photo
        cache.loadFilmstrip(others, { items, publish ->
            assertEquals(others.take(1), items)
            publish(items.single(), frame)
        })
        assertSame(frame, cache.best(photo))
        assertSame(frame, cache.best(others.first()))
        assertNull(cache.best(others.last()))
    }

    @Test fun speculativeBatchDoesNotRetryBusyOrPoisonForegroundOnTransientFailure() = runBlocking {
        val frame = createBitmap(320, 320)
        var calls = 0
        val cache = FolderArtwork(media = { items, _, publish ->
            calls++
            for (item in items) {
                val status = when {
                    calls > 1 -> MediaStatus.OK
                    item == photo -> MediaStatus.BUSY
                    else -> MediaStatus.DECODE_FAILED
                }
                publish(item, MediaHeader(status, item == movie), frame.takeIf { status == MediaStatus.OK })
            }
        })
        cache.prefetchPreviews(listOf(photo, movie)) {}
        assertEquals(1, calls)
        assertEquals(MediaStatus.OK, cache.derived(movie, preview))
        assertEquals(MediaStatus.OK, cache.derived(photo, preview))
        assertEquals(3, calls)
    }

    @Test fun onlyTheFirstLocalWindowSkipsTheScrollDelay() = runBlocking {
        val items = listOf(photo, movie)
        val window = FolderWindow(FolderPage("local", items))
        val loaded = mutableListOf<FolderItem>()
        val cache = FolderArtwork(directory = ThumbnailDirectory("local", ""), conserve = { true }, media = { batch, _, publish ->
            loaded.addAll(batch)
            for (item in batch) publish(item, MediaHeader(MediaStatus.OK, !item.photo), createBitmap(32, 20))
        })
        fun open(index: Int) = launch(start = CoroutineStart.UNDISPATCHED) {
            cache.loadWindow(window, index..index, listOf(items[index]), null)
        }
        assertTrue(open(0).isCompleted)
        val second = open(1)
        assertEquals(listOf(photo), loaded)
        second.join()
        assertEquals(items, loaded)
    }

    @Test fun selectedLocalPhotoGetsTheDecoderBeforeTheRestOfTheStrip() = runBlocking {
        val next = photo.copy(id = "local:1", name = "next.jpg")
        val last = photo.copy(id = "local:2", name = "last.jpg")
        val release = CompletableDeferred<Unit>()
        val order = mutableListOf<FolderItem>()
        val cache = FolderArtwork(directory = ThumbnailDirectory("local", ""), media = { items, _, publish ->
            val item = items.single()
            order.add(item)
            if (item == next) release.await()
            publish(item, MediaHeader(MediaStatus.OK, false), createBitmap(32, 20))
        })
        val covers = launch(start = CoroutineStart.UNDISPATCHED) { cache.loadFilmstrip(listOf(next, last), null) }
        val main = launch(start = CoroutineStart.UNDISPATCHED) { cache.derived(photo, preview) }
        assertEquals(listOf(next), order)
        release.complete(Unit)
        main.join()
        covers.join()
        assertEquals(listOf(next, photo, last), order)
    }

    @Test fun lateFilmstripFrameCannotRestoreAStaleFile() = runBlocking {
        val started = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        val cache = FolderArtwork(media = { _, variant, publish ->
            if (variant == MediaVariant.THUMB) {
                started.complete(Unit)
                release.await()
                publish(photo, MediaHeader(MediaStatus.OK, false), createBitmap(32, 20))
            } else publish(photo, MediaHeader(MediaStatus.STALE, false), null)
        })
        val covers = launch { cache.loadFilmstrip(listOf(photo), null) }
        started.await()
        assertEquals(MediaStatus.STALE, cache.derived(photo, preview))
        release.complete(Unit)
        covers.join()
        assertNull(cache.image(photo))
    }

    @Test fun changedFilesLoseAllCachedVariants() = runBlocking {
        val cache = FolderArtwork(media = { _, _, publish ->
            publish(photo, MediaHeader(MediaStatus.STALE, false), null)
        })
        cache.store(photo, MediaVariant.THUMB, createBitmap(32, 20))
        assertEquals(MediaStatus.STALE, cache.derived(photo, preview))
        assertNull(cache.best(photo))
        assertEquals(MediaStatus.STALE, cache.derived(photo, MediaVariant.THUMB))
    }

    @Test fun speculationIsBoundedAndNeverMovesGridOrChangesRoute() = runBlocking {
        val first = FolderPage(HistoryValue.LAN.stored, listOf(photo), true, token = "snapshot", total = 1024, media = true)
        val window = FolderWindow(first)
        val navigator = MediaNavigator(window)
        val strip = navigator.initial(0).first
        val reads = mutableListOf<Int>()
        val next = navigator.adjacent(strip, true) { offset ->
            reads.add(offset)
            first.copy(items = List(128) { FolderItem("id${it + offset}", "note.txt", 2, 0) })
        }
        assertEquals(listOf(128, 256), reads)
        assertEquals(384, next.resume)
        assertNull(window[128])
        try {
            navigator.adjacent(strip, true, next.resume) {
                first.copy(route = "Tailscale", items = List(128) { movie.copy(id = "FKT1$it") })
            }
            fail("route changed")
        } catch (_: DirectoryUnavailable) { }
        assertNull(window[384])
    }
}
