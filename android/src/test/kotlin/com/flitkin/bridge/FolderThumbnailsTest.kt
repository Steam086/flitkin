package com.flitkin.bridge

import android.graphics.Bitmap
import android.graphics.Color
import androidx.core.graphics.createBitmap
import java.io.*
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
class FolderThumbnailsTest {
    private val photo = FolderItem("FKT1file", "照片.JPEG", 800_000, 42)
    private val video = FolderItem("FKT1movie", "电影.mkv", 8L shl 30, 100)
    private fun wire(block: DataOutputStream.() -> Unit): DataInputStream {
        val bytes = ByteArrayOutputStream()
        DataOutputStream(bytes).use { it.block() }
        return DataInputStream(bytes.toByteArray().inputStream())
    }

    @Test fun visibleSearchResultsLoadAllMatchingPagesInOneDirectory() = runBlocking {
        val photos = List(5) { photo.copy(id = "FKT1$it", name = "Ocean $it.jpg") }
        val first = photos.take(2) + List(FOLDER_PAGE_SIZE - 2) { FolderItem("doc$it", "doc$it.txt", 15, 12) }
        val search = FolderSearch("root", "LAN") { _, offset ->
            if (offset == 0) FolderPage("LAN", first, more = true)
            else FolderPage("LAN", photos.drop(2))
        }
        val peer = Computer("desktop", "Workstation")
        val loads = mutableListOf<List<FolderItem>>()
        val covers = photos.associateWith { createBitmap(18, 18) }
        val view = SearchView(search, ThumbnailDirectory("LAN", ""), FolderThumbnailPool(), peer, "root") { items, show ->
            loads += items
            items.forEach { show(it, covers.getValue(it)) }
        }
        val hits = photos.map { SearchName("", it.name, false, it.size, it.modified) }
        view.loadCovers(hits, FolderOrder())
        assertEquals(listOf(photos.take(2), photos.drop(2)), loads)
        hits.forEachIndexed { i, hit -> assertSame(covers.getValue(photos[i]), view.cover(hit)) }
        view.loadCovers(hits.asReversed(), FolderOrder())
        assertEquals(2, loads.size)
    }

    @Test fun capabilityAndBatchScopeAreExplicit() {
        val peer = Computer("desktop", "Mac")
        val batch = ThumbnailBatch(listOf(photo, video), false) { _, _ -> fail() }
        val input = wire { FolderCall(peer, "root", thumbnails = batch).sendRequest(this) }
        assertEquals(THUMBNAILS, input.read())
        assertEquals("root", String(input.readNBytes(input.readUnsignedByte())))
        assertEquals(0, input.readInt())
        assertEquals(listOf(photo.id, video.id), readThumbnailIds(input))
        assertEquals(-1, input.read())
        assertThrows(IllegalArgumentException::class.java) {
            FolderCall(peer, "root", file = photo, thumbnails = batch).sendRequest(DataOutputStream(ByteArrayOutputStream()))
        }
        for (file in listOf(photo.copy(id = "legacy"), photo.copy(name = "photo.apk"), photo.copy(size = 0),
            photo.copy(name = "playlist.m3u8"), photo.copy(name = "network.sdp"),
            photo.copy(size = -1), photo.copy(id = "FKT1/a"))) {
            assertThrows(IllegalArgumentException::class.java) { ThumbnailBatch(listOf(file), false) { _, _ -> } }
        }
        for (items in listOf(emptyList(), listOf(video, video), List(13) { video.copy(id = "FKT1$it") })) {
            assertThrows(IllegalArgumentException::class.java) { ThumbnailBatch(items, true) { _, _ -> } }
        }
        for (request in listOf(byteArrayOf(0), byteArrayOf(13), byteArrayOf(1, 65),
            byteArrayOf(1, 1, 47), byteArrayOf(2, 1, 65, 1, 65))) {
            assertThrows(IllegalArgumentException::class.java) { readThumbnailIds(DataInputStream(request.inputStream())) }
        }
    }

    @Test fun rejectBadBoundariesAndNeverPublishAfterRevocation() {
        val frames = mutableListOf<FolderItem>()
        val batch = ThumbnailBatch(listOf(photo, video), false) { item, _ -> frames.add(item) }
        for (n in listOf(-1, THUMBNAIL_BYTES + 1, Int.MAX_VALUE)) {
            assertThrows(IllegalStateException::class.java) { batch.read(wire { writeByte(2); writeInt(n) }) {} }
        }
        assertThrows(IllegalStateException::class.java) { batch.read(wire { writeByte(1) }) {} }
        assertThrows(EOFException::class.java) { batch.read(wire { writeByte(2); writeInt(100); writeByte(0) }) {} }
        assertTrue(frames.isEmpty())
        val input = wire { writeByte(2); writeInt(0); writeInt(0) }
        assertThrows(IOException::class.java) { batch.read(input) { if (frames.isNotEmpty()) throw IOException() } }
        assertEquals(listOf(photo), frames)
    }

