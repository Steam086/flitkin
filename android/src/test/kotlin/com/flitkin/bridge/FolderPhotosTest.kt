package com.flitkin.bridge

import androidx.compose.runtime.*
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.graphics.createBitmap
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FolderPhotosTest {
    @get:Rule val rule = createComposeRule()
    private val files = listOf("z.PNG", "video.mp4", "manual.pdf", "b.webp", "big.jpg", "dir.png", "a.jpeg")
        .mapIndexed { i, name -> FolderItem("id$i", name, when (i) {
            4 -> (16L shl 20) + 1
            5 -> -1L
            else -> 1024L
        }, 0) }
    private val bitmap = createBitmap(320, 180)
    private val calls = mutableListOf<String>()
    private var showing by mutableStateOf(true)

    private fun show(
        page: FolderPage = FolderPage("Tailscale", files), index: Int = 3,
        read: suspend (Int) -> FolderPage = { error("unexpected batch") },
        fetch: suspend (FolderItem) -> Unit = {}
    ) {
        val window = FolderWindow(page)
        rule.setContent {
            BridgeTheme {
                if (showing) FolderMediaViewer(window, index, read, { item, _ ->
                    calls.add(item.name)
                    fetch(item)
                    bitmap
                }, remember { FolderArtwork() }, { _, _ -> }, true, false, {}) { showing = false }
            }
        }
        settle()
    }

    private fun settle() {
        rule.waitForIdle()
        rule.mainClock.advanceTimeBy(500)
        rule.waitForIdle()
    }

    private fun photo(name: String) = rule.onNodeWithContentDescription(name).assertIsDisplayed()

    @Test fun newlyResolvedHandlesShowTheirOwnThumbnailBeforeDelayedHighResolution() {
        val pool = FolderThumbnailPool()
        val source = ThumbnailDirectory("LAN", "/Ocean")
        val images = listOf(files[0], files[3]).mapIndexed { index, item ->
            item.copy(id = "FKT1photo$index", modified = 42)
        }
        val grid = FolderArtwork(thumbnails = pool, directory = source)
        val covers = images.map { createBitmap(40, 40) }
        images.forEachIndexed { index, image -> grid.store(image, MediaVariant.THUMB, covers[index]) }
        val fresh = images.map { it.copy(id = it.id + "next") }
        val cache = FolderArtwork(thumbnails = pool, directory = source)
        val window = FolderWindow(FolderPage("LAN", fresh))
        val release = CompletableDeferred<Unit>()
        rule.setContent {
            BridgeTheme {
                FolderMediaViewer(window, 0, { error("no next page") }, { item, _ ->
                    calls.add(item.name)
                    release.await()
                    bitmap
                }, cache, { _, _ -> }, true, false, {}) {}
            }
        }
        try {
            settle()
            assertSame(covers[0], cache.best(fresh[0]))
            photo(images[0].name).performTouchInput { swipeLeft() }
            settle()
            photo(images[1].name)
            assertSame(covers[1], cache.best(fresh[1]))
            assertEquals(images.map { it.name }, calls)
        } finally { release.complete(Unit) }
        settle()
        assertSame(bitmap, cache.best(fresh[1]))
    }

    @Test fun swipeInDisplayOrderAndPanOnlyWhenZoomed() {
        show()
        rule.onNodeWithText("3 / 4").assertIsDisplayed()
        assertEquals(listOf("b.webp"), calls)
        photo("b.webp").performTouchInput { doubleClick() }
        settle()
        photo("b.webp").performTouchInput { swipeLeft() }
        settle()
        assertEquals(listOf("b.webp"), calls)
        photo("b.webp").performTouchInput { doubleClick() }
        settle()
        photo("b.webp").performTouchInput { swipeLeft() }
        settle()
        photo("a.jpeg").performTouchInput { swipeLeft() }
        settle()
        rule.onNodeWithText("4 / 4").assertIsDisplayed()
        photo("a.jpeg").performTouchInput { swipeRight() }
        settle()
        photo("b.webp").performTouchInput { swipeRight() }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.play_named, "video.mp4")).assertIsDisplayed().performTouchInput {
            swipe(center, center + androidx.compose.ui.geometry.Offset(250f, 0f), 200)
        }
        settle()
        photo("z.PNG")
        rule.onNodeWithText("1 / 4").assertIsDisplayed()
        assertEquals(listOf("b.webp", "a.jpeg", "z.PNG"), calls)
    }

    @Test fun videoWithCachedGridThumbnailDefersUpgradeAndNeighborPrefetch() {
        val movie = files[1].copy(id = "FKT1movie", modified = 42)
        val neighbor = files[0].copy(id = "FKT1neighbor", modified = 42)
        val window = FolderWindow(FolderPage(HistoryValue.LAN.stored, listOf(movie, neighbor), media = true))
        val requested = mutableListOf<Pair<MediaVariant, List<FolderItem>>>()
        val thumb = createBitmap(80, 60)
        val cache = FolderArtwork(media = { items, variant, publish ->
            requested.add(variant to items)
            items.forEach {
                publish(it, MediaHeader(MediaStatus.OK, it == movie, width = 320, height = 180), bitmap)
            }
        })
        cache.store(movie, MediaVariant.THUMB, thumb)
        rule.setContent {
            BridgeTheme {
                FolderMediaViewer(window, 0, { error("no batch") }, { _, _ -> error("no original") },
                    cache, { _, _ -> error("no legacy") }, true, false, {}) {}
            }
        }
        rule.waitForIdle()
        rule.mainClock.advanceTimeBy(250)
        rule.waitForIdle()
        assertTrue("Expected cached video thumbnail to defer network upgrade, got $requested", requested.isEmpty())
        assertSame(thumb, cache.best(movie))
        rule.mainClock.advanceTimeBy(900)
        rule.waitForIdle()
        assertTrue(requested.any { it.first == MediaVariant.PREVIEW && movie in it.second })
        assertTrue(requested.any { it.first == MediaVariant.PREVIEW && neighbor in it.second })
        assertSame(bitmap, cache.best(movie))
        assertSame(bitmap, cache.best(neighbor))
    }

    @Test fun playCancelsPreviewAndFilmstripBeforeInvokingPlayback() {
        val movie = files[1].copy(id = "FKT1movie")
        val neighbor = files[0].copy(id = "FKT1neighbor")
        val window = FolderWindow(FolderPage("LAN", listOf(movie, neighbor)))
        val jobs = mutableMapOf<FolderItem, Job>()
        var played = false
        rule.setContent {
            BridgeTheme {
                FolderMediaViewer(window, 0, { error("no batch") }, { _, _ -> error("no original") },
                    remember { FolderArtwork() }, { batch, _ ->
                        jobs[batch.single()] = currentCoroutineContext().job
                        awaitCancellation()
                    }, true, false, play = {
                        assertTrue(jobs.values.all { it.isCancelled })
                        played = true
                    }) {}
            }
        }
        settle()
        assertEquals(setOf(movie, neighbor), jobs.keys)
        assertTrue(jobs.values.all { it.isActive })
        rule.onNodeWithContentDescription(tr(R.string.play_named, movie.name)).performClick()
        assertTrue(played)
    }

    @Test fun localPrefetchIsSerialAndCancelledOnClose() {
        var cancelled = false
        show(FolderPage(HistoryValue.LAN.stored, files)) {
            if (it.name == "a.jpeg") try { awaitCancellation() } finally { cancelled = true }
        }
        photo("b.webp")
        assertEquals(listOf("b.webp", "a.jpeg"), calls)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        settle()
        assertTrue(cancelled)
    }

    @Test fun swipeAcrossBatchesSkipsNonImagesAndReturnsToOriginal() {
        val text = FolderItem("text", "notes.txt", 10, 0)
        val batch = List(FOLDER_PAGE_SIZE) { text.copy(id = "txt$it") }
        val first = FolderPage("Tailscale", batch.dropLast(1) + files[0], true,
            token = "snapshot", total = FOLDER_PAGE_SIZE * 2 + 2)
        val reads = mutableListOf<Int>()
        show(first, FOLDER_PAGE_SIZE - 1, read = { start ->
            reads.add(start)
            if (start == FOLDER_PAGE_SIZE) first.copy(items = batch)
            else first.copy(items = listOf(files[3], files[6]), more = false)
        })
        assertTrue(reads.isEmpty())
        photo("z.PNG").performTouchInput { swipeLeft() }
        settle()
        assertEquals(listOf(128, 256), reads)
        rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, "z.PNG")).assertIsDisplayed()
        photo("b.webp").performTouchInput { swipeRight() }
        settle()
        photo("z.PNG")
        assertEquals(listOf(128, 256), reads)
    }

    @Test fun lanBoundaryPreloadsVideoCoverAndKeepsPageAfterPlayback() {
        val movie = files[1].copy(id = "FKT1m")
        val photo = files[0].copy(id = "FKT1p")
        val text = List(127) { FolderItem("n$it", "note.txt", 17, 0) }
        val first = FolderPage(HistoryValue.LAN.stored, text + photo, true, token = "snapshot", total = 129, media = true)
        val window = FolderWindow(first)
        val reads = mutableListOf<Int>()
        val played = mutableListOf<FolderItem>()
        val saves = mutableListOf<Pair<Int, FolderItem>>()
        var paused by mutableStateOf(false)
        val cache = FolderArtwork(media = { items, variant, publish ->
            assertEquals(MediaVariant.PREVIEW, variant)
            val item = items.single()
            calls.add(item.name)
            publish(item, MediaHeader(MediaStatus.OK, item == movie, width = 320, height = 180,
                duration = if (item == movie) 83000 else 0), bitmap)
        })
        rule.setContent {
            BridgeTheme {
                FolderMediaViewer(window, 127, { offset ->
                    reads.add(offset)
                    first.copy(items = listOf(movie), more = false)
                }, { _, _ -> error("must not fetch originals") }, cache, { _, _ -> error("legacy request") },
                    true, paused, { played.add(it); paused = true },
                    saveGallery = { index, item -> saves.add(index to item) }) {}
            }
        }
        settle()
        assertEquals(listOf(photo.name, movie.name), calls)
        assertEquals(listOf(128), reads)
        assertTrue(played.isEmpty())
        assertNull(window[128])
        rule.onNodeWithContentDescription(tr(R.string.more_actions, photo.name)).performClick()
        rule.onNodeWithText(tr(R.string.save_gallery)).performClick()
        assertEquals(listOf(127 to photo), saves)
        photo(photo.name).performTouchInput { swipeLeft() }
        settle()
        rule.onNodeWithText("01:23").assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, movie.name)).performClick()
        rule.onNodeWithText(tr(R.string.save_gallery)).performClick()
        assertEquals(listOf(127 to photo, 128 to movie), saves)
        rule.onNodeWithContentDescription(tr(R.string.play_named, movie.name)).performClick()
        settle()
        assertEquals(listOf(movie), played)
        rule.runOnIdle { paused = false }
        settle()
        rule.onNodeWithText(tr(R.string.directory_position, 129, 129)).assertIsDisplayed()
        assertEquals(listOf(photo.name, movie.name), calls)
        assertEquals(listOf(128), reads)
    }

    @Test fun remotePreviewStartsWithGridImageAndOnlyZoomRequestsDetail() {
        val image = files[0].copy(name = "large.heif", id = "FKT1p", size = 21L shl 20)
        val movie = files[1].copy(id = "FKT1m")
        val window = FolderWindow(FolderPage("Tailscale", listOf(image, movie), media = true))
        val variants = mutableListOf<MediaVariant>()
        val release = CompletableDeferred<Unit>()
        val cache = FolderArtwork(media = { items, variant, publish ->
            assertEquals(listOf(image), items)
            variants.add(variant)
            release.await()
            publish(image, MediaHeader(MediaStatus.OK, false, 3600, 2400, 640, 360), createBitmap(640, 360))
        })
        cache.store(image, MediaVariant.THUMB, bitmap)
        rule.setContent {
            BridgeTheme {
                FolderMediaViewer(window, 0, { error("no batch") }, { _, _ -> error("no original") },
                    cache, { _, _ -> error("no legacy artwork") }, false, false, { error("autoplay") }) {}
            }
        }
        settle()
        photo(image.name)
        assertSame(bitmap, cache.best(image))
        rule.runOnIdle { release.complete(Unit) }
        settle()
        assertEquals(listOf(MediaVariant.PREVIEW), variants)
        photo(image.name).performTouchInput { doubleClick() }
        settle()
        assertEquals(listOf(MediaVariant.PREVIEW, MediaVariant.DETAIL), variants)
        photo(image.name).performTouchInput { swipeLeft() }
        settle()
        photo(image.name)
        photo(image.name).performTouchInput { doubleClick() }
        settle()
        photo(image.name).performTouchInput { swipeLeft() }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.play_named, movie.name)).assertIsDisplayed()
        assertEquals(2, variants.size)
    }

    @Test fun movingToAnInFlightNeighborReusesTheSameDownload() {
        val release = CompletableDeferred<Unit>()
        show(FolderPage(HistoryValue.LAN.stored, files)) { if (it.name == "a.jpeg") release.await() }
        photo("b.webp").performTouchInput { swipeLeft() }
        settle()
        rule.runOnIdle { release.complete(Unit) }
        settle()
        photo("a.jpeg")
        assertEquals(1, calls.count { it == "a.jpeg" })
    }

    @Test fun endOfDirectoryWithNoMorePhotosStopsAtLastImage() {
        val items = List(FOLDER_PAGE_SIZE) { files[1].copy(id = "movie$it") }.dropLast(1) + files[0]
        val first = FolderPage("Tailscale", items, true, token = "snapshot", total = items.size + 1)
        var reads = 0
        show(first, items.lastIndex, read = {
            reads++
            first.copy(items = listOf(files[2]), more = false)
        })
        repeat(2) {
            photo("z.PNG").performTouchInput { swipeLeft() }
            settle()
        }
        photo("z.PNG")
        assertEquals(1, reads)
        assertEquals(listOf("z.PNG"), calls)
    }

    @Test fun changedSnapshotCannotSupplyTheNextImage() {
        val items = List(FOLDER_PAGE_SIZE) { files[1].copy(id = "movie$it") }.dropLast(1) + files[0]
        val first = FolderPage("Tailscale", items, true, token = "snapshot", total = items.size + 1)
        show(first, items.lastIndex, read = {
            first.copy(items = listOf(files[3]), token = "different", more = false)
        })
        photo("z.PNG").performTouchInput { swipeLeft() }
        settle()
        rule.onNodeWithText(tr(R.string.retry)).assertIsDisplayed()
        assertEquals(listOf("z.PNG"), calls)
    }

    @Test fun failedImageCanRetryWithoutClosingTheViewer() {
        show { if (calls.size == 1) throw FolderError(UiMessage { "offline" }) }
        rule.onNodeWithText(tr(R.string.retry)).performClick()
        settle()
        photo("b.webp")
        assertEquals(2, calls.size)
    }
}
