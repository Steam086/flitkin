package com.flitkin.bridge

import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import androidx.core.graphics.createBitmap
import java.net.SocketException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.awaitCancellation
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
class FolderCoverRecoveryTest {
    @get:Rule val rule = createComposeRule()
    private val photos = List(129) { FolderItem("FKT1p$it", "beach$it.jpg", 1250, 42) }
    private val bitmap = createBitmap(80, 40)
    private val batches = mutableListOf<List<Int>>()
    private val reads = mutableListOf<Int>()
    private val paused = mutableStateOf(false)
    private val checking = mutableStateOf(false)
    private lateinit var cache: FolderArtwork

    private fun show(start: Int = 0, count: Int = 6, route: String = "LAN", conserve: Boolean = false,
                     columns: Int = 2, legacy: ThumbnailLoader? = null,
                     load: MediaLoader = { _, _, _ -> error("unexpected media") }) {
        val first = FolderPage(route, photos.take(minOf(count, 128)), count > 128, token = "snapshot",
            total = count, media = legacy == null)
        val window = FolderWindow(first)
        val state = LazyGridState(start)
        cache = FolderArtwork(conserve = { conserve }, media = if (legacy != null) null else { items, variant, publish ->
            assertEquals(MediaVariant.THUMB, variant)
            batches.add(items.map(photos::indexOf))
            load(items, variant, publish)
        })
        rule.setContent {
            LoadFolderWindow(window, state, "parent", FolderOrder(), paused.value, checking, { _, offset, query, _ ->
                reads.add(offset)
                assertEquals(first.token, query.token)
                first.copy(items = photos.drop(offset), more = false)
            }, { error("unexpected invalidation") }) { _, _ -> }
            LoadFolderArtwork(window, state, cache, paused.value || window.fetching, checking,
                legacy ?: { _, _ -> error("unexpected legacy") })
            LazyVerticalGrid(GridCells.Fixed(columns), Modifier.height(300.dp), state) {
                items(count) { Spacer(Modifier.height(100.dp)) }
            }
        }
        advance(180)
    }

    private fun advance(ms: Long) {
        rule.waitForIdle()
        rule.mainClock.advanceTimeBy(ms)
        rule.waitForIdle()
    }

    private fun scroll(index: Int) {
        rule.onNode(hasScrollToIndexAction()).performScrollToIndex(index)
        advance(300)
    }

    @Test fun slowDesktopBatchDoesNotBlockTheOtherLaneOrRepeatCompletedFrames() {
        val first = CompletableDeferred<Unit>()
        val second = CompletableDeferred<Unit>()
        show(count = 15, columns = 5) { items, _, publish ->
            if (items.first() == photos[0]) {
                publish(items.first(), MediaHeader(MediaStatus.OK, false), bitmap)
                first.await()
                throw SocketException("interrupted")
            }
            if (items.first() == photos[6]) second.await()
            items.forEach { publish(it, MediaHeader(MediaStatus.OK, false), bitmap) }
        }
        assertEquals(listOf((0..5).toList(), (6..11).toList()), batches)
        second.complete(Unit)
        advance(100)
        assertEquals((12..14).toList(), batches.last())
        assertNull(cache.image(photos[1]))
        assertSame(bitmap, cache.image(photos[14]))
        first.complete(Unit)
        advance(1000)
        assertEquals(4, batches.size)
        assertEquals((1..5).toList(), batches.last())
        photos.take(15).forEach { assertSame(bitmap, cache.image(it)) }
    }

    @Test fun pausingTheGridCancelsBothBatchesAndLeavesQueuedWorkUnstarted() {
        var cancelled = 0
        show(count = 15, columns = 5) { _, _, _ ->
            try { awaitCancellation() } finally { cancelled++ }
        }
        rule.runOnIdle { paused.value = true }
        advance(1000)
        assertEquals(2, cancelled)
        assertEquals(2, batches.size)
    }

    @Test fun expiredShareCancelsTheOtherBatchWithoutStartingQueuedWork() {
        var cancelled = false
        show(count = 15, columns = 5) { items, _, _ ->
            if (items.first() == photos[6]) throw FolderError(msg(R.string.share_expired_refresh), invalidated = true)
            try { awaitCancellation() } finally { cancelled = true }
        }
        advance(2000)
        assertTrue(cancelled)
        assertEquals(2, batches.size)
    }

    @Test fun conservedGridKeepsOneFullBatchInFlight() {
        show(count = 15, columns = 5, conserve = true) { _, _, _ -> awaitCancellation() }
        assertEquals(listOf((0..11).toList()), batches)
    }

    @Test fun stationaryViewportRecoversOnlyMissingFramesAfterPartialNetworkFailure() {
        show { items, _, publish ->
            for (item in items) {
                if (batches.size == 1 && item == photos[2]) throw SocketException("interrupted")
                publish(item, MediaHeader(MediaStatus.OK, false), bitmap)
            }
        }
        assertSame(bitmap, cache.image(photos[0]))
        assertNull(cache.image(photos[2]))
        advance(3000)
        assertEquals(listOf((0..5).toList(), (2..5).toList()), batches)
        photos.take(6).forEach { assertSame(bitmap, cache.image(it)) }
    }

