package com.flitkin.bridge

import android.content.Context
import android.graphics.Insets
import android.text.format.Formatter
import android.view.WindowInsets
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.*
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class RecipientPickerTest {
    @get:Rule val rule = createComposeRule()
    private val a = Computer("aaa1234", "Mac")
    private val b = Computer("bbb1234", "PC")
    private val devices = BridgeState().peerStatuses(listOf(a, b), setOf(a.pin, b.pin))

    @Test fun quickSendPreselectsAndNetworkChangesCannotSilentlyReduceTheSet() {
        val draft = SendDraft(b)
        var peers by mutableStateOf(devices)
        var sent = emptyList<Computer>()
        rule.setContent {
            BridgeTheme {
                Column {
                    RecipientPicker(peers, draft.recipients, false, 1024, true) { sent = it }
                }
            }
        }
        rule.onNodeWithText(b.name).assertIsOn()
        val before = rule.onNodeWithText(b.name).fetchSemanticsNode().boundsInRoot
        rule.onNode(hasText(b.name) and hasStateDescription(tr(R.string.recipient_position, 1))).assertIsOn()
        rule.onNodeWithText(tr(R.string.send_to_device, b.name)).assertIsEnabled()
        rule.onNodeWithText(a.name).performClick()
        val send = rule.onNodeWithText(qty(R.plurals.send_to_devices, 2))
        assertEquals(before, rule.onNodeWithText(b.name).fetchSemanticsNode().boundsInRoot)
        rule.onNode(hasText(a.name) and hasStateDescription(tr(R.string.recipient_position, 2))).assertIsOn()
        val total = Formatter.formatFileSize(ApplicationProvider.getApplicationContext<Context>(), 2048)
        rule.onNodeWithText(total, substring = true).assertIsDisplayed()
        rule.runOnIdle { peers = devices.take(1) }
        send.assertIsNotEnabled()
        rule.runOnIdle { peers = devices }
        send.performClick()
        assertEquals(listOf(b, a), sent)
        rule.onNodeWithText(b.name).performClick()
        rule.onNodeWithText(tr(R.string.send_to_device, a.name)).assertIsEnabled()
        rule.onNode(hasText(a.name) and hasStateDescription(tr(R.string.recipient_position, 1))).assertIsOn()
        assertEquals(before, rule.onNodeWithText(b.name).fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithText(tr(R.string.queued_size, formatSize(1024))).assertDoesNotExist()
    }

    @Test fun clipboardHasASeparateSingleSelectionAndNeverPreselectsAPhone() {
        val draft = SendDraft(a)
        draft.recipients.value = listOf(a.pin, b.pin)
        rule.setContent {
            BridgeTheme {
                Column {
                    RecipientPicker(devices, draft.clipboardTarget, true, 4, true) {}
                }
            }
        }
        rule.onNodeWithText(a.name).assertIsSelected()
        rule.onNodeWithText(b.name).performClick()
        rule.onNodeWithText(a.name).assertIsNotSelected()
        rule.onNodeWithText(tr(R.string.write_to_clipboard, b.name)).assertIsEnabled()
        assertEquals(listOf(b.pin), draft.clipboardTarget.value)
        assertEquals(listOf(a.pin, b.pin), draft.recipients.value)
        val phone = SendDraft(a.copy(phoneAddress = "192.168.1.3"))
        assertFalse(phone.clipboard)
        assertTrue(phone.clipboardTarget.value.isEmpty())
    }

    private fun keyboard(bottom: Int) = rule.runOnIdle {
        val view = ShadowDialog.getLatestDialog().window!!.decorView
        view.dispatchApplyWindowInsets(WindowInsets.Builder()
            .setInsets(WindowInsets.Type.ime(), Insets.of(0, 0, 0, bottom))
            .setVisible(WindowInsets.Type.ime(), bottom > 0).build())
    }

    @Test
    @Config(qualifiers = "zh-rCN-w320dp-h690dp-mdpi", fontScale = 1.5f)
    fun keyboardLeavesARecipientAndTheNextStepVisible() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val draft = SendDraft()
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            for (pc in listOf(a, b)) {
                Computers.savePair(app, pc.pin, pc.name, false, InetAddress.getLoopbackAddress(), null, true)
                Computers.configure(app, pc.pin, pc.name, TailRoute("100.64.0.8"), true)
            }
            rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
            rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            val field = rule.onNode(hasSetTextAction())
            field.performClick()
            keyboard(300)
            field.performTextInput("草稿\n".repeat(5))
            val first = rule.onAllNodes(hasText(a.name) or hasText(b.name)).onFirst()
            first.assertIsDisplayed()
            assertTrue(first.fetchSemanticsNode().boundsInRoot.bottom <= 390)
            rule.onNodeWithText(tr(R.string.choose_computer)).assertIsDisplayed()
            rule.onNodeWithText(b.name).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.write_to_clipboard, b.name)).assertIsDisplayed().assertIsEnabled()
        } finally {
            Bridge.stopped()
            for (pc in listOf(a, b)) Computers.remove(app, pc.pin)
        }
    }

    @Test fun switchingDeliveryKeepsOneTargetAndRequiresAnExplicitChoiceForSeveral() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val draft = SendDraft()
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            for (pc in listOf(a, b)) {
                Computers.savePair(app, pc.pin, pc.name, false, InetAddress.getLoopbackAddress(), null, true)
                Computers.configure(app, pc.pin, pc.name, TailRoute("100.64.0.8"), true)
            }
            rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
            rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            rule.onNode(hasSetTextAction()).performTextInput("Hello")
            rule.onNodeWithText(b.name).performScrollTo().performClick()
            val txt = rule.onNodeWithText(tr(R.string.txt_file))
            val copy = rule.onNodeWithText(tr(R.string.desktop_clipboard))
            txt.performScrollTo().performClick()
            rule.onNodeWithText(b.name).assertIsOn()
            rule.onNodeWithText(tr(R.string.send_to_device, b.name)).assertIsEnabled()
            copy.performScrollTo().performClick()
            rule.onNodeWithText(b.name).assertIsSelected()
            rule.onNodeWithText(tr(R.string.files_kind)).performClick()
            rule.onNodeWithText(b.name).assertIsOn()
            rule.onNodeWithText(a.name).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            txt.assertIsSelected()
            copy.performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.pick_one_computer)).performScrollTo().assertIsDisplayed()
            for (pc in listOf(a, b)) rule.onNodeWithText(pc.name).assertIsNotSelected()
            rule.onNodeWithText(tr(R.string.write_clipboard)).assertIsNotEnabled()
            txt.performScrollTo().performClick()
            assertEquals(listOf(b.pin, a.pin), draft.recipients.value)
            copy.performScrollTo().performClick()
            rule.onNodeWithText(a.name).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.write_to_clipboard, a.name)).assertIsEnabled()
        } finally {
            Bridge.stopped()
            for (pc in listOf(a, b)) Computers.remove(app, pc.pin)
        }
    }

    @Test fun switchingToTextKeepsTheSelectedTemporaryPhoneAsATxtRecipient() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val draft = SendDraft()
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            Computers.savePair(app, a.pin, a.name, false, InetAddress.getLoopbackAddress(), null, true)
            Computers.savePair(app, b.pin, "Pixel 10", false, InetAddress.getLoopbackAddress(), ByteArray(32), false)
            rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
            rule.onNodeWithText("Pixel 10").performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            rule.onNodeWithText(tr(R.string.txt_file)).assertIsSelected()
            rule.onNode(hasSetTextAction()).performTextInput("Hello")
            rule.onNodeWithText(tr(R.string.send_to_device, "Pixel 10")).assertIsEnabled()
            assertTrue(draft.clipboardTarget.value.isEmpty())
        } finally {
            Bridge.stopped()
            Computers.remove(app, a.pin)
            Computers.remove(app, b.pin)
        }
    }

    @Test fun keyboardLeavesTheEditorAndMultiSendReachableWithoutMovingTheTabs() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val draft = SendDraft()
        val phones = listOf("手机甲", "手机乙")
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.168.1.2") }
        try {
            for (name in phones) {
                Computers.savePair(app, name, name, false, InetAddress.getLoopbackAddress(), ByteArray(32), true)
            }
            rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
            rule.onNodeWithText(tr(R.string.files_kind)).performClick()
            val tabs = rule.onNodeWithText(tr(R.string.text_kind))
            val initial = tabs.fetchSemanticsNode().boundsInRoot
            for (name in phones) rule.onNodeWithText(name).performScrollTo().performClick()
            val send = rule.onNodeWithText(qty(R.plurals.send_to_devices, 2))
            send.assertIsDisplayed().assertIsNotEnabled()
            tabs.performClick()
            rule.onNodeWithText(tr(R.string.txt_file)).assertIsSelected()
            val field = rule.onNode(hasSetTextAction())
            field.performClick().assertIsFocused()
            val imeHeight = 300
            keyboard(imeHeight)
            field.performTextInput("消息\n".repeat(24))
            field.assertIsDisplayed().assertIsFocused()
            rule.onNodeWithText(tr(R.string.paste)).assertIsDisplayed()
            assertEquals(initial, tabs.fetchSemanticsNode().boundsInRoot)
            send.assertIsDisplayed().assertIsEnabled()
            assertTrue(send.fetchSemanticsNode().boundsInRoot.bottom <= 844 - imeHeight)
            assertEquals(initial, tabs.fetchSemanticsNode().boundsInRoot)
            rule.onNodeWithText(tr(R.string.files_kind)).performClick()
            keyboard(0)
            assertEquals(initial, tabs.fetchSemanticsNode().boundsInRoot)
            assertEquals(phones, draft.recipients.value)
            send.assertIsDisplayed().assertIsNotEnabled()
        } finally {
            Bridge.stopped()
            for (name in phones) Computers.remove(app, name)
        }
    }

    @Test
    @Config(qualifiers = "zh-rCN-w640dp-h320dp-land-night-mdpi", fontScale = 1.8f)
    fun largeLandscapeTextScrollsUnderTheTabsAndTrayStillGuardsTheDraft() {
        val draft = SendDraft()
        var opened = false
        rule.setContent {
            BridgeTheme { SendSheet(draft, {}, {}, {}, trayCount = 2, onTray = { opened = true }) }
        }
        val files = rule.onNodeWithText(tr(R.string.files_kind))
        val initial = files.fetchSemanticsNode().boundsInRoot
        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        val field = rule.onNode(hasSetTextAction())
        field.performClick()
        keyboard(164)
        field.performTextInput("保留这条草稿")
        field.performScrollTo().assertIsDisplayed().assertIsFocused()
        rule.onNodeWithText(tr(R.string.paste)).performScrollTo().assertIsDisplayed()
        keyboard(0)
        rule.onNodeWithText(tr(R.string.txt_file)).performScrollTo().performClick()
        assertEquals(initial, files.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
        files.performClick()
        rule.onNodeWithText(tr(R.string.send_from_tray, 2)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.keep_editing)).performClick()
        assertFalse(opened)
        rule.onNode(hasSetTextAction()).assertTextEquals("保留这条草稿")
        assertEquals(initial, files.fetchSemanticsNode().boundsInRoot)
        files.performClick()
        rule.onNodeWithText(tr(R.string.send_from_tray, 2)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.discard_text)).performClick()
        assertTrue(opened)
    }

    @Test fun compactEditorKeepsTheDraftAcrossModesAndOnlyOffersClearForNonemptyText() {
        val draft = SendDraft()
        var starts = 0
        rule.setContent { BridgeTheme { SendSheet(draft, { starts++ }, {}, {}) } }
        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        val clear = rule.onNodeWithText(tr(R.string.clear))
        val clipboard = rule.onNodeWithText(tr(R.string.desktop_clipboard))
        val txt = rule.onNodeWithText(tr(R.string.txt_file))
        val field = rule.onNode(hasSetTextAction())
        clear.assertDoesNotExist()
        clipboard.assertIsSelected()
        rule.onNodeWithText(tr(R.string.replace_contents)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.multiple_recipients)).assertIsDisplayed()
        field.performTextInput("草稿")
        txt.performClick().assertIsSelected()
        rule.onNodeWithText(SendSource.Text.NAME).assertIsDisplayed()
        clipboard.performClick().assertIsSelected()
        field.assertTextEquals("草稿")
        clear.performClick().assertDoesNotExist()
        assertEquals("", draft.input.text)
        rule.onNodeWithText(tr(R.string.input_text)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.choose_computer)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.enable_bridge)).assertIsDisplayed().performClick()
        assertEquals(1, starts)
        try {
            rule.runOnIdle { Bridge.stopped(R.string.service_failed) }
            rule.onNodeWithText(tr(R.string.service_failed)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.enable_bridge)).assertIsEnabled()
        } finally {
            Bridge.stopped()
        }
    }

    @Test
    @Config(qualifiers = "zh-rCN-w320dp-h690dp-mdpi", fontScale = 1.5f)
    fun largeTextStacksDeliveryOptionsAboveTheEnableButton() {
        val draft = SendDraft()
        rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        fun bounds(label: String) = rule.onNodeWithText(label).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val clipboard = bounds(tr(R.string.desktop_clipboard))
        val txt = bounds(tr(R.string.txt_file))
        assertTrue(clipboard.bottom <= txt.top)
        assertTrue(txt.bottom <= bounds(tr(R.string.enable_bridge)).top)
        rule.onNodeWithText(tr(R.string.txt_file)).performClick().assertIsSelected()
    }

    @Test fun generalSendStartsWithContentAndDoesNotRequireAPeerToPickFiles() {
        val draft = SendDraft()
        rule.setContent {
            BridgeTheme { SendSheet(draft, {}, {}, {}) }
        }
        rule.onNodeWithText(tr(R.string.files_kind)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.photos_videos)).assertIsEnabled()
        rule.onNodeWithText(tr(R.string.files)).assertIsEnabled()
        rule.onNodeWithText(tr(R.string.text_kind)).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.input_text)).assertExists()
    }

    @Test fun textEditingKeepsControlsAndSelectionStableThroughKeyboardFrames() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val draft = SendDraft()
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            Computers.savePair(app, a.pin, a.name, false, InetAddress.getLoopbackAddress(), ByteArray(32), true)
            rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
            val tab = rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            val field = rule.onNode(hasSetTextAction())
            rule.onNodeWithText(tr(R.string.txt_file)).performClick()
            rule.onNodeWithText(a.name).performClick()
            field.performClick().performTextInput("draft")
            val send = rule.onNodeWithText(tr(R.string.send_to_device, a.name))
            val paste = rule.onNodeWithText(tr(R.string.paste))
            val clear = rule.onNodeWithText(tr(R.string.clear))
            val top = tab.fetchSemanticsNode().boundsInRoot
            val start = field.fetchSemanticsNode().boundsInRoot.top
            val left = paste.fetchSemanticsNode().boundsInRoot.left
            val right = clear.fetchSemanticsNode().boundsInRoot.right
            for (bottom in listOf(1, 120, 250, 360, 395, 350, 120, 0)) {
                keyboard(bottom)
                assertEquals(top, tab.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
                assertEquals(start, field.assertIsFocused().fetchSemanticsNode().boundsInRoot.top, 1f)
                assertEquals(left, paste.assertIsDisplayed().fetchSemanticsNode().boundsInRoot.left, 1f)
                assertEquals(right, clear.assertIsDisplayed().fetchSemanticsNode().boundsInRoot.right, 1f)
                rule.onNodeWithText(tr(R.string.txt_file)).assertIsSelected().assertIsDisplayed()
                rule.onNodeWithText(a.name).assertIsOn().assertIsDisplayed()
                assertTrue(send.assertIsEnabled().fetchSemanticsNode().boundsInRoot.bottom <= 844 - bottom)
            }
            keyboard(430)
            rule.onNodeWithText(tr(R.string.new_transfer)).assertIsNotDisplayed()
            tab.assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.txt_file)).assertIsSelected().assertIsDisplayed()
            keyboard(470)
            tab.assertIsNotDisplayed()
            rule.onNodeWithText(tr(R.string.txt_file)).assertIsSelected().assertIsDisplayed()
            clear.performClick()
            assertTrue(draft.input.text.isEmpty())
            send.assertIsNotEnabled()
        } finally {
            Bridge.stopped()
            Computers.remove(app, a.pin)
        }
    }

    @Test fun finishedTextKeepsTheEditorDrawnUntilTheWindowIsRemoved() {
        val draft = SendDraft()
        var returned = false
        rule.setContent { BridgeTheme { SendSheet(draft, {}, { returned = true }, {}) } }
        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("draft")
        rule.runOnIdle { draft.pending = "already-finished" }
        rule.waitForIdle()
        assertTrue(returned)
        rule.onNodeWithText(tr(R.string.new_transfer), useUnmergedTree = true).assertIsDisplayed()
        rule.onNode(hasSetTextAction(), useUnmergedTree = true).assertTextEquals("draft")
    }

    @Test fun progressWaitsForSlowSendsAndPreservesTheEditorHeader() {
        val draft = SendDraft(a)
        val peer = a.copy(route = TailRoute("100.64.0.9", RouteMode.TAIL))
        val batch = SendBatch(peer, listOf(SendSource.Text("Hello")), clipboard = true)
        val release = CountDownLatch(1)
        val sender = TailSender { _, _ -> release.await(5, TimeUnit.SECONDS) }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            rule.setContent { BridgeTheme { SendSheet(draft, {}, {}, {}) } }
            rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            rule.onNode(hasSetTextAction()).performTextInput("Hello")
            val close = rule.onNodeWithContentDescription(tr(R.string.close))
            val before = close.fetchSemanticsNode().boundsInRoot
            rule.mainClock.autoAdvance = false
            rule.runOnIdle {
                assertTrue(Outbox.start(batch))
                draft.pending = batch.id
            }
            rule.mainClock.advanceTimeBy(80)
            rule.onNodeWithText(tr(R.string.stop_batch)).assertDoesNotExist()
            rule.mainClock.advanceTimeBy(320)
            rule.onNodeWithText(tr(R.string.stop_batch)).assertIsDisplayed()
            assertEquals(before, close.fetchSemanticsNode().boundsInRoot)
        } finally {
            rule.mainClock.autoAdvance = true
            Outbox.cancel()
            release.countDown()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
        }
    }

    @Test fun sendAndFoldersUseTheDisplayedHomeOrderWithoutChangingSelectionOrder() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            for (pc in listOf(a, b)) {
                Computers.savePair(app, pc.pin, pc.name, false, InetAddress.getLoopbackAddress(), ByteArray(32), true)
            }
            val peers = Computers.all.value
            val state = Bridge.state.value
            val last = peers.last()
            val row = TransferRecord("", "example.txt", last.name, 1, 1, sent = true, devicePin = last.pin)
            val session = FolderSession(app)
            val draft = SendDraft()
            var page by mutableStateOf<BridgePage?>(BridgePage.Home)
            val checks = ReceiptChecks()
            rule.setContent {
                CompositionLocalProvider(LocalReceiptChecks provides checks) {
                    BridgeTheme {
                        when (page) {
                            BridgePage.Home -> DeviceList(rememberLazyListState(), state, peers, emptySet(),
                                null, false, {}, {}, listOf(RecentTransfer(row, 1, 1)), {}, {}) {}
                            BridgePage.Folders -> Column { FolderScreen(state, session, {}, {}) }
                            else -> SendSheet(draft, {}, {}, {})
                        }
                    }
                }
            }
            fun position(name: String) = rule.onNodeWithText(name, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            assertTrue(position(last.name).left < position(peers.first().name).left)
            rule.runOnIdle { page = BridgePage.Folders }
            assertTrue(position(last.name).top < position(peers.first().name).top)
            rule.runOnIdle { page = null }
            assertTrue(position(last.name).top < position(peers.first().name).top)
            for (peer in peers) rule.onNodeWithText(peer.name).performClick()
            assertEquals(peers.map { it.pin }, draft.recipients.value)
        } finally {
            Bridge.stopped()
            for (pc in listOf(a, b)) Computers.remove(app, pc.pin)
        }
    }
}
