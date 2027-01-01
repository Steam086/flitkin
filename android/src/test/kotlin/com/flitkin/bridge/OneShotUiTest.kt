package com.flitkin.bridge

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.view.WindowManager
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import kotlinx.coroutines.ExperimentalCoroutinesApi
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w360dp-h720dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class OneShotUiTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val hotspot = Hotspot("ap0", InetAddress.getByName("192.168.43.1") as Inet4Address, 24)
    private val state = BridgeState(Phase.LISTENING, ip4 = "192.168.43.1", hotspot = hotspot)

    @Test fun receiveScreenExposesScanNearbyAndManualFlows() {
        val clipboard = RuntimeEnvironment.getApplication().getSystemService(ClipboardManager::class.java)
        fun copy(text: String) = clipboard.setPrimaryClip(ClipData.newPlainText("shot", text))
        val peer = InetSocketAddress(InetAddress.getByName("192.168.43.9"), 45000)
        val hint = ShotHint("abcdef0123456789", peer, shotNow() + 120)
        var nearby by mutableStateOf<List<List<ShotHint>>>(emptyList())
        var scanError by mutableStateOf<Int?>(null)
        var scans = 0
        var sensitive = false
        val started = mutableListOf<ShotRequest>()

        rule.setContent {
            BridgeTheme {
                Column(Modifier.verticalScroll(rememberScrollState()).padding(16.dp)) {
                    ShotReceivePanel(
                        nearby = nearby,
                        accepts = { true },
                        scanning = false,
                        scanError = scanError,
                        onScan = { scans++ },
                        onSensitive = { sensitive = it },
                        start = { started += it }
                    )
                }
            }
        }

        val scanCard = rule.onNodeWithText(tr(R.string.shot_scan_qr)).assertIsDisplayed()
        val searching = rule.onNodeWithText(tr(R.string.shot_nearby)).assertIsDisplayed()
        assertTrue(scanCard.fetchSemanticsNode().boundsInRoot.bottom <= searching.fetchSemanticsNode().boundsInRoot.top)
        scanCard.performClick()
        assertEquals(1, scans)
        assertFalse(sensitive)

        rule.runOnIdle { scanError = R.string.allow_camera }
        rule.onNodeWithText(tr(R.string.allow_camera)).assertIsDisplayed()
        rule.runOnIdle {
            scanError = null
            nearby = listOf(listOf(hint))
        }

        rule.onNodeWithText(tr(R.string.shot_nearby_found)).assertIsDisplayed()
        rule.onNodeWithText("#ABCDEF").assertIsDisplayed().performClick()
        val pickup = rule.onNodeWithText(tr(R.string.shot_pickup)).assertIsDisplayed()
        pickup.performTextInput("123456")
        rule.runOnIdle { assertTrue(sensitive) }
        rule.onNodeWithText(tr(R.string.receive)).performScrollTo().performClick()
        rule.runOnIdle {
            assertEquals(1, started.size)
            assertEquals(listOf(peer), started.last().endpoints)
            assertEquals("123456", started.last().code)
        }

        rule.onNodeWithText(tr(R.string.shot_manual_entry)).performScrollTo().performClick()
        copy("not-a-valid-transfer")
        rule.onNodeWithText(tr(R.string.paste)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.shot_paste_invalid)).performScrollTo().assertIsDisplayed()

        val qr = OneShotQR(listOf(peer), "a".repeat(64), ByteArray(32) { 1 }, shotNow() + 120).format()
        copy(qr)
        rule.onNodeWithText(tr(R.string.paste)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.shot_pickup)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.receive)).performScrollTo().performClick()
        rule.runOnIdle {
            assertEquals(2, started.size)
            assertEquals(listOf(peer), started.last().qr?.endpoints)
        }

        copy("192.168.43.10:45001#654321")
        rule.onNodeWithText(tr(R.string.paste)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.receive)).performScrollTo().performClick()
        rule.runOnIdle {
            assertEquals(3, started.size)
            assertEquals("654321", started.last().code)
            assertEquals(InetSocketAddress(InetAddress.getByName("192.168.43.10"), 45001), started.last().endpoints.single())
        }
    }

    @Test fun switchingTabsAndExpandingManualEntryKeepTheSheetAndTabsInPlace() {
        rule.setContent { BridgeTheme { OneShotSheet(state, ShotEntry(), {}, {}) } }

        fun top(id: Int) = rule.onNodeWithText(tr(id)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot.top
        val title = top(R.string.shot_title)
        val tabs = top(R.string.send)
        fun assertStable() {
            assertEquals(title, top(R.string.shot_title), 1f)
            assertEquals(tabs, top(R.string.send), 1f)
        }

        rule.onNodeWithText(tr(R.string.receive)).performClick()
        assertStable()
        val manual = rule.onNodeWithText(tr(R.string.shot_manual_entry))
        manual.assertIsDisplayed().performClick()
        assertStable()
        rule.onNodeWithText(tr(R.string.paste)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.shot_address)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.shot_pickup)).assertIsDisplayed()
        val receive = rule.onNode(hasText(tr(R.string.receive)) and !isSelected())
        assertTrue(receive.assertIsDisplayed().fetchSemanticsNode().boundsInRoot.height >= 48f)
        manual.assertIsDisplayed().performClick()
        assertStable()
        rule.onNodeWithText(tr(R.string.shot_scan_qr)).assertIsDisplayed()
        manual.performClick()
        rule.onNodeWithText(tr(R.string.send)).assertIsDisplayed().performClick()
        assertStable()
        rule.onNodeWithText(tr(R.string.shot_intro)).assertIsDisplayed()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h320dp-mdpi")
    fun shortSheetWithLargeTextCanScrollToManualFieldsAndBackToSend() {
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, 1.6f)) {
                BridgeTheme { OneShotSheet(state, ShotEntry(), {}, {}) }
            }
        }
        rule.onNodeWithText(tr(R.string.receive)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.shot_manual_entry)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.paste)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.shot_address)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.shot_pickup)).performScrollTo().performTextInput("42")
        rule.onNode(hasText(tr(R.string.receive)) and !isSelected()).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.send)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.shot_intro)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.create_transfer)).performScrollTo().assertIsDisplayed()
    }

    @Test fun offlinePreparationKeepsFilesAndApprovalUntilTheHotspotIsReady() {
        val uri = android.net.Uri.parse("content://picker.test/report.pdf")
        registerPickerFiles(app, uri)
        val entry = ShotEntry()
        var network by mutableStateOf(BridgeState())
        rule.setContent { BridgeTheme { OneShotSheet(network, entry, { network = BridgeState(Phase.WAITING) }, {}) } }
        rule.onNodeWithText(tr(R.string.files)).assertIsEnabled()
        rule.onNodeWithText(tr(R.string.enable_bridge)).performClick()
        rule.runOnIdle { entry.draft.documents = listOf(SendSource.Document(uri)) }
        rule.waitUntil(5000) { rule.onAllNodesWithText("report.pdf").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(tr(R.string.shot_confirm)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.create_transfer)).performScrollTo().assertIsNotEnabled()
        rule.runOnIdle { network = state }
        rule.onNodeWithText("report.pdf").performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.shot_confirm)).performScrollTo().assertIsOff()
        rule.onNodeWithText(tr(R.string.create_transfer)).performScrollTo().assertIsEnabled()
    }

    @Test fun offlineReceiveKeepsManualInputButDoesNotBrowseOrConnectUntilOnline() {
        var network by mutableStateOf(BridgeState(Phase.WAITING))
        val entry = ShotEntry()
        rule.setContent { BridgeTheme { OneShotSheet(network, entry, {}, {}) } }
        rule.onNodeWithText(tr(R.string.receive)).assertIsEnabled().performClick()
        rule.onNodeWithText(tr(R.string.shot_nearby)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.shot_scan_qr)).assertIsEnabled()
        rule.onNodeWithText(tr(R.string.shot_manual_entry)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.shot_address)).performScrollTo().performTextInput("192.168.43.9:45000")
        rule.onNodeWithText(tr(R.string.shot_pickup)).performScrollTo().performTextInput("123456")
        val submit = rule.onNode(hasText(tr(R.string.receive)) and !isSelected())
        submit.performScrollTo().assertIsNotEnabled()
        rule.runOnIdle { network = state }
        rule.onNodeWithText(tr(R.string.shot_nearby)).assertExists()
        rule.onNodeWithText("192.168.43.9:45000").assertExists()
        rule.onNodeWithText("123456").assertExists()
        submit.performScrollTo().assertIsEnabled()
    }

    @Test fun offlineScanStaysProtectedAndRequiresATapEvenAfterJoiningTheHotspot() {
        val peer = InetSocketAddress(InetAddress.getByName("192.168.43.9"), 45000)
        val entry = ShotEntry(OneShotQR(listOf(peer), "a".repeat(64), ByteArray(32) { 1 }, shotNow() + 120).format())
        var network by mutableStateOf(BridgeState(Phase.WAITING))
        rule.setContent { BridgeTheme { OneShotSheet(network, entry, {}, {}) } }
        val receive = rule.onNodeWithText(tr(R.string.receive))
        receive.assertIsDisplayed().assertIsNotEnabled()
        rule.runOnIdle { network = state }
        rule.onNodeWithText(tr(R.string.shot_scanned)).assertIsDisplayed()
        receive.assertIsEnabled()
        assertTrue(ShadowDialog.getLatestDialog().window!!.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0)
        rule.onNodeWithText(tr(R.string.cancel)).performClick()
        rule.onNodeWithText(tr(R.string.shot_scan_qr)).assertIsDisplayed()
        assertEquals(0, ShadowDialog.getLatestDialog().window!!.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE)
    }

    @Test fun sendTabKeepsTheFileAndNamesTheSendersApprovalAndCreationStep() {
        val uri = android.net.Uri.parse("content://picker.test/report.pdf")
        registerPickerFiles(app, uri)
        val entry = ShotEntry()
        entry.draft.documents = listOf(SendSource.Document(uri))
        rule.setContent { BridgeTheme { OneShotSheet(state, entry, {}, {}) } }
        rule.waitUntil(5000) { rule.onAllNodesWithText("report.pdf").fetchSemanticsNodes().isNotEmpty() }
        assertEquals("对方取件前需我确认", tr(R.string.shot_confirm))
        assertEquals("创建临时传输", tr(R.string.create_transfer))
        rule.onNodeWithText(tr(R.string.shot_confirm)).performScrollTo().assertIsOn().performClick()
        rule.onNodeWithText(tr(R.string.create_transfer)).performScrollTo().assertIsDisplayed().assertIsEnabled()
        rule.onNodeWithText(tr(R.string.receive)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.send)).assertIsDisplayed().performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithText("report.pdf").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(tr(R.string.shot_confirm)).performScrollTo().assertIsOff()
        assertEquals(listOf(uri), entry.draft.documents.map { it.uri })
    }

    @Test fun oneShotSheetScopesSecureFlagToActiveSecrets() {
        fun isSecure(): Boolean =
            ShadowDialog.getLatestDialog().window!!.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0

        rule.setContent { BridgeTheme { OneShotSheet(state, ShotEntry(), {}, {}) } }
        rule.onNodeWithText(tr(R.string.shot_title)).assertIsDisplayed()
        assertFalse("Idle send tab should not block screenshots", isSecure())

        rule.onNodeWithText(tr(R.string.receive)).performClick()
        rule.onNodeWithText(tr(R.string.shot_scan_qr)).assertIsDisplayed()
        assertFalse("Idle receive tab should not block screenshots", isSecure())

        rule.onNodeWithText(tr(R.string.shot_manual_entry)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.shot_pickup)).performScrollTo().performTextInput("42")
        rule.runOnIdle { assertTrue("Entering a pickup code should enable FLAG_SECURE", isSecure()) }

        rule.onNodeWithText(tr(R.string.send)).performClick()
        rule.runOnIdle { assertFalse("Switching back to idle send tab should clear FLAG_SECURE", isSecure()) }
    }

    @Test fun addDeviceAndOneShotReceiveKeepActionsReachableAcrossLocalesAndLargeText() {
        var scale by mutableFloatStateOf(1f)
        var showOneShot by mutableStateOf(false)
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme {
                    Column(Modifier.width(320.dp).verticalScroll(rememberScrollState()).padding(16.dp)) {
                        if (!showOneShot) {
                            PairingActions(true, {}, {}, {}, {}, {})
                        } else {
                            ShotReceivePanel(emptyList(), { true }, false, null, {}, {}) {}
                        }
                    }
                }
            }
        }
        fun fits(label: String, maxLines: Int = 2) {
            val node = rule.onNodeWithText(label, useUnmergedTree = true).performScrollTo().assertIsDisplayed()
            val layouts = mutableListOf<TextLayoutResult>()
            node.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
            val text = layouts.single()
            assertTrue(label, text.lineCount in 1..maxLines)
            assertFalse(label, text.isLineEllipsized(text.lineCount - 1))
        }

        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            for (fontScale in listOf(1f, 1.6f)) {
                rule.runOnIdle { showOneShot = false; scale = fontScale }
                val labels = listOf(R.string.scan, R.string.my_qr, R.string.nearby_devices, R.string.enter_code, R.string.scan_photo)
                for (id in labels) fits(tr(id))
                val scan = rule.onNodeWithText(tr(R.string.scan)).fetchSemanticsNode().boundsInRoot
                val nearby = rule.onNodeWithText(tr(R.string.nearby_devices)).fetchSemanticsNode().boundsInRoot
                val enter = rule.onNodeWithText(tr(R.string.enter_code)).fetchSemanticsNode().boundsInRoot
                val photo = rule.onNodeWithText(tr(R.string.scan_photo)).fetchSemanticsNode().boundsInRoot
                assertTrue(scan.bottom <= nearby.top)
                assertTrue(nearby.bottom <= enter.top)
                assertTrue(enter.bottom <= photo.top)
                assertTrue(nearby.height >= 48f && enter.height >= 48f && photo.height >= 48f)

                rule.runOnIdle { showOneShot = true }
                for (id in listOf(R.string.shot_scan_qr, R.string.shot_nearby, R.string.shot_manual_entry)) fits(tr(id))
                val shotScan = rule.onNodeWithText(tr(R.string.shot_scan_qr)).fetchSemanticsNode().boundsInRoot
                val shotNearby = rule.onNodeWithText(tr(R.string.shot_nearby)).fetchSemanticsNode().boundsInRoot
                val shotManual = rule.onNodeWithText(tr(R.string.shot_manual_entry)).fetchSemanticsNode().boundsInRoot
                assertTrue(shotScan.height >= 48f && shotManual.height >= 48f)
                assertTrue(shotScan.bottom <= shotNearby.top && shotNearby.bottom <= shotManual.top)
            }
        }
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test fun shotStatusDisplaysCodePromptProgressAndActions() {
        val endpoint = InetSocketAddress(InetAddress.getByName("192.168.43.9"), 45000)
        val qr = OneShotQR(listOf(endpoint), "b".repeat(64), ByteArray(32) { 2 }, shotNow() + 120)
        val prompt = ShotStage.Prompt(
            peer = "Pixel",
            offer = OneShotManifest("Pixel", listOf(FileMetadata("report.pdf", 2048))),
            expires = shotNow() + 60
        )
        var stage by mutableStateOf<ShotStage>(ShotStage.Ready(qr, "abcdef0123456789", "123456"))
        var closed = 0
        var retried = 0

        rule.setContent {
            BridgeTheme {
                Column(Modifier.verticalScroll(rememberScrollState()).padding(16.dp)) {
                    ShotStatus(stage, close = { closed++ }, again = { retried++ })
                }
            }
        }

        rule.onNodeWithText("123 456").assertIsDisplayed()
        rule.onNodeWithText("192.168.43.9:45000").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.cancel)).performScrollTo().performClick()
        assertEquals(1, closed)

        rule.runOnIdle { stage = prompt }
        rule.onNodeWithText("report.pdf").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.receive)).performScrollTo().performClick()
        assertEquals(true, prompt.answer.getCompleted())

        rule.runOnIdle { stage = ShotStage.Progress("report.pdf", 1, 1, 1024, 2048) }
        rule.onNodeWithText("report.pdf").assertIsDisplayed()

        rule.runOnIdle { stage = ShotStage.Message(R.string.shot_wrong_code, finished = true) }
        rule.onNodeWithText(tr(R.string.retry)).assertIsDisplayed().performClick()
        assertEquals(1, retried)

        rule.runOnIdle { stage = ShotStage.Message(R.string.shot_done, finished = true) }
        rule.onNodeWithText(tr(R.string.retry)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.done)).assertIsDisplayed().performClick()
        assertEquals(2, closed)
    }
}