    @Test fun decoderBoundsAndRealJpegRoundTrip() {
        assertEquals(320 to 180, thumbnailSize(3840, 2160))
        assertEquals(1 to 320, thumbnailSize(1, 25_000))
        assertEquals(32 to 20, thumbnailSize(32, 20))
        assertThrows(IllegalArgumentException::class.java) { thumbnailSize(Int.MAX_VALUE, 3) }
        assertThrows(IllegalArgumentException::class.java) { thumbnailSize(32000, 32000) }
        val source = createBitmap(320, 180).also { it.eraseColor(Color.rgb(30, 100, 200)) }
        val frame = ThumbnailFrame()
        frame.write(ByteArray(THUMBNAIL_BYTES + 4))
        frame.write(1)
        frame.write(ByteArray(THUMBNAIL_BYTES))
        assertEquals(THUMBNAIL_BYTES + 4, frame.size())
        assertTrue(frame.encode(source))
        val input = wire { frame.writeTo(this) }
        val jpeg = input.readNBytes(input.readInt())
        assertEquals(-1, input.read())
        assertTrue(jpeg.size <= THUMBNAIL_BYTES)
        val decoded = checkNotNull(decodeThumbnail(jpeg))
        assertEquals(320, decoded.width)
        assertEquals(180, decoded.height)
        assertTrue(Color.blue(decoded.getPixel(10, 10)) > 150)
        assertTrue(frame.encode(createBitmap(30, 60)))
        val smaller = wire { frame.writeTo(this) }
        assertEquals(60, decodeThumbnail(smaller.readNBytes(smaller.readInt()))?.height)
        assertEquals(-1, smaller.read())
        fun encoded(b: Bitmap, fmt: Bitmap.CompressFormat) = ByteArrayOutputStream().use {
            assertTrue(b.compress(fmt, 80, it))
            it.toByteArray()
        }
        assertNull(decodeThumbnail(encoded(createBitmap(321, 20), Bitmap.CompressFormat.JPEG)))
        assertNull(decodeThumbnail(encoded(source, Bitmap.CompressFormat.PNG)))
        assertNull(decodeThumbnail(byteArrayOf(-1, -40, 0, 0)))
        assertNull(decodeThumbnail(ByteArray(THUMBNAIL_BYTES + 1)))
    }

    @Test fun sharedCoversRebindHandlesOnlyForTheSameDirectoryRouteAndVersion() {
        val pool = FolderThumbnailPool()
        fun cache(path: String, route: String = "LAN") =
            FolderArtwork(thumbnails = pool, directory = ThumbnailDirectory(route, path))
        val first = cache("/trip")
        val image = createBitmap(20, 20)
        first.store(photo, MediaVariant.THUMB, image)
        val next = photo.copy(id = "FKT1fresh")
        assertSame(image, cache("/trip").best(next))
        assertNull(cache("/trip").best(next.copy(modified = 43)))
        assertNull(cache("/trip").best(next.copy(size = photo.size + 1)))
        assertNull(cache("/trip").best(next.copy(id = "unavailable")))
        assertNull(cache("/other").best(next))
        assertNull(cache("/trip", "Tailscale").best(next))
        val unversioned = photo.copy(modified = 0L)
        first.store(unversioned, MediaVariant.THUMB, image)
        assertNull(cache("/trip").best(unversioned))
        pool.evictAll()
        assertNull(first.best(photo))
    }

    @Test fun boundedPageCacheBatchesOnlyEligibleMisses() = runBlocking {
        val one = createBitmap(100, 100)
        val cache = FolderArtwork(one.allocationByteCount * 2)
        val visible = List(26) { photo.copy(id = "FKT1$it") } + video + photo.copy(id = "old")
        val requests = mutableListOf<List<FolderItem>>()
        val load: ThumbnailLoader = { items, receive ->
            requests += items
            for (file in items) receive(file, if (file == video) null else one)
        }
        cache.load(visible, load)
        assertEquals(listOf(12, 12, 3), requests.map { it.size })
        assertNull(cache.image(visible[0]))
        assertSame(one, cache.image(visible[25]))
        cache.load(visible.takeLast(4), load)
        assertEquals(3, requests.size)
        cache.load(visible.take(1), load)
        assertEquals(listOf(visible.first()), requests.last())
        assertNull(cache.image(visible[24]))
    }
}
