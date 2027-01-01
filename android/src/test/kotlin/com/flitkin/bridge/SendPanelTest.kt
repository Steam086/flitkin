package com.flitkin.bridge

import androidx.compose.foundation.layout.Column
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w360dp-h800dp-mdpi", fontScale = 1.3f)
class SendPanelTest {
    @get:Rule val rule = createComposeRule()
    private val a = Delivery("peer1", "Desk", 7, 7, msg(R.string.received_named, "report.pdf"))
    private val b = Delivery("peer2", "Laptop", 7)
    private val pending = SendState(b.name, batchId = "batch", pin = b.pin, total = 7, deliveries = listOf(a, b))

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h800dp-xhdpi", fontScale = 1f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun currentFileProgressStaysSeparateFromDeliveryConfirmation() {
        var row by mutableStateOf(pending.copy(name = "Design Kit.zip", number = 2, sent = 1, size = 1000,
            bytesPerSecond = 8_250_000))
        rule.setContent { BridgeTheme { SendingPanel(row) {} } }
        val name = rule.onNodeWithText(row.name)
        val original = name.fetchSemanticsNode().boundsInRoot
        val batch = rule.onNodeWithText(tr(R.string.confirmed_batch, 8, 14))
        val first = rule.onNodeWithText(tr(R.string.sent_progress, tr(R.string.less_than_one_percent)))
            .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        assertTrue(original.right < first.left && original.center.y in first.top..first.bottom)
        for (percent in listOf(3, 68, 99)) {
            rule.runOnIdle { row = row.copy(sent = percent * 10L) }
            val label = tr(R.string.sent_progress, tr(R.string.percentage, percent))
            assertEquals(first, rule.onNodeWithText(label).fetchSemanticsNode().boundsInRoot)
            assertEquals(original, name.fetchSemanticsNode().boundsInRoot)
            batch.assertIsDisplayed()
        }
        rule.runOnIdle { row = row.copy(bytesPerSecond = 0) }
        rule.onNodeWithText(tr(R.string.transfer_paused)).assertIsDisplayed()
        rule.runOnIdle { row = row.copy(sent = row.size) }
        val info = rule.onNodeWithText(tr(R.string.file_index, 2, 7), substring = true).getUnclippedBoundsInRoot()
        val waiting = rule.onNodeWithText(tr(R.string.waiting_confirmation)).assertIsDisplayed().getUnclippedBoundsInRoot()
        assertTrue("metadata $info and confirmation $waiting", waiting.top >= info.bottom || waiting.left >= info.right + 12.dp)
        rule.onNodeWithText(tr(R.string.sent_progress, tr(R.string.percentage, 100))).assertDoesNotExist()
        batch.assertIsDisplayed()
    }

    @Test
    @Config(qualifiers = "zh-rCN-w320dp-h680dp-mdpi", fontScale = 2f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun activeRecipientKeepsItsNameBesideStopAtLargeFontSizes() {
        val laptop = b.copy(name = "MacBook Air")
        val transfer = pending.copy(peer = laptop.name, deliveries = listOf(a, laptop),
            name = "Design Kit.zip", sent = 68, size = 100)
        rule.setContent { BridgeTheme { SendingPanel(transfer) {} } }
        val title = rule.onNodeWithText(tr(R.string.send_to, laptop.name), useUnmergedTree = true)
        val layout = mutableListOf<TextLayoutResult>()
        title.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
        val result = layout.single()
        for (line in 0 until result.lineCount) {
            assertFalse(result.isLineEllipsized(line))
            assertTrue(result.getLineRight(line) <= result.size.width + 1f)
            assertTrue(result.getLineBottom(line) <= result.size.height + 1f)
        }
        val stop = rule.onNodeWithText(tr(R.string.stop_all)).assertHasClickAction().assertIsDisplayed()
            .fetchSemanticsNode().boundsInRoot
        assertTrue(stop.width >= 48f && stop.height >= 48f)
        assertFalse(title.fetchSemanticsNode().boundsInRoot.overlaps(stop))
        val device = tr(R.string.device_index, 2, 2, tr(R.string.lan))
        val file = tr(R.string.file_index, 1, 7)
        rule.onNodeWithText(tr(R.string.detail_lines, device, file)).assertIsDisplayed()
    }

    @Test @Config(qualifiers = "zh-rCN-w390dp-h844dp-mdpi", fontScale = 1f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun progressAndFollowingContentStayPutBetweenFiles() {
        var row by mutableStateOf(pending)
        rule.setContent {
            BridgeTheme {
                Column {
                    SendingPanel(row) {}
                    Text("Below")
                }
            }
        }
        fun positions() = listOf(tr(R.string.skip), "Below").map { rule.onNodeWithText(it).fetchSemanticsNode().boundsInRoot }
        val before = positions()
        for (name in listOf("First.jpg", "Long file name for a second attachment with two lines.png")) {
            val next = pending.copy(name = name)
            for (step in listOf(next, next.copy(size = 200, sent = 20), next.copy(size = 200, sent = 200),
                    pending.copy(preflight = SendStage.PREPARING))) {
                rule.runOnIdle { row = step }
                assertEquals("$name ${step.stage}", before, positions())
            }
        }
    }

    @Test fun activeRecipientAppearsOnceAndQueueDisclosureKeepsStopScopesVisible() {
        var row by mutableStateOf(pending)
        rule.setContent { BridgeTheme { SendingPanel(row) {} } }
        rule.onNodeWithText(tr(R.string.connecting)).assertIsDisplayed()
        rule.onAllNodesWithText(b.name, substring = true).assertCountEquals(1)
        rule.onNodeWithText(tr(R.string.sending)).assertDoesNotExist()
        rule.onNodeWithText(a.name).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.other_recipients, 1)).performClick()
        rule.onNodeWithText(a.name).assertIsDisplayed()
        rule.runOnIdle { row = row.copy(name = "file.png", number = 3, size = 200, sent = 75) }
        rule.onNodeWithText(tr(R.string.file_index, 3, 7), substring = true).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.confirmed_batch, 9, 14)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.stop_all)).assertHasClickAction().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.skip)).assertHasClickAction().assertIsDisplayed()
        rule.runOnIdle { row = row.copy(sent = 200) }
        rule.onNodeWithText(tr(R.string.waiting_confirmation)).assertIsDisplayed()
    }

    @Test fun partialDeliveryLeadsWithTheResultAndOnlyOffersRetryForTheMissedRecipient() {
        val failed = b.copy(outcome = msg(R.string.confirmed_count, 0, 7, msg(R.string.peer_offline)))
        val result = pending.copy(outcome = msg(R.string.partial_delivery, 1, 2), failed = true,
            deliveries = listOf(a, failed), canRetry = true)
        rule.setContent { BridgeTheme { SendingPanel(result) {} } }
        rule.onNodeWithContentDescription(tr(R.string.transfer_incomplete)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.partial_delivery, 1, 2)).assertIsDisplayed()
        rule.onNodeWithText(failed.message!!).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.retry)).performClick()
        rule.onNodeWithText(tr(R.string.retry_send_title, b.name)).assertIsDisplayed()
    }

    @Test fun failedPhotoIsRetryableOnHomeAndOnlyInItsRecipientSheetAfterDismissal() {
        val peer = Computer("desk", "Desk")
        val sender = TailSender { _, _ -> error("unexpected remote send") }
        val photo = SendSource.Document(android.net.Uri.parse("content://gallery/1"))
        val batch = SendBatch(peer, listOf(photo), reviewed = listOf(FileMetadata("lake.jpg", 42)))
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            assertTrue(Outbox.start(batch))
            val result = checkNotNull(Outbox.state.value)
            var pin by mutableStateOf<String?>(null)
            rule.setContent {
                BridgeTheme {
                    val selected = pin
                    if (selected == null) HomeSendPanel(result) {}
                    else SendSheet(remember(selected) { SendDraft(peer.copy(pin = selected)) }, {}, {}, {}, trayCount = 2)
                }
            }
            rule.onNodeWithText("lake.jpg").assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.retry)).assertIsEnabled().performClick()
            rule.onNodeWithText(qty(R.plurals.retry_unconfirmed, 1)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.cancel)).performClick()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.runOnIdle { pin = "laptop" }
            rule.onNodeWithText("lake.jpg").assertDoesNotExist()
            rule.runOnIdle { pin = peer.pin }
            rule.onNodeWithText("lake.jpg").assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.remove)).performClick()
            val title = tr(R.string.remove_pending, peer.name)
            rule.onNode(hasText(tr(R.string.remove)) and hasAnyAncestor(isDialog() and hasAnyDescendant(hasText(title))))
                .performClick()
            rule.onNodeWithText("lake.jpg").assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.send_from_tray, 2)).performScrollTo().assertIsDisplayed()
        } finally {
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
        }
    }

    @Test fun aSuccessfulSendFitsOneRowAndOnlyTheLatestSuccessCanTimeOut() {
        val success = SendState("Desk", batchId = "first", outcome = msg(R.string.received_named, "note.txt"))
        var task by mutableStateOf(success)
        val dismissed = mutableListOf<String>()
        rule.mainClock.autoAdvance = false
        rule.setContent {
            BridgeTheme {
                Column {
                    HomeSendPanel(task) { dismissed += it.batchId }
                    Text("next")
                }
            }
        }
        rule.mainClock.advanceTimeBy(200)
        rule.onNodeWithText(success.result!!, substring = true).assertIsDisplayed()
        assertTrue(rule.onNodeWithText("next").fetchSemanticsNode().boundsInRoot.top <= 60f)
        rule.mainClock.advanceTimeBy(3000)
        assertTrue("Early dismissal $dismissed", dismissed.isEmpty())
        rule.runOnIdle { task = success.copy(batchId = "error", failed = true, outcome = msg(R.string.peer_offline)) }
        rule.mainClock.advanceTimeUntil(1000) {
            rule.onAllNodesWithText(tr(R.string.peer_offline)).fetchSemanticsNodes().isNotEmpty()
        }
        rule.onNodeWithText(tr(R.string.peer_offline)).assertIsDisplayed()
        rule.mainClock.advanceTimeBy(6000)
        assertTrue(dismissed.isEmpty())
        rule.runOnIdle { task = success.copy(batchId = "second") }
        rule.mainClock.advanceTimeUntil(1000) {
            rule.onAllNodesWithText(success.result!!, substring = true).fetchSemanticsNodes().isNotEmpty()
        }
        rule.mainClock.advanceTimeBy(6000)
        assertEquals(listOf("second"), dismissed)
        rule.mainClock.autoAdvance = true
    }
}
