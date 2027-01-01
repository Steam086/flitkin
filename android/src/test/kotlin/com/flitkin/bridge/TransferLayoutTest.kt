package com.flitkin.bridge

import android.content.Context
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.*
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import kotlinx.coroutines.flow.first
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
class TransferLayoutTest {
    @get:Rule val rule = createComposeRule()

    private fun bounds(text: String) = rule.onNodeWithText(text, useUnmergedTree = true)
        .fetchSemanticsNode().boundsInRoot

    private fun waitFor(text: String) = rule.waitUntil(5000) {
        rule.onAllNodesWithText(text, substring = true, useUnmergedTree = true)
            .fetchSemanticsNodes().isNotEmpty()
    }

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h740dp-mdpi")
    fun emptyHistoryKeepsItsTabsAndMessageWhileEachFilterLoads() {
        val scroll = LazyListState()
        var ready by mutableIntStateOf(HistoryFilter.All.direction)
        rule.setContent {
            BridgeTheme {
                HistoryPageScreen(scroll, ListSnapshot(emptyList())) { query, index ->
                    if (query.direction != ready) null
                    else HistoryLoad(HistoryPage(HistoryRange(query, 0, 0, 0), index, emptyList()))
                }
            }
        }
        fun tabs() = HistoryFilter.entries.map {
            val node = rule.onNodeWithText(it.label).assertIsDisplayed().fetchSemanticsNode()
            node.id to node.boundsInRoot
        }
        rule.onNodeWithText(tr(R.string.all)).assertIsSelected()
        val original = tabs()
        for (filter in listOf(HistoryFilter.Sent, HistoryFilter.Received, HistoryFilter.All)) {
            rule.onNodeWithText(filter.label).performClick()
            assertEquals(original, tabs())
            rule.onNodeWithText(filter.label).assertIsSelected()
            rule.onNodeWithText(filter.emptyLabel).assertIsDisplayed()
            rule.onNode(hasProgressBarRangeInfo(ProgressBarRangeInfo.Indeterminate)).assertDoesNotExist()
            rule.runOnIdle { ready = filter.direction }
            assertEquals(original, tabs())
            rule.onNodeWithText(filter.emptyLabel).assertIsDisplayed()
        }
    }

