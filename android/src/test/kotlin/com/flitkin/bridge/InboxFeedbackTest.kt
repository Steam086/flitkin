package com.flitkin.bridge

import android.app.Application
import android.app.Notification
import android.app.NotificationManager
import androidx.test.core.app.ApplicationProvider
import androidx.compose.foundation.layout.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import java.io.EOFException
import java.util.UUID
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class InboxFeedbackTest {
    private var now = 0L
    private val feed = InboxFeedback().apply { foreground = true }
    private val job = InboxProgress("电脑", feed) { now }
    private val batch = Manifest(UUID.randomUUID(), 5, 0, List(5) { FileMetadata("$it.pdf", 100) })
    private fun file(i: Int) = TransferRecord("content://test/$i", "$i.pdf", "电脑", 100, now,
        devicePin = "peer", batchId = batch.id.toString())

    @Test fun oneCompletionAfterPublicationEvenWhenReceiptLost() {
        for (i in 0..4) {
            job.begin(batch.copy(index = i))
            now += 1000
            job.progress(70)
            val n = checkNotNull(feed.notice.value)
            assertEquals(100L * i + 70, n.done)
            assertEquals(i, n.saved)
            assertFalse(n.finished)
            assertFalse(feed.unread.value)
            job.saved(file(i))
        }
        val done = checkNotNull(job.finish(EOFException()))
        assertTrue(feed.finish(done))
        assertEquals(500L, done.done)
        assertEquals(5, done.saved)
        assertEquals(3, done.samples.size)
        assertNull(done.problem)
        assertTrue(feed.hapticOnce(done))
        assertFalse(feed.hapticOnce(done))
        feed.dismiss(done)
        assertNull(feed.notice.value)
        assertTrue(feed.unread.value)
        feed.read()
        assertFalse(feed.unread.value)
    }

    @Test fun partialUsesOnlyPublishedBytesAndDoesNotReportSuccess() {
        job.begin(batch)
        job.saved(file(0))
        job.begin(batch.copy(index = 1))
        now += 900
        job.progress(40)
        val partial = checkNotNull(job.finish(EOFException()))
        feed.finish(partial)
        assertEquals("接收中断 · 已保存 1/5", partial.title)
        assertEquals(100L, partial.done)
        assertFalse(feed.hapticOnce(partial))
        assertEquals(file(0).uri, partial.samples.single().uri)
    }

    @Test fun separateLegacyConnectionsOnlyAnnounceTheFinalMember() {
        for (index in 0..4) {
            val socket = InboxProgress("电脑", feed) { now }
            socket.begin(batch.copy(index = index))
            socket.saved(file(index))
            val result = socket.finish(null)
            if (index < 4) {
                assertNull(result)
                assertNull(feed.notice.value)
            } else {
                assertEquals(5, result?.saved)
                assertEquals(500L, result?.done)
            }
        }
    }

    @Test fun backgroundDoesNotReplayOrVibrate() {
        feed.foreground = false
        job.begin(Manifest(null, 1, 0, batch.files.take(1)))
        job.saved(file(0))
        val done = checkNotNull(job.finish(null))
        assertFalse(feed.finish(done))
        feed.foreground = true
        assertTrue(feed.unread.value)
        assertNull(feed.notice.value)
        assertNull(job.finish(null))
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w360dp-h720dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class InboxOverlayTest {
    @get:Rule val rule = createComposeRule()
    private val feed = InboxFeedback().apply { foreground = true }

    @Test fun notificationTargetsTheCorrectBatchAndSingleFile() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        shadowOf(app).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
        val manager = app.getSystemService(NotificationManager::class.java)
        val file = TransferRecord("content://test/report", "report.pdf", "电脑", 20, 0,
            devicePin = "peer", batchId = "project")
        app.notifyReceived(file, 3, 60)
        app.notifyReceived(file.copy(uri = "content://test/other", batchId = null))
        val notices = manager.activeNotifications
        assertEquals(2, notices.map { it.tag }.distinct().size)
        for (notice in notices) {
            assertFalse(notice.tag.contains("content://"))
            assertEquals(notice.tag, shadowOf(notice.notification.contentIntent).savedIntent.identifier)
        }
        val batch = notices.single { it.notification.actions.single().title == tr(R.string.view_batch) }.notification
        assertEquals(Notification.VISIBILITY_PRIVATE, batch.visibility)
        assertEquals(tr(R.string.view_batch), batch.actions.single().title.toString())
        val target = shadowOf(batch.contentIntent).savedIntent
        assertEquals("project", target.getStringExtra("batch"))
        assertEquals("peer", target.getStringExtra("peer"))
        assertNull(target.getStringExtra(android.content.Intent.EXTRA_TITLE))
        val other = notices.single { it.notification.actions.single().title == tr(R.string.open_file) }.notification
        assertEquals(tr(R.string.open_file), other.actions.single().title.toString())
        val single = shadowOf(other.contentIntent).savedIntent
        assertNull(single.getStringExtra("batch"))
        assertNull(single.dataString)
        assertEquals("content://test/other", single.getStringExtra("location"))
        assertEquals(file.name, single.getStringExtra(android.content.Intent.EXTRA_TITLE))
    }

    @Test fun failedOpenKeepsTheReceiptAvailableForAnotherAttempt() {
        val file = TransferRecord("content://missing/1", "lost.pdf", "Laptop", 100, 0)
        val receipt = InboxNotice(1, "Laptop", file.name, 100, 1, 100, 1, samples = listOf(file), finished = true)
        feed.finish(receipt)
        rule.setContent { BridgeTheme { InboxOverlay(feed = feed) } }
        val open = rule.onNodeWithText(tr(R.string.open_file))
        open.performClick()
        rule.waitUntil(5000) {
            rule.runOnIdle { org.robolectric.shadows.ShadowToast.getTextOfLatestToast() == missingFile }
        }
        rule.mainClock.advanceTimeBy(10000)
        open.assertIsDisplayed().assertIsEnabled()
        assertSame(receipt, feed.notice.value)
        rule.onNodeWithContentDescription(tr(R.string.close_incoming)).performClick()
        assertNull(feed.notice.value)
    }

    @Test fun progressBecomesActionableCardAboveToolbar() {
        val name = "资料".repeat(30) + ".pdf"
        val file = TransferRecord("content://test/one", name, "电脑", 100, 0)
        val progress = InboxNotice(1, "电脑", name, 100, 1, done = 10)
        feed.progress(progress)
        rule.setContent {
            BridgeTheme {
                Box(Modifier.fillMaxSize()) {
                    BridgeToolbar(BridgePage.Home, 0, {}, {}, Modifier.align(Alignment.BottomCenter))
                    InboxOverlay(Modifier.align(Alignment.BottomCenter).padding(bottom = actionClearance), feed)
                }
            }
        }
        rule.mainClock.advanceTimeBy(900)
        rule.onNodeWithText(tr(R.string.receiving_index, 1, 1)).assertIsDisplayed()
        rule.runOnIdle { feed.finish(progress.copy(saved = 1, done = 100, samples = listOf(file), finished = true)) }
        rule.mainClock.advanceTimeBy(900)
        rule.onNodeWithText(qty(R.plurals.received_count, 1)).assertIsDisplayed()
        val action = rule.onNodeWithText(tr(R.string.open_file)).assertIsDisplayed().assertHasClickAction()
        val shared = rule.onNodeWithText(tr(R.string.shared))
        assertTrue(action.fetchSemanticsNode().boundsInRoot.bottom < shared.fetchSemanticsNode().boundsInRoot.top)
        rule.onNodeWithText(name).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close_incoming)).performClick()
        rule.waitForIdle()
        rule.onNodeWithText(tr(R.string.open_file)).assertDoesNotExist()
        shared.assertIsDisplayed()
        assertTrue(feed.unread.value)
    }

    @Test fun overlayCanHideActiveReceiveWhileStillShowingFinishedCard() {
        val file = TransferRecord("content://test/done", "photo.jpg", "Laptop", 100, 0)
        val progress = InboxNotice(1, "Laptop", file.name, 100, 1, done = 25)
        feed.progress(progress)
        rule.setContent { BridgeTheme { InboxOverlay(feed = feed, showActive = false) } }
        rule.mainClock.advanceTimeBy(900)
        rule.onNodeWithText(tr(R.string.receiving_index, 1, 1)).assertDoesNotExist()
        assertEquals(listOf(progress), feed.activeNotices.value)
        rule.runOnIdle { feed.finish(progress.copy(saved = 1, done = 100, samples = listOf(file), finished = true)) }
        rule.mainClock.advanceTimeBy(900)
        rule.onNodeWithText(qty(R.plurals.received_count, 1)).assertIsDisplayed()
        assertTrue(feed.activeNotices.value.isEmpty())
    }

}
