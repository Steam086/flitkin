package com.flitkin.bridge

import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.graphics.createBitmap
import kotlinx.coroutines.CompletableDeferred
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
class FolderPrefetchTest {
    @get:Rule val rule = createComposeRule()
    private val photos = List(10) { FolderItem("FKT1p$it", "ocean$it.jpg", 25000, 77) }
    private val thumb = createBitmap(48, 24)
    private val preview = createBitmap(640, 320)
    private val requests = mutableListOf<Pair<MediaVariant, List<FolderItem>>>()
    private val release = CompletableDeferred<Unit>()
    private lateinit var cache: FolderArtwork

    private fun show(items: List<FolderItem> = photos, index: Int = 0, next: List<FolderItem> = emptyList(),
                     hold: FolderItem? = null, conserve: Boolean = false, covers: Boolean = true, local: Boolean = false,
                     route: String = "LAN", cover: suspend (FolderItem) -> MediaStatus = { MediaStatus.OK }) {
        val directory = if (local) ThumbnailDirectory("local", "") else null
        val page = FolderPage(directory?.route ?: route, items, next.isNotEmpty(), token = "version",
            total = items.size + next.size, media = true)
        val window = FolderWindow(page, localItems = items.takeIf { local })
        cache = FolderArtwork(directory = directory, conserve = { conserve }, media = { batch, variant, publish ->
            requests.add(variant to batch)
            for (item in batch) {
                if (item == hold && variant == MediaVariant.PREVIEW) release.await()
                if (variant == MediaVariant.THUMB) {
                    val status = cover(item)
                    publish(item, MediaHeader(status, !item.photo), thumb.takeIf { status == MediaStatus.OK })
                } else if (!item.photo) publish(item, MediaHeader(MediaStatus.UNSUPPORTED, true), null)
                else publish(item, MediaHeader(MediaStatus.OK, false), preview)
            }
        })
        rule.setContent {
            BridgeTheme {
                FolderMediaViewer(window, index, { start ->
                    assertEquals(128, start)
                    page.copy(items = next, more = false)
                }, { _, _ -> error("no originals") }, cache, { _, _ -> error("no legacy") }, covers, false, {}) {}
            }
        }
        rule.waitForIdle()
    }

    private fun settle() {
        rule.mainClock.advanceTimeBy(650)
        rule.waitForIdle()
    }

    private fun photo(index: Int) = rule.onNodeWithContentDescription(photos[index].name)