    @Test fun onlyBusyAndDecodeFailuresRetryAndTheBudgetIsShared() {
        val failures = MediaStatus.entries.filter { it != MediaStatus.OK }
        show { items, _, publish ->
            for (item in items) {
                val status = failures[photos.indexOf(item)]
                publish(item, MediaHeader(status, false), null)
            }
        }
        advance(6000)
        val retry = failures.indices.filter { failures[it] == MediaStatus.BUSY || failures[it] == MediaStatus.DECODE_FAILED }
        assertEquals(listOf(failures.indices.toList(), retry, retry), batches)
        rule.runOnIdle { paused.value = true }
        advance(200)
        rule.runOnIdle { paused.value = false }
        advance(180)
        assertEquals(retry, batches.last())
        assertEquals(4, batches.size)
    }

    @Test fun undecodableJpegDoesNotDiscardFollowingFramesOrBlockIdleCovers() {
        show(count = 129) { items, _, publish ->
            for (item in items) publish(item, MediaHeader(MediaStatus.OK, false), bitmap.takeUnless { item == photos[1] })
        }
        advance(4000)
        assertEquals(listOf((0..5).toList(), listOf(1), listOf(1), listOf(6, 7, 8)), batches)
        assertNull(cache.image(photos[1]))
        assertSame(bitmap, cache.image(photos[5]))
    }

    @Test fun idlePrefetchDoesNotRetryOrSuppressAFutureVisibleRequest() {
        show(count = 129) { items, _, publish ->
            for (item in items) {
                val status = if (batches.size == 2) MediaStatus.DECODE_FAILED else MediaStatus.OK
                publish(item, MediaHeader(status, false), bitmap.takeIf { status == MediaStatus.OK })
            }
        }
        advance(3000)
        assertEquals(listOf((0..5).toList(), listOf(6, 7, 8)), batches)
        scroll(6)
        assertEquals((6..11).toList(), batches.last())
        assertSame(bitmap, cache.image(photos[6]))
    }

    @Test fun lowPowerModeLimitsRecoveryToVisibleItems() {
        show(count = 129, conserve = true) { items, _, publish ->
            if (batches.size == 1) throw FolderError(msg(R.string.desktop_busy), retryable = true)
            items.forEach { publish(it, MediaHeader(MediaStatus.OK, false), bitmap) }
        }
        advance(3000)
        scroll(10)
        advance(3000)
        assertEquals(listOf((0..5).toList(), (0..5).toList(), (10..15).toList()), batches)
    }

    @Test fun legacyTimeoutAndEmptyFramesCanRecoverWithoutARefresh() {
        show(legacy = { items, publish ->
            batches.add(items.map(photos::indexOf))
            if (batches.size == 1) {
                publish(items[0], bitmap)
                publish(items[1], null)
            } else items.forEach { publish(it, bitmap) }
        })
        advance(3000)
        assertEquals(listOf((0..5).toList(), (1..5).toList()), batches)
        photos.take(6).forEach { assertSame(bitmap, cache.image(it)) }
    }

    @Test fun lastPageComesFirstThenIdleTimeRepairsTheInterruptedRange() {
        var cancelled = false
        show(start = 106, count = 129) { items, _, publish ->
            if (batches.size == 1) {
                publish(items.first(), MediaHeader(MediaStatus.OK, false), bitmap)
                try { awaitCancellation() } finally { cancelled = true }
            }
            items.forEach { publish(it, MediaHeader(MediaStatus.OK, false), bitmap) }
        }
        scroll(128)
        assertTrue(cancelled)
        assertEquals(listOf(128), reads)
        assertEquals((124..128).toList(), batches[1])
        assertSame(bitmap, cache.image(photos.last()))
        advance(1500)
        assertEquals((111 downTo 107).toList(), batches.last().take(5))
        assertTrue(batches.all { it.size <= THUMBNAIL_BATCH })
        assertEquals(1, batches.flatten().count { it == 106 })
        scroll(106)
        assertEquals(3, batches.size)
        assertEquals(listOf(128), reads)
    }

    @Test fun checkingOrLosingAccessStopsRetriesAndOffscreenWork() {
        show(count = 129) { _, _, _ ->
            if (batches.size == 1) throw SocketException("interrupted")
            throw FolderError(msg(R.string.share_expired_refresh), invalidated = true)
        }
        rule.runOnIdle { checking.value = true }
        advance(2000)
        assertEquals(1, batches.size)
        rule.runOnIdle { checking.value = false }
        advance(5000)
        assertEquals(listOf((0..5).toList(), (0..5).toList()), batches)
    }

    @Test fun remoteScrollingDefersAbandonedFramesUntilVisibleAgain() {
        show(count = 129, route = "Tailscale") { items, _, publish ->
            if (batches.size == 1) {
                publish(items.first(), MediaHeader(MediaStatus.OK, false), bitmap)
                throw SocketException("interrupted")
            }
            items.forEach { publish(it, MediaHeader(MediaStatus.OK, false), bitmap) }
        }
        scroll(10)
        advance(2500)
        assertEquals(listOf((0..5).toList(), (10..15).toList()), batches)
        scroll(0)
        assertEquals((1..5).toList(), batches.last())
    }
}
