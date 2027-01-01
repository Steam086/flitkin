package com.flitkin.bridge

import android.Manifest
import android.app.Application
import android.app.KeyguardManager
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.os.Looper
import android.view.ViewGroup
import android.view.WindowManager
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowToast

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35], qualifiers = "zh-rCN")
class InstantClipboardTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val manager = app.getSystemService(NotificationManager::class.java)
    private val clipboard = app.getSystemService(ClipboardManager::class.java)
    private val main = shadowOf(Looper.getMainLooper())
    private val pin = "a1".repeat(32)
    private val text = "本次复制的内容"
    private val sender = TailSender { _, _ -> error("Unexpected remote connection") }

    @Before fun prepare() {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS,
            "${app.packageName}.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION")
        Computers.savePair(app, pin, "Mac", false, InetAddress.getLoopbackAddress(), null, true)
        app.startup.edit {
            putString(QUICK_DEFAULT, pin)
            putBoolean(QUICK_INSTANT, true)
        }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        clipboard.setPrimaryClip(ClipData.newPlainText(null, text))
    }

    @After fun reset() {
        Bridge.onRetryInbox = null
        Outbox.cancel()
        Outbox.dismiss()
        Outbox.detach(sender)
        Bridge.stopped()
        main.idle()
        Computers.remove(app, pin)
    }

    private fun tap(expectPreview: Boolean = false) {
        val action = app.bridgeNotification().actions.first()
        val intent = shadowOf(action.actionIntent).savedIntent
        assertEquals(QUICK_PASTE, intent.action)
        assertTrue(intent.flags and Intent.FLAG_ACTIVITY_NO_ANIMATION != 0)
        Robolectric.buildActivity(NotificationSend::class.java, intent).use { controller ->
            val activity = controller.create().start().resume().get()
            assertTrue(activity.window.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0)
            activity.onWindowFocusChanged(true)
            assertEquals(!expectPreview, activity.isFinishing)
            val content = activity.findViewById<ViewGroup>(android.R.id.content)
            assertEquals(expectPreview, content.childCount > 0)
            activity.onWindowFocusChanged(false)
            activity.onWindowFocusChanged(true)
        }
        main.idle()
    }

    private fun assertNotice(channelId: String, importance: Int, title: String, detail: String?, timeout: Long) {
        val notice = manager.activeNotifications.single().notification
        assertEquals(channelId, notice.channelId)
        val channel = manager.getNotificationChannel(channelId)
        assertEquals(importance, channel.importance)
        assertNull(channel.sound)
        assertFalse(channel.shouldVibrate())
        assertEquals(timeout, notice.timeoutAfter)
        assertEquals(Notification.VISIBILITY_PRIVATE, notice.visibility)
        assertEquals(title, notice.extras.getString(Notification.EXTRA_TITLE))
        assertEquals(detail, notice.extras.getString(Notification.EXTRA_TEXT))
        assertFalse(notice.extras.toString().contains("Mac"))
        assertFalse(notice.extras.toString().contains(text))
        assertFalse(notice.extras.toString().contains("下一次复制"))
        assertEquals(Main::class.java.name, shadowOf(notice.contentIntent).savedIntent.component?.className)
        assertTrue(notice.actions.isNullOrEmpty())
    }

    private fun assertProblem(expected: Int) =
        assertNotice(CLIPBOARD_ISSUES, NotificationManager.IMPORTANCE_HIGH,
            tr(R.string.quick_instant_failed), tr(expected), 0L)

    @Test fun selectingDefaultAloneAndSensitiveTextStillRequirePreview() {
        Bridge.onRetryInbox = { fail("Preview must wait for confirmation") }
        app.startup.edit { remove(QUICK_INSTANT) }
        tap(expectPreview = true)
        app.startup.edit { putBoolean(QUICK_INSTANT, true) }
        assertTrue(app.copyPrivateText("sensitive", text))
        tap(expectPreview = true)
        assertNull(Outbox.state.value)
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun lockedPhoneNeverPastes() {
        shadowOf(app.getSystemService(KeyguardManager::class.java)).setIsDeviceLocked(true)
        Bridge.onRetryInbox = { fail("Locked phone must not send") }
        tap()
        main.idleFor(6, TimeUnit.SECONDS)
        assertNull(Outbox.state.value)
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun launcherShortcutCannotUseInstantConsent() {
        val intent = Intent(app, QuickShortcut::class.java).setAction(QUICK_PASTE)
        Robolectric.buildActivity(QuickShortcut::class.java, intent).use { controller ->
            val activity = controller.create().start().resume().get()
            activity.onWindowFocusChanged(true)
            assertFalse(activity.isFinishing)
            assertTrue(activity.findViewById<ViewGroup>(android.R.id.content).childCount > 0)
        }
        main.idleFor(6, TimeUnit.SECONDS)
        assertNull(Outbox.state.value)
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun failureStillGetsBriefFeedbackIfNotificationsAreBlocked() {
        shadowOf(manager).setNotificationsEnabled(false)
        clipboard.clearPrimaryClip()
        tap()
        assertEquals(tr(R.string.clipboard_empty), ShadowToast.getTextOfLatestToast())
        assertTrue(manager.activeNotifications.isEmpty())
    }

    @Test fun invalidTextNeverFallsBackToAFile() {
        clipboard.clearPrimaryClip()
        tap()
        assertProblem(R.string.clipboard_empty)
        clipboard.setPrimaryClip(ClipData.newPlainText(null, "字".repeat(350_000)))
        tap()
        assertProblem(R.string.use_txt)
        assertNull(Outbox.state.value)
    }

    @Test fun waitsOffScreenAndNeverRetargetsOrQueuesAnotherTap() {
        val retries = mutableListOf<String>()
        Bridge.onRetryInbox = { retries += it }
        tap()
        assertTrue(manager.activeNotifications.isEmpty())
        tap()
        assertProblem(R.string.quick_busy)
        assertEquals(listOf(pin), retries)
        app.startup.edit { putString(QUICK_DEFAULT, "different") }
        main.idleFor(6, TimeUnit.SECONDS)
        assertProblem(R.string.quick_unavailable)
        assertNull(Outbox.state.value)
    }

    @Test fun unreachableDesktopOnlyNotifiesAfterTimeout() {
        tap()
        assertTrue(manager.activeNotifications.isEmpty())
        main.idleFor(6, TimeUnit.SECONDS)
        assertProblem(R.string.quick_instant_offline)
    }

    private fun verifiedReply() = byteArrayOf(1, 1) + MessageDigest.getInstance("SHA-256").digest(text.encodeToByteArray())

    @Test fun richClipboardWritesOnlyPlainTextToTheComputer() {
        clipboard.setPrimaryClip(ClipData.newHtmlText(null, text, "<a href=\"https://example.test\">$text</a>"))
        exchange(verifiedReply())
        assertNotice(CLIPBOARD_SUCCESS, NotificationManager.IMPORTANCE_LOW, tr(R.string.clipboard_updated), null, 2_000L)
    }

    @Test fun verifiedReceiptShowsOnlyASilentTwoSecondNotification() {
        exchange(verifiedReply())
        assertNotice(CLIPBOARD_SUCCESS, NotificationManager.IMPORTANCE_LOW, "已写入电脑剪贴板", null, 2_000L)
        assertFalse(manager.getNotificationChannel(CLIPBOARD_SUCCESS).canShowBadge())
        assertNull(ShadowToast.getTextOfLatestToast())
    }

    @Test fun blockedSuccessDoesNotTriggerAToastOrHideFailures() {
        manager.createNotificationChannel(NotificationChannel(CLIPBOARD_SUCCESS, "off", NotificationManager.IMPORTANCE_NONE))
        exchange(verifiedReply())
        assertTrue(manager.activeNotifications.isEmpty())
        assertNull(ShadowToast.getTextOfLatestToast())
        clipboard.clearPrimaryClip()
        tap()
        assertProblem(R.string.clipboard_empty)
    }

    @Test fun lateReceiptDoesNotClearTheWarningForASecondTap() {
        exchange(verifiedReply()) {
            tap()
            assertProblem(R.string.quick_busy)
        }
        val notices = manager.activeNotifications.associate { it.notification.channelId to it.notification }
        assertEquals(setOf(CLIPBOARD_ISSUES, CLIPBOARD_SUCCESS), notices.keys)
        assertEquals(tr(R.string.quick_busy), notices.getValue(CLIPBOARD_ISSUES).extras.getString(Notification.EXTRA_TEXT))
    }

    @Test fun issueAlertsUseOnlyTheCurrentChannel() {
        manager.createNotificationChannel(NotificationChannel("clipboard_issues", "unrelated", NotificationManager.IMPORTANCE_DEFAULT))
        clipboard.clearPrimaryClip()
        tap()
        assertProblem(R.string.clipboard_empty)
        assertNotNull(manager.getNotificationChannel("clipboard_issues"))
    }

    @Test fun blockedIssueChannelUsesToast() {
        manager.createNotificationChannel(NotificationChannel(CLIPBOARD_ISSUES, "blocked", NotificationManager.IMPORTANCE_NONE))
        clipboard.clearPrimaryClip()
        tap()
        assertEquals(tr(R.string.clipboard_empty), ShadowToast.getTextOfLatestToast())
        assertTrue(manager.activeNotifications.isEmpty())
        assertEquals(NotificationManager.IMPORTANCE_NONE, manager.getNotificationChannel(CLIPBOARD_ISSUES).importance)
    }

    @Test fun deniedWriteExplainsHowToEnableIt() {
        exchange(byteArrayOf(2))
        assertProblem(R.string.clipboard_denied)
    }

    @Test fun missingReceiptAsksToCheckBeforeResending() {
        exchange(byteArrayOf(1))
        assertNotice(CLIPBOARD_ISSUES, NotificationManager.IMPORTANCE_HIGH, "未确认写入",
            tr(R.string.quick_instant_check), 0L)
    }

    private fun exchange(reply: ByteArray, inFlight: () -> Unit = {}) {
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val watcher = Robolectric.buildService(Relay::class.java).get().watchSends()
        val ready = CountDownLatch(1)
        val offered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val socket = object : BatchSocket() {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) { offered.countDown() }
            }
        }
        val input = object : ByteArrayInputStream(byteArrayOf(20, 0, 1, 1) + reply) {
            override fun read(): Int {
                ready.countDown()
                if (!release.await(5, TimeUnit.SECONDS)) return -1
                return super.read()
            }
        }
        val wire = ByteArrayOutputStream()
        try {
            Computers.sessions.attach(socket, pin) { true }
            val worker = thread {
                Outbox.listen(app, socket, pin, DataInputStream(input), DataOutputStream(wire), power, false, true)
            }
            assertTrue(ready.await(5, TimeUnit.SECONDS))
            tap()
            assertTrue(offered.await(5, TimeUnit.SECONDS))
            clipboard.setPrimaryClip(ClipData.newPlainText(null, "下一次复制"))
            main.idleFor(1500, TimeUnit.MILLISECONDS)
            assertTrue(Outbox.state.value?.instant == true)
            assertTrue(manager.activeNotifications.isEmpty())
            inFlight()
            release.countDown()
            worker.join(5000)
            assertFalse(worker.isAlive)
            main.idle()
            assertNull(Outbox.state.value)
            val data = DataInputStream(wire.toByteArray().inputStream())
            assertEquals(OFFER_TEXT, data.offerKind())
            val bytes = text.encodeToByteArray()
            assertEquals(bytes.size, data.readInt())
            if (reply.first() == 1.toByte()) {
                assertArrayEquals(bytes, data.readNBytes(bytes.size))
                assertEquals(32, data.readNBytes(32).size)
            }
            assertEquals(-1, data.read())
        } finally {
            release.countDown()
            watcher.cancel()
            Computers.sessions.detach(socket)
            socket.close()
            power.stop()
        }
    }
}
