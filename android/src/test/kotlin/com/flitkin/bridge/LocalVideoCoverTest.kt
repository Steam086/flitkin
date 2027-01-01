package com.flitkin.bridge

import android.content.ContentResolver
import android.content.Context
import android.database.Cursor
import android.database.MatrixCursor
import android.graphics.Bitmap
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.os.CancellationSignal
import android.provider.MediaStore
import android.util.Size
import androidx.core.graphics.createBitmap
import androidx.test.core.app.ApplicationProvider
import java.io.FileDescriptor
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowContentResolver
import org.robolectric.shadows.ShadowMediaMetadataRetriever
import org.robolectric.shadows.util.DataSource

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class LocalVideoCoverTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val docs = LocalDocuments(app).apply { name = "Lake.mp4" }
    private val cache = LocalDirectoryCache(docs.root)
    private val hit = SearchName("/Notes", docs.name, false, docs.bytes.size.toLong(), docs.modified)
    private val movie = hit.localItem(1)
    private val note = FolderItem("local:0", "Map.txt", 56, 15)
    private val preview = createBitmap(1280, 720)

    init {
        PrivateFolders.add(app, docs.root)
        DataSource.setFileDescriptorTransform { _, _ -> "lake" }
        val data = DataSource.toDataSource(FileDescriptor())
        ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_DURATION, "60000")
        ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH, "3840")
        ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT, "2160")
        ShadowMediaMetadataRetriever.addScaledFrame(data, 3_000_000L, 1280, 720, preview)
    }

    private fun listing() = LocalListing(app, docs.root, hit.parent, LocalSnapshot(listOf(note, movie)),
        thumbnails = cache.thumbnails)

    @Test fun returningToParentAfterBrowsingAnotherFullGridReusesBothSetsOfCovers() {
        fun grid(parent: String) = FolderArtwork(thumbnails = cache.thumbnails, directory = ThumbnailDirectory("local", parent))
        val parent = grid("")
        val child = grid("/Notes")
        val items = List(20) { movie.copy(id = "local:$it", name = "Lake$it.mp4") }
        val frame = createBitmap(THUMBNAIL_EDGE, THUMBNAIL_EDGE)
        for (item in items) parent.store(item, MediaVariant.THUMB, frame)
        for (item in items) child.store(item, MediaVariant.THUMB, frame)
        val returned = grid("")
        for (item in items) assertSame(frame, returned.image(item))
        cache.clear()
        assertNull(returned.image(items.first()))
    }

    @Test fun missingSystemCoversNeverOpenVideoEvenWhenVisibleOrInSearch() = runBlocking {
        val list = listing()
        list.artwork.loadWindow(list.window, 0..0, listOf(note), null)
        assertEquals(1, docs.thumbnailRequests)
        assertEquals(0, docs.opens)
        assertNull(list.artwork.image(movie))
        list.artwork.loadWindow(list.window, 1..1, listOf(movie), null)
        assertEquals(2, docs.thumbnailRequests)
        val search = LocalSearchView(app, listOf(LocalDirectory(docs.root)), cache)
        search.loadCovers(listOf(hit), FolderOrder())
        assertEquals(3, docs.thumbnailRequests)
        assertEquals(0, docs.opens)
        assertNull(list.artwork.image(movie))
        assertNull(search.cover(hit))
    }

    @Test
    @Config(shadows = [Covers::class, MediaUris::class])
    fun searchAndGridShareOnlyVersionedMediaStoreCoversWithinTheTree() = runBlocking {
        docs.supportsThumbnail = true
        val search = LocalSearchView(app, listOf(LocalDirectory(docs.root)), cache)
        search.loadCovers(listOf(hit), FolderOrder())
        val frame = checkNotNull(search.cover(hit))
        assertEquals(180, frame.height)
        val grid = listing().artwork
        grid.load(listOf(movie), null)
        assertEquals(34_000L, grid.duration(movie))
        assertSame(frame, grid.image(movie))
        assertEquals(0, docs.opens)
        assertNull(grid.image(movie.copy(modified = hit.modified + 1)))
        assertNull(grid.image(movie.copy(size = hit.size + 1)))
        assertNull(search.cover(hit.copy(parent = "/Other")))
        cache.clear()
        assertNull(search.cover(hit))
        assertNull(grid.image(movie))
    }

    @Implements(MediaStore::class)
    class MediaUris {
        companion object {
            @JvmStatic @Implementation
            fun getMediaUri(context: Context, documentUri: Uri): Uri {
                check(documentUri.authority == "com.android.externalstorage.documents")
                return Uri.parse("content://media/external/file/42")
            }
        }
    }

    @Implements(ContentResolver::class)
    class Covers : ShadowContentResolver() {
        @Implementation override fun query(uri: Uri, projection: Array<out String>, selection: String?,
                                  args: Array<out String>?, order: String?, signal: CancellationSignal?): Cursor? {
            if (uri.authority != "media") return super.query(uri, projection, selection, args, order, signal)
            return MatrixCursor(projection).apply {
                addRow(projection.map { if (it == MediaStore.Video.Media.DURATION) 34_000L else null })
            }
        }

        @Implementation fun loadThumbnail(uri: Uri, size: Size, signal: CancellationSignal): Bitmap {
            signal.throwIfCanceled()
            if (uri.authority == "media") return createBitmap(size.width, 180)
            check(uri.lastPathSegment!!.endsWith("/Lake.mp4"))
            return createBitmap(size.width, size.height / 2)
        }
    }

    @Test
    @Config(shadows = [Covers::class])
    fun idleProviderHitIsReadyWhenVisibleWithoutOpeningVideo() = runBlocking {
        val list = listing()
        list.artwork.loadWindow(list.window, 0..0, listOf(note), null)
        val cover = checkNotNull(list.artwork.image(movie))
        assertEquals(160, cover.height)
        list.artwork.load(listOf(movie), null)
        assertSame(cover, list.artwork.image(movie))
        assertEquals(0, docs.opens)
    }

    @Test
    @Config(shadows = [Covers::class, MediaUris::class])
    fun mediaStoreAlsoSuppliesPhotosWithoutDocumentThumbnailSupport() = runBlocking {
        docs.name = "Lake.jpg"
        val photo = movie.copy(name = docs.name)
        val grid = listing().artwork
        grid.load(listOf(photo), null)
        assertEquals(180, grid.image(photo)?.height)
        assertEquals(0, docs.opens)
    }

    @Test
    @Config(shadows = [MediaUris::class])
    fun unavailableMediaThumbnailFallsBackToDocumentWithoutExtractingAFrame() = runBlocking {
        val grid = listing().artwork
        grid.load(listOf(movie), null)
        assertEquals(1, docs.thumbnailRequests)
        assertNull(grid.image(movie))
        assertEquals(0, docs.opens)
    }

    @Test fun localGridLimitsParallelProviderReadsAndCancelsQueuedFiles() = runBlocking {
        docs.extraFiles = List(7) { "Clip$it.mp4" }
        val snapshot = LocalDirectory(docs.root, SearchName("/Notes", true)).read(app, FolderOrder())
        val list = LocalListing(app, docs.root, "/Notes", snapshot)
        val started = AtomicInteger()
        val cancelled = AtomicInteger()
        val full = CompletableDeferred<Unit>()
        docs.onThumbnail = { signal ->
            val release = CountDownLatch(1)
            signal?.setOnCancelListener { cancelled.incrementAndGet(); release.countDown() }
            if (started.incrementAndGet() == 4) full.complete(Unit)
            release.await(5, TimeUnit.SECONDS)
        }
        val job = launch { list.artwork.loadWindow(list.window, 0..7, list.items, null) }
        try { withTimeout(3000) { full.await() } }
        finally { job.cancelAndJoin() }
        assertEquals(4, started.get())
        assertEquals(4, cancelled.get())
        assertEquals(0, docs.opens)
    }

    @Test
    @Config(shadows = [Covers::class, MediaUris::class])
    fun parallelGridPublishesEveryCoverOnlyInItsOwnTree() = runBlocking {
        docs.extraFiles = List(15) { "Scene$it.mp4" }
        val snapshot = LocalDirectory(docs.root, SearchName("/Notes", true)).read(app, FolderOrder())
        val grid = LocalListing(app, docs.root, "/Notes", snapshot, thumbnails = cache.thumbnails).artwork
        grid.load(snapshot.items, null)
        val reopened = LocalListing(app, docs.root, "/Notes", snapshot, thumbnails = cache.thumbnails).artwork
        val other = LocalListing(app, docs.other, "/Notes", snapshot, thumbnails = cache.thumbnails).artwork
        for (item in snapshot.items) {
            val image = checkNotNull(grid.image(item))
            assertSame(image, reopened.image(item))
            assertNull(other.image(item))
            assertNull(reopened.image(item.copy(modified = 0)))
        }
        assertEquals(0, docs.opens)
    }

    @Test
    @Config(shadows = [Covers::class, MediaUris::class])
    fun providerCoverCanFinishDuringVideoDecode() = runBlocking {
        val started = CompletableDeferred<Unit>()
        val release = CountDownLatch(1)
        DataSource.setFileDescriptorTransform { _, _ ->
            started.complete(Unit)
            check(release.await(5, TimeUnit.SECONDS))
            "lake"
        }
        val viewer = listing().artwork
        val selected = async { viewer.derived(movie, MediaVariant.PREVIEW) }
        try {
            withTimeout(3000) {
                started.await()
                val grid = listing().artwork
                grid.load(listOf(movie), null)
                assertEquals(180, grid.image(movie)?.height)
                assertFalse(selected.isCompleted)
            }
        } finally { release.countDown() }
        assertEquals(MediaStatus.OK, selected.await())
        assertEquals(1, docs.opens)
    }

    @Test fun viewerPreloadsOnlyProviderCoversForAdjacentVideos() = runBlocking {
        val grid = listing().artwork
        grid.loadFilmstrip(listOf(movie), null)
        assertFalse("The viewer must not wait for a skipped video frame", grid.needsPreview(movie))
        grid.prefetchPreviews(listOf(movie)) { fail("Unexpected video preview") }
        assertEquals(1, docs.thumbnailRequests)
        assertEquals(0, docs.opens)
        assertEquals(MediaStatus.OK, grid.derived(movie, MediaVariant.PREVIEW))
        assertSame(preview, grid.best(movie))
        assertEquals(60_000L, grid.duration(movie))
        assertEquals(1, docs.opens)
    }

    @Test fun lostGrantAfterProviderMissNeverOpensTheVideo() = runBlocking {
        docs.onThumbnail = { PrivateFolders.forget(app, docs.root) }
        val grid = listing().artwork
        grid.load(listOf(movie), null)
        assertEquals(1, docs.thumbnailRequests)
        assertEquals(0, docs.opens)
        assertNull(grid.image(movie))
        assertEquals(MediaStatus.STALE, grid.derived(movie, MediaVariant.PREVIEW))
    }

    @Test fun fileChangedDuringExtractionNeverPopulatesTheSharedCache() = runBlocking {
        DataSource.setFileDescriptorTransform { _, _ -> docs.modified++; "lake" }
        val grid = listing().artwork
        assertEquals(MediaStatus.STALE, grid.derived(movie, MediaVariant.PREVIEW))
        assertEquals(1, docs.opens)
        assertNull(grid.image(movie))
        assertNull(listing().artwork.image(movie))
        assertEquals(MediaStatus.STALE, grid.derived(movie, MediaVariant.PREVIEW))
    }

    @Test fun cancelledPreviewDoesNotPublishOrBlockTheNextPreview() = runBlocking {
        val started = CompletableDeferred<Unit>()
        val resume = CountDownLatch(1)
        DataSource.setFileDescriptorTransform { _, _ ->
            started.complete(Unit)
            check(resume.await(4, TimeUnit.SECONDS))
            "lake"
        }
        val list = listing()
        val job = launch { list.artwork.derived(movie, MediaVariant.PREVIEW) }
        try {
            withTimeout(5000) { started.await() }
            job.cancel()
        } finally { resume.countDown() }
        job.join()
        assertNull(list.artwork.image(movie))
        assertEquals(MediaStatus.OK, list.artwork.derived(movie, MediaVariant.PREVIEW))
        assertSame(preview, list.artwork.best(movie))
        assertEquals(2, docs.opens)
    }
}
