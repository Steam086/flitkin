package com.flitkin.bridge

import android.content.Context
import android.net.Uri
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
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
class FolderScreenTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val session = FolderSession(app)
    private val a = Computer("aaaa", "demo-laptop")
    private val b = Computer("bbbb", "MacBook Air")
    private val phone = Computer("cccc", "Pixel 9", phoneAddress = "192.0.2.1")
    private val state = BridgeState(Phase.ONLINE, online = setOf(a.pin, b.pin))
    private val devices = state.pairedStatuses(listOf(a, b, phone), state.online)
    private var visible by mutableStateOf(true)
    private var peers by mutableStateOf(devices)
    private var presence by mutableStateOf(emptySet<String>())
    private val calls = mutableListOf<String>()

    private fun show(read: suspend (Computer) -> FolderPage = { peer ->
        calls += peer.pin
        FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("one", "项目资料", -1, 0, FolderAccess.ADD),
            FolderItem("two", "相机照片", -1, 0), FolderItem("three", "文件投递箱", -1, 0, FolderAccess.DROP)))
    }) {
        rule.setContent {
            BridgeTheme {
                if (visible) BridgeViewport { toolbar ->
                    Column(Modifier.fillMaxSize()) { FolderWorkspace(state, peers, session, {}, {}, presence, read = read) }
                    BridgeToolbar(BridgePage.Folders, 0, {}, {}, toolbar)
                }
            }
        }
    }

    @Test fun foldingMovesFollowingRowsGraduallyAndCanReverseMidFlight() {
        peers = devices.take(2)
        show { peer ->
            calls += peer.pin
            FolderPage("LAN", listOf(FolderItem("root", "${peer.name} docs", -1, 0)))
        }
        val next = rule.onNodeWithText(b.name)
        fun top() = next.fetchSemanticsNode().boundsInRoot.top
        val first = rule.onNodeWithText(a.name)
        rule.onNodeWithText("${a.name} docs").assertIsDisplayed()
        first.assert(hasStateDescription(tr(R.string.detail_pair, tr(R.string.connected), tr(R.string.expanded))))
        rule.onNodeWithText(tr(R.string.local_folders_hint)).assertIsDisplayed()
        val start = top()
        rule.mainClock.autoAdvance = false
        first.performClick()
        rule.mainClock.advanceTimeBy(96)
        val middle = top()
        first.performClick()
        rule.mainClock.advanceTimeBy(48)
        val reversing = top()
        rule.mainClock.advanceTimeBy(240)
        assertEquals(start, top())
        first.performClick()
        rule.mainClock.advanceTimeBy(256)
        val end = top()
        assertTrue("positions $start $middle $reversing $end", end < middle && middle < start &&
            reversing > end && reversing < start)
        val local = rule.onNodeWithText(tr(R.string.local_folders))
        local.performClick()
        fun frames(count: Int) = List(count) {
            rule.mainClock.advanceTimeByFrame()
            top()
        }
        val positions = frames(18)
        assertTrue("local positions $positions", positions.last() < positions[6] && positions[6] < end)
        assertTrue(positions.zipWithNext().all { (from, to) -> to <= from })
        val group = rule.onNodeWithText(tr(R.string.other_devices))
        group.performClick()
        val moving = frames(7)
        group.performClick()
        val restored = frames(18)
        assertTrue("device positions $moving", moving.last() < positions.last())
        assertEquals(positions.last(), restored.last())
        assertEquals(listOf(a.pin, b.pin), calls)
    }

    @Test fun fileDetailsLabelSizeAndKeepFolderDetailsFreeOfFileSizes() {
        var folder by mutableStateOf(false)
        rule.setContent {
            BridgeTheme {
                EntryDetails(SearchName("", "Sample", folder, 2048, 0), "Laptop",
                    tr(if (folder) R.string.open_folder else R.string.open_file), {}, {})
            }
        }
        rule.onNodeWithText(tr(R.string.size)).assertIsDisplayed()
        rule.onNodeWithText(formatSize(2048)).assertIsDisplayed()
        rule.runOnIdle { folder = true }
        rule.onNodeWithText(tr(R.string.size)).assertDoesNotExist()
    }

    @Test fun groupsAndDevicesFoldIndependentlyAndLongPressShowsAccessWithoutBrowsing() {
        peers = devices.take(2)
        show { peer ->
            calls += peer.pin
            FolderPage("LAN", listOf(FolderItem("root", peer.name + " files", -1, 0, FolderAccess.DROP)))
        }
        val first = rule.onNodeWithText(a.name + " files")
        first.performTouchInput { longClick() }
        rule.onNodeWithText(tr(R.string.access_value, FolderAccess.DROP.label)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.device_value, a.name)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertEquals(2, calls.size)
        rule.onNodeWithText(a.name).performTouchInput { longClick() }
        rule.onNodeWithText(tr(R.string.device_details)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(a.name).performClick()
        first.assertDoesNotExist()
        rule.onNodeWithText(b.name + " files").assertIsDisplayed()
        val group = rule.onNodeWithText(tr(R.string.other_devices))
        group.performClick()
        rule.onNodeWithText(b.name).assertDoesNotExist()
        rule.runOnIdle { visible = false }
        group.assertDoesNotExist()
        rule.runOnIdle { visible = true }
        rule.onNodeWithText(b.name).assertDoesNotExist()
        group.performClick()
        rule.onNodeWithText(b.name + " files").assertIsDisplayed()
        first.assertDoesNotExist()
        rule.runOnIdle { session.select(a.pin); visible = false }
        group.assertDoesNotExist()
        rule.runOnIdle { visible = true }
        first.assertIsDisplayed()
    }

    @Test fun isolatedBadGrantCanBeRetriedWithoutReplayingPrivileges() {
        val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
        val key = "folders." + a.pin
        prefs.edit().putString(key, "invalid").commit()
        try {
            show()
            rule.waitUntil(5000) {
                rule.onAllNodesWithText(tr(R.string.share_settings_read_failed)).fetchSemanticsNodes().isNotEmpty()
            }
            rule.runOnIdle {
                assertFalse(session.local.containsKey(a))
                assertTrue(session.local.containsKey(b))
            }
            assertEquals("invalid", prefs.getString(key, null))
            rule.onNodeWithContentDescription(tr(R.string.more_for_named, a.name)).performClick()
            rule.onNodeWithText(tr(R.string.shared_by_me)).assertIsNotEnabled()
            rule.onNodeWithText(tr(R.string.refresh_shared)).assertIsEnabled()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            prefs.edit().remove(key).commit()
            rule.onNodeWithText(tr(R.string.retry)).performClick()
            rule.waitUntil(5000) {
                rule.onAllNodesWithText(tr(R.string.share_settings_read_failed)).fetchSemanticsNodes().isEmpty()
            }
        } finally { prefs.edit().remove(key).commit() }
    }

    @Test fun accessHistoryRecoversFromBadDataAndRefreshesOffTheUiThread() {
        val prefs = app.getSharedPreferences("folder-access", Context.MODE_PRIVATE)
        prefs.edit().putString(a.pin, "invalid").commit()
        try {
            rule.setContent {
                BridgeTheme {
                    FolderSharing(a, true, FolderAction(a.pin, FolderTool.Log), {}, {})
                }
            }
            fun waitFor(text: String) = rule.waitUntil(5000) {
                rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty()
            }
            waitFor(tr(R.string.share_settings_read_failed))
            prefs.edit().remove(a.pin).commit()
            FolderShares.note(app, a.pin, HistoryValue.LAN.stored, HistoryValue.BROWSE.stored, "sample.txt")
            rule.onNodeWithText(tr(R.string.retry)).performClick()
            waitFor("sample.txt")
            rule.onNodeWithText(tr(R.string.clear_history)).performClick()
            waitFor(tr(R.string.no_access_history))
            assertTrue(FolderShares.activity(app, a.pin).isEmpty())
        } finally { prefs.edit().remove(a.pin).commit() }
    }

    @Test fun accessGroupsKeepEveryTimestampAndDenialSeparate() {
        val prefs = app.getSharedPreferences("folder-access", Context.MODE_PRIVATE)
        val browse = HistoryValue.BROWSE.stored
        val route = HistoryValue.LAN.stored
        val rows = org.json.JSONArray()
        for (time in listOf(7000L, 6000L, 5000L, 4000L)) {
            val event = org.json.JSONArray().put(time).put(route).put(browse).put("Photos")
            if (time != 4000L) event.put(time == 5000L)
            rows.put(event)
        }
        prefs.edit().putString(a.pin, rows.toString()).commit()
        try {
            rule.setContent { BridgeTheme { FolderSharing(a, true, FolderAction(a.pin, FolderTool.Log), {}, {}) } }
            rule.waitUntil(5000) { rule.onAllNodesWithText("Photos", substring = true).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(tr(R.string.share_fingerprint, a.pin)).assertIsDisplayed()
            rule.onAllNodesWithText("Photos", substring = true).assertCountEquals(3)
            rule.onNodeWithText(tr(R.string.access_refused), substring = true).performScrollTo().assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.repeated_access, 2), substring = true).performScrollTo().performClick()
            for (time in listOf(7000L, 6000L, 5000L, 4000L)) {
                rule.onNodeWithText(DisplayDate.EVENT.format(time), substring = true).performScrollTo().assertIsDisplayed()
            }
            assertEquals(4, FolderShares.activity(app, a.pin).size)
        } finally { prefs.edit().remove(a.pin).commit() }
    }

    @Test fun manageGrantStagesChangesAndPreservesFreeze() {
        val route = TailRoute("100.64.0.8", receive = true)
        val peer = a.copy(route = route)
        Computers.savePair(app, a.pin, a.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, a.pin, a.name, route, true)
        val picker = TestSharePicker(app)
        FolderShares.add(app, peer, picker.tree, "资料", true, 0, FolderAccess.ADD)
        var grant by mutableStateOf(FolderShares.grants(app, a.pin).single())
        try {
            rule.setContent {
                BridgeTheme {
                    key(grant) {
                        FolderSharing(peer, true, FolderAction(a.pin, FolderTool.Manage, grant),
                            onChanged = { grant = FolderShares.grants(app, a.pin).single() }, close = {})
                    }
                }
            }
            rule.onNodeWithText(tr(R.string.save_changes)).assertIsNotEnabled()
            rule.onNodeWithText(tr(R.string.freeze_share)).performClick()
            rule.waitUntil(5000) { grant.frozen }
            rule.onNodeWithText(tr(R.string.access_permissions)).performClick()
            rule.onNodeWithText(tr(R.string.detail_pair, peer.name, grant.name)).performScrollTo().assertIsDisplayed()
            for (id in listOf(R.string.read_description, R.string.add_description, R.string.drop_description)) {
                rule.onNodeWithText(tr(id)).performScrollTo().assertIsDisplayed()
            }
            rule.onNodeWithText(tr(R.string.access_permissions)).performScrollTo().performClick()
            assertEquals(FolderAccess.ADD, FolderShares.grants(app, a.pin).single().access)
            rule.onNodeWithText(tr(R.string.access_permissions)).performClick()
            rule.onNodeWithText(tr(R.string.read_only)).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.allow_tail_access)).performClick()
            rule.onNodeWithText(tr(R.string.unfreeze_share)).assertIsNotEnabled()
            assertTrue(grant.tail && grant.access == FolderAccess.ADD)
            rule.onNodeWithText(tr(R.string.save_changes)).performClick()
            rule.waitUntil(5000) { !grant.tail && grant.access == FolderAccess.READ }
            assertTrue(grant.frozen)
            rule.onNodeWithText(tr(R.string.unfreeze_share)).performClick()
            rule.waitUntil(5000) { !grant.frozen }
        } finally {
            Computers.remove(app, a.pin)
        }
    }

    @Test fun memorySurvivesRestartButNotExpiryOrTrustRemoval() {
        val now = 100_000_000L
        val day = 86_400_000L
        val memory = session.memory
        assertNull(memory.read(now))
        memory.select(a.pin, now)
        assertEquals(a.pin, FolderSession(app).memory.read(now + day - 1))
        assertNull(memory.read(now + day))
        assertNull(memory.read(now - 1))
        memory.select("", now)
        assertEquals("", FolderSession(app).memory.read(now + 30 * day))
        Computers.savePair(app, a.pin, a.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.savePair(app, b.pin, b.name, false, InetAddress.getLoopbackAddress(), null, true)
        memory.select(a.pin, now)
        Computers.remove(app, b.pin)
        assertEquals(a.pin, memory.read(now))
        Computers.configure(app, a.pin, a.name, null, false)
        assertNull(memory.read(now))
        Computers.configure(app, a.pin, a.name, null, true)
        memory.select(a.pin, now)
        Computers.remove(app, a.pin)
        assertNull(memory.read(now))
    }

    @Test
    @Config(qualifiers = "en-rUS-w350dp-h700dp-mdpi", fontScale = 1f)
    fun deviceNameFitsBesideOneMenuWithBothActions() {
        val host = a.copy(name = "Mika-MacBook-Air.local")
        peers = state.pairedStatuses(listOf(host), state.online)
        show()
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val layout = mutableListOf<TextLayoutResult>()
            val name = rule.onNodeWithText(host.name, useUnmergedTree = true)
            name.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
            assertFalse(layout.single().isLineEllipsized(0))
            rule.onNodeWithText(tr(R.string.shared_by_me)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.refresh_shared)).assertDoesNotExist()
            val more = rule.onNodeWithContentDescription(tr(R.string.more_for_named, host.name))
            val bounds = more.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue("$language $bounds", bounds.width >= 48 && bounds.height >= 48 && bounds.right <= 350)
            assertTrue(name.fetchSemanticsNode().boundsInRoot.right <= bounds.left)
            more.performClick()
            rule.onNodeWithText(tr(R.string.refresh_shared)).assertIsDisplayed().assertIsEnabled()
            rule.onNodeWithText(tr(R.string.shared_by_me)).assertIsDisplayed().assertHasClickAction()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        }
        assertEquals(listOf(host.pin), calls)
        assertNull(session.memory.read())
    }

    @Test fun folderRowsIndentPastDeviceAndSectionTitles() {
        show()
        fun left(label: String) = rule.onNodeWithText(label, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.left
        val deviceLeft = left(a.name)
        assertTrue(deviceLeft > left(tr(R.string.other_devices)))
        val folderLeft = rule.onAllNodesWithText("项目资料", useUnmergedTree = true)[0].fetchSemanticsNode().boundsInRoot.left
        assertTrue("folder $folderLeft should indent past device $deviceLeft", folderLeft > deviceLeft)
    }

    @Test fun visibleLocationsLoadIndependentlyAndOnlyUserActionsRenewMemory() {
        show()
        rule.onAllNodesWithText("项目资料").assertCountEquals(2)
        assertEquals(setOf(a.pin, b.pin), calls.toSet())
        assertNull(session.memory.read())
        rule.runOnIdle { peers = state.pairedStatuses(listOf(b, a, phone), state.online) }
        rule.waitForIdle()
        assertEquals(2, calls.size)
        rule.onAllNodesWithText("文件投递箱")[0].performClick()
        rule.onNodeWithText(tr(R.string.drop_files)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.create_folder)).assertDoesNotExist()
        assertEquals(b.pin, session.memory.read())
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onAllNodesWithText("项目资料").assertCountEquals(2)
        assertEquals(2, calls.size)
    }

    private fun openOutgoing(name: String) {
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, name)).performClick()
        val enabled = hasText(tr(R.string.shared_by_me)) and isEnabled()
        rule.waitUntil(5000) { rule.onAllNodes(enabled).fetchSemanticsNodes().isNotEmpty() }
        rule.onNode(enabled).performClick()
    }

    @Test fun offlineLocationKeepsLocalControlsAndWaitsForConnection() {
        peers = listOf(devices.last())
        session.select(phone.pin)
        show()
        val status = rule.onNodeWithText(tr(R.string.offline_manage)).fetchSemanticsNode().boundsInRoot
        val menu = rule.onNodeWithContentDescription(tr(R.string.more_for_named, phone.name)).fetchSemanticsNode().boundsInRoot
        assertTrue(status.center.y in menu.top..menu.bottom)
        rule.onNodeWithText(tr(R.string.access_history)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.foreground_only)).assertDoesNotExist()
        openOutgoing(phone.name)
        rule.onNodeWithText(tr(R.string.add)).assertHasClickAction()
        rule.onNode(hasText(tr(R.string.foreground_only)) and hasClickAction()).performClick()
        rule.onAllNodesWithText(tr(R.string.foreground_access)).filter(hasClickAction() and isSelected()).assertCountEquals(1)
        rule.onNodeWithText(tr(R.string.open_ten)).assertIsNotEnabled().assert(hasText(tr(R.string.share_folder_first)))
        rule.onNodeWithText(tr(R.string.cancel)).performClick()
        rule.onNodeWithText(tr(R.string.access_history)).performClick()
        rule.onNodeWithText(tr(R.string.no_access_history)).assertExists()
        rule.onNodeWithText(tr(R.string.back_shared)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.my_shares)).performClick()
        rule.onNodeWithText(tr(R.string.no_local_shares)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.share_a_folder)).assertHasClickAction()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        assertTrue(calls.isEmpty())
        rule.runOnIdle { peers = state.pairedStatuses(listOf(phone), setOf(phone.pin)) }
        rule.waitForIdle()
        assertEquals(listOf(phone.pin), calls)
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h600dp-mdpi", fontScale = 1.6f)
    fun offlineRefreshOnlyReadsTheSelectedDeviceAndKeepsItsErrorVisible() {
        peers = listOf(devices.first(), devices.last())
        val result = CompletableDeferred<FolderPage>()
        show { peer ->
            calls += peer.pin
            if (peer == phone) result.await() else FolderPage("LAN")
        }
        val menu = rule.onNodeWithContentDescription(tr(R.string.more_for_named, phone.name))
        rule.onNode(hasScrollToIndexAction()).performScrollToKey(phone.pin)
        val bottom = menu.performScrollTo().fetchSemanticsNode().boundsInRoot.bottom
        assertTrue(bottom <= rule.onNodeWithContentDescription(tr(R.string.send)).fetchSemanticsNode().boundsInRoot.top)
        menu.performClick()
        rule.onNodeWithText(tr(R.string.offline_grant)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.shared_by_me)).performScrollTo().assertIsDisplayed()
        val refresh = rule.onNodeWithText(tr(R.string.refresh_shared))
        refresh.performScrollTo().performClick()
        rule.waitForIdle()
        assertEquals(listOf(a.pin, phone.pin), calls)
        assertEquals(phone.pin, session.memory.read())
        menu.performScrollTo().performClick()
        refresh.assertIsNotEnabled()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.runOnIdle { result.completeExceptionally(FolderError(msg(R.string.shared_read_failed))) }
        rule.onNodeWithText(tr(R.string.shared_read_failed)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.offline_manage)).assertDoesNotExist()
    }

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h800dp-mdpi")
    fun foregroundModeAndAccessLogShareOneRow() {
        val local = LocalFolders(emptyList(), FolderMode.FOREGROUND, 0)
        rule.setContent { BridgeTheme {
            Column(Modifier.width(296.dp)) { FolderDeviceActions(devices.first(), local, true, {}) {} }
        } }
        openOutgoing(a.name)
        val mode = rule.onNode(hasText(tr(R.string.foreground_only)) and hasClickAction()).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val log = rule.onNodeWithText(tr(R.string.access_history)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        assertEquals(mode.center.y, log.center.y, 1f)
        assertTrue(mode.right <= log.left)
    }

    @Test fun pausedDeviceShowsOneEffectiveReasonAndKeepsTheFolderPauseAfterResume() {
        val grant = FolderGrant("one", Uri.EMPTY, "Projects", false, 0, frozen = true)
        var local by mutableStateOf(LocalFolders(listOf(grant), FolderMode.PAUSED, 0))
        rule.setContent { BridgeTheme {
            Column(Modifier.width(320.dp)) { FolderDeviceActions(devices.first(), local, true, {}) {} }
        } }
        openOutgoing(a.name)
        rule.onAllNodesWithText(tr(R.string.both_paused), substring = true)[0].assertIsDisplayed()
        rule.runOnIdle { local = local.copy(mode = FolderMode.RUNNING) }
        rule.onAllNodesWithText(tr(R.string.folder_paused), substring = true)[0].assertIsDisplayed()
        rule.runOnIdle { local = local.copy(grants = listOf(grant.copy(frozen = false))) }
        rule.onAllNodesWithText(tr(R.string.share_available), substring = true)[0].assertIsDisplayed()
    }

    @Test fun outgoingIsFoldedPerDeviceAndKeepsExposureVisible() {
        val grant = FolderGrant("one", Uri.EMPTY, "本机资料", false, 0)
        var device by mutableStateOf(devices.first())
        var local by mutableStateOf(LocalFolders(listOf(grant), FolderMode.RUNNING, 0))
        var action: FolderAction? = null
        rule.setContent { BridgeTheme {
            Column(Modifier.width(296.dp)) { FolderDeviceActions(device, local, true, {}) { action = it } }
        } }
        rule.onNodeWithText("本机资料").assertDoesNotExist()
        openOutgoing(device.peer.name)
        rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.share_available), tr(R.string.while_running_background))).assertIsDisplayed()
        rule.onNodeWithText("本机资料").assertIsDisplayed().performClick()
        rule.runOnIdle {
            assertEquals(FolderAction(a.pin, FolderTool.Manage, grant), action)
            device = devices[1]
            local = local.copy(mode = FolderMode.PAUSED, minutes = 8)
        }
        rule.onNodeWithText("本机资料").assertDoesNotExist()
        openOutgoing(device.peer.name)
        rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.share_available), qty(R.plurals.temporary_access_left, 8))).assertIsDisplayed()
        rule.runOnIdle { local = local.copy(minutes = 0) }
        rule.onNodeWithText(tr(R.string.paused)).assertIsDisplayed()
        rule.runOnIdle { local = local.copy(grants = listOf(grant.copy(frozen = true))) }
        rule.onNodeWithText(tr(R.string.both_paused)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.add)).performClick()
        rule.runOnIdle { assertEquals(FolderAction(b.pin, FolderTool.Add), action) }
    }

    @Test fun overviewOpensLocalPickerWithoutLookingUpRemoteShares() {
        session.showingLocal = true
        show()
        rule.onNodeWithContentDescription(tr(R.string.choose_access_device)).performClick()
        rule.onNodeWithText(tr(R.string.choose_share_target)).assertIsDisplayed()
        rule.onNodeWithText(phone.name).assertHasClickAction().assertIsEnabled()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.choose_share_target)).assertDoesNotExist()
        assertTrue(calls.isEmpty())
    }

    @Test fun pickerDistinguishesNamesakesAndKeepsOfflineGrantTargetsSelectable() {
        val online = a.copy(pin = "a".repeat(60) + "1234")
        val offline = online.copy(pin = "b".repeat(60) + "1234")
        val targets = state.pairedStatuses(listOf(online, offline, phone), setOf(online.pin))
        val grant = FolderGrant("one", Uri.EMPTY, "项目", false, 0)
        val local = mapOf(online.pin to LocalFolders(emptyList(), FolderMode.PAUSED, 0),
            offline.pin to LocalFolders(listOf(grant), FolderMode.PAUSED, 0))
        var chosen: String? = null
        rule.setContent { BridgeTheme { FolderDeviceSheet(targets, local, {}) { chosen = it } } }
        rule.onNodeWithText(online.pin.take(12), substring = true).assertDoesNotExist()
        val connected = tr(R.string.connected_by, tr(R.string.lan))
        rule.onNodeWithText("#a1234").assert(hasText(tr(R.string.detail_pair, connected, qty(R.plurals.folder_count, 0))))
        rule.onNodeWithText(phone.name).assert(hasText(tr(R.string.loading_share_count), substring = true))
        rule.onNodeWithText("#b1234")
            .assert(hasText(tr(R.string.detail_pair, tr(R.string.offline), qty(R.plurals.folder_count, 1))))
            .assertIsEnabled().performClick()
        rule.runOnIdle { assertEquals(offline.pin, chosen) }
    }

    @Test fun desktopRearmingKeepsLanRowsStableWithoutReloading() {
        val computers = listOf(a, b)
        val remaining = setOf(b.pin)
        val gap = state.withControls(remaining)
        peers = state.pairedStatuses(computers, state.online)
        show()
        val summary = rule.onNodeWithText(tr(R.string.local_folders))
        val connected = rule.onAllNodesWithText(tr(R.string.lan))
        fun bounds() = listOf(summary, connected[0], connected[1]).map { it.fetchSemanticsNode().boundsInRoot }
        val before = bounds()
        rule.runOnIdle {
            presence = setOf(a.pin)
            peers = state.pairedStatuses(computers, remaining)
        }
        assertEquals(before, bounds())
        rule.runOnIdle { peers = gap.pairedStatuses(computers, remaining) }
        assertEquals(before, bounds())
        rule.runOnIdle {
            peers = state.pairedStatuses(computers, state.online)
            presence = emptySet()
        }
        assertEquals(before, bounds())
        rule.runOnIdle { peers = gap.pairedStatuses(computers, remaining) }
        rule.onNodeWithText(tr(R.string.offline_manage)).assertIsDisplayed()
        connected.assertCountEquals(1)
        assertEquals(listOf(a.pin, b.pin), calls)
    }

    @Test fun losingOneDeviceDropsItsRowsAndRechecksOnlyThatLocation() {
        peers = devices.take(2)
        show { peer ->
            calls += peer.pin
            FolderPage("LAN", listOf(FolderItem("root", "${peer.name} files", -1, 0)))
        }
        rule.onNodeWithText("${a.name} files").assertIsEnabled()
        rule.onNodeWithText("${b.name} files").assertIsEnabled()
        rule.runOnIdle { peers = state.withControls(setOf(b.pin)).pairedStatuses(listOf(a, b), setOf(b.pin)) }
        rule.onNodeWithText("${a.name} files").assertDoesNotExist()
        rule.onNodeWithText("${b.name} files").assertIsEnabled()
        rule.runOnIdle { peers = devices.take(2) }
        rule.onNodeWithText("${a.name} files").assertIsEnabled()
        assertEquals(2, calls.count { it == a.pin })
        assertEquals(1, calls.count { it == b.pin })
    }

    @Test fun displayGraceCannotStartAnOfflineRead() {
        session.select(a.pin)
        peers = state.withControls(emptySet()).pairedStatuses(listOf(a), emptySet())
        presence = setOf(a.pin)
        show()
        rule.onNodeWithText(tr(R.string.lan)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.offline_manage)).assertDoesNotExist()
        rule.runOnIdle { presence = emptySet() }
        rule.onNodeWithText(tr(R.string.offline_manage)).assertExists()
        assertTrue(calls.isEmpty())
    }

    @Test fun returningAndRefreshingKeepRowsInPlaceButNeverOpenAnOldHandle() {
        val progress = rule.onNode(hasProgressBarRangeInfo(ProgressBarRangeInfo.Indeterminate))
        peers = listOf(devices.first())
        val next = CompletableDeferred<FolderPage>()
        val refresh = CompletableDeferred<FolderPage>()
        show {
            calls += it.pin
            when (calls.size) {
                1 -> FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("old", "资料", -1, 0)))
                2 -> next.await()
                else -> refresh.await()
            }
        }
        val row = rule.onNodeWithText("资料")
        row.assertIsEnabled()
        val menu = rule.onNodeWithContentDescription(tr(R.string.more_for_named, a.name))
        val before = menu.fetchSemanticsNode().boundsInRoot
        rule.runOnIdle { visible = false }
        row.assertDoesNotExist()
        rule.runOnIdle { visible = true }
        rule.waitForIdle()
        progress.assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.access_history)).assertDoesNotExist()
        row.assertIsNotEnabled()
        assertEquals(before, menu.fetchSemanticsNode().boundsInRoot)
        rule.mainClock.advanceTimeBy(400)
        progress.assertExists()
        assertEquals(before, menu.fetchSemanticsNode().boundsInRoot)
        rule.runOnIdle { next.complete(FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("new", "资料", -1, 0)))) }
        row.assertIsEnabled()
        progress.assertDoesNotExist()
        menu.performClick()
        rule.onNodeWithText(tr(R.string.refresh_shared)).performClick()
        progress.assertDoesNotExist()
        row.assertIsNotEnabled()
        rule.runOnIdle { refresh.completeExceptionally(FolderError(UiMessage { "授权已失效" })) }
        rule.onNodeWithText("授权已失效").assertExists()
        row.assertDoesNotExist()
        rule.runOnIdle { visible = false }
        rule.runOnIdle { visible = true }
        row.assertDoesNotExist()
    }

    @Test fun changingRoutesNeverPreviewsAnotherRoutesShares() {
        peers = listOf(devices.first())
        show { peer ->
            if (peer.route != null) awaitCancellation()
            FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("old", "仅局域网可见", -1, 0)))
        }
        rule.onNodeWithText("仅局域网可见").assertIsDisplayed()
        rule.runOnIdle { visible = false }
        rule.onNodeWithText("仅局域网可见").assertDoesNotExist()
        val replacement = a.copy(route = TailRoute("100.64.0.8", RouteMode.TAIL))
        rule.runOnIdle {
            session.select(a.pin)
            peers = state.pairedStatuses(listOf(replacement), emptySet())
            visible = true
        }
        rule.onNodeWithText(a.name).assertExists()
        rule.onNodeWithText("仅局域网可见").assertDoesNotExist()
    }

    @Test fun removingPeerCancelsOnlyItsRead() {
        var cancelled = false
        show { peer ->
            if (peer == a) try { awaitCancellation() } finally { cancelled = true }
            FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("b", "来自 B", -1, 0)))
        }
        rule.onNodeWithText("来自 B").assertExists()
        assertFalse(cancelled)
        rule.runOnIdle { peers = listOf(devices[1]) }
        rule.onNodeWithText("来自 B").assertExists()
        assertTrue(cancelled)
    }

    @Test fun toolbarFitsSmallScreensWithSendAction() {
        var width by mutableStateOf(320.dp)
        var page by mutableStateOf(BridgePage.Home)
        var sends = 0
        rule.setContent {
            BridgeTheme {
                Box(Modifier.width(width)) {
                    BridgeToolbar(page, 2, { sends++ }, { page = it })
                }
            }
        }
        val labels = listOf(tr(R.string.devices), tr(R.string.shared))
        for (w in listOf(320, 340, 360, 390)) {
            rule.runOnIdle { width = w.dp }
            val nodes = labels.map { rule.onNodeWithText(it) } + rule.onNodeWithContentDescription(tr(R.string.send))
            val initial = nodes.map { it.assertIsDisplayed().fetchSemanticsNode().boundsInRoot }
            var last = 0f
            for (bounds in initial) {
                assertTrue("$w $bounds", bounds.width >= 48 && bounds.left >= last && bounds.right <= w)
                last = bounds.right
            }
            for (node in nodes.take(labels.size)) {
                node.performClick().assertIsSelected()
                assertEquals(initial, nodes.map { it.fetchSemanticsNode().boundsInRoot })
                nodes.last().performClick()
            }
        }
        assertEquals(8, sends)
    }

    @Test fun locationHostNameDoesNotWrapItsLastLettersOntoAnotherLine() {
        val host = b.copy(name = "studio-design-notebook-workstation-Air.local")
        peers = state.pairedStatuses(listOf(a, host), state.online)
        show()
        val layout = mutableListOf<TextLayoutResult>()
        rule.onNodeWithText(host.name, useUnmergedTree = true).performSemanticsAction(
            SemanticsActions.GetTextLayoutResult) { it(layout) }
        assertEquals(1, layout.single().lineCount)
    }

    @Test fun foldStatesPersistAcrossSessionsAndForgetRemovedDevices() {
        peers = devices.take(2)
        var currentSession by mutableStateOf(session)
        rule.setContent {
            BridgeTheme {
                if (visible) BridgeViewport { toolbar ->
                    Column(Modifier.fillMaxSize()) {
                        FolderWorkspace(state, peers, currentSession, {}, {}, presence) { peer ->
                            calls += peer.pin
                            FolderPage(HistoryValue.LAN.stored, listOf(
                                FolderItem("one", "${peer.name} docs", -1, 0, FolderAccess.ADD),
                                FolderItem("two", "${peer.name} photos", -1, 0)
                            ))
                        }
                    }
                    BridgeToolbar(BridgePage.Folders, 0, {}, {}, toolbar)
                }
            }
        }
        rule.onNodeWithText("${a.name} docs").assertIsDisplayed().assert(hasText(tr(R.string.can_add)))
        rule.onNodeWithText(a.name).performClick()
        rule.onNodeWithText("${a.name} docs").assertDoesNotExist()
        rule.onNodeWithText(
            tr(R.string.detail_pair, tr(R.string.lan), qty(R.plurals.shared_folder_count, 2))
        ).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.local_folders)).performClick()
        rule.onNodeWithText(tr(R.string.local_folders_hint)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.other_devices)).performClick()
        rule.onNodeWithText(a.name).assertDoesNotExist()

        rule.runOnIdle {
            visible = false
            currentSession = FolderSession(app)
        }
        rule.waitForIdle()
        assertFalse(currentSession.localExpanded)
        assertFalse(currentSession.devicesExpanded)
        assertTrue(currentSession.isDeviceFolded(a.pin))
        assertFalse(currentSession.isDeviceFolded(b.pin))

        rule.runOnIdle { visible = true }
        rule.onNodeWithText(tr(R.string.local_folders_hint)).assertDoesNotExist()
        rule.onNodeWithText(a.name).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.other_devices)).performClick()
        rule.onNodeWithText("${b.name} docs").assertIsDisplayed()
        rule.onNodeWithText("${a.name} docs").assertDoesNotExist()

        Computers.savePair(app, a.pin, a.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.savePair(app, b.pin, b.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            currentSession.setDeviceFolded(a.pin, true)
            currentSession.setDeviceFolded(b.pin, true)
            Computers.configure(app, a.pin, a.name, null, false)
            assertFalse(FolderSession(app).isDeviceFolded(a.pin))
            assertTrue(FolderSession(app).isDeviceFolded(b.pin))
            Computers.remove(app, b.pin)
            assertFalse(FolderSession(app).isDeviceFolded(b.pin))
        } finally {
            Computers.remove(app, a.pin)
            Computers.remove(app, b.pin)
        }
    }
}