    private fun thumbnail(index: Int) = rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, photos[index].name))

    private fun covers() = requests.filter { it.first == MediaVariant.THUMB }.flatMap { it.second }

    @Test fun visibleCoversOnBothSidesLoadBeforeTheMainPhotoEvenOverTailscale() {
        val movie = FolderItem("FKT1m", "lake.mp4", 2400, 42)
        val items = photos.toMutableList().apply { set(3, movie) }
        show(items, 4, hold = photos[4], route = "Tailscale")
        try {
            settle()
            assertEquals(listOf(items[5], movie), covers().take(2))
            assertEquals(items.take(9).filterNot { it == photos[4] }.toSet(), covers().toSet())
            covers().forEach { assertSame(thumb, cache.image(it)) }
            assertNull(cache.best(photos[4]))
        } finally { release.complete(Unit) }
        settle()
        assertEquals(listOf(photos[4]), requests.filter { it.first == MediaVariant.PREVIEW }.flatMap { it.second })
    }

    @Test fun draggingTheStripKeepsOverlappingWorkAndLoadsNewVideosBeforeRelease() {
        val movie = FolderItem("FKT1m", "lake.mp4", 2400, 42)
        val gate = CompletableDeferred<Unit>()
        show(photos.take(6) + movie + photos.drop(7), route = "Tailscale") {
            if (it == photos[1]) gate.await()
            MediaStatus.OK
        }
        settle()
        thumbnail(0).performTouchInput {
            down(center)
            moveTo(center.copy(x = center.x - 160f), 200)
        }
        settle()
        rule.runOnIdle { gate.complete(Unit) }
        settle()
        assertSame(thumb, cache.image(movie))
        assertEquals(1, covers().count { it == photos[1] })
        assertEquals(listOf(MediaVariant.PREVIEW to photos.take(1)), requests.filter { it.first != MediaVariant.THUMB })
        thumbnail(0).performTouchInput { up() }
        settle()
        thumbnail(3).assertIsSelected()
        photo(3).assertIsDisplayed()
    }

    @Test fun stalledCoverDoesNotHoldUpTheMainPhotoOrItsNeighbors() {
        show(index = 4) {
            if (it == photos[5]) release.await()
            MediaStatus.OK
        }
        try {
            settle()
            assertTrue(photos[5] in covers())
            assertSame(preview, cache.best(photos[5]))
            photo(4).performTouchInput { swipeLeft() }
            settle()
            photo(5).assertIsDisplayed()
            photo(5).performTouchInput { swipeRight() }
            settle()
            photo(4).assertIsDisplayed()
        } finally { release.complete(Unit) }
    }

    @Test fun hidingTheStripCancelsItsBatchAndShowingItOnlyFillsGaps() {
        var cancelled = false
        show(route = "Tailscale") {
            if (it == photos[2] && !cancelled) {
                try { release.await() } finally { cancelled = true }
            }
            MediaStatus.OK
        }
        settle()
        assertSame(thumb, cache.image(photos[1]))
        photo(0).performTouchInput { click() }
        settle()
        assertTrue(cancelled)
        assertNull(cache.image(photos[2]))
        photo(0).performTouchInput { click() }
        settle()
        assertEquals(photos.subList(2, 5), requests.last().second)
        assertSame(thumb, cache.image(photos[2]))
    }

    @Test fun filmstripRetriesOnlyTransientGapsWithoutWaitingForASwipe() {
        show(route = "Tailscale") {
            when (it) {
                photos[1] -> if (covers().count { item -> item == it } == 1) MediaStatus.BUSY else MediaStatus.OK
                photos[2] -> MediaStatus.UNSUPPORTED
                photos[3] -> MediaStatus.DECODE_FAILED
                else -> MediaStatus.OK
            }
        }
        rule.mainClock.advanceTimeBy(3000)
        rule.waitForIdle()
        assertSame(thumb, cache.image(photos[1]))
        assertEquals(listOf(2, 1, 3, 1), (1..4).map { i -> covers().count { it == photos[i] } })
    }

    @Test fun filmstripFollowsSelectionAndDoesNotStartSpeculativeReads() {
        show(index = 3, conserve = true)
        settle()
        val midpoint = photo(3).fetchSemanticsNode().boundsInRoot.center.x
        assertEquals(midpoint, thumbnail(3).assertIsSelected().fetchSemanticsNode().boundsInRoot.center.x, 1f)
        thumbnail(5).performClick()
        settle()
        photo(5).assertIsDisplayed()
        assertEquals(midpoint, thumbnail(5).assertIsSelected().fetchSemanticsNode().boundsInRoot.center.x, 1f)
        thumbnail(5).performTouchInput { swipe(center, center.copy(x = center.x - 105f), 300) }
        settle()
        photo(7).assertIsDisplayed()
        thumbnail(7).assertIsSelected()
        assertEquals(listOf(3, 5, 7).map { MediaVariant.PREVIEW to listOf(photos[it]) },
            requests.filter { it.first != MediaVariant.THUMB })
        assertEquals(photos.toSet() - photos[3], covers().toSet())
        assertEquals(covers().distinct(), covers())
    }

    @Test fun singleTapHidesControlsAcrossSwipesWithoutResizingTheImage() {
        show()
        settle()
        val before = photo(0).getUnclippedBoundsInRoot()
        photo(0).performTouchInput { click() }
        settle()
        val close = rule.onNodeWithContentDescription(tr(R.string.close_preview))
        close.assertDoesNotExist()
        thumbnail(0).assertDoesNotExist()
        val after = photo(0).getUnclippedBoundsInRoot()
        assertEquals(before.left, after.left)
        assertEquals(before.right, after.right)
        assertEquals(before.top, after.top)
        assertEquals(before.bottom.value, after.bottom.value, 1f)
        photo(0).performTouchInput { swipeLeft() }
        settle()
        close.assertDoesNotExist()
        photo(1).performTouchInput { click() }
        settle()
        close.assertIsDisplayed()
        thumbnail(1).assertIsSelected()
    }

    @Test fun doubleTapAnimatesTowardTheTouchedPointAndBackWithoutTogglingControls() {
        show(items = photos.take(1))
        settle()
        thumbnail(0).assertDoesNotExist()
        fun left() = photo(0).getUnclippedBoundsInRoot().left.value
        val initial = left()
        rule.mainClock.autoAdvance = false
        try {
            photo(0).performTouchInput { doubleClick(center.copy(x = width * .7f)) }
            rule.mainClock.advanceTimeBy(96)
            val halfway = left()
            rule.mainClock.advanceTimeBy(350)
            val enlarged = left()
            assertTrue("$initial -> $halfway -> $enlarged", enlarged < halfway && halfway < initial)
            assertEquals(-1.25f * photo(0).fetchSemanticsNode().boundsInRoot.width, enlarged, 2f)
            rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertIsDisplayed()
            photo(0).performTouchInput { doubleClick() }
            rule.mainClock.advanceTimeBy(96)
            assertTrue(left() > enlarged && left() < initial)
            rule.mainClock.advanceTimeBy(350)
            assertEquals(initial, left(), 1f)
        } finally { rule.mainClock.autoAdvance = true }
    }

    @Test fun togglingControlsPreservesTheZoomedViewport() {
        show()
        settle()
        photo(0).performTouchInput { doubleClick(center.copy(x = width * .65f)) }
        settle()
        val left = photo(0).getUnclippedBoundsInRoot().left.value
        assertTrue(left < 0)
        photo(0).performTouchInput { click() }
        settle()
        thumbnail(0).assertDoesNotExist()
        assertEquals(left, photo(0).getUnclippedBoundsInRoot().left.value, 1f)
    }

    @Test fun filmstripJumpsAcrossResolvedPagesAndBackWithoutLosingTheSelection() {
        val notes = List(127) { FolderItem("n$it", "note$it.txt", 44, 34) }
        show(notes + photos[0], 127, photos.drop(1))
        settle()
        thumbnail(2).performClick()
        settle()
        thumbnail(2).assertIsSelected()
        photo(2).assertIsDisplayed()
        thumbnail(0).performClick()
        settle()
        thumbnail(0).assertIsSelected()
        photo(0).assertIsDisplayed()
        assertEquals(1, requests.count { it.first == MediaVariant.PREVIEW && photos[2] in it.second })
    }

    @Test fun photoUsesDialogWidthAndKeepsCloseReachable() {
        show(conserve = true)
        settle()
        val dialog = rule.onNode(isDialog()).fetchSemanticsNode().boundsInRoot
        val bounds = photo(0).fetchSemanticsNode().boundsInRoot
        assertTrue(dialog.width > 0)
        assertEquals(dialog.left, bounds.left, 1f)
        assertEquals(dialog.right, bounds.right, 1f)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertIsDisplayed().assertHasClickAction()
    }

    private fun dragLeft() {
        photo(0).performTouchInput {
            down(center.copy(x = width * .92f))
            moveTo(center.copy(x = width * .78f), 8L)
            moveTo(center.copy(x = width * .48f), 8L)
            moveTo(center.copy(x = width * .16f), 8L)
        }
    }

    @Test fun localVideoDragOnlyRequestsACoverUntilSelectionSettles() {
        val movie = FolderItem("local:1", "Lake.mp4", 2400, 77)
        show(listOf(photos[0].copy(id = "local:0"), movie), local = true)
        dragLeft()
        settle()
        fun variants() = requests.filter { movie in it.second }.map { it.first }
        assertTrue(MediaVariant.THUMB in variants())
        assertFalse(MediaVariant.PREVIEW in variants())
        photo(0).performTouchInput { up() }
        settle()
        assertEquals(1, variants().count { it == MediaVariant.PREVIEW })
    }

    @Test fun dragResolvesBoundaryBeforeReleaseWithoutWaitingForIdle() {
        val prefix = List(127) { FolderItem("n$it", "note$it.txt", 44, 34) }
        show(prefix + photos[0], 127, listOf(photos[1]))
        rule.mainClock.advanceTimeBy(16)
        assertEquals(listOf(MediaVariant.PREVIEW to listOf(photos[0])), requests)
        dragLeft()
        settle()
        assertSame(preview, cache.best(photos[1]))
        photo(0).performTouchInput { up() }
        settle()
        photo(1).assertIsDisplayed()
        assertEquals(1, requests.count { it.first == MediaVariant.PREVIEW && photos[1] in it.second })
    }

    @Test fun coldSwipeAcrossPageHasACoverBeforeDelayedPreview() {
        val prefix = List(127) { FolderItem("n$it", "note$it.txt", 44, 34) }
        show(prefix + photos[0], 127, listOf(photos[1]), hold = photos[1])
        assertEquals(listOf(MediaVariant.PREVIEW to photos.take(1)), requests)
        dragLeft()
        settle()
        assertSame(thumb, cache.best(photos[1]))
        photo(0).performTouchInput { up() }
        settle()
        photo(1).assertIsDisplayed()
        rule.runOnIdle { release.complete(Unit) }
        settle()
        assertSame(preview, cache.best(photos[1]))
        assertEquals(listOf(MediaVariant.PREVIEW, MediaVariant.THUMB),
            requests.filter { photos[1] in it.second }.map { it.first })
    }

    @Test fun delayedFirstPreviewOnNextPageDoesNotTrapThePagerAtTheBoundary() {
        val prefix = List(127) { FolderItem("n$it", "note$it.txt", 44, 34) }
        show(prefix + photos[0], 127, photos.subList(1, 4), hold = photos[1])
        settle()
        photo(0).performTouchInput { swipeLeft() }
        settle()
        photo(1).assertIsDisplayed().performTouchInput { swipeLeft() }
        settle()
        photo(2).assertIsDisplayed()
        assertSame(thumb, cache.best(photos[2]))
        rule.runOnIdle { release.complete(Unit) }
        settle()
        assertSame(preview, cache.best(photos[2]))
        assertEquals(1, requests.count { it.first == MediaVariant.PREVIEW && photos[1] in it.second })
    }

    @Test fun nearbyThumbRemainsVisibleWhileBatchIsInFlightAndUpgradesOnce() {
        show(hold = photos[1])
        settle()
        assertSame(thumb, cache.best(photos[1]))
        photo(0).performTouchInput { swipeLeft() }
        settle()
        photo(1).assertIsDisplayed()
        rule.onAllNodes(hasProgressBarRangeInfo(ProgressBarRangeInfo.Indeterminate)).fetchSemanticsNodes()
            .forEach { assertTrue(it.boundsInRoot.isEmpty) }
        rule.runOnIdle { release.complete(Unit) }
        settle()
        assertSame(preview, cache.best(photos[1]))
        assertEquals(1, requests.count { it.first == MediaVariant.PREVIEW && photos[1] in it.second })
    }

    @Test fun filmstripCanReachTheNextPageBeyondThePreviewWindow() {
        val prefix = List(124) { FolderItem("n$it", "note$it.txt", 44, 34) }
        show(prefix + photos.take(4), 124, photos.drop(4))
        settle()
        thumbnail(4).assertIsDisplayed()
        assertSame(thumb, cache.image(photos[4]))
        assertNull(cache.image(photos[5]))
        assertTrue(requests.filter { it.first == MediaVariant.PREVIEW }.all { photos[4] !in it.second })
    }

    @Test fun nearestPreviewsShareTheFirstBatchAcrossThePageBreak() {
        val prefix = List(126) { FolderItem("n$it", "note$it.txt", 44, 34) }
        show(prefix + photos.take(2), 127, photos.drop(2))
        settle()
        assertEquals(listOf(listOf(photos[1]), listOf(photos[2], photos[0]), photos.subList(3, 5)),
            requests.filter { it.first == MediaVariant.PREVIEW }.map { it.second })
        for (i in 0..4) assertSame(preview, cache.best(photos[i]))
        assertSame(thumb, cache.best(photos[5]))
        assertNull(cache.best(photos.last()))
        assertTrue(requests.all { (v, batch) -> batch.size <= v.count })
    }

    @Test fun openingAtTheStartKeepsForwardPreviewsInOneBatch() {
        show(covers = false)
        settle()
        assertEquals(listOf(MediaVariant.PREVIEW to photos.take(1), MediaVariant.PREVIEW to photos.subList(1, 4)), requests)
    }

    @Test fun unsupportedSelectedMovieDoesNotStopPhotoPrefetch() {
        show(listOf(FolderItem("FKT1m", "clip.avi", 1000, 42)) + photos)
        settle()
        assertSame(preview, cache.best(photos[0]))
    }

    @Test fun withoutCoversBothNeighborsAreReadyBeforeMoreDistantPreviews() {
        show(index = 4, hold = photos[6], covers = false)
        settle()
        assertSame(preview, cache.best(photos[5]))
        assertSame(preview, cache.best(photos[3]))
        assertNull(cache.best(photos[6]))
        photo(4).performTouchInput { swipeRight() }
        settle()
        photo(3).assertIsDisplayed()
        assertEquals(1, requests.count { photos[3] in it.second })
        assertTrue(MediaVariant.PREVIEW to listOf(photos[2], photos[1], photos[0]) in requests)
        assertTrue(requests.all { it.first == MediaVariant.PREVIEW })
    }

    @Test fun firstBatchFrameIsUsableBeforeTheTailAndReversingReprioritizes() {
        show(index = 4, hold = photos[3])
        settle()
        assertSame(preview, cache.best(photos[5]))
        assertSame(thumb, cache.best(photos[6]))
        photo(4).performTouchInput { swipeLeft() }
        settle()
        photo(5).assertIsDisplayed()
        photo(5).performTouchInput { swipeRight() }
        settle()
        photo(4).assertIsDisplayed()
        assertTrue(MediaVariant.PREVIEW to listOf(photos[3], photos[2], photos[1]) in requests)
        assertEquals(1, requests.count { it.first == MediaVariant.PREVIEW && photos[5] in it.second })
        assertSame(preview, cache.best(photos[4]))
        assertSame(thumb, cache.best(photos[6]))
    }

    @Test fun reverseThumbnailIsReadyEvenIfTheForwardPreviewBatchStalls() {
        show(index = 4, hold = photos[5])
        settle()
        assertSame(thumb, cache.best(photos[3]))
        assertSame(thumb, cache.best(photos[2]))
        assertEquals(1, requests.count { it.first == MediaVariant.THUMB })
    }

    @Test fun conservingOnlyLoadsTheCurrentPreviewAndVisibleCovers() {
        show(conserve = true)
        settle()
        assertEquals(listOf(MediaVariant.PREVIEW to photos.take(1), MediaVariant.THUMB to photos.subList(1, 5)), requests)
    }

    @Test fun disabledCoversDoNotFetchThumbnailsOrMovieFrames() {
        val movie = FolderItem("FKT1m", "clip.mp4", 1000, 42)
        show(photos.take(1) + movie + photos.drop(1), covers = false)
        settle()
        thumbnail(0).assertDoesNotExist()
        assertTrue(requests.all { (v, batch) -> v == MediaVariant.PREVIEW && movie !in batch })
        assertSame(preview, cache.best(photos[1]))
    }
}
