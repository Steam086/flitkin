package com.flitkin.bridge

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.core.view.drawToBitmap
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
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
class DeviceLayoutTest {
    @get:Rule val rule = createComposeRule()

    private val first = Computer("a", "电脑 A")
    private val second = Computer("b", "电脑 B")
    private var state by mutableStateOf(BridgeState())
    private var accepting by mutableStateOf(emptySet<String>())
    private var nearby by mutableStateOf<NearbyDiscovery?>(null)
    private var scale by mutableFloatStateOf(1f)
    private var width by mutableStateOf(340.dp)
    private var sentTo: Computer? = null
    private var opened: Computer? = null
    private var connected = 0
    private var manageAction: Pair<Computer, DeviceManageStart>? = null

    private fun groupHeading(count: Int) =
        rule.onNodeWithText(tr(R.string.named_detail, tr(R.string.devices), count))

    private fun show(vararg peers: Computer) {
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme {
                    Box(Modifier.width(width)) {
                        DeviceList(rememberLazyListState(), state, peers.toList(), accepting, nearby, false,
                            { manageAction = it.peer to DeviceManageStart.Overview },
                            { sentTo = it }, emptyList(), {}, { opened = it },
                            onAdd = {},
                            onManageAction = { device, start -> manageAction = device.peer to start },
                            onConnect = { connected++ }) {
                            StatusPanel(state, state.mode, false, true) { state = state.copy(phase = Phase.STARTING) }
                        }
                    }
                }
            }
        }
    }

    private fun top(peer: Computer) = rule.onNodeWithText(peer.name, useUnmergedTree = true)
        .fetchSemanticsNode().boundsInRoot.top

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h740dp-night-mdpi", fontScale = 1.3f)
    fun homeBridgeFitsBesideTheWordmarkAndBothActions() {
        lateinit var view: android.view.View
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                Column { PairingPanel(state, rememberLazyListState(), true, {}, true, {}, {}, {}, {}, emptyList(), {}) {} }
            }
        }
        val title = rule.onNodeWithText(tr(R.string.app_name)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        fun action(id: Int) = rule.onNodeWithContentDescription(tr(id)).assertIsDisplayed()
            .assertHasClickAction().fetchSemanticsNode().boundsInRoot
        val history = action(R.string.transfer_history)
        val settings = action(R.string.settings)
        assertTrue(title.right <= history.left && history.right <= settings.left)
        assertEquals(title.center.y, history.center.y, 1f)
        val image = rule.runOnIdle { view.drawToBitmap() }
        assertTrue((0 until title.left.toInt()).any { x ->
            image.getPixel(x, title.center.y.toInt()) == nightColors.tertiary.toArgb()
        })
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun firstDeviceOpensNearbyDirectlyAndKeepsAllPairingMethods() {
        var toggles = 0
        rule.setContent {
            BridgeTheme {
                Column {
                    PairingPanel(state, rememberLazyListState(), true, {}, true, { toggles++ }, {}, {}, {}, emptyList(), {}) {}
                }
            }
        }
        rule.onNodeWithText(tr(R.string.enable_bridge)).performClick()
        assertEquals(1, toggles)
        rule.onNodeWithText(tr(R.string.nearby_devices)).assertDoesNotExist()
        rule.runOnIdle { state = BridgeState(Phase.BINDING, errorId = R.string.listen_retry) }
        rule.onNodeWithText(tr(R.string.nearby_devices)).assertIsDisplayed().assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.devices)).assertDoesNotExist()
        val methods = listOf(tr(R.string.scan), tr(R.string.my_qr), tr(R.string.enter_code), tr(R.string.scan_photo))
        for (label in methods) rule.onNodeWithText(label).assertDoesNotExist()
        rule.runOnIdle { state = BridgeState(Phase.LISTENING, ip4 = "192.0.2.1") }
        rule.onNodeWithText(tr(R.string.nearby_devices)).assertIsEnabled().performClick()
        rule.onNodeWithContentDescription(tr(R.string.back)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.stop_discovery)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.add_device)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.more_pairing_methods)).assertIsEnabled().performClick()
        for (label in methods) rule.onNodeWithText(label).assertIsDisplayed().assertIsEnabled()
        rule.onNode(hasText(tr(R.string.nearby_devices)) and hasAnyAncestor(isDialog())).performClick()
        rule.onNodeWithContentDescription(tr(R.string.back)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.scan)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.more_pairing_methods)).assertIsDisplayed()
    }

    @Test fun nearbyOpensWithoutRadiosAndStartsLanDiscoveryWhenHotspotAppears() {
        state = BridgeState(Phase.WAITING)
        rule.setContent {
            BridgeTheme {
                Column { PairingPanel(state, rememberLazyListState(), true, {}, true, {}, {}, {}, {}, emptyList(), {}) {} }
            }
        }
        rule.onNodeWithText(tr(R.string.nearby_devices)).assertIsEnabled().performClick()
        rule.onNodeWithText(tr(R.string.stop_discovery)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.search_lan)).assertDoesNotExist()
        rule.runOnIdle {
            val ip = InetAddress.getByName("192.168.43.1") as java.net.Inet4Address
            state = BridgeState(Phase.LISTENING, ip4 = ip.hostAddress!!, hotspot = Hotspot("ap0", ip, 24))
        }
        rule.onNodeWithText(tr(R.string.search_lan)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.stop_discovery)).performClick()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-night-mdpi", fontScale = 2f)
    fun nearbyIsAboveSendAndDiscoveryTitleFitsAtLargeFontScale() {
        state = BridgeState(Phase.LISTENING, ip4 = "192.0.2.1")
        rule.setContent {
            BridgeTheme {
                BridgeViewport { toolbar ->
                    Column {
                        PairingPanel(state, rememberLazyListState(), true, {}, true, {}, {}, {}, {}, emptyList(), {}) {
                            StatusPanel(state, state.mode, false, true) {}
                        }
                    }
                    BridgeToolbar(BridgePage.Home, 0, {}, {}, toolbar)
                }
            }
        }
        val nearby = rule.onNodeWithText(tr(R.string.nearby_devices))
        val send = rule.onNodeWithContentDescription(tr(R.string.send)).fetchSemanticsNode().boundsInRoot
        val action = nearby.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        assertTrue(action.height >= 48f && action.bottom <= send.top)
        nearby.performClick()
        val title = rule.onNode(hasText(tr(R.string.nearby_devices)) and hasAnyAncestor(isDialog()), useUnmergedTree = true)
        val layout = mutableListOf<TextLayoutResult>()
        title.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
        val text = layout.single()
        val slot = title.fetchSemanticsNode().size
        assertEquals(1, text.lineCount)
        assertFalse(text.isLineEllipsized(0))
        assertTrue(text.multiParagraph.intrinsics.maxIntrinsicWidth <= slot.width + 1f)
        assertTrue(text.getLineBottom(0) <= slot.height + 1f)
        rule.onNodeWithText(tr(R.string.stop_discovery)).assertIsDisplayed().performClick()
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun pairedHeaderUsesShortLabelAndKeepsFullDiscoveryTitle() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        val pin = "a".repeat(64)
        Computers.savePair(app, pin, "Laptop", false, InetAddress.getLoopbackAddress(), null, true)
        try {
            state = BridgeState(Phase.LISTENING, ip4 = "192.0.2.1")
            rule.setContent {
                BridgeTheme {
                    Column {
                        PairingPanel(state, rememberLazyListState(), true, {}, true, {}, {}, {}, {}, emptyList(), {}) {}
                    }
                }
            }
            val nearby = rule.onNodeWithText(tr(R.string.nearby_short)).assertIsDisplayed()
                .assertContentDescriptionEquals(tr(R.string.nearby_devices))
            nearby.assertTouchHeightIsEqualTo(48.dp)
            assertTrue(nearby.fetchSemanticsNode().boundsInRoot.height < 48f)
            rule.runOnIdle { state = BridgeState(Phase.WAITING) }
            nearby.assertIsEnabled().performClick()
            rule.onNodeWithText(tr(R.string.stop_discovery)).performClick()
            rule.onNodeWithContentDescription(tr(R.string.add_device)).performClick()
            rule.onNodeWithText(tr(R.string.scan)).assertIsNotEnabled()
            rule.onNode(hasText(tr(R.string.nearby_devices)) and hasAnyAncestor(isDialog())).assertIsEnabled().performClick()
            rule.onNode(hasText(tr(R.string.nearby_devices)) and hasAnyAncestor(isDialog())).assertIsDisplayed()
        } finally {
            Computers.remove(app, pin)
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-night-mdpi", fontScale = 1.6f)
    fun nearbyHistoryAndSettingsStayAccessibleWithPairedDevices() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        val pin = "a".repeat(64)
        Computers.savePair(app, pin, "Laptop", false, InetAddress.getLoopbackAddress(), null, true)
        try {
            rule.setContent {
                BridgeTheme {
                    Column {
                        PairingPanel(state, rememberLazyListState(), true, {}, true, {}, {}, {}, {},
                            emptyList(), {}, unread = true) {}
                    }
                }
            }
            val nearby = rule.onNodeWithContentDescription(tr(R.string.nearby_devices))
            nearby.assertTextEquals(tr(R.string.nearby_short))
            val settings = rule.onNodeWithContentDescription(tr(R.string.settings))
            val start = nearby.assertIsDisplayed().assertIsNotEnabled().fetchSemanticsNode().boundsInRoot
            val gear = settings.fetchSemanticsNode().boundsInRoot
            val history = rule.onNodeWithContentDescription(tr(R.string.transfer_history))
                .assertIsDisplayed().assertHasClickAction().assert(hasStateDescription(tr(R.string.new_arrival)))
                .fetchSemanticsNode().boundsInRoot
            val add = rule.onNodeWithContentDescription(tr(R.string.add_device)).fetchSemanticsNode().boundsInRoot
            assertTrue(start.top >= history.bottom && history.right <= gear.left)
            assertTrue("history button $history", history.width >= 48f && history.height >= 48f)
            assertEquals(history.center.y, gear.center.y, 1f)
            assertTrue(start.right <= add.left)
            assertEquals(start.center.y, add.center.y, 1f)
            nearby.assertTouchHeightIsEqualTo(48.dp)
            rule.runOnIdle { state = BridgeState(Phase.LISTENING, ip4 = "192.0.2.1") }
            rule.onNodeWithContentDescription(tr(R.string.add_device)).assertIsDisplayed()
            nearby.assertIsEnabled().performClick()
            rule.onNodeWithText(tr(R.string.stop_discovery)).assertIsDisplayed()
            rule.runOnIdle { state = state.copy(ip4 = "192.0.2.2") }
            rule.onNodeWithText(tr(R.string.stop_discovery)).assertDoesNotExist()
            rule.runOnIdle { state = state.copy(phase = Phase.ONLINE, online = setOf(pin)) }
            assertEquals(start, nearby.assertIsEnabled().fetchSemanticsNode().boundsInRoot)
            nearby.performClick()
            rule.onNodeWithText(tr(R.string.stop_discovery)).performClick()
            rule.onNodeWithText(tr(R.string.scan)).assertDoesNotExist()
        } finally {
            Computers.remove(app, pin)
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun longHostNameStaysOnOneLineAndKeepsItsAccessibleLabel() {
        val host = first.copy(name = "Studio-MacBook-Air.local")
        state = BridgeState(Phase.ONLINE, online = setOf(host.pin))
        accepting = state.online
        show(host)
        val layout = mutableListOf<TextLayoutResult>()
        rule.onNodeWithText(host.name, useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
        assertEquals(1, layout.single().lineCount)
        rule.onNodeWithText(host.name)
            .assertTextEquals(host.name, tr(R.string.ready_to_receive), tr(R.string.lan))
            .assert(hasStateDescription(tr(R.string.trusted)))
        rule.onNodeWithText(host.name).performClick()
        assertEquals(host, manageAction?.first)
    }

    @Test
    @Config(qualifiers = "zh-rCN-w390dp-h844dp-mdpi", fontScale = 1f)
    fun routeTagFitsBesideReadyStatusAndDisappearsWhenOffline() {
        width = 390.dp
        accepting = setOf(first.pin)
        show(first)
        val ready = rule.onNodeWithText(tr(R.string.ready_to_receive), useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        val route = rule.onNodeWithText(tr(R.string.lan), useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        val send = rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).fetchSemanticsNode().boundsInRoot
        assertEquals(ready.center.y, route.center.y, 1f)
        assertTrue(ready.right < route.left && route.right < send.left)
        rule.runOnIdle { accepting = emptySet() }
        rule.onNodeWithText(first.name).assertTextEquals(first.name, tr(R.string.disconnected))
            .assert(hasStateDescription(tr(R.string.trusted)))
    }

    @Test
    @Config(qualifiers = "en-rUS-w480dp-h834dp-mdpi", fontScale = 1f)
    fun routeTagWrapsAsAWholeAndKeepsSendReachable() {
        width = 320.dp
        state = BridgeState(Phase.ONLINE, online = setOf(first.pin))
        accepting = state.online
        show(first)
        val ready = tr(R.string.ready_to_receive)
        val route = tr(R.string.lan)
        fun bounds(label: String): Rect {
            val layout = mutableListOf<TextLayoutResult>()
            val node = rule.onNodeWithText(label, useUnmergedTree = true).assertIsDisplayed()
                .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
            val text = layout.single()
            assertEquals(1, text.lineCount)
            assertFalse(text.isLineEllipsized(0))
            assertTrue(text.getLineRight(0) <= text.size.width)
            return node.fetchSemanticsNode().boundsInRoot
        }
        val height = rule.onNodeWithText(first.name).fetchSemanticsNode().boundsInRoot.height
        assertTrue(bounds(ready).bottom <= bounds(route).top)
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertIsEnabled().performClick()
        assertEquals(first, sentTo)
        rule.runOnIdle { width = 480.dp }
        assertTrue(bounds(ready).right < bounds(route).left)
        assertEquals(bounds(ready).center.y, bounds(route).center.y, 1f)
        assertEquals(height, rule.onNodeWithText(first.name).fetchSemanticsNode().boundsInRoot.height, 0f)
        rule.runOnIdle { width = 320.dp; scale = 2f }
        assertTrue(bounds(ready).bottom <= bounds(route).top)
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertIsDisplayed().assertIsEnabled()
    }

    @Test fun unsavedNameKeepsFoldersVisibleAndExplainsHowToOpenThem() {
        rule.setContent {
            BridgeTheme {
                DeviceManageSheet(PeerStatus(first, false, false), first, state, emptySet(), null, {}, {},
                    { opened = it }, DeviceManageStart.Rename)
            }
        }
        rule.onNode(hasSetTextAction()).performTextReplacement("Studio")
        rule.onNodeWithText(tr(R.string.shared_folders)).performScrollTo().assertIsDisplayed().assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.save_before_folders)).assertIsDisplayed()
        assertNull(opened)
        rule.onNode(hasSetTextAction()).performTextReplacement(first.name)
        rule.onNodeWithText(tr(R.string.shared_folders)).performScrollTo().performClick()
        assertEquals(first, opened)
    }

    @Test fun unpairExplainsRevocationAndLocalDataRetention() {
        val detail = tr(R.string.unpair_details, first.name)
        for (word in listOf("共享", "剪贴板", "远程", "收藏", "最近访问", "文件", "传输记录")) {
            assertTrue(detail, detail.contains(word))
        }
    }

    @Test fun browseFromDeviceManagementRequiresTrustedPeer() {
        var peer by mutableStateOf(first)
        rule.setContent {
            BridgeTheme {
                DeviceManageSheet(PeerStatus(peer, false, false), peer, state, emptySet(), null, {}, {}, { opened = it })
            }
        }
        rule.onNodeWithText(tr(R.string.shared_folders)).performClick()
        assertEquals(first, opened)
        rule.runOnIdle { peer = first.copy(phoneAddress = "192.168.1.2") }
        rule.onNodeWithText(tr(R.string.shared_folders)).performClick()
        assertEquals(peer, opened)
        rule.runOnIdle { peer = first.copy(expires = Long.MAX_VALUE) }
        rule.onNodeWithText(tr(R.string.shared_folders)).assertDoesNotExist()
        rule.onNodeWithText("浏览文件").assertDoesNotExist()
    }

    @Test fun deviceSubpagesNeverDrawTwoSetsOfControlsDuringRapidNavigation() {
        rule.setContent {
            BridgeTheme {
                DeviceManageSheet(PeerStatus(first, false, false), first, state, emptySet(), null, {}, {}, {})
            }
        }
        val overview = rule.onNodeWithText(tr(R.string.shared_folders))
        val trustOption = rule.onNodeWithText(tr(R.string.temporary_trust))
        overview.assertIsDisplayed()
        rule.mainClock.autoAdvance = false
        try {
            repeat(3) {
                rule.onNodeWithText(tr(R.string.trust_type)).performSemanticsAction(SemanticsActions.OnClick) { it() }
                androidx.compose.runtime.snapshots.Snapshot.sendApplyNotifications()
                rule.mainClock.advanceTimeBy(48)
                trustOption.assertIsDisplayed()
                overview.assertDoesNotExist()
                rule.onNodeWithContentDescription(tr(R.string.back_manage)).performSemanticsAction(SemanticsActions.OnClick) { it() }
                androidx.compose.runtime.snapshots.Snapshot.sendApplyNotifications()
                rule.mainClock.advanceTimeBy(48)
                overview.assertIsDisplayed()
                trustOption.assertDoesNotExist()
            }
        } finally { rule.mainClock.autoAdvance = true }
    }

    @Test fun unavailablePairingInstructionsKeepTheirContrastInBothThemes() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        rule.setContent { BridgeTheme { Column { PairingActions(false, {}, {}, {}, {}, {}) } } }
        try {
            for (mode in listOf(Appearance.LIGHT, Appearance.DARK)) {
                rule.runOnIdle { app.setAppearance(mode) }
                val colors = if (mode == Appearance.DARK) nightColors else dayColors
                for (id in listOf(R.string.scan_subtitle, R.string.enter_code_subtitle)) {
                    val layout = mutableListOf<TextLayoutResult>()
                    rule.onNodeWithText(tr(id), useUnmergedTree = true)
                        .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
                    assertEquals(colors.onSurfaceVariant, layout.single().layoutInput.style.color)
                }
                rule.onNodeWithText(tr(R.string.scan)).assertIsNotEnabled()
            }
        } finally { rule.runOnIdle { app.setAppearance(Appearance.SYSTEM) } }
    }

    @Test fun manageDeviceUsesSubpagesForColorAndRemoteOptionsAndKeepsFullWidthAfterBack() {
        val remote = first.copy(route = TailRoute("office.example.ts.net"))
        var dismissed = false
        rule.setContent {
            BridgeTheme {
                DeviceManageSheet(PeerStatus(remote, false, false), remote, state, emptySet(), null,
                    onDismiss = { dismissed = true }, onSaved = {}, onFolders = {})
            }
        }
        val before = rule.onNodeWithText(tr(R.string.manage_device)).fetchSemanticsNode().parent!!.boundsInRoot
        rule.onNodeWithText(tr(R.string.receive_remotely)).assertDoesNotExist()
        rule.onNodeWithText(FolderPalette.AMBER.label).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.device_color)).performClick()
        val teal = rule.onNodeWithText(FolderPalette.TEAL.label).performScrollTo().performClick()
        teal.assertIsSelected()
        val rose = rule.onNodeWithText(FolderPalette.ROSE.label).performScrollTo()
        val graphite = rule.onNodeWithText(FolderPalette.GRAPHITE.label).performScrollTo()
        assertEquals(teal.fetchSemanticsNode().boundsInRoot.width, rose.fetchSemanticsNode().boundsInRoot.width, 1f)
        assertEquals(teal.fetchSemanticsNode().boundsInRoot.width, graphite.fetchSemanticsNode().boundsInRoot.width, 1f)
        rule.onNodeWithText(tr(R.string.save)).assertIsEnabled()
        rule.onNodeWithText(tr(R.string.connection)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.receive_remotely)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.mobile_data)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.back_manage)).performClick()
        val after = rule.onNodeWithText(tr(R.string.manage_device)).fetchSemanticsNode().parent!!.boundsInRoot
        assertEquals(before.width, after.width, 1f)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        assertFalse(dismissed)
        rule.onNodeWithText(tr(R.string.discard_title)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.discard)).performClick()
        assertTrue(dismissed)
    }

    @Test fun folderShortcutIsIndependentOfSendAndTrustGated() {
        accepting = setOf(first.pin, second.pin)
        show(first, second.copy(expires = Long.MAX_VALUE))
        val ready = tr(R.string.ready_to_receive)
        val lan = tr(R.string.lan)
        rule.onNodeWithText(first.name).assertTextEquals(first.name, ready, lan)
        rule.onNodeWithText(second.name).assertTextEquals(second.name, ready, lan, tr(R.string.temporary_short))
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, first.name)).performClick()
        rule.onNodeWithText(tr(R.string.browse_shares)).performClick()
        assertEquals(first, opened)
        assertNull(sentTo)
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, second.name)).performClick()
        rule.onNodeWithText(tr(R.string.browse_shares)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.rename)).performClick()
        assertEquals(second.pin to DeviceManageStart.Rename, manageAction?.let { it.first.pin to it.second })
    }

    @Test fun offlineConnectButtonEnablesBridgeWhenDisconnected() {
        state = BridgeState(Phase.OFF)
        show(first)
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.connect_named, first.name)).assertIsEnabled().performClick()
        assertEquals(1, connected)
    }

    @Test fun offlineCardsKeepTheirSurfaceReadableTitleAndManagementActions() {
        val remote = Computer("c", "电脑 C", route = TailRoute("100.64.0.1"))
        state = BridgeState(Phase.ONLINE, "192.0.2.1", online = setOf(first.pin))
        nearby = NearbyDiscovery(mapOf(second.pin to R.string.offline)) {}
        lateinit var view: android.view.View
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                DeviceList(rememberLazyListState(), state, listOf(first, second, remote), state.online,
                    nearby, false, {}, {}, emptyList(), {}, {}) {}
            }
        }
        rule.mainClock.advanceTimeBy(4000)
        val bitmap = rule.runOnIdle { view.drawToBitmap() }
        for (peer in listOf(first, remote, second)) {
            val title = rule.onNodeWithText(peer.name, useUnmergedTree = true).assertIsDisplayed()
            val bounds = title.fetchSemanticsNode().boundsInRoot
            val background = bitmap.getPixel(bounds.left.toInt() - 5, bounds.center.y.toInt())
            val layout = mutableListOf<TextLayoutResult>()
            title.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
            val style = layout.single().layoutInput.style
            assertEquals(dayColors.surface.toArgb(), background)
            assertEquals(if (peer == second) FontWeight.SemiBold else FontWeight.Bold, style.fontWeight)
            assertEquals(dayColors.onSurface, style.color)
        }
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, second.name)).assertIsEnabled()
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, second.name)).assertHasClickAction()
    }

    @Test fun onlineDeviceBadgeUsesDevicePaletteWhileOfflineStaysMuted() {
        val onlinePeer = first.copy(folderPalette = FolderPalette.AMBER)
        val offlinePeer = second.copy(folderPalette = FolderPalette.AMBER)
        state = BridgeState(Phase.ONLINE, "192.0.2.1", online = setOf(onlinePeer.pin))
        lateinit var view: android.view.View
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                DeviceList(rememberLazyListState(), state, listOf(onlinePeer, offlinePeer), state.online,
                    null, false, {}, {}, emptyList(), {}, {}) {}
            }
        }
        val bitmap = rule.runOnIdle { view.drawToBitmap() }
        val amberContainer = FolderPalette.AMBER.dayContainer.toArgb()
        fun hasAmberBadge(name: String): Boolean {
            val bounds = rule.onNodeWithText(name, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            val top = (bounds.top.toInt() - 60).coerceAtLeast(0)
            val left = bounds.left.toInt()
            for (y in top until bounds.top.toInt()) {
                for (x in left until left + 52) {
                    if (bitmap.getPixel(x, y) == amberContainer) return true
                }
            }
            return false
        }
        assertTrue("online device should render its amber badge", hasAmberBadge(onlinePeer.name))
        assertFalse("offline device should keep muted gray badge", hasAmberBadge(offlinePeer.name))
    }

    @Test fun sectionHeaderSeparatesCollapseFromAddDeviceAndKeepsStatusCompact() {
        state = BridgeState(Phase.OFF)
        var added = 0
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, 1f)) {
                BridgeTheme {
                    Box(Modifier.width(390.dp)) {
                        DeviceList(rememberLazyListState(), state, listOf(first, second), emptySet(), null, false,
                            {}, {}, emptyList(), {}, {}, onAdd = { added++ }, onConnect = {}) {
                            StatusPanel(state, state.mode, false, true) { state = state.copy(phase = Phase.LISTENING) }
                        }
                    }
                }
            }
        }
        val statusBounds = rule.onNodeWithText(tr(R.string.receiving_off), useUnmergedTree = true)
            .fetchSemanticsNode().parent!!.boundsInRoot
        assertTrue("Compact status card expected <= 72dp, got ${statusBounds.height}", statusBounds.height <= 72f)
        val heading = groupHeading(2).fetchSemanticsNode().boundsInRoot
        val add = rule.onNodeWithContentDescription(tr(R.string.add_device)).fetchSemanticsNode().boundsInRoot
        assertTrue("Add button should sit to the right of section heading", add.left >= heading.right - 1f)
        rule.onNodeWithContentDescription(tr(R.string.add_device)).assertTouchHeightIsEqualTo(48.dp)
        rule.onNodeWithContentDescription(tr(R.string.add_device)).performClick()
        assertEquals(1, added)
        rule.onNodeWithText(first.name).assertIsDisplayed()
        groupHeading(2).performClick()
        rule.onNodeWithText(first.name).assertDoesNotExist()
    }

    @Test fun aFullTrayAndOneShotStayBelowTheDevicesAndAboveTheToolbar() {
        state = BridgeState(Phase.ONLINE, ip4 = "192.0.2.1", online = setOf(first.pin, second.pin))
        val files = listOf(TrayItem(1, "report.pdf", 1024))
        var opened = false
        rule.setContent {
            BridgeTheme {
                BridgeViewport { toolbar ->
                    DeviceList(rememberLazyListState(), state, listOf(first, second), state.online,
                        null, false, {}, {}, emptyList(), {}, {},
                        traySummary = { TraySummary(files, true, {}, {}, {}, onOneShot = { opened = true }) }
                    ) { StatusPanel(state, state.mode, false, true) {} }
                    BridgeToolbar(BridgePage.Home, files.size, {}, {}, toolbar)
                }
            }
        }
        fun bounds(text: String) = rule.onNodeWithText(text).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val tray = bounds(tr(R.string.tray) + qty(R.plurals.tray_file_count, 1))
        rule.onNodeWithText(tr(R.string.receiving_on)).assertIsOn()
        rule.onNodeWithText(tr(R.string.encrypted_on_demand)).assertIsDisplayed()
        val shot = bounds(tr(R.string.shot_title))
        assertTrue(bounds(second.name).bottom <= tray.top)
        assertTrue(tray.bottom <= shot.top)
        val toolbar = rule.onNodeWithContentDescription(tr(R.string.send)).fetchSemanticsNode().boundsInRoot
        assertTrue(shot.bottom <= toolbar.top)
        val send = rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name))
        val action = send.assertTextContains(tr(R.string.send)).fetchSemanticsNode().boundsInRoot
        send.assertTouchHeightIsEqualTo(48.dp)
        assertTrue(action.top >= bounds(first.name).bottom && action.right <= bounds(second.name).left)
        rule.onNodeWithText(tr(R.string.shot_title)).performClick()
        assertTrue(opened)
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun homeAccentsTrackServiceAndTrayIndependently() {
        lateinit var view: android.view.View
        var canSend by mutableStateOf(false)
        val files = listOf(TrayItem(1, "photo.jpg", 1024))
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                Column {
                    StatusPanel(state, state.mode, false, true) {}
                    TraySummary(files, canSend, {}, {}, {})
                }
            }
        }
        fun checkColors(running: Boolean, ready: Boolean) {
            rule.mainClock.advanceTimeBy(500)
            val bitmap = rule.runOnIdle { view.drawToBitmap() }
            val pixels = IntArray(bitmap.width * bitmap.height)
            bitmap.getPixels(pixels, 0, bitmap.width, 0, 0, bitmap.width, bitmap.height)
            assertEquals(running, dayBadges.running.container.toArgb() in pixels)
            assertEquals(ready, dayColors.primaryContainer.toArgb() in pixels)
        }
        checkColors(false, false)
        rule.runOnIdle { state = BridgeState(Phase.ONLINE) }
        checkColors(true, false)
        rule.runOnIdle { canSend = true }
        checkColors(true, true)
        rule.runOnIdle { state = BridgeState() }
        checkColors(false, true)
    }

    @Test fun homeListIconsAlignAndDirectionAppearsBesideEachPeer() {
        val files = listOf("photo.jpg", "app.apk", "movie.mp4", "archive.zip", "invoice.pdf")
        val palettes = listOf(FolderPalette.TEAL, FolderPalette.SLATE, FolderPalette.PLUM, FolderPalette.AMBER, FolderPalette.CLAY)
        val rows = files.mapIndexed { i, name ->
            RecentTransfer(TransferRecord("", name, "Desk $i", 1024, 1000L, id = i + 1L, sent = i % 2 == 0), 2, 2048)
        }
        lateinit var view: android.view.View
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                Column {
                    TraySummary(emptyList(), false, {}, {}, {}, onOneShot = {})
                    RecentTransfers(rows) {}
                }
            }
        }
        val bitmap = rule.runOnIdle { view.drawToBitmap() }
        fun bounds(text: String) = rule.onNodeWithText(text, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        fun pixels(x: Int, y: Int, width: Int, height: Int) = IntArray(width * height).also {
            bitmap.getPixels(it, 0, width, x, y, width, height)
        }
        val start = bounds(tr(R.string.tray)).left.toInt()
        assertEquals(start, bounds(tr(R.string.shot_title)).left.toInt())
        for ((index, entry) in rows.withIndex()) {
            val file = entry.latest
            val title = bounds(file.name)
            assertEquals(start, title.left.toInt())
            val direction = tr(if (file.sent) R.string.to_device else R.string.from_device)
            val peer = rule.onNodeWithText(tr(R.string.history_peer, direction, file.device), substring = true,
                useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            val icon = pixels(start - 36, title.top.toInt(), 36, (peer.bottom - title.top).toInt())
            val palette = palettes[index]
            assertTrue(file.name, palette.dayIcon.toArgb() in icon)
            assertFalse(file.name, palette.dayContainer.toArgb() in icon)
            val arrow = pixels(start, peer.top.toInt(), 14, peer.height.toInt())
            val badge = if (file.sent) dayBadges.sent else dayBadges.received
            assertTrue(file.name, badge.icon.toArgb() in arrow)
            assertFalse(file.name, badge.container.toArgb() in arrow)
        }
    }

    @Test fun busyReceptionLocksTheCardWithoutDimmingItsSwitch() {
        lateinit var view: android.view.View
        rule.setContent {
            view = LocalView.current
            BridgeTheme { StatusPanel(state, state.mode, false, true) {} }
        }
        val card = rule.onNode(isToggleable())
        fun switchPixels(phase: Phase): IntArray {
            rule.runOnIdle { state = BridgeState(phase) }
            rule.mainClock.advanceTimeBy(500)
            if (state.busy) card.assertIsNotEnabled() else card.assertIsEnabled()
            if (state.enabled) card.assertIsOn() else card.assertIsOff()
            val bounds = card.fetchSemanticsNode().boundsInRoot
            return rule.runOnIdle {
                IntArray(36 * 18).also {
                    view.drawToBitmap().getPixels(it, 0, 36, bounds.right.toInt() - 54, bounds.center.y.toInt() - 9, 36, 18)
                }
            }
        }
        val off = switchPixels(Phase.OFF)
        val starting = switchPixels(Phase.STARTING)
        assertFalse(off.contentEquals(starting))
        assertArrayEquals(starting, switchPixels(Phase.ONLINE))
        assertArrayEquals(off, switchPixels(Phase.STOPPING))
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun statusCentersVisibleLinesAndOnlyReservesTimeoutSpaceInTemporaryMode() {
        state = BridgeState(Phase.ONLINE)
        rule.setContent { BridgeTheme { StatusPanel(state, state.mode, false, true) {} } }
        fun checkCard(title: String, hint: String): Float {
            val card = rule.onNode(isToggleable()).assertHasClickAction().fetchSemanticsNode().boundsInRoot
            fun lines(text: String) = rule.onNodeWithText(text, useUnmergedTree = true)
                .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertEquals("Vertical padding for $title", lines(title).top - card.top, card.bottom - lines(hint).bottom, 1f)
            return card.height
        }
        val height = checkCard(tr(R.string.receiving_on), tr(R.string.encrypted_on_demand))
        assertTrue("Resident status height: $height", height in 64f..72f)
        rule.runOnIdle { state = BridgeState() }
        assertEquals(height, checkCard(tr(R.string.receiving_off), tr(R.string.start_resident)), 0f)
        rule.runOnIdle { state = BridgeState(mode = RunMode.TEMPORARY) }
        val temporary = checkCard(tr(R.string.receiving_off), tr(R.string.start_temporary))
        rule.runOnIdle { state = state.copy(phase = Phase.LISTENING) }
        assertEquals(temporary, checkCard(tr(R.string.receiving_on), tr(R.string.idle_timeout)), 0f)
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun onlineSwitchDistinguishesAvailabilityAndAnIncomingTransfer() {
        state = BridgeState(Phase.ONLINE)
        rule.setContent { BridgeTheme { StatusPanel(state, state.mode, false, true) {} } }
        rule.onNodeWithText(tr(R.string.receiving_on)).assertIsOn()
        rule.onNodeWithText(tr(R.string.encrypted_on_demand)).assertIsDisplayed()
        rule.runOnIdle { state = state.copy(receiving = 1) }
        rule.onNodeWithText(tr(R.string.receiving_files)).assertIsOn()
        rule.onNodeWithText(tr(R.string.stay_on)).assertIsDisplayed()
    }

    @Test fun startupAndDiscoveryKeepFirstDeviceAnchored() {
        show(first)
        for (mode in RunMode.entries) for (size in listOf(320, 340, 390)) for (fontScale in listOf(1f, 1.3f, 1.6f, 2f)) {
            rule.runOnIdle {
                width = size.dp
                scale = fontScale
                state = BridgeState(mode = mode)
                accepting = emptySet()
            }
            val start = top(first)
            fun checkPosition() = assertEquals("$size dp, scale=$scale, $mode, ${state.phase}", start, top(first))
            rule.onNodeWithText(tr(R.string.receiving_off)).performClick()
            checkPosition()
            for (phase in listOf(Phase.WAITING, Phase.BINDING, Phase.LISTENING)) {
                rule.runOnIdle { state = state.copy(phase = phase) }
                checkPosition()
            }
            rule.runOnIdle {
                state = state.copy(ip4 = "192.168.1.2")
                nearby = NearbyDiscovery(mapOf(first.pin to R.string.allow_or_scan)) {}
            }
            checkPosition()
            rule.runOnIdle { nearby = NearbyDiscovery(mapOf(first.pin to R.string.open_devices)) {} }
            checkPosition()
            rule.runOnIdle {
                nearby = null
                state = state.withControls(setOf(first.pin))
            }
            checkPosition()
            rule.runOnIdle { accepting = setOf(first.pin) }
            checkPosition()
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w375dp-h834dp-mdpi")
    fun onDemandRecoveryKeepsSendAndDoesNotGrowEitherRow() {
        val remote = first.copy(name = "lab-desktop", route = TailRoute("100.64.0.1"))
        val hint = R.string.computer_vpn_lan
        var retried: String? = null
        state = BridgeState(Phase.LISTENING, "192.168.1.2")
        nearby = NearbyDiscovery(mapOf(remote.pin to hint, second.pin to hint)) { retried = it }
        show(remote, second)
        val start = top(second)
        rule.mainClock.advanceTimeBy(4000)
        rule.onNodeWithText(remote.name).assertTextEquals(remote.name, tr(R.string.connect_on_send), tr(R.string.tailscale_name))
        rule.onNodeWithText(tr(R.string.open_devices)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, remote.name)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, second.name)).assertIsEnabled()
        rule.mainClock.advanceTimeBy(12000)
        rule.onNodeWithText(remote.name).assertTextContains(tr(R.string.connect_on_send))
        rule.onNodeWithText(second.name).assertTextContains(tr(R.string.vpn_lan_short))
        rule.onNodeWithText(tr(hint)).assertDoesNotExist()
        assertEquals(start, top(second))
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, remote.name)).performClick()
        assertEquals(remote, sentTo)
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, remote.name)).performClick()
        rule.onNode(hasText(tr(R.string.reconnect)) and hasAnyAncestor(isPopup())).performClick()
        assertEquals(remote.pin, retried)
    }

    @Test fun vpnHintWaitsForRecoveryAndClearsWhenTheComputerConnects() {
        state = BridgeState(Phase.LISTENING, "192.168.1.2")
        nearby = NearbyDiscovery(mapOf(first.pin to R.string.computer_vpn_lan, second.pin to R.string.stay_or_scan)) {}
        show(first, second)
        val short = tr(R.string.vpn_lan_short)
        rule.mainClock.advanceTimeBy(4000)
        rule.onNodeWithText(short).assertDoesNotExist()
        rule.mainClock.advanceTimeBy(12000)
        rule.onNodeWithText(first.name).assertTextContains(short)
        rule.onNodeWithText(second.name).assertTextContains(tr(R.string.offline))
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, first.name)).performClick()
        rule.onNodeWithText(tr(R.string.connection_help)).performClick()
        rule.onNodeWithText(tr(R.string.computer_vpn_lan)).assertIsDisplayed()
        rule.onNode(hasText(tr(R.string.reconnect)) and hasAnyAncestor(isDialog())).assertIsEnabled()
        rule.runOnIdle { accepting = setOf(first.pin) }
        rule.onNodeWithText(short).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.computer_vpn_lan)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertIsEnabled()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h740dp-mdpi", fontScale = 1.3f)
    fun missingRouteNamesIpv6WithoutHidingRetryOnNarrowScreens() {
        width = 320.dp
        scale = 1.3f
        state = BridgeState(Phase.LISTENING, "192.168.1.2", ipv6Failure = Ipv6Failure.NoDefaultRoute)
        nearby = NearbyDiscovery(mapOf(first.pin to R.string.ipv6_no_default_route)) {}
        show(first)
        rule.mainClock.advanceTimeBy(3500)
        val short = tr(R.string.ipv6_route_missing_short)
        assertTrue(short.contains("IPv6"))
        val layout = mutableListOf<TextLayoutResult>()
        rule.onNodeWithText(short, useUnmergedTree = true).assertIsDisplayed()
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
        assertFalse(layout.single().hasVisualOverflow)
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).assertIsDisplayed().assertIsEnabled()
    }

    @Test fun missingIpv6RouteExplainsOnlyTheAffectedRowAndClearsOnRecovery() {
        state = BridgeState(Phase.LISTENING, "192.168.1.2", ipv6Failure = Ipv6Failure.NoDefaultRoute)
        val hint = R.string.ipv6_no_default_route
        val short = tr(R.string.ipv6_route_missing_short)
        assertTrue(short.contains("IPv6"))
        nearby = NearbyDiscovery(mapOf(first.pin to hint, second.pin to R.string.stay_or_scan)) {}
        show(first, second)
        rule.mainClock.advanceTimeBy(3500)
        rule.onNodeWithText(first.name).assertTextContains(short)
        rule.onNodeWithText(second.name).assertTextContains(tr(R.string.offline))
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, first.name)).performClick()
        rule.onNodeWithText(tr(R.string.connection_help)).performClick()
        rule.onNodeWithText(tr(hint)).assertIsDisplayed()
        rule.runOnIdle { nearby = NearbyDiscovery(mapOf(first.pin to R.string.ipv6_route_and_vpn)) {} }
        rule.onNodeWithText(tr(R.string.ipv6_route_and_vpn)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.close)).performClick()
        rule.onNodeWithText(first.name).assertTextContains(short)
        rule.runOnIdle {
            state = state.copy(ipv6Failure = null)
            nearby = NearbyDiscovery(mapOf(first.pin to R.string.stay_or_scan)) {}
        }
        rule.onNodeWithText(short).assertDoesNotExist()
        rule.onNodeWithText(first.name).assertTextContains(tr(R.string.offline))
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).assertIsEnabled()
    }

    @Test fun singleRetryBelongsToLostPeerAndClearsOnReadiness() {
        state = BridgeState(Phase.ONLINE, "192.168.1.2")
        accepting = setOf(first.pin)
        show(first)
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).assertDoesNotExist()
        val y = top(first)
        var retried: String? = null
        rule.runOnIdle {
            accepting = emptySet()
            state = state.withControls(emptySet())
            nearby = NearbyDiscovery(mapOf(first.pin to R.string.computer_no_lan)) { retried = it }
        }
        rule.waitForIdle()
        rule.mainClock.autoAdvance = false
        rule.mainClock.advanceTimeBy(1800)
        rule.onNodeWithText(tr(R.string.restoring_connection), substring = true).assertExists()
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.connect_named, first.name)).assertIsNotEnabled()
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertDoesNotExist()
        assertEquals(y, top(first))
        rule.mainClock.advanceTimeBy(1800)
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).assertIsDisplayed().assertIsEnabled()
        rule.onNodeWithText("蓝牙发现").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.computer_no_lan)).assertDoesNotExist()
        rule.mainClock.advanceTimeBy(12000)
        rule.onNodeWithText(tr(R.string.computer_no_lan)).assertDoesNotExist()
        rule.mainClock.autoAdvance = true
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, first.name)).performClick()
        rule.onNodeWithText(tr(R.string.connection_help)).performClick()
        rule.onNodeWithText(tr(R.string.computer_no_lan)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.reconnect)).performClick()
        rule.waitForIdle()
        rule.mainClock.advanceTimeBy(500)
        assertEquals(first.pin, retried)
        rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.waiting_desktop_response)).assertIsDisplayed()
        rule.runOnIdle { state = state.copy(lanResponses = mapOf(first.pin to android.os.SystemClock.elapsedRealtime())) }
        rule.onNodeWithText(tr(R.string.inbox_pending)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertDoesNotExist()
        assertEquals(y, top(first))
        rule.runOnIdle {
            state = state.withControls(setOf(first.pin))
            assertTrue(state.lanResponses.isEmpty())
            accepting = setOf(first.pin)
        }
        rule.mainClock.autoAdvance = true
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, first.name)).assertExists()
        rule.onNodeWithText(tr(R.string.computer_no_lan)).assertDoesNotExist()
    }

    @Test fun heartbeatDoesNotDiagnoseAClosedWindowOrReuseTimeout() {
        state = BridgeState(Phase.ONLINE, "192.168.1.2", online = setOf(first.pin))
        var retried: String? = null
        Bridge.onRetryInbox = { retried = it }
        try {
            show(first)
            rule.mainClock.autoAdvance = false
            rule.mainClock.advanceTimeBy(2000)
            rule.onNodeWithText(first.name).assertTextEquals(first.name, tr(R.string.online), tr(R.string.lan))
            rule.onNodeWithText("接收通道", substring = true).assertDoesNotExist()
            rule.mainClock.advanceTimeBy(1500)
            rule.onNodeWithText(tr(R.string.inbox_pending)).assertExists()
            rule.onNodeWithText(tr(R.string.reconnect)).assertDoesNotExist()
            rule.mainClock.advanceTimeBy(12000)
            rule.onNodeWithText(tr(R.string.inbox_unavailable)).assertExists()
            rule.onNodeWithText(tr(R.string.computer_not_ready)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.reconnect_named, first.name)).performClick()
            rule.waitForIdle()
            rule.mainClock.advanceTimeBy(500)
            assertEquals(first.pin, retried)
            rule.onNodeWithText(tr(R.string.inbox_unavailable)).assertDoesNotExist()
            rule.mainClock.autoAdvance = true
            rule.runOnIdle { accepting = setOf(first.pin) }
            rule.onNodeWithText(first.name).assertTextEquals(first.name, tr(R.string.ready_to_receive), tr(R.string.lan))
            rule.runOnIdle { accepting = emptySet() }
            rule.waitForIdle()
            rule.mainClock.autoAdvance = false
            rule.mainClock.advanceTimeBy(2000)
            rule.onNodeWithText("接收通道", substring = true).assertDoesNotExist()
        } finally {
            Bridge.onRetryInbox = null
            rule.mainClock.autoAdvance = true
        }
    }

    @Test fun homeShowsTwoRowsAndKeepsTheOtherDevicesActionableInTheSheet() {
        width = 390.dp
        val peers = (1..9).map { Computer("peer$it", "Studio $it") }
        val remote = peers[6].copy(route = TailRoute("office.example.ts.net"))
        val ready = peers.last()
        state = BridgeState(Phase.ONLINE, "192.0.2.1", online = setOf(peers[5].pin))
        accepting = setOf(ready.pin)
        show(*peers.map { if (it.pin == remote.pin) remote else it }.toTypedArray())
        fun title(peer: Computer) = rule.onNodeWithText(peer.name, useUnmergedTree = true)
            .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val left = title(ready)
        val right = title(remote)
        assertTrue(left.right < right.left && left.top == right.top)
        assertTrue(title(peers[5]).top > left.bottom)
        assertEquals(title(peers[5]).top, title(peers.first()).top, 1f)
        val hidden = peers[7]
        rule.onNodeWithText(hidden.name).assertDoesNotExist()
        val all = rule.onNodeWithText(tr(R.string.show_all_devices)).assertIsDisplayed()
        rule.runOnIdle { accepting = setOf(hidden.pin) }
        assertEquals(left, title(ready))
        assertEquals(right, title(remote))
        rule.onNodeWithText(hidden.name).assertDoesNotExist()
        all.performClick()
        val sheet = hasAnyAncestor(isDialog())
        rule.onNode(hasText(tr(R.string.all_devices)) and sheet).assertIsDisplayed()
        val inSheet = rule.onNode(hasText(hidden.name) and sheet)
        val position = inSheet.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val send = hasContentDescription(tr(R.string.send_to_named, hidden.name)) and sheet
        rule.runOnIdle { accepting = setOf(ready.pin) }
        rule.onNode(send).assertDoesNotExist()
        inSheet.assertTextContains(tr(R.string.offline))
        assertEquals(position.top, inSheet.fetchSemanticsNode().boundsInRoot.top, 1f)
        rule.runOnIdle { accepting = setOf(hidden.pin) }
        rule.onNode(hasText(peers[4].name) and sheet).performScrollTo().assertIsDisplayed()
        rule.onNode(send).performScrollTo().assertIsEnabled().performClick()
        assertEquals(hidden, sentTo)
        rule.onNode(hasText(tr(R.string.all_devices)) and sheet).assertDoesNotExist()
        all.performClick()
        rule.onNode(hasContentDescription(tr(R.string.more_for_named, peers[4].name)) and sheet)
            .performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.rename)).performClick()
        assertEquals(peers[4] to DeviceManageStart.Rename, manageAction)
        rule.onNode(hasText(tr(R.string.all_devices)) and sheet).assertDoesNotExist()
    }

    @Test fun receiveChannelsDoNotReorderOnlinePeers() {
        state = BridgeState(Phase.ONLINE, "192.168.1.2", online = setOf(first.pin, second.pin))
        show(first, second)
        fun position(peer: Computer) = rule.onNodeWithText(peer.name, useUnmergedTree = true)
            .fetchSemanticsNode().boundsInRoot
        val a = position(first)
        val b = position(second)
        assertTrue(a.right < b.left && a.top == b.top)
        rule.runOnIdle { accepting = setOf(second.pin) }
        assertEquals(a, position(first))
        assertEquals(b, position(second))
        rule.onNodeWithContentDescription(tr(R.string.send_to_named, second.name)).performClick()
        assertEquals(second, sentTo)
        rule.runOnIdle { accepting = state.online }
        assertEquals(a, position(first))
        assertEquals(b, position(second))
    }

    @Test fun connectingAndLosingAPeerKeepsActionsUnderTheSameFinger() {
        state = BridgeState(Phase.LISTENING, "192.168.1.2")
        show(first, second)
        val before = listOf(top(first), top(second))
        val more = rule.onNodeWithContentDescription(tr(R.string.more_for_named, second.name))
        val bounds = more.fetchSemanticsNode().boundsInRoot
        more.performTouchInput { down(center) }
        rule.runOnIdle { accepting = setOf(second.pin) }
        rule.mainClock.advanceTimeBy(600)
        assertEquals(before, listOf(top(first), top(second)))
        assertEquals(bounds, more.fetchSemanticsNode().boundsInRoot)
        more.performTouchInput { up() }
        rule.onNodeWithText(tr(R.string.manage_details)).performClick()
        assertEquals(second, manageAction?.first)
        rule.runOnIdle { accepting = emptySet() }
        assertEquals(before, listOf(top(first), top(second)))
        rule.onNodeWithText(tr(R.string.waiting_device)).assertDoesNotExist()
    }
}
