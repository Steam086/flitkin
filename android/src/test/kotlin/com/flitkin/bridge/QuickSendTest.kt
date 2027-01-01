package com.flitkin.bridge

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.view.WindowManager
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import androidx.core.view.drawToBitmap
import org.robolectric.shadows.ShadowDialog
import java.net.InetAddress
import java.io.*
import java.security.MessageDigest
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class QuickSendTest {
    private val mac = Computer("mac", "电脑")
    private val pc = mac.copy(pin = "pc")
    private val phone = mac.copy(pin = "phone", phoneAddress = "192.168.1.1")
    private val temporary = mac.copy(pin = "temp", expires = Long.MAX_VALUE)

    @Test fun upgradeRetainsPinnedComponentsAndActions() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val pkg = "com.flitkin.bridge"
        assertEquals(pkg, app.packageName)
        assertEquals("$pkg.PASTE", QUICK_PASTE)
        assertEquals("$pkg.PHOTO", QUICK_PHOTO)
        val pm = app.packageManager
        for (name in listOf("Main", "QuickShortcut", "ShareActivity")) {
            val component = ComponentName(pkg, "$pkg.$name")
            assertTrue(pm.getActivityInfo(component, 0).exported)
        }
        for (name in listOf("BridgeTile", "ClipboardTile")) {
            val component = ComponentName(pkg, "$pkg.$name")
            assertTrue(pm.getServiceInfo(component, 0).exported)
        }
    }

    @Test fun defaultAndShortcutAreBoundToTrustedCertificates() {
        assertEquals(listOf(pc, mac), quickPeers(listOf(phone, temporary, mac, pc), pc.pin))
        assertNotEquals(pc.shortcutId(), mac.shortcutId())
        assertEquals(mac.shortcutId(), mac.copy(name = "new").shortcutId())
        for (peer in listOf(phone, temporary)) {
            assertThrows(IllegalArgumentException::class.java) {
                SendBatch(peer, listOf(SendSource.Text("test")), clipboard = true)
            }
        }
    }

    @Test fun waitForInboxOnlyForChosenPeer() = runBlocking {
        val request = QuickRequest(mac.pin, true, 1000)
        val peers = MutableStateFlow(listOf(mac, pc))
        val bridge = MutableStateFlow(BridgeState(phase = Phase.ONLINE, online = setOf(mac.pin)))
        val ready = MutableStateFlow(setOf(pc.pin))
        val retry = mutableListOf<String>()
        suspend fun waitForTarget() = awaitQuickPeer(request, peers, bridge, ready, { retry += it }, { 0L })
        val job = async(start = CoroutineStart.UNDISPATCHED) { waitForTarget() }
        yield()
        assertFalse(job.isCompleted)
        ready.value = setOf(mac.pin)
        assertEquals(mac, job.await())
        assertEquals(listOf(mac.pin), retry)
        ready.value = emptySet()
        val lost = async(start = CoroutineStart.UNDISPATCHED) { waitForTarget() }
        peers.value = listOf(mac.copy(expires = Long.MAX_VALUE), pc)
        assertNull(lost.await())
        peers.value = listOf(mac)
        assertNull(awaitQuickPeer(request, peers, bridge, ready, {}, { 1000L }))
        peers.value = listOf(mac.copy(route = TailRoute("100.64.1.2", RouteMode.TAIL)))
        assertEquals(peers.value.first(), waitForTarget())
    }

    @Test fun clipboardImagesRequireSeparateConsentAndReceipt() {
        val body = byteArrayOf(1, 2, 3)
        val digest = MessageDigest.getInstance("SHA-256").digest(body)
        val wire = ByteArrayOutputStream()
        fun send(reply: ByteArray): String {
            wire.reset()
            return sendDocument(DataInputStream(reply.inputStream()), DataOutputStream(wire),
                body.inputStream(), "photo.png", 3, clipboard = true, picture = true) {}
        }
        assertThrows(ClipboardFailure::class.java) { send(byteArrayOf(2)) }
        assertEquals(7, wire.size())
        assertThrows(IOException::class.java) { send(byteArrayOf()) }
        assertEquals(7, wire.size())
        assertTrue(assertThrows(MissingReceipt::class.java) { send(byteArrayOf(1, 1) + ByteArray(32)) }.clipboard)
        assertEquals("", send(byteArrayOf(1, 1) + digest))
        DataInputStream(wire.toByteArray().inputStream()).use {
            assertEquals(OFFER_PNG, it.offerKind())
            assertEquals(3, it.readInt())
            assertArrayEquals(body + digest, it.readBytes())
        }
        assertFalse(FileMetadata("too-large.JPG", CLIPBOARD_IMAGE_LIMIT + 1).canCopyImage)
        assertFalse(FileMetadata("file.txt", 2).canCopyImage)
        assertTrue(FileMetadata("shot.PNG", CLIPBOARD_IMAGE_LIMIT).canCopyImage)
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class QuickShareUiTest {
    @get:Rule val rule = createComposeRule()
    private val context = ApplicationProvider.getApplicationContext<Context>()

    @Test fun settingsDistinguishDefaultComputerFromInstantSending() {
        val pin = "abcdef12"
        Computers.savePair(context, pin, "Mac", false, InetAddress.getLoopbackAddress(), null, true)
        try {
            context.startup.edit().putString(QUICK_DEFAULT, pin).remove(QUICK_INSTANT).apply()
            rule.setContent {
                BridgeTheme {
                    Column {
                        SettingsScreen(BridgeState(), rememberScrollState(), true, true, RunMode.RESIDENT,
                            true, false, {}, {}, {}, {}, {})
                    }
                }
            }
            rule.onNodeWithText(tr(R.string.quick_default_name, "Mac")).assertIsDisplayed().performClick()
            rule.onNodeWithText(tr(R.string.quick_instant)).assertIsDisplayed().assertIsOff().performClick().assertIsOn()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.onNodeWithText(tr(R.string.quick_instant_name, "Mac")).assertIsDisplayed()
            assertEquals(pin, context.instantClipboardPin())
        } finally {
            Computers.remove(context, pin)
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h700dp-mdpi", fontScale = 1.4f)
    fun shortcutsAndDedicatedTargetsAreSeparateAndNamesakesCanBeVerified() {
        val first = "1abcde123"
        val second = "2abcde123"
        val pins = listOf(first, second)
        for (pin in pins) Computers.savePair(context, pin, "Office", false, InetAddress.getLoopbackAddress(), null, true)
        try {
            context.startup.edit().putString(QUICK_DEFAULT, first).putBoolean(QUICK_INSTANT, true).apply()
            rule.setContent {
                BridgeTheme {
                    Column {
                        SettingsScreen(BridgeState(), rememberScrollState(), true, true, RunMode.RESIDENT,
                            true, false, {}, {}, {}, {}, {})
                    }
                }
            }
            fun tap(label: String) = rule.onNodeWithText(label).performScrollTo().assertIsDisplayed().performClick()
            fun close() = rule.onNodeWithContentDescription(tr(R.string.close)).performScrollTo().performClick()
            tap(tr(R.string.quick_instant_name, tr(R.string.fingerprint_suffix, "Office", first)))
            rule.onNodeWithText(tr(R.string.quick_instant_hint)).performScrollTo().assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.quick_publish)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.share_entry_disabled)).assertDoesNotExist()
            tap(tr(R.string.quick_default))
            for (pin in pins) {
                rule.onNodeWithText(tr(R.string.quick_pin_suffix, pin)).performScrollTo().assertIsDisplayed()
            }
            tap(tr(R.string.quick_pin_suffix, second))
            rule.onNodeWithText(tr(R.string.quick_instant)).performScrollTo().assertIsOff()
            assertNull(context.instantClipboardPin())
            tap(tr(R.string.quick_methods))
            rule.onNodeWithText(tr(R.string.quick_publish)).performScrollTo().assertIsEnabled()
            rule.onNodeWithText(tr(R.string.quick_photo)).performScrollTo().assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.quick_instant)).assertDoesNotExist()
            close()
            tap(tr(R.string.share_entries))
            for (pin in pins) {
                rule.onNodeWithText(tr(R.string.fingerprint_suffix, tr(R.string.share_entry_disabled), pin))
                    .performScrollTo().assertIsDisplayed()
            }
            rule.onNodeWithText(tr(R.string.quick_publish)).assertDoesNotExist()
            close()
            close()
            rule.onNodeWithText(tr(R.string.quick_default_name, tr(R.string.fingerprint_suffix, "Office", second)))
                .performScrollTo().assertIsDisplayed()
        } finally {
            pins.forEach { Computers.remove(context, it) }
        }
    }

    @Test fun selectedTextIsNotAnAttachmentAndCanStillBeSentAsAFile() {
        val files = Intent(Intent.ACTION_PROCESS_TEXT).setType("text/plain")
            .putExtra(Intent.EXTRA_PROCESS_TEXT, "选中的文字")
            .putExtra(Intent.EXTRA_STREAM, Uri.parse("content://example/wrong")).sharedFiles()
        assertEquals("选中的文字", (files.single() as SendSource.Text).preview)
        var more = false
        rule.setContent {
            BridgeTheme { QuickPanel(files, null, {}, {}, { more = true }, true, {}) }
        }
        rule.onNodeWithText("选中的文字").assertIsDisplayed()
        assertTrue(ShadowDialog.getLatestDialog().window!!.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0)
        rule.onNodeWithText(tr(R.string.write_clipboard)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.quick_txt)).performClick()
        rule.onNodeWithText(tr(R.string.quick_txt)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.quick_more)).performClick()
        assertTrue(more)
    }

    @Test fun directShareOnlyShowsChosenDeviceAndTapCanBeCancelled() {
        Bridge.started(RunMode.RESIDENT)
        val peer = Computer("one", "MacBook Air")
        val other = Computer("two", "Fedora")
        val retries = mutableListOf<String>()
        Bridge.onRetryInbox = { retries += it }
        try {
            for (device in listOf(peer, other))
                Computers.savePair(context, device.pin, device.name, false, InetAddress.getLoopbackAddress(), null, true)
            rule.setContent {
                BridgeTheme {
                    QuickPanel(listOf(SendSource.Text("发送到电脑的文字")), peer.shortcutId(),
                        {}, {}, {}, true, {})
                }
            }
            rule.onNodeWithText(other.name).assertDoesNotExist()
            rule.onNodeWithText(peer.name).assertIsDisplayed()
            System.getenv("FLITKIN_UI_OUTPUT")?.let { dir ->
                val bitmap = rule.runOnIdle { ShadowDialog.getLatestDialog().window!!.decorView.drawToBitmap() }
                File(dir, "quick.png").outputStream().use { bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it) }
            }
            assertTrue(retries.isEmpty())
            rule.onNodeWithText(peer.name).performClick()
            rule.onNodeWithText(tr(R.string.cancel_send)).assertIsDisplayed().performClick()
            rule.onNodeWithText(peer.name).assertIsDisplayed()
            assertEquals(listOf(peer.pin), retries)
            assertNull(Outbox.state.value)
        } finally {
            Bridge.onRetryInbox = null
            Bridge.stopped()
            for (device in listOf(peer, other)) Computers.remove(context, device.pin)
        }
    }

    @Test fun notificationUsesPrivateActionsAndShortcutsOnlyAdvertiseComputers() {
        val actions = context.bridgeNotification().actions
        assertEquals(listOf(tr(R.string.quick_paste), tr(R.string.quick_photo)), actions.map { it.title })
        for (action in actions) {
            assertTrue(action.isAuthenticationRequired)
            val intent = org.robolectric.Shadows.shadowOf(action.actionIntent).savedIntent
            assertEquals(NotificationSend::class.java.name, intent.component?.className)
            assertFalse(context.packageManager.getActivityInfo(intent.component!!, 0).exported)
        }
        assertNotEquals(actions[0].actionIntent, actions[1].actionIntent)
        val mac = Computer("mac", "MacBook")
        val manager = context.getSystemService(android.content.pm.ShortcutManager::class.java)
        val address = InetAddress.getLoopbackAddress()
        try {
            Computers.savePair(context, mac.pin, mac.name, false, address, null, true)
            Computers.savePair(context, "phone", "Phone", false, address, ByteArray(32), true)
            Computers.savePair(context, "guest", "Guest", false, address, null, false)
            QuickDevices.publish(context)
            val id = manager.dynamicShortcuts.single().id
            assertEquals(mac.shortcutId(), id)
            assertTrue(manager.dynamicShortcuts.single().categories!!.contains("com.flitkin.bridge.DEVICE"))
            context.startup.edit().putBoolean(QUICK_PUBLISH, false).apply()
            QuickDevices.publish(context)
            assertTrue(manager.dynamicShortcuts.isEmpty())
        } finally {
            for (pin in listOf("mac", "phone", "guest")) Computers.remove(context, pin)
            context.startup.edit().remove(QUICK_PUBLISH).apply()
        }
    }

    @Test fun removingTrustClearsDefaultAndInstantPreference() {
        context.startup.edit().putString(QUICK_DEFAULT, "gone").putBoolean(QUICK_INSTANT, true).apply()
        QuickDevices.changed(context, emptyList())
        assertFalse(context.startup.contains(QUICK_DEFAULT))
        assertFalse(context.startup.getBoolean(QUICK_INSTANT, false))
    }

    @Test fun clipboardPicturesRequireSingleReviewedImage() {
        val source = SendSource.Document(Uri.parse("content://example/test"))
        val mac = Computer("mac", "Mac")
        fun batch(name: String) = SendBatch(mac, listOf(source), clipboard = true, reviewed = listOf(FileMetadata(name, 3)))
        assertTrue(batch("shot.jpg").picture)
        assertThrows(IllegalArgumentException::class.java) { batch("sample.pdf") }
    }
}
