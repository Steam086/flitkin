package com.flitkin.bridge

import android.content.Context
import android.graphics.Insets
import android.view.WindowInsets
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w640dp-h850dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class BilingualLayoutTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.3f)
    fun quickSendKeepsThePreviewAndSelectionWhenLanguageChanges() {
        val original = "Original %s 📎"
        val files = listOf(SendSource.Text(original))
        rule.setContent { BridgeTheme { QuickPanel(files, null, {}, {}, {}, true, {}) } }
        rule.onNodeWithText(tr(R.string.write_clipboard)).assertIsSelected()
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE, AppLanguage.ENGLISH)) {
            rule.runOnIdle { AppText.select(app, language) }
            rule.onNodeWithText(original).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.quick_send)).assertIsDisplayed()
            val copy = rule.onNodeWithText(tr(R.string.write_clipboard)).assertIsSelected()
            val file = rule.onNodeWithText(tr(R.string.quick_txt)).assertIsNotSelected()
            fits(tr(R.string.quick_txt))
            fits(tr(R.string.write_clipboard))
            val a = copy.fetchSemanticsNode().boundsInRoot
            val b = file.fetchSemanticsNode().boundsInRoot
            assertTrue(a.left >= b.right || a.top >= b.bottom)
            rule.onNodeWithText(tr(R.string.quick_more)).performScrollTo().assertIsDisplayed()
        }
    }

    private fun fits(label: String, maxLines: Int = 1, matcher: SemanticsMatcher = hasText(label)) {
        val node = rule.onNode(matcher, useUnmergedTree = true)
        val layouts = mutableListOf<TextLayoutResult>()
        node.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        val text = layouts.single()
        val size = node.fetchSemanticsNode().size
        assertTrue(label, text.lineCount in 1..maxLines)
        assertFalse(label, text.isLineEllipsized(text.lineCount - 1))
        if (text.lineCount == 1) assertTrue(label, text.multiParagraph.intrinsics.maxIntrinsicWidth <= size.width + 1.5f)
        assertTrue(label, text.getLineBottom(text.lineCount - 1) <= size.height + 1.5f)
    }

    @Test
    @Config(qualifiers = "en-rUS-w580dp-h850dp-mdpi", fontScale = 1f)
    fun appearanceChoicesKeepDistinctTargetsWhenLabelsGrow() {
        var width by mutableIntStateOf(320)
        var scale by mutableFloatStateOf(1f)
        var current by mutableStateOf(Appearance.SYSTEM)
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme {
                    Column(Modifier.width(width.dp).padding(horizontal = 12.dp)) {
                        AppearancePicker(current) { current = it }
                    }
                }
            }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            for ((w, s) in listOf(200 to 1f, 280 to 1.3f, 320 to 1f, 360 to 1.3f, 390 to 1f, 320 to 1.6f, 320 to 2f, 580 to 1f)) {
                rule.runOnIdle { width = w; scale = s }
                val bounds = Appearance.entries.map { mode ->
                    val target = rule.onNodeWithText(mode.label).assertIsDisplayed().assertHasClickAction()
                    val box = target.fetchSemanticsNode().boundsInRoot
                    assertTrue("$language $w/$s: $box", box.width >= 48 && box.height >= 48 && box.right <= w)
                    target.performClick().assertIsSelected()
                    fits(mode.label, 2)
                    box
                }
                assertTrue(bounds.zipWithNext().all { (a, b) -> !a.overlaps(b) })
            }
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h680dp-mdpi", fontScale = 1.6f)
    fun clipboardChipsKeepIndependentGrantsAndWarnBeforeAutoCopy() {
        val edit = DeviceDraft(Computer("peer", "Studio"))
        rule.setContent {
            BridgeTheme {
                Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 12.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)) { ClipPermissions(edit) }
            }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            fun chip(description: Int, label: Int) = rule.onNode(hasContentDescription(tr(description)) and hasText(tr(label)))
            val shareText = chip(R.string.clip_sync_share_text, R.string.clip_sync_text_type)
            val shareImage = chip(R.string.clip_sync_share_image, R.string.clip_sync_image_type)
            val readText = chip(R.string.clip_sync_read_text, R.string.clip_sync_text_type)
            val readImage = chip(R.string.clip_sync_read_image, R.string.clip_sync_image_type)
            val auto = rule.onNodeWithText(tr(R.string.clip_sync_auto))
            val warning = rule.onNodeWithText(tr(R.string.clip_sync_warning))
            auto.assertDoesNotExist()
            warning.assertDoesNotExist()
            fits(tr(R.string.clip_sync_outgoing), 2)
            fits(tr(R.string.clip_sync_incoming), 2)
            val info = rule.onNodeWithText(tr(R.string.clip_sync_info)).getUnclippedBoundsInRoot()
            val chips = listOf(shareText, shareImage, readText, readImage)
            val bounds = chips.map {
                it.assertIsNotSelected().assertTouchHeightIsEqualTo(48.dp).getUnclippedBoundsInRoot()
            }
            for ((a, b) in bounds.chunked(2)) {
                assertTrue(a.top == b.top && a.right <= b.left && b.right <= 320.dp)
            }
            assertTrue(bounds[0].bottom <= info.top && info.bottom <= bounds[2].top)
            for (chip in listOf(shareText, shareImage, readImage)) {
                chip.performScrollTo().assertIsDisplayed().performClick().assertIsSelected()
            }
            auto.assertDoesNotExist()
            assertEquals(11, edit.clipSync)
            readText.performScrollTo().performClick().assertIsSelected()
            assertEquals(bounds, chips.map { it.getUnclippedBoundsInRoot() })
            warning.performScrollTo().assertIsDisplayed()
            fits(tr(R.string.clip_sync_warning), 8)
            auto.performScrollTo().assertIsOff().performClick().assertIsOn()
            readText.performScrollTo().performClick().assertIsNotSelected()
            auto.assertDoesNotExist()
            warning.assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.clip_sync_resume)).performScrollTo().assertIsDisplayed()
            assertEquals(27, edit.clipSync)
            readText.performScrollTo().performClick()
            auto.performScrollTo().assertIsOn()
            assertEquals(31, edit.clipSync)
            auto.performClick()
            for (chip in chips) {
                chip.performScrollTo().assertIsSelected().performClick().assertIsNotSelected()
            }
            assertFalse(edit.changed)
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h740dp-mdpi", fontScale = 1.3f)
    fun clipboardSummaryDistinguishesDraftPermissionsFromSavedAutoCopy() {
        val peer = Computer("peer", "Studio", clipSync = 1 or 4 or 8 or ClipWire.AUTO)
        rule.setContent {
            BridgeTheme { DeviceManageSheet(PeerStatus(peer, false, false), peer, BridgeState(), emptySet(), null, {}, {}, {}) }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val english = language == AppLanguage.ENGLISH
            val active = if (english) "Two-way text · Receive images · Auto-copy" else "双向文本 · 接收图片 · 自动复制"
            val paused = if (english) "Share text · Receive images" else "共享文本 · 接收图片"
            val row = rule.onNodeWithText(tr(R.string.clip_sync))
            val back = rule.onNodeWithContentDescription(tr(R.string.back_manage))
            val text = rule.onNodeWithContentDescription(tr(R.string.clip_sync_read_text))
            val pull = rule.onNodeWithText(tr(R.string.clip_sync_pull))
            row.performScrollTo().assertTextContains(active).performClick()
            pull.performScrollTo().assertIsDisplayed()
            text.performScrollTo().performClick()
            pull.assertDoesNotExist()
            back.performClick()
            row.performScrollTo().assertTextContains(paused)
            fits(paused, 3)
            rule.onNodeWithText(tr(R.string.save)).assertIsEnabled()
            row.performClick()
            text.performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.clip_sync_auto)).performScrollTo().assertIsOn()
            pull.performScrollTo().assertIsDisplayed()
            back.performClick()
            row.performScrollTo().assertTextContains(active)
            fits(active, 3)
            rule.onNodeWithText(tr(R.string.save)).assertDoesNotExist()
        }
    }

    @Test fun navigationAndFiltersFitBothLanguagesDuringResizingAndSelection() {
        var width by mutableIntStateOf(320)
        var scale by mutableFloatStateOf(1f)
        var page by mutableStateOf(BridgePage.Home)
        var filter by mutableStateOf(HistoryFilter.All)
        var sends = 0
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme {
                    Column(Modifier.width(width.dp)) {
                        Column(Modifier.padding(horizontal = 22.dp)) {
                            BridgeTabs(HistoryFilter.entries, filter, { it.label }) { filter = it }
                            BridgeTabs(SortField.entries, SortField.MODIFIED, { it.label }) {}
                            BridgeTabs(SendKind.entries, SendKind.File, { it.label }) {}
                        }
                        Column(Modifier.padding(horizontal = 12.dp)) {
                            SettingsTabs(RunMode.entries, RunMode.RESIDENT, { it.label }) {}
                        }
                        BridgeToolbar(page, 1, { sends++ }, { page = it })
                    }
                }
            }
        }
        val sizes = listOf(320 to 1f, 320 to 1.3f, 320 to 1.6f, 320 to 2f, 360 to 2f, 580 to 1.6f)
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            for ((w, s) in sizes) {
                rule.runOnIdle { width = w; scale = s }
                val send = rule.onNodeWithContentDescription(tr(R.string.send))
                rule.onNodeWithText(tr(R.string.send)).assertIsDisplayed()
                val action = send.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
                assertTrue(action.width >= 48 && action.height >= 48)
                for (tab in destinations) {
                    val target = rule.onNodeWithText(tab.label).assertIsDisplayed()
                    val box = target.fetchSemanticsNode().boundsInRoot
                    assertTrue(tab.label, box.width >= 48 && box.height >= 48)
                    assertFalse(tab.label, action.overlaps(box))
                    target.performClick().assertIsSelected()
                    fits(tab.label)
                    assertEquals(action, send.fetchSemanticsNode().boundsInRoot)
                }
                val before = sends
                send.performClick()
                assertEquals(before + 1, sends)
                rule.onNodeWithText(HistoryFilter.Received.label).performClick().assertIsSelected()
                fits(HistoryFilter.Received.label)
                fits(SortField.MODIFIED.label)
                fits(SendKind.File.label)
                fits(RunMode.RESIDENT.label)
            }
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w280dp-h640dp-mdpi", fontScale = 2f)
    fun aVeryNarrowSplitWindowKeepsEveryDestinationAndSendKindReachable() {
        var page by mutableStateOf(BridgePage.Home)
        var kind by mutableStateOf(SendKind.Text)
        rule.setContent {
            BridgeTheme {
                Column {
                    BridgeTabs(SendKind.entries, kind, { it.label }, Modifier.padding(horizontal = 22.dp)) { kind = it }
                    BridgeTabs(SortField.entries, SortField.MODIFIED, { it.label }, Modifier.padding(horizontal = 22.dp)) {}
                    BridgeToolbar(page, 0, {}, { page = it })
                }
            }
        }
        rule.onNodeWithText(SendKind.File.label).performClick().assertIsSelected()
        fits(SendKind.File.label, 2)
        fits(SortField.MODIFIED.label)
        for (tab in destinations) {
            val target = rule.onNode(hasContentDescription(tab.label) or hasText(tab.label)).assertIsDisplayed()
            val box = target.fetchSemanticsNode().boundsInRoot
            assertTrue(tab.label, box.width >= 48 && box.height >= 48)
            target.performClick().assertIsSelected()
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h600dp-mdpi", fontScale = 1.6f)
    fun aLongDeviceGroupLabelDoesNotHideTheDisclosureOrAddAction() {
        val peers = listOf(Computer("a", "Laptop"), Computer("b", "Backup computer"))
        var adds = 0
        rule.setContent {
            BridgeTheme {
                DeviceList(rememberLazyListState(), BridgeState(), peers, emptySet(), null, false, {}, {},
                    emptyList(), {}, {}, onAdd = { adds++ }, onConnect = {}) {}
            }
        }
        val group = tr(R.string.named_detail, tr(R.string.devices), peers.size)
        fits(group, 2)
        fits(peers.last().name, 2)
        rule.onNodeWithText(group).performClick()
        rule.onNodeWithText(peers.last().name).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.add_device)).performClick()
        assertEquals(1, adds)
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h740dp-night-mdpi", fontScale = 1f)
    fun homeCardsKeepRouteTrustAndActionsReachableWhenTextGrows() {
        val remote = Computer("remote", "Studio-MacBook-Air.local",
            route = TailRoute("studio.example.ts.net"), expires = Long.MAX_VALUE)
        val local = Computer("local", "Office")
        val peers = listOf(remote, local, Computer("third", "Backup"))
        var scale by mutableFloatStateOf(1f)
        var selected: Computer? = null
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme {
                    DeviceList(rememberLazyListState(), BridgeState(Phase.ONLINE), peers, setOf(local.pin),
                        null, false, {}, { selected = it }, emptyList(), {}, {}, onAdd = {}, onNearby = {}, canDiscover = true) {}
                }
            }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language); scale = 1f }
            fun send(peer: Computer) = rule.onNodeWithContentDescription(tr(R.string.send_to_named, peer.name))
            val first = send(local).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val second = send(remote).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue(first.right < second.left && first.top == second.top)
            for (id in listOf(R.string.tailscale_name, R.string.temporary_short, R.string.connect_on_send)) {
                fits(tr(id))
                val status = rule.onNodeWithText(tr(id), useUnmergedTree = true).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
                assertTrue(status.left >= second.left && status.bottom < second.top)
            }
            rule.onNodeWithText(tr(R.string.show_all_devices)).assertDoesNotExist()
            rule.runOnIdle { scale = 1.8f }
            val row = send(remote).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue(send(local).fetchSemanticsNode().boundsInRoot.bottom < row.top)
            rule.onNodeWithText(tr(R.string.show_all_devices)).performScrollTo().performClick()
            val sheet = hasAnyAncestor(isDialog())
            rule.onNode(sheet and hasText(peers.last().name)).performScrollTo().assertIsDisplayed()
            rule.onNode(sheet and hasContentDescription(tr(R.string.close))).performClick()
            send(remote).performScrollTo().performClick()
            assertEquals(remote, selected)
            selected = null
            rule.onNodeWithContentDescription(tr(R.string.nearby_devices)).performScrollTo()
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h440dp-night-mdpi", fontScale = 2f)
    fun emptyFolderActionCanScrollAboveTheRaisedToolbarInAShortWindow() {
        val session = FolderSession(app)
        var page by mutableStateOf(BridgePage.Home)
        rule.setContent {
            BridgeTheme {
                BridgeViewport { toolbar ->
                    if (page == BridgePage.Folders) Column(Modifier.fillMaxSize()) {
                        FolderWorkspace(BridgeState(), emptyList(), session, {}, { page = BridgePage.Home })
                    }
                    BridgeToolbar(page, 0, {}, { page = it }, toolbar)
                }
            }
        }
        rule.onNode(hasText(BridgePage.Folders.label) and isSelectable()).performClick().assertIsSelected()
        val title = tr(R.string.shared)
        fits(title, matcher = hasText(title) and SemanticsMatcher.keyIsDefined(SemanticsProperties.Heading))
        fits(tr(R.string.my_shares))
        val go = rule.onNodeWithText(tr(R.string.go_to_devices))
        rule.onNode(hasScrollAction()).performTouchInput { swipeUp() }
        val action = go.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val send = rule.onNodeWithContentDescription(tr(R.string.send)).fetchSemanticsNode().boundsInRoot
        assertTrue("empty state action $action behind $send", action.bottom <= send.top)
        go.performClick()
        rule.onNode(hasText(BridgePage.Home.label) and hasClickAction()).assertIsSelected()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h500dp-mdpi", fontScale = 1.6f)
    fun retryActionFitsAndTracksConnectivity() {
        var enabled by mutableStateOf(false)
        var attempts = 0
        rule.setContent {
            BridgeTheme {
                PairIssueDialog(PairIssue(msg(R.string.reconnect_incomplete), msg(R.string.check_desktop),
                    PairRetry.PHOTO), enabled, {}, { attempts++ })
            }
        }
        val retry = rule.onNodeWithText(PairRetry.PHOTO.label)
        retry.performScrollTo().assertIsDisplayed().assertIsNotEnabled()
        rule.runOnIdle { enabled = true }
        retry.performScrollTo().assertIsDisplayed().assertIsEnabled()
        fits(PairRetry.PHOTO.label)
        retry.performClick()
        assertEquals(1, attempts)
    }

    @Test
    @Config(qualifiers = "en-rUS-w640dp-h320dp-land-night-mdpi", fontScale = 1.8f)
    fun modalSheetRespectsLandscapeCutoutAndSideNavigationBar() {
        rule.setContent {
            BridgeTheme {
                BridgeSheet(onDismiss = {}) {
                    Button({}, Modifier.fillMaxWidth()) { Text(tr(R.string.close)) }
                    Spacer(Modifier.fillMaxHeight())
                }
            }
        }
        rule.runOnIdle {
            ShadowDialog.getLatestDialog().window!!.decorView.dispatchApplyWindowInsets(WindowInsets.Builder()
                .setInsets(WindowInsets.Type.displayCutout(), Insets.of(32, 64, 0, 0))
                .setInsets(WindowInsets.Type.navigationBars(), Insets.of(0, 0, 48, 0))
                .setVisible(WindowInsets.Type.navigationBars(), true).build())
        }
        val box = rule.onNodeWithText(tr(R.string.close)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        assertTrue(box.left >= 32 && box.top >= 64 && box.right <= 640 - 48 && box.height >= 48)
    }
}