    @Test fun historyFiltersKeepRowsAndIgnoreLateResultsDuringRapidTaps() {
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        val sent = TransferRecord("", "out.txt", "Peer", 1, 2, id = 2, sent = true)
        val received = TransferRecord("content://example/1", "in.txt", "Peer", 1, 1, id = 1)
        val pages = mutableStateMapOf<Int, HistoryLoad>()
        fun complete(filter: HistoryFilter, vararg rows: TransferRecord) {
            val range = HistoryRange(HistoryQuery(filter.direction), rows.size, rows.maxOf { it.id }, 0)
            pages[filter.direction] = HistoryLoad(HistoryPage(range, 0, rows.toList()))
        }
        complete(HistoryFilter.All, sent, received)
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme {
                    HistoryPageScreen(scroll, ListSnapshot(listOf(sent))) { query, _ -> pages[query.direction] }
                }
            }
        }
        val devices = bounds(tr(R.string.all_devices))
        rule.onNodeWithText(HistoryFilter.Sent.label).performClick()
        rule.onNodeWithText(sent.name).assertIsDisplayed()
        rule.onNodeWithText(received.name).assertDoesNotExist()
        rule.onNodeWithText(qty(R.plurals.history_count, 1)).assertIsDisplayed()
        assertEquals(devices, bounds(tr(R.string.all_devices)))
        rule.onNodeWithText(HistoryFilter.Received.label).performClick()
        rule.runOnIdle { complete(HistoryFilter.Sent, sent.copy(name = "late.txt")) }
        rule.onNodeWithText(HistoryFilter.Received.label).assertIsSelected()
        rule.onNodeWithText("late.txt").assertDoesNotExist()
        rule.onNodeWithText(received.name).assertIsDisplayed()
        rule.onNodeWithText(sent.name).assertDoesNotExist()
        rule.runOnIdle { complete(HistoryFilter.Received, received.copy(name = "fresh.txt")) }
        rule.onNodeWithText("fresh.txt").assertIsDisplayed()
        rule.onNodeWithText(received.name).assertDoesNotExist()
        assertEquals(devices, bounds(tr(R.string.all_devices)))
    }

    @Test fun aPartialPageCannotProveAnotherFilterIsEmptyOrAcceptStaleActions() {
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        val rows = List(HISTORY_PAGE_SIZE) { i ->
            TransferRecord("", "out$i.txt", "Peer", 1, 1, id = i + 1L, sent = true)
        }
        val range = HistoryRange(HistoryQuery(), rows.size + 1, rows.size + 1L, 0)
        val all = HistoryLoad(HistoryPage(range, 0, rows))
        var received by mutableStateOf<HistoryLoad?>(null)
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme {
                    HistoryPageScreen(scroll, ListSnapshot(rows.take(1))) { query, _ ->
                        if (query.direction == HistoryFilter.All.direction) all else received
                    }
                }
            }
        }
        val more = tr(R.string.more_for_named, rows.first().name)
        rule.onNodeWithContentDescription(more).assertIsEnabled()
        rule.onNodeWithText(HistoryFilter.Received.label).performClick()
        rule.onNodeWithText(HistoryFilter.Received.emptyLabel).assertDoesNotExist()
        rule.onNodeWithText(HistoryFilter.Received.label).assertIsSelected()
        rule.onNodeWithText(rows.first().name).assertDoesNotExist()
        rule.onNodeWithContentDescription(more).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.all_devices)).assertIsDisplayed()
        rule.onNodeWithText(qty(R.plurals.history_count, range.count)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.next_page)).assertDoesNotExist()
        rule.runOnIdle { received = HistoryLoad(null) }
        rule.onNodeWithText(tr(R.string.history_failed)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.retry)).assertIsEnabled()
        rule.onNodeWithText(rows.first().name).assertDoesNotExist()
    }

    @Test fun incompleteSendsStaySeparateFromReceivedAndNeverCountAsDelivered() {
        val row = IncompleteSend("queue", "gone", "pin", "Office", "missed.txt", 0, 1, storeSendReason(msg(R.string.peer_offline)), 1L)
        rule.setContent {
            BridgeTheme {
                HistoryPageScreen(remember { LazyListState() }, ListSnapshot(emptyList()), incomplete = listOf(row)) { query, index ->
                    HistoryLoad(HistoryPage(HistoryRange(query, 0, 0, 0), index, emptyList()))
                }
            }
        }
        val incomplete = rule.onNodeWithText(tr(R.string.incomplete_sends, 1))
        rule.onNodeWithText(tr(R.string.received)).performClick()
        incomplete.assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.sent)).performClick()
        rule.onNodeWithText(tr(R.string.no_sent)).assertIsDisplayed()
        incomplete.performClick()
        rule.onNodeWithText(tr(R.string.unconfirmed_file, row.name)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.confirmed_count, 0, 1, tr(R.string.peer_offline))).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.retry_reselect)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.retry)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.delete_history)).performClick()
        rule.onNodeWithText(tr(R.string.forget_incomplete)).assertIsDisplayed()
    }

    @Test fun incompleteSendsLabelOnlyTheFirstOfSeveralUnconfirmedFiles() {
        var row by mutableStateOf(IncompleteSend("queue", "gone", "pin", "Office", "draft.txt", 1, 3,
            storeSendReason(msg(R.string.confirmed_count, 1, 3, msg(R.string.send_stopped))), 1L))
        rule.setContent { BridgeTheme { IncompleteSends(listOf(row)) {} } }
        rule.onNodeWithText(tr(R.string.incomplete_sends, 1)).performClick()
        rule.onNodeWithText(tr(R.string.first_unsent, row.name)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.confirmed_count, 1, 3, tr(R.string.send_stopped))).assertIsDisplayed()
        rule.runOnIdle {
            row = row.copy(confirmed = 2, name = "last.txt",
                storedReason = storeSendReason(msg(R.string.confirmed_count, 2, 3, msg(R.string.send_stopped))))
        }
        rule.onNodeWithText(tr(R.string.unconfirmed_file, row.name)).assertIsDisplayed()
    }

    @Test @Config(qualifiers = "en-rUS-w360dp-h740dp-mdpi")
    fun incompleteSendsUseRemainingCountInsteadOfMissingNamesUrisOrPaths() {
        var row by mutableStateOf(IncompleteSend("queue", "gone", "pin", "Office", "", 1, 3,
            storeSendReason(msg(R.string.confirmed_count, 1, 3, msg(R.string.stopped_verify))), 1L))
        rule.setContent { BridgeTheme { IncompleteSends(listOf(row)) {} } }
        rule.onNodeWithText(tr(R.string.incomplete_sends, 1)).performClick()
        rule.onNodeWithText(qty(R.plurals.unconfirmed_files, 2)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.files_kind), substring = true).assertDoesNotExist()
        for (name in listOf("content://example/document/42", "/storage/example/draft.txt")) {
            rule.runOnIdle {
                row = row.copy(name = name, confirmed = 0, total = 1,
                    storedReason = storeSendReason(msg(R.string.confirmed_count, 0, 1, msg(R.string.stopped_verify))))
            }
            rule.onNodeWithText(qty(R.plurals.unconfirmed_files, 1)).assertIsDisplayed()
            rule.onNodeWithText(name, substring = true).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.confirmed_count, 0, 1, tr(R.string.stopped_verify))).assertIsDisplayed()
        }
    }

    @Test fun historyFailureCanRetryWithoutSwitchingTabs() {
        val scroll = LazyListState()
        var attempts = 0
        rule.setContent {
            BridgeTheme {
                HistoryPageScreen(scroll, null) { query, index ->
                    remember {
                        if (++attempts == 1) HistoryLoad(null)
                        else HistoryLoad(HistoryPage(HistoryRange(query, 0, 0L, 0), index, emptyList()))
                    }
                }
            }
        }
        waitFor(tr(R.string.history_failed))
        rule.onNodeWithText(tr(R.string.retry)).performClick()
        waitFor(tr(R.string.no_history))
        rule.onNodeWithText(tr(R.string.history_failed)).assertDoesNotExist()
        assertEquals(2, attempts)
    }

    @Test fun largeHistoryCanSelectAcrossPagesAndChangeFilters() {
        val history = TransferHistory.get(ApplicationProvider.getApplicationContext<Context>())
        val fixtures = List(150) { i -> TransferRecord("", "entry$i.txt", "History test peer", 12, i.toLong(),
            sent = true, devicePin = "layout-history") }
        history.recordAll(fixtures)
        try {
            val scroll = LazyListState()
            val checks = ReceiptChecks()
            rule.setContent {
                CompositionLocalProvider(LocalReceiptChecks provides checks) {
                    BridgeTheme { TransferHistoryScreen(scroll, history) {} }
                }
            }
            waitFor(tr(R.string.all_devices))
            rule.onNodeWithText(tr(R.string.all_devices)).performClick()
            rule.onAllNodesWithText("History test peer").onLast().performClick()
            val first = hasText("entry149.txt") and SemanticsMatcher.keyIsDefined(SemanticsActions.OnLongClick)
            rule.waitUntil(5000) { rule.onAllNodes(first).fetchSemanticsNodes().isNotEmpty() }
            rule.onNode(first).performSemanticsAction(SemanticsActions.OnLongClick)
            rule.onNodeWithText(tr(R.string.select_all)).performClick()
            waitFor(tr(R.string.records_selected, 150))
            rule.onNodeWithContentDescription(tr(R.string.next_page)).assertDoesNotExist()
            rule.runOnIdle { assertEquals(HISTORY_PAGE_SIZE + 1, scroll.layoutInfo.totalItemsCount) }
            rule.onNode(hasScrollAction()).performScrollToIndex(HISTORY_PAGE_SIZE - 5)
            rule.waitUntil(5000) { rule.runOnIdle { scroll.layoutInfo.totalItemsCount == 151 } }
            rule.runOnIdle { scroll.requestScrollToItem(HISTORY_PAGE_SIZE) }
            waitFor("entry21.txt")
            rule.onNodeWithText("entry21.txt").performClick()
            waitFor(tr(R.string.records_selected, 149))
            rule.onNodeWithText(tr(R.string.select_all)).performClick()
            waitFor(tr(R.string.records_selected, 150))
            rule.onNodeWithText(tr(R.string.deselect_all)).performClick()
            rule.onNodeWithContentDescription(tr(R.string.delete_history)).assertDoesNotExist()
            rule.runOnIdle { scroll.requestScrollToItem(0) }
            waitFor("entry149.txt")
            rule.onNodeWithText(tr(R.string.received)).performClick()
            waitFor(tr(R.string.no_received))
            rule.onNodeWithContentDescription(tr(R.string.delete_history)).assertDoesNotExist()
        } finally {
            kotlinx.coroutines.runBlocking {
                history.remove(history.files().first().orEmpty().filter { it.devicePin == "layout-history" })
            }
        }
    }

    @Test fun restoredSentPositionCanReturnToLatestAndSearchKeepsBothFilters() {
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        val rows = List(33) { i ->
            val device = if (i == 10) "Office" else "Laptop"
            val name = if (i == 0 || i == 10) "report.PDF" else "item-$i.zip"
            TransferRecord("", name, device, 10, System.currentTimeMillis() - i * 86400000L,
                id = 33L - i, sent = true, devicePin = device)
        }
        val incoming = rows.first().copy(sent = false, id = 34L, uri = "content://test/a")
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme { TransferHistoryScreen(scroll, ListSnapshot(rows + incoming)) }
            }
        }
        rule.onNodeWithText(tr(R.string.sent)).performClick()
        rule.runOnIdle { scroll.requestScrollToItem(19) }
        rule.onNodeWithContentDescription(tr(R.string.history_latest)).assertIsDisplayed().performClick()
        rule.onNodeWithText(qty(R.plurals.history_count, 33)).assertIsDisplayed()
        rule.onAllNodesWithText("report.PDF").onFirst().assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.history_search)).performClick()
        val field = rule.onNode(hasSetTextAction())
        field.performTextInput("report.pdf")
        rule.onNodeWithText(qty(R.plurals.history_count, 2)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.all_devices)).performClick()
        rule.onAllNodesWithText("Office").onLast().performClick()
        rule.onNodeWithText(qty(R.plurals.history_count, 1)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.received)).performClick()
        rule.onNodeWithText(tr(R.string.no_history_matches)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.sent)).performClick()
        field.assertTextContains("report.pdf")
        rule.onNodeWithContentDescription(tr(R.string.clear_search)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        rule.onNodeWithText(tr(R.string.sent)).assertIsSelected()
        rule.onNodeWithText(qty(R.plurals.history_count, 1)).assertIsDisplayed()
        rule.onNodeWithText("report.PDF").assertIsDisplayed()
    }

    @Test fun filtersStayPutAndMissingReceiptsDoNotPushDownTheNextRow() {
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        val rows = List(24) { i ->
            TransferRecord("content://example/$i", "doc$i.txt", "Test", 123, 1000L,
                id = i + 1L, sent = i % 2 == 1)
        }
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme { TransferHistoryScreen(scroll, ListSnapshot(rows)) }
            }
        }
        waitFor(missingFile)
        val next = bounds("doc1.txt")
        val missing = checkNotNull(checks.get(rows.first()))
        rule.runOnIdle { missing.value = false }
        assertEquals(next, bounds("doc1.txt"))
        rule.runOnIdle { missing.value = true }
        assertEquals(next, bounds("doc1.txt"))

        val tabs = bounds(tr(R.string.received))
        val devices = bounds(tr(R.string.all_devices))
        rule.runOnIdle { scroll.dispatchRawDelta(16f) }
        assertTrue(scroll.firstVisibleItemScrollOffset > 0)
        for (filter in listOf(R.string.sent, R.string.received, R.string.all)) {
            assertEquals(tabs, bounds(tr(R.string.received)))
            assertEquals(devices, bounds(tr(R.string.all_devices)))
            rule.onNodeWithText(tr(filter)).performClick()
            rule.waitForIdle()
            assertEquals(0, scroll.firstVisibleItemIndex)
            assertEquals(0, scroll.firstVisibleItemScrollOffset)
            assertEquals(tabs, bounds(tr(R.string.received)))
            assertEquals(devices, bounds(tr(R.string.all_devices)))
            if (filter != R.string.sent) assertEquals(true, checks.get(rows.first())?.value)
        }
    }

    @Test fun recentReceiptStatusKeepsRowHeightWithAndWithoutIcons() {
        val checks = ReceiptChecks()
        val first = TransferRecord("content://example/1", "first.txt", "电脑", 123, 1000L, id = 1)
        val second = first.copy(name = "second.txt", id = 2, sent = true)
        val rows = listOf(first, second).map { RecentTransfer(it, 1, it.size) }
        var scale by mutableFloatStateOf(1f)
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks, LocalDensity provides Density(1f, scale)) {
                BridgeTheme { Column { RecentTransfers(rows) {} } }
            }
        }
        waitFor(missingFile)
        val missing = checkNotNull(checks.get(first))
        for (fontScale in listOf(1f, 1.6f)) {
            rule.runOnIdle { scale = fontScale }
            val marker = rule.onNodeWithText(tr(R.string.missing), useUnmergedTree = true).assertIsDisplayed()
            assertTrue(bounds(first.name).right <= marker.fetchSemanticsNode().boundsInRoot.left)
            val direction = tr(R.string.history_peer, tr(R.string.from_device), first.device)
            rule.onNodeWithText(direction, substring = true).assertIsDisplayed()
            val visible = rule.onNode(hasText(direction, substring = true) and
                SemanticsMatcher.keyIsDefined(SemanticsActions.GetTextLayoutResult), useUnmergedTree = true)
            if (fontScale == 1f) visible.assertDoesNotExist() else visible.assertIsDisplayed()
            val next = bounds("second.txt")
            rule.runOnIdle { missing.value = false }
            marker.assertDoesNotExist()
            assertEquals(next, bounds("second.txt"))
            rule.runOnIdle { missing.value = true }
            assertEquals(next, bounds("second.txt"))
        }
    }

    @Test fun homeOpensDetailsAndPairingWithoutMovingTheSendButton() {
        rule.setContent {
            BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                {}, {}, {}, {}, {}, {}, {})
        }
        waitFor(tr(R.string.identity_failed))
        val send = rule.onNodeWithContentDescription(tr(R.string.send))
        val position = send.fetchSemanticsNode().boundsInRoot
        rule.onNodeWithText(tr(R.string.history)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.transfer_history)).performClick()
        rule.onNodeWithText(tr(R.string.transfer_history)).assertIsDisplayed()
        send.assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.shared)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        assertEquals(position, send.fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithContentDescription(tr(R.string.add_photos_files)).performClick()
        rule.onNodeWithText(tr(R.string.photos_videos)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.tray)).performClick()
        waitFor(tr(R.string.tray_empty))
        rule.onNodeWithText(tr(R.string.add_photos_files)).performClick()
        rule.onNodeWithText(tr(R.string.files)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        send.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.settings)).performClick()
        rule.onNodeWithText(tr(R.string.help)).assertIsDisplayed()
        send.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        assertEquals(position, send.fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithContentDescription(tr(R.string.add_device)).performClick()
        for (name in listOf(tr(R.string.scan), tr(R.string.my_qr), tr(R.string.enter_code), tr(R.string.scan_photo))) {
            rule.onNodeWithText(name).assertIsDisplayed()
        }
    }

    @Test fun preparingTrayFilesNeverMovesRecentTransfersOverTheTray() {
        var preparing by mutableStateOf(false)
        val row = TransferRecord("", "report.txt", "Desk", 123, 1000L, sent = true)
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides remember { ReceiptChecks() }) {
                BridgeTheme {
                    DeviceList(androidx.compose.foundation.lazy.rememberLazyListState(), BridgeState(),
                        emptyList(), emptySet(), null, false, {}, {}, listOf(RecentTransfer(row, 1, 123)), {}, {},
                        traySummary = { TraySummary(emptyList(), false, {}, {}, {}, onOneShot = {}) }) {
                        if (preparing) Box(Modifier.padding(44.dp))
                    }
                }
            }
        }
        val gap = { bounds(tr(R.string.recent_transfers)).top - bounds(tr(R.string.shot_title)).bottom }
        val before = gap()
        rule.mainClock.autoAdvance = false
        for (active in listOf(true, false)) {
            rule.runOnIdle { preparing = active }
            repeat(4) {
                rule.mainClock.advanceTimeByFrame()
                assertEquals(before, gap())
            }
        }
        rule.mainClock.autoAdvance = true
    }

    @Test fun trayReflectsOnlyItsOwnCurrentFileAndNeverOffersASecondSubmission() {
        val files = listOf(TrayItem(1, "clip.mp4", 1024))
        val initial = SendState("Computer", batchId = "attempt", trayId = 1)
        var state by mutableStateOf(initial)
        rule.setContent {
            BridgeTheme { TraySummary(files, true, {}, {}, { fail() }, sending = state) }
        }
        val pending = tr(R.string.tray_pending, formatSize(1024))
        for (step in listOf(initial, initial.copy(preflight = SendStage.APPROVAL),
            initial.copy(size = 1024, sent = 100), initial.copy(size = 1024, sent = 1024))) {
            rule.runOnIdle { state = step }
            rule.onNodeWithText(tr(step.stage.label)).assertIsDisplayed()
            rule.onNodeWithText(pending).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.send_all)).assertIsNotEnabled()
        }
        rule.runOnIdle { state = initial.copy(outcome = msg(R.string.send_failed), failed = true) }
        rule.onNodeWithText(pending).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.send_all)).assertIsEnabled()
        rule.runOnIdle { state = initial.copy(trayId = null) }
        rule.onNodeWithText(pending).assertIsDisplayed()
    }

    @Test fun traySummarySeparatesAddingOpeningAndSending() {
        var files by mutableStateOf(emptyList<TrayItem>())
        var canSend by mutableStateOf(false)
        val events = mutableListOf<String>()
        rule.setContent {
            BridgeTheme {
                TraySummary(files, canSend, { events += "open" }, { events += "add" }, { events += "send" })
            }
        }
        rule.onNodeWithText(tr(R.string.tray_hint)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.send_all)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.add_photos_files)).performClick()
        rule.runOnIdle { files = listOf(TrayItem(1, "photo.jpg", 1024)) }
        rule.onNodeWithText(tr(R.string.tray) + qty(R.plurals.tray_file_count, 1)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.tray_pending, formatSize(1024))).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.send_all)).assertIsDisplayed().assertIsNotEnabled()
        rule.runOnIdle { canSend = true }
        rule.onNodeWithText(tr(R.string.send_all)).assertIsEnabled().performClick()
        assertEquals(listOf("add", "open", "send"), events)
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun trayActionsFitBesideTheSummaryAndMoveBelowItForLargeText() {
        var scale by mutableFloatStateOf(1f)
        val files = listOf(TrayItem(1, "a.jpg", 530000), TrayItem(2, "b.jpg", 530000))
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme { TraySummary(files, true, {}, {}, {}) }
            }
        }
        val title = bounds(tr(R.string.tray) + qty(R.plurals.tray_file_count, 2))
        val send = bounds(tr(R.string.send_all))
        assertTrue(send.left > title.right && send.top < title.bottom)
        rule.runOnIdle { scale = 2f }
        val summary = tr(R.string.tray_pending, formatSize(files.sumOf { it.size }))
        val pending = rule.onNodeWithText(summary, useUnmergedTree = true)
            .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        assertTrue(bounds(tr(R.string.send_all)).top >= pending.bottom)
        rule.onNodeWithText(tr(R.string.send_all)).assertIsDisplayed().assertHasClickAction()
    }

    @Test fun recentlySentFilesArePresentOnTheFirstFrameBackHome() {
        val context = ApplicationProvider.getApplicationContext<Context>()
        val history = TransferHistory.get(context)
        for (i in 1..4) history.record(TransferRecord("", "sent$i.txt", "Test", 123, i.toLong(), sent = true))
        rule.setContent {
            BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                {}, {}, {}, {}, {}, {}, {})
        }
        waitFor(tr(R.string.identity_failed))
        waitFor(tr(R.string.recent_transfers))
        val recent = bounds(tr(R.string.recent_transfers))
        val preview = listOf("sent4.txt", "sent3.txt", "sent2.txt")
        val positions = preview.map(::bounds)
        rule.onNodeWithText("sent1.txt").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.more_history)).performClick()
        waitFor(tr(R.string.sent))
        waitFor("sent1.txt")
        val firstRow = bounds("sent4.txt")
        rule.mainClock.autoAdvance = false
        rule.onNodeWithContentDescription(tr(R.string.back)).performSemanticsAction(SemanticsActions.OnClick)
        rule.mainClock.advanceTimeUntil(1000) {
            rule.onAllNodesWithText("FlitKin").fetchSemanticsNodes().isNotEmpty()
        }
        assertEquals(recent, bounds(tr(R.string.recent_transfers)))
        assertEquals(positions, preview.map(::bounds))
        rule.mainClock.autoAdvance = true
        rule.waitForIdle()
        assertEquals(positions, preview.map(::bounds))
        rule.onNodeWithText("sent1.txt").assertDoesNotExist()
        rule.mainClock.autoAdvance = false
        rule.onNodeWithText(tr(R.string.more_history)).performSemanticsAction(SemanticsActions.OnClick)
        rule.mainClock.advanceTimeUntil(1000) {
            rule.onAllNodesWithText(tr(R.string.sent)).fetchSemanticsNodes().isNotEmpty()
        }
        assertEquals(firstRow, bounds("sent4.txt"))
        rule.onNodeWithText(qty(R.plurals.history_count, 4)).assertIsDisplayed()
        rule.mainClock.autoAdvance = true
    }

    @Test fun lastHistoryRowUsesTheSpaceFreedByTheToolbar() {
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        val records = ListSnapshot(List(18) { i ->
            TransferRecord("", "file$i.txt", "Test", 123, 1000L, id = i + 1L, sent = true)
        })
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme {
                    Box(Modifier.fillMaxSize().padding(bottom = 20.dp)) {
                        TransferHistoryScreen(scroll, records)
                    }
                }
            }
        }
        rule.runOnIdle { scroll.requestScrollToItem(scroll.layoutInfo.totalItemsCount - 1) }
        rule.runOnIdle {
            val info = scroll.layoutInfo
            val last = info.visibleItemsInfo.last()
            assertEquals(info.totalItemsCount - 1, last.index)
            assertEquals(16, info.viewportEndOffset - last.offset - last.size)
        }
    }

    @Test fun floatingToolbarSupportsRapidTabSwitchesAndBadges() {
        var page by mutableStateOf(BridgePage.Home)
        rule.setContent {
            BridgeTheme {
                BridgeToolbar(page, trayCount = 2, onSend = {}, onPage = { page = it })
            }
        }
        rule.onNodeWithText(tr(R.string.devices)).assertIsSelected()
        rule.mainClock.autoAdvance = false
        try {
            rule.onNodeWithText(tr(R.string.shared)).performClick()
            repeat(4) { rule.mainClock.advanceTimeByFrame() }
            assertEquals(BridgePage.Folders, page)
            rule.onNodeWithText(tr(R.string.devices)).performClick()
            repeat(4) { rule.mainClock.advanceTimeByFrame() }
            assertEquals(BridgePage.Home, page)
            rule.onNodeWithText(tr(R.string.shared)).performClick()
            repeat(6) { rule.mainClock.advanceTimeByFrame() }
            assertEquals(BridgePage.Folders, page)
        } finally {
            rule.mainClock.autoAdvance = true
        }
        rule.waitForIdle()
        rule.onNodeWithText(tr(R.string.shared)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.devices)).assertIsNotSelected()
    }

    @Test
    @Config(qualifiers = "zh-rCN-w390dp-h560dp-mdpi")
    fun homeScrollKeepsSendExtendedAndStationary() {
        val history = TransferHistory.get(ApplicationProvider.getApplicationContext<Context>())
        for (i in 1..4) history.record(TransferRecord("", "sent$i.txt", "Test", 123, i.toLong(), sent = true))
        rule.setContent {
            BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                {}, {}, {}, {}, {}, {}, {})
        }
        waitFor(tr(R.string.identity_failed))
        val send = rule.onNodeWithContentDescription(tr(R.string.send))
        val position = send.fetchSemanticsNode().boundsInRoot
        val list = rule.onNode(hasScrollAction())
        fun offset() = list.fetchSemanticsNode().config[SemanticsProperties.VerticalScrollAxisRange].value()
        assertEquals(0f, offset(), 0f)
        list.performScrollToKey("recent")
        waitFor(tr(R.string.recent_transfers))
        list.performScrollToKey("recent")
        rule.onNodeWithText(tr(R.string.recent_transfers)).assertIsDisplayed()
        assertTrue(offset() > 0f)
        rule.onNodeWithText(tr(R.string.send)).assertIsDisplayed()
        assertEquals(position, send.fetchSemanticsNode().boundsInRoot)
        list.performScrollToIndex(0)
        assertEquals(0f, offset(), 0f)
        assertEquals(position, send.fetchSemanticsNode().boundsInRoot)
    }

    @Test fun historyRowsRenderAllFileTypes() {
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        val names = listOf("photo.jpg", "clip.mp4", "song.mp3", "doc.pdf", "sheet.xlsx",
            "pack.zip", "app.apk", "Main.kt", "notes.txt", "README")
        val rows = names.mapIndexed { i, name ->
            TransferRecord("content://example/$i", name, "Mac", 1024L * (i + 1), 1000L + i,
                id = i + 1L, sent = i % 2 == 0)
        }
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme { TransferHistoryScreen(scroll, ListSnapshot(rows)) }
            }
        }
        waitFor("photo.jpg")
        rule.onNodeWithText("clip.mp4").assertIsDisplayed()
        rule.onNodeWithText("doc.pdf").assertIsDisplayed()
    }

    @Test fun deletingSearchCharactersKeepsRowsAndCountUntilTheNextResult() {
        val row = TransferRecord("", "notes.txt", "Desk", 10, 1, id = 1, sent = true)
        var ready by mutableStateOf("")
        val checks = ReceiptChecks()
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme {
                    HistoryPageScreen(remember { LazyListState() }, ListSnapshot(listOf(row))) { query, _ ->
                        if (query.search != ready) null else {
                            val rows = listOf(row).filter { it.name.contains(ready) }
                            HistoryLoad(HistoryPage(HistoryRange(query, rows.size, 1, 0), 0, rows))
                        }
                    }
                }
            }
        }
        val back = rule.onNodeWithContentDescription(tr(R.string.back)).fetchSemanticsNode().boundsInRoot
        rule.onNodeWithContentDescription(tr(R.string.history_search)).performClick()
        val field = rule.onNode(hasSetTextAction())
        field.performTextReplacement("notes")
        rule.runOnIdle { ready = "notes" }
        val before = bounds(row.name)
        val more = rule.onNodeWithContentDescription(tr(R.string.more_for_named, row.name))
        more.assertIsEnabled()
        field.performTextReplacement("note")
        assertEquals(before, bounds(row.name))
        rule.onNodeWithText(qty(R.plurals.history_count, 1)).assertIsDisplayed()
        more.assertIsNotEnabled()
        field.performTextReplacement("miss")
        rule.runOnIdle { ready = "note" }
        more.assertIsNotEnabled()
        rule.runOnIdle { ready = "miss" }
        rule.onNodeWithText(row.name).assertDoesNotExist()
        field.performTextReplacement("mis")
        rule.onNodeWithText(tr(R.string.no_history_matches)).assertIsDisplayed()
        rule.onNodeWithText(qty(R.plurals.history_count, 0)).assertIsDisplayed()
        assertEquals(back, rule.onNodeWithContentDescription(tr(R.string.exit_search)).fetchSemanticsNode().boundsInRoot)
    }

    @Test fun activeTransfersKeepRowHeightStableAndFilterCleanlyWithoutMovingTabs() {
        val row = TransferRecord("", "saved.txt", "Laptop", 100, System.currentTimeMillis(), id = 1, sent = true, devicePin = "pin-a")
        val checks = ReceiptChecks()
        var stopped = false
        var uploadStopped = false
        var active by mutableStateOf(listOf(
            ActiveTransferItem(
                key = "send:b1", kind = ActiveTransferKind.Send, pin = "pin-a", peer = "Laptop",
                title = tr(R.string.connecting), detail = tr(R.string.connecting), progress = null,
                stopLabel = tr(R.string.stop_batch), onStop = { stopped = true }
            ),
            ActiveTransferItem(
                key = "download:d1", kind = ActiveTransferKind.Download, pin = "pin-b", peer = "Studio",
                title = "archive.zip", detail = "12% · 2.4 MB/s", progress = 0.12f,
                stopLabel = tr(R.string.stop_download), stopConfirmTitle = tr(R.string.stop_download_title),
                stopConfirmBody = tr(R.string.resume_notice), onStop = { uploadStopped = true }
            )
        ))
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme {
                    HistoryPageScreen(
                        remember { LazyListState() },
                        ListSnapshot(listOf(row)),
                        active = active
                    ) { query, index ->
                        val rows = listOf(row).filter { it.matches(query.direction, query.device) }
                        HistoryLoad(HistoryPage(HistoryRange(query, rows.size, 1, 0), index, rows))
                    }
                }
            }
        }
        val tabs = bounds(tr(R.string.sent))
        val devices = bounds(tr(R.string.all_devices))
        val savedBefore = bounds("saved.txt")
        rule.onNodeWithText(tr(R.string.active_transfers)).assertIsDisplayed()
        // Update progress, filename, and speed across stages and verify zero vertical jump.
        for (update in listOf(
            Triple("clip.mp4", "1% · 512 KB/s", 0.01f),
            Triple("very_long_recording_name_2027_01_01_1305.mp4", "58% · 124.8 MB/s", 0.58f),
            Triple("very_long_recording_name_2027_01_01_1305.mp4", tr(R.string.waiting_confirmation), 1f)
        )) {
            rule.runOnIdle {
                active = listOf(
                    active[0].copy(title = update.first, detail = update.second, progress = update.third),
                    active[1]
                )
            }
            assertEquals(tabs, bounds(tr(R.string.sent)))
            assertEquals(devices, bounds(tr(R.string.all_devices)))
            assertEquals(savedBefore, bounds("saved.txt"))
        }
        // Filter by Sent / Received and ensure tabs stay put and only matching active items show.
        rule.onNodeWithText(tr(R.string.sent)).performClick()
        assertEquals(tabs, bounds(tr(R.string.sent)))
        rule.onNodeWithText("very_long_recording_name_2027_01_01_1305.mp4").assertIsDisplayed()
        rule.onNodeWithText("archive.zip").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.stop_batch)).performClick()
        assertTrue(stopped)

        rule.onNodeWithText(tr(R.string.received)).performClick()
        assertEquals(tabs, bounds(tr(R.string.sent)))
        rule.onNodeWithText("archive.zip").assertIsDisplayed()
        rule.onNodeWithText("very_long_recording_name_2027_01_01_1305.mp4").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.stop_download)).performClick()
        rule.onNodeWithText(tr(R.string.stop_download_title)).assertIsDisplayed()
        assertFalse(uploadStopped)
        rule.onNodeWithText(tr(R.string.stop_transfer)).performClick()
        assertTrue(uploadStopped)
    }

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h740dp-mdpi")
    fun activeTransferCardKeepsStopActionReachableAtLargeFontScale() {
        val item = ActiveTransferItem(
            key = "upload:u1", kind = ActiveTransferKind.Upload, pin = "pin-a", peer = "Workstation-Office-Main",
            title = "QuarterlyFinancialReport2027FinalApproved.pdf",
            detail = "Uploading 1 of 3 · QuarterlyFinancialReport2027FinalApproved.pdf",
            progress = 0.45f,
            stopLabel = tr(R.string.stop_upload),
            stopConfirmTitle = tr(R.string.stop_upload_title),
            stopConfirmBody = tr(R.string.resume_notice),
            onStop = {}
        )
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, 1.6f)) {
                BridgeTheme {
                    HistoryPageScreen(
                        remember { LazyListState() },
                        ListSnapshot(emptyList()),
                        active = listOf(item)
                    ) { query, index ->
                        HistoryLoad(HistoryPage(HistoryRange(query, 0, 0, 0), index, emptyList()))
                    }
                }
            }
        }
        val title = bounds(item.title)
        val stop = rule.onNodeWithText(tr(R.string.stop_upload)).assertIsDisplayed().assertHasClickAction()
            .fetchSemanticsNode().boundsInRoot
        assertTrue(stop.left >= title.right)
        assertTrue(stop.right <= 360f)
    }

    @Test fun incompleteSendsSupportsClearingAllBatchesAtOnce() {
        val context = ApplicationProvider.getApplicationContext<Context>()
        val history = TransferHistory.get(context)
        val first = IncompleteSend("q-clear-1", "a1", "pin-1", "Office", "one.txt", 0, 2, storeSendReason(msg(R.string.send_stopped)), 2L)
        val second = IncompleteSend("q-clear-2", "a2", "pin-1", "Office", "two.txt", 0, 3, storeSendReason(msg(R.string.peer_offline)), 1L)
        history.updateIncomplete(first.queueId, listOf(first))
        history.updateIncomplete(second.queueId, listOf(second))
        try {
            var rows by mutableStateOf(listOf(first, second))
            rule.setContent {
                BridgeTheme {
                    HistoryPageScreen(
                        remember { LazyListState() },
                        ListSnapshot(emptyList()),
                        incomplete = rows
                    ) { query, index ->
                        HistoryLoad(HistoryPage(HistoryRange(query, 0, 0, 0), index, emptyList()))
                    }
                }
            }
            rule.onNodeWithText(tr(R.string.incomplete_sends, 2)).performClick()
            rule.onNodeWithText(tr(R.string.clear_incomplete)).assertIsDisplayed().performClick()
            rule.onNodeWithText(tr(R.string.clear_incomplete_title, 2)).assertIsDisplayed()
            rule.onNode(
                hasText(tr(R.string.clear_incomplete)) and
                    hasAnyAncestor(isDialog() and hasAnyDescendant(hasText(tr(R.string.clear_incomplete_title, 2))))
            ).performClick()
            rule.waitUntil(5000) {
                kotlinx.coroutines.runBlocking {
                    history.incomplete().first().orEmpty().none { it.queueId == first.queueId || it.queueId == second.queueId }
                }
            }
            rule.runOnIdle { rows = emptyList() }
            rule.onNodeWithText(tr(R.string.incomplete_sends, 2)).assertDoesNotExist()
        } finally {
            history.clearIncomplete(listOf(first.queueId, second.queueId))
        }
    }
}
