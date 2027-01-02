package com.flitkin.bridge

import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.view.WindowManager
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.v2.createEmptyComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.test.core.app.ApplicationProvider
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.InputStream
import java.io.RandomAccessFile
import java.net.InetAddress
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h800dp-port-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class QuickPhotoTest {
    @get:Rule val rule = createEmptyComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val devices = mapOf("a" to "Mac", "b" to "PC", "c" to "Long Desktop Name")

    @After fun cleanup() {
        Bridge.stopped()
        devices.keys.forEach { Computers.remove(app, it) }
    }

    @Test fun systemShareOffersReadyTemporaryComputerWithoutGrantingQuickAccess() {
        Bridge.started(RunMode.RESIDENT)
        val name = "Studio Mac"
        Computers.savePair(app, "a", name, false, InetAddress.getLoopbackAddress(), null, false)
        Bridge.updateSession { it.copy(ip4 = "192.0.2.1").withControls(setOf("a")) }
        val socket = BatchSocket()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val stop = CountDownLatch(1)
        val input = object : InputStream() {
            override fun read(): Int { stop.await(15, TimeUnit.SECONDS); return -1 }
        }
        check(Computers.sessions.attach(socket, "a") { true })
        val listening = CompletableFuture.runAsync {
            Outbox.listen(app, socket, "a", DataInputStream(input), DataOutputStream(ByteArrayOutputStream()),
                power, mobile = false, quiet = true)
        }
        try {
            rule.waitUntil(5000) { "a" in Outbox.ready.value }
            val photo = Uri.parse("content://picker.test/image.png")
            registerPickerFiles(app, photo)
            val intent = Intent(Intent.ACTION_SEND).setType("image/png").putExtra(Intent.EXTRA_STREAM, photo)
            Robolectric.buildActivity(ShareActivity::class.java, intent).use { host ->
                host.create().start().resume().visible()
                rule.waitUntil(5000) { rule.onAllNodesWithText("image.png").fetchSemanticsNodes().isNotEmpty() }
                rule.onNodeWithText(tr(R.string.quick_send)).assertDoesNotExist()
                rule.onNodeWithText(tr(R.string.write_clipboard)).assertDoesNotExist()
                rule.onNodeWithText(name).assertIsOff().performClick()
                rule.onNodeWithText(tr(R.string.send_to_device, name)).assertIsDisplayed().assertIsEnabled()
                assertFalse(Computers.all.value.single().permanent)
                assertNull(Outbox.state.value)
            }
        } finally {
            stop.countDown()
            listening.get(5, TimeUnit.SECONDS)
            Computers.sessions.detach(socket)
            power.stop()
            socket.close()
        }
    }

    @Test fun trustedComputerStillGetsQuickSendAndMoreDevicesKeepsTextPrivate() {
        Bridge.started(RunMode.RESIDENT)
        Computers.savePair(app, "a", "Office PC", false, InetAddress.getLoopbackAddress(), null, true)
        val intent = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, "Hello")
        Robolectric.buildActivity(ShareActivity::class.java, intent).use { host ->
            val activity = host.create().start().resume().visible().get()
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.quick_send)).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText("Office PC").assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.quick_more)).performScrollTo().performClick()
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.add_to_tray)).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(tr(R.string.add_to_tray)).assertIsDisplayed()
            assertTrue(activity.window.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0)
            assertNull(Outbox.state.value)
        }
    }

    @Test fun multibyteTextOverClipboardLimitExplainsTxtDelivery() {
        val intent = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, "字".repeat(350_000))
        checkFileOnly(intent, tr(R.string.quick_text_limit))
    }

    @Test fun oversizedPictureExplainsOriginalDelivery() {
        val photo = Uri.parse("content://picker.test/screenshot.png")
        val file = app.cacheDir.resolve("screenshot.png")
        RandomAccessFile(file, "rw").use { it.setLength(CLIPBOARD_IMAGE_LIMIT + 1) }
        registerPickerFiles(app, photo, contents = file)
        val intent = Intent(Intent.ACTION_SEND).setType("image/png").putExtra(Intent.EXTRA_STREAM, photo)
        checkFileOnly(intent, tr(R.string.quick_image_limit))
    }

    private fun checkFileOnly(intent: Intent, hint: String) {
        Bridge.started(RunMode.RESIDENT)
        Computers.savePair(app, "a", "Office PC", false, InetAddress.getLoopbackAddress(), null, true)
        app.startup.edit().putString(QUICK_DEFAULT, "a").apply()
        Robolectric.buildActivity(ShareActivity::class.java, intent).use { host ->
            host.create().start().resume().visible()
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.ready_to_send)).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(tr(R.string.write_clipboard)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.write_to_clipboard, "Office PC")).assertDoesNotExist()
            rule.onNodeWithText(hint).performScrollTo().assertIsDisplayed()
            rule.onNodeWithText("Office PC").performScrollTo().assertIsDisplayed().assertIsEnabled()
            assertNull(Outbox.state.value)
        }
    }

    @Test fun systemShareNeverRedirectsAnUnavailableShortcut() {
        Bridge.started(RunMode.RESIDENT)
        Computers.savePair(app, "a", "Office PC", false, InetAddress.getLoopbackAddress(), null, true)
        val intent = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, "Hello")
            .putExtra(Intent.EXTRA_SHORTCUT_ID, "missing-device")
        Robolectric.buildActivity(ShareActivity::class.java, intent).use { host ->
            host.create().start().resume().visible()
            rule.onNodeWithText(tr(R.string.quick_unavailable)).assertIsDisplayed()
            rule.onNodeWithText("Office PC").assertDoesNotExist()
            assertNull(Outbox.state.value)
        }
    }

    private fun sendImage(check: (NotificationSend) -> Unit) {
        Bridge.started(RunMode.RESIDENT)
        val photo = Uri.parse("content://picker.test/image.png")
        registerPickerFiles(app, photo)
        val action = app.bridgeNotification().actions.single { it.title == tr(R.string.quick_photo) }
        val intent = shadowOf(action.actionIntent).savedIntent
        assertEquals(QUICK_PHOTO, intent.action)
        Robolectric.buildActivity(NotificationSend::class.java, intent).use { host ->
            val activity = host.create().start().resume().visible().get()
            val picker = checkNotNull(shadowOf(activity).nextStartedActivityForResult)
            assertTrue(activity.activityResultRegistry.dispatchResult(picker.requestCode, Activity.RESULT_OK, Intent().setData(photo)))
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.quick_original)).fetchSemanticsNodes().isNotEmpty() }
            check(activity)
        }
    }

    private fun sendText(sensitive: Boolean = false, check: (NotificationSend) -> Unit) {
        Bridge.started(RunMode.RESIDENT)
        Computers.savePair(app, "a", "Studio", false, InetAddress.getLoopbackAddress(), null, true)
        val text = "Project notes"
        if (sensitive) assertTrue(app.copyPrivateText("private", text))
        else app.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText(null, text))
        val action = app.bridgeNotification().actions.single { it.title == tr(R.string.quick_paste) }
        Robolectric.buildActivity(NotificationSend::class.java, shadowOf(action.actionIntent).savedIntent).use { host ->
            val activity = host.create().start().resume().visible().get()
            activity.onWindowFocusChanged(true)
            rule.onNodeWithText(text).assertIsDisplayed()
            check(activity)
        }
    }

    @Test fun notificationTextAllowsScreenshotsOnlyInTheQuickPanel() = checkTextScreenshots(false)

    @Test fun sensitiveNotificationTextStaysProtected() = checkTextScreenshots(true)

    private fun checkTextScreenshots(sensitive: Boolean) = sendText(sensitive) { activity ->
        val secure = WindowManager.LayoutParams.FLAG_SECURE
        for (label in listOf(tr(R.string.write_clipboard), tr(R.string.quick_txt))) {
            rule.onNodeWithText(label).performClick().assertIsSelected()
            assertEquals(sensitive, activity.window.attributes.flags and secure != 0)
            assertEquals(sensitive, ShadowDialog.getLatestDialog().window!!.attributes.flags and secure != 0)
        }
        rule.onNodeWithText(tr(R.string.quick_more)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.add_to_tray)).assertIsDisplayed()
        assertTrue(activity.window.attributes.flags and secure != 0)
        assertNull(Outbox.state.value)
    }

    @Test @Config(qualifiers = "zh-rCN-w390dp-h844dp-port-mdpi", fontScale = 1f)
    fun notificationTextModesKeepTheSheetStill() = checkTextLayout()

    @Test @Config(qualifiers = "en-rUS-w320dp-h740dp-port-night-mdpi", fontScale = 1.2f)
    fun wrappedClipboardHintDoesNotMoveTheSheet() = checkTextLayout(wrapped = true)

    private fun checkTextLayout(wrapped: Boolean = false) = sendText {
        val copy = tr(R.string.write_clipboard)
        val txt = tr(R.string.quick_txt)
        val more = tr(R.string.quick_more)
        fun bounds() = listOf(tr(R.string.quick_send), "Project notes", txt, copy, "Studio", more).associateWith {
            rule.onNodeWithText(it).getUnclippedBoundsInRoot()
        }
        rule.onNodeWithText(copy).assertIsSelected()
        val before = bounds()
        assertEquals(if (wrapped) 2 else 1, textLayout(tr(R.string.quick_tap_copy)).lineCount)
        rule.onNodeWithText(txt).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.shared_text_file)).assertIsDisplayed()
        assertEquals(1, textLayout(tr(R.string.quick_tap_txt)).lineCount)
        assertEquals(before, bounds())
        rule.onNodeWithText(copy).performClick().assertIsSelected()
        assertEquals(before, bounds())
        val card = before.getValue("Studio")
        val footer = before.getValue(more)
        assertEquals(card.left, footer.left)
        assertEquals(card.right, footer.right)
        assertTrue(footer.top >= card.bottom)
        val summary = tr(R.string.quick_more_hint)
        rule.onNode(hasText(more) and hasText(summary)).performScrollTo().assertIsDisplayed().assertHasClickAction()
        val layout = textLayout(summary)
        assertFalse(layout.didOverflowHeight || layout.isLineEllipsized(layout.lineCount - 1))
        assertEquals(summary.length, layout.getLineEnd(layout.lineCount - 1, visibleEnd = true))
    }

    @Test fun notificationPhotoAllowsScreenshotsInBothModes() = sendImage { activity ->
        val secure = WindowManager.LayoutParams.FLAG_SECURE
        for (label in listOf(tr(R.string.quick_original), tr(R.string.write_clipboard))) {
            rule.onNodeWithText(label).performClick().assertIsSelected()
            assertEquals(0, activity.window.attributes.flags and secure)
            assertEquals(0, ShadowDialog.getLatestDialog().window!!.attributes.flags and secure)
        }
    }

    @Test fun photoCanGoStraightToTheNamedClipboardWithoutChangingFileDelivery() {
        Computers.savePair(app, "a", "Office", false, InetAddress.getLoopbackAddress(), null, true)
        Computers.savePair(app, "b", "Studio", false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, "b", "Studio", TailRoute("100.64.0.8", mode = RouteMode.TAIL), true)
        app.startup.edit().putString(QUICK_DEFAULT, "b").apply()
        val release = CountDownLatch(1)
        val sender = TailSender { _, _ -> release.await(5, TimeUnit.SECONDS) }
        Outbox.attach(sender)
        try {
            sendImage {
                rule.onNodeWithText(tr(R.string.quick_original)).assertIsSelected()
                rule.onNodeWithText(tr(R.string.write_to_clipboard, "Office")).assertDoesNotExist()
                assertNull(Outbox.state.value)
                rule.onNodeWithText(tr(R.string.write_to_clipboard, "Studio")).performScrollTo().performClick()
                val state = rule.runOnIdle { checkNotNull(Outbox.state.value) }
                assertEquals("b", state.pin)
                assertTrue(state.clipboard)
                assertFalse(state.instant)
            }
        } finally {
            Outbox.cancel()
            release.countDown()
            Outbox.dismiss()
            Outbox.detach(sender)
        }
    }

    @Test fun photoShortcutNeverFallsBackToTheDefaultClipboard() {
        Bridge.started(RunMode.RESIDENT)
        Computers.savePair(app, "a", "Office", false, InetAddress.getLoopbackAddress(), null, true)
        Computers.savePair(app, "b", "Studio", false, InetAddress.getLoopbackAddress(), null, true)
        app.startup.edit().putString(QUICK_DEFAULT, "b").apply()
        val photo = Uri.parse("content://picker.test/shot.png")
        registerPickerFiles(app, photo)
        val shortcut = Computers.all.value.single { it.pin == "a" }.shortcutId()
        val intent = Intent(Intent.ACTION_SEND).setType("image/png").putExtra(Intent.EXTRA_STREAM, photo)
            .putExtra(Intent.EXTRA_SHORTCUT_ID, shortcut)
        Robolectric.buildActivity(ShareActivity::class.java, intent).use { host ->
            host.create().start().resume().visible()
            val button = tr(R.string.write_to_clipboard, "Office")
            rule.waitUntil(5000) { rule.onAllNodesWithText(button).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(button).performScrollTo().assertIsDisplayed().assertHasClickAction()
            rule.runOnIdle { Computers.remove(app, "a") }
            rule.onNodeWithText(button).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.write_to_clipboard, "Studio")).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.quick_unavailable)).performScrollTo().assertIsDisplayed()
            assertNull(Outbox.state.value)
        }
    }

    @Test fun modesFitAtPhoneWidth() = checkModes(stacked = false)

    @Test @Config(qualifiers = "en-rUS-w320dp-h740dp-port-mdpi", fontScale = 1.3f)
    fun modesShareWidthOnNarrowScreens() = checkModes(stacked = false)

    @Test @Config(qualifiers = "en-rUS-w320dp-h740dp-port-mdpi", fontScale = 2f)
    fun modesStackAtLargeFontSizes() = checkModes(stacked = true)

    private fun textLayout(label: String): TextLayoutResult {
        val layouts = mutableListOf<TextLayoutResult>()
        rule.onNodeWithText(label, useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        return layouts.single()
    }

    private fun checkModes(stacked: Boolean) = sendImage {
        val labels = listOf(tr(R.string.quick_original), tr(R.string.write_clipboard))
        fun bounds() = labels.map { label ->
            val text = textLayout(label)
            assertEquals(label, 1, text.lineCount)
            assertFalse(label, text.hasVisualOverflow || text.isLineEllipsized(0))
            rule.onNodeWithText(label).fetchSemanticsNode().boundsInRoot
        }
        rule.onNodeWithText(labels.first()).assertIsSelected()
        val before = bounds()
        val (left, right) = before
        assertTrue(left.height >= 48 && right.height >= 48)
        assertTrue(if (stacked) left.bottom <= right.top else left.right <= right.left)
        rule.onNodeWithText(labels.last()).performClick().assertIsSelected()
        assertEquals(before, bounds())
    }

    @Test fun cardsStayAlignedWhenDefaultDeviceConnects() = checkCards()

    @Test @Config(qualifiers = "en-rUS-w320dp-h740dp-port-mdpi", fontScale = 1.3f)
    fun wrappedNamesAndStatusesKeepEqualCardHeights() = checkCards()

    @Test @Config(qualifiers = "en-rUS-w320dp-h740dp-port-mdpi", fontScale = 2f)
    fun singleDeviceReservesStatusSpaceBesideSendAction() = checkCards(devices.filterKeys { it == "a" })

    private fun checkCards(peers: Map<String, String> = devices) {
        for ((pin, name) in peers) Computers.savePair(app, pin, name, false, InetAddress.getLoopbackAddress(), null, true)
        app.startup.edit().putString(QUICK_DEFAULT, "a").apply()
        sendImage {
            fun positions() = peers.values.map { name ->
                val card = rule.onNodeWithText(name).fetchSemanticsNode()
                card.positionInRoot.y to card.size.height
            }
            assertFalse(textLayout("Default · Tap to connect").didOverflowHeight)
            val before = positions()
            assertEquals(1, before.distinct().size)
            rule.runOnIdle { Bridge.updateSession { it.withControls(peers.keys) } }
            assertFalse(textLayout("Default · Online").didOverflowHeight)
            assertEquals(before, positions())
        }
    }
}
