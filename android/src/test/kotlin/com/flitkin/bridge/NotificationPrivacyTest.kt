package com.flitkin.bridge

import android.Manifest
import android.app.Application
import android.app.Notification
import android.app.NotificationManager
import android.os.Bundle
import android.os.SystemClock
import android.widget.FrameLayout
import android.widget.ProgressBar
import android.widget.TextView
import androidx.test.core.app.ApplicationProvider
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS")
class NotificationPrivacyTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val manager = app.getSystemService(NotificationManager::class.java)
    private val device = "Study-Desktop"
    private val name = "private-plan.pdf"
    private val file = TransferRecord("content://picker.test/$device/$name", name, device, 2048, 0,
        batchId = "sample-batch", devicePin = "sample-pin")

    @Before fun prepare() {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
    }

    @After fun reset() {
        manager.cancelAll()
        AppText.select(app, AppLanguage.SYSTEM)
    }

    @Suppress("DEPRECATION")
    private fun assertPrivate(notice: Notification, tag: String? = null) {
        fun Bundle.fields() = keySet().joinToString { "$it=${get(it)}" }
        val fields = listOf(tag, notice.extras.fields(), notice.tickerText, notice.group,
            notice.actions?.map { it.title to it.extras.fields() }).joinToString()
        for (secret in listOf(device, name, "content://")) assertFalse(fields, secret in fields)
        assertEquals(Notification.VISIBILITY_PRIVATE, notice.visibility)
        assertTrue(notice.contentIntent.isImmutable)
    }

    @Test fun clipboardCountdownUsesTheRemainingLifetimeAndUpdatesTheCopyAction() {
        val offer = ClipCandidate(device, ClipFrame(ClipWire.DIRECT, ClipWire.PRIVATE or ClipWire.TEXT,
            size = 500_000), 0, false)
        val initial = ClipNotice(offer, 0, 0)
        val started = System.currentTimeMillis()
        app.clipNotification(initial, 83_500L)
        val first = manager.activeNotifications.single().notification
        assertEquals(tr(R.string.clip_sync_tap), first.extras.getString(Notification.EXTRA_TEXT))
        assertEquals(tr(R.string.clip_sync_ignore), first.actions.single().title)
        assertEquals(initial.token, shadowOf(first.contentIntent).savedIntent.identifier)
        assertTrue(first.`when` - 83_500L in started..System.currentTimeMillis())
        val detail = tr(R.string.clip_sync_large, 2, 4)
        val next = ClipNotice(offer, 1, 4)
        val updated = System.currentTimeMillis()
        app.clipNotification(next, 80_500L)
        val part = manager.activeNotifications.single().notification
        assertTrue(part.`when` - 80_500L in updated..System.currentTimeMillis())
        assertEquals(80_500L, part.timeoutAfter)
        assertTrue(part.extras.getBoolean(Notification.EXTRA_SHOW_CHRONOMETER))
        assertTrue(part.extras.getBoolean(Notification.EXTRA_CHRONOMETER_COUNT_DOWN))
        assertEquals(detail, part.extras.getString(Notification.EXTRA_TEXT))
        assertEquals(Notification.VISIBILITY_SECRET, part.visibility)
        assertTrue(part.contentIntent.isImmutable)
        assertEquals(next.token, shadowOf(part.contentIntent).savedIntent.identifier)
        assertEquals("Direct · Text · ${formatSize(500_000)}", part.extras.getString(Notification.EXTRA_SUB_TEXT))
        val end = part.actions.single()
        assertEquals(tr(R.string.clip_sync_end_parts), end.title)
        assertTrue(end.isAuthenticationRequired)
        assertTrue(end.actionIntent.isImmutable)
        assertNotEquals(part.contentIntent, end.actionIntent)
        assertNotEquals(first.actions.single().actionIntent, end.actionIntent)
        assertEquals(next.token, shadowOf(end.actionIntent).savedIntent.identifier)
        assertFalse(part.extras.toString().contains(device))
    }

    @Test fun receivedFileAndSenderAreVisibleOnlyInThePrivateView() {
        app.notifyReceived(file)
        val entry = manager.activeNotifications.single()
        val notice = entry.notification
        assertTrue(notice.extras.getString(Notification.EXTRA_TITLE)!!.contains(device))
        assertTrue(notice.extras.getString(Notification.EXTRA_TEXT)!!.contains(name))
        assertPrivate(checkNotNull(notice.publicVersion), entry.tag)
    }

    @Test fun backgroundTransferPublishesProgressBeforeCompletion() {
        val large = file.copy(size = 121L shl 20)
        var now = 0L
        val job = InboxProgress(device, InboxFeedback(), app) { now }
        job.begin(Manifest(null, 1, 0, listOf(FileMetadata(name, large.size))))
        val first = manager.activeNotifications.single()
        assertEquals(RECEIVED, first.notification.channelId)
        assertTrue(first.notification.extras.getString(Notification.EXTRA_TITLE)!!.contains(device))
        assertPrivate(checkNotNull(first.notification.publicVersion), first.tag)
        for (percent in 1..100) {
            now += 100
            job.progress(large.size * percent / 100)
            val update = manager.activeNotifications.single()
            assertEquals(first.tag, update.tag)
            assertTrue(update.notification.flags and Notification.FLAG_ONGOING_EVENT != 0)
            val published = update.notification.extras.getInt(Notification.EXTRA_PROGRESS)
            assertTrue("progress $published at $percent", published in (percent - 8)..percent)
        }
        now += 1000
        job.progress(large.size)
        val verifying = manager.activeNotifications.single().notification
        assertEquals(tr(R.string.verifying), verifying.extras.getString(Notification.EXTRA_TEXT))
        job.saved(large)
        app.notifyReceived(large, notice = job.finish(null))
        val result = manager.activeNotifications.single()
        assertEquals(first.tag, result.tag)
        assertEquals(0, result.notification.flags and Notification.FLAG_ONGOING_EVENT)
        assertEquals(0, result.notification.extras.getInt(Notification.EXTRA_PROGRESS_MAX))
    }

    @Test fun leavingAnUnfinishedBatchClearsItsProgressButKeepsOtherTransfers() {
        val batch = Manifest(null, 1, 0, listOf(FileMetadata(name, file.size)))
        val first = InboxProgress(device, InboxFeedback(), app)
        val second = InboxProgress("Other desktop", InboxFeedback(), app)
        first.begin(batch)
        val tag = manager.activeNotifications.single().tag
        second.begin(batch)
        assertEquals(2, manager.activeNotifications.size)
        assertNull(first.finish(null))
        assertNotEquals(tag, manager.activeNotifications.single().tag)
        assertNull(second.finish(null))
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun receiveFailureReplacesProgressAndPermissionDenialPostsNothing() {
        val job = InboxProgress(device, InboxFeedback(), app)
        val batch = Manifest(null, 1, 0, listOf(FileMetadata(name, file.size)))
        job.begin(batch)
        val token = manager.activeNotifications.single().tag
        app.notifyReceiveFailure(checkNotNull(job.finish(java.io.EOFException())))
        val failure = manager.activeNotifications.single()
        assertEquals(token, failure.tag)
        assertEquals(0, failure.notification.flags and Notification.FLAG_ONGOING_EVENT)
        manager.cancelAll()
        shadowOf(app).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
        InboxProgress(device, InboxFeedback(), app).begin(batch)
        app.notifyReceived(file)
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun publicReceiptsFailuresAndTemporaryRequestsKeepOnlyCountsAndActions() {
        val failed = InboxNotice(1, device, name, 8192, 4, problemId = R.string.resend_connection, finished = true)
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            AppText.select(app, language)
            app.notifyReceived(file)
            app.notifyReceived(file, 4, 8192)
            app.notifyReceived(file, 2, 4096, failed.copy(saved = 2))
            app.notifyReceiveFailure(failed.copy(notificationTag = "separate-failure"))
            app.notifyRequest(ReceiveRequest(Computer("sample-pin", device), listOf(FileMetadata(name, 2048)),
                SystemClock.elapsedRealtime() + 30_000L))
            val all = manager.activeNotifications
            assertEquals(5, all.size)
            val public = all.map { entry ->
                val receipt = entry.notification
                if (receipt.publicVersion != null) {
                    assertTrue(receipt.extras.getString(Notification.EXTRA_TITLE)!!.contains(device))
                    assertEquals(Notification.VISIBILITY_PRIVATE, receipt.visibility)
                }
                (receipt.publicVersion ?: receipt).also { assertPrivate(it, entry.tag) }
            }
            fun find(title: String) = public.single { it.extras.getString(Notification.EXTRA_TITLE) == title }
            val single = find(qty(R.plurals.received_count, 1))
            val batch = find(qty(R.plurals.received_count, 4))
            assertNotEquals(single.contentIntent, batch.contentIntent)
            assertEquals(formatSize(file.size), single.extras.getString(Notification.EXTRA_TEXT))
            assertEquals(tr(R.string.open_file), single.actions.single().title)
            assertEquals(tr(R.string.view_batch), batch.actions.single().title)
            assertEquals(tr(R.string.view_batch), find(tr(R.string.interrupted_count, 2, 4)).actions.single().title)
            assertEquals(failed.problem, find(tr(R.string.receive_failed)).extras.getString(Notification.EXTRA_TEXT))
            val request = find(qty(R.plurals.temporary_files, 1))
            assertTrue(request.timeoutAfter in 1..30_000L)
            assertEquals(Main::class.java.name, shadowOf(request.contentIntent).savedIntent.component?.className)
            manager.cancelAll()
        }
    }

    @Suppress("DEPRECATION")
    @Test fun progressPreservesIndicesSpeedAndBatchScopedCancelButNotNames() {
        val task = SendState(device, name, 512, 2048, batchId = "test-batch", number = 2, total = 3,
            pin = "second", bytesPerSecond = 256, deliveries = listOf(Delivery("first", "Laptop", 3), Delivery("second", device, 3)))
        val notice = app.sendNotification(task)
        assertPrivate(notice)
        assertTrue(notice.extras.getString(Notification.EXTRA_SUB_TEXT)!!.contains("2/2"))
        val details = "2/3 · " + task.progressText(formatSpeed = ::formatSpeed)
        assertEquals(details, notice.extras.getString(Notification.EXTRA_TEXT))
        for (content in listOf(notice.contentView, notice.bigContentView)) {
            val row = content.apply(app, FrameLayout(app))
            assertEquals(details, row.findViewById<TextView>(R.id.status).text.toString())
            assertEquals(25, row.findViewById<ProgressBar>(R.id.progress).progress)
        }
        val cancel = shadowOf(notice.actions.single().actionIntent).savedIntent
        assertEquals(CANCEL_SEND, cancel.action)
        assertEquals(task.batchId, cancel.data?.schemeSpecificPart)
        assertEquals(SHOW_SEND, shadowOf(notice.contentIntent).savedIntent.action)
        assertNull(shadowOf(app.bridgeNotification().contentIntent).savedIntent.action)
    }
}
