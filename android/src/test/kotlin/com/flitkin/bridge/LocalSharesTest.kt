package com.flitkin.bridge

import android.app.Activity
import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.core.app.ActivityOptionsCompat
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowContentResolver

internal class TestSharePicker(app: Context) : ActivityResultRegistryOwner {
    private val authority = "com.android.externalstorage.documents"
    private val documentId = "primary:Documents/Sketches"
    val tree: Uri = DocumentsContract.buildTreeDocumentUri(authority, documentId)
    private val provider = object : ContentProvider() {
        override fun onCreate() = true
        override fun getType(uri: Uri) = Document.MIME_TYPE_DIR
        override fun insert(uri: Uri, values: ContentValues?): Uri = error("Unexpected write")
        override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?): Int = error("Unexpected write")
        override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int = error("Unexpected delete")
        override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                           args: Array<out String>?, order: String?) = MatrixCursor(checkNotNull(projection)).apply {
            check(DocumentsContract.getDocumentId(uri) == documentId)
            addRow(arrayOf<Any?>(documentId, "Sketches", Document.MIME_TYPE_DIR, null, 42L, Document.FLAG_DIR_SUPPORTS_CREATE))
        }
    }
    init {
        provider.attachInfo(app, ProviderInfo().also { it.authority = authority })
        ShadowContentResolver.registerProviderInternal(authority, provider)
    }
    private var request = 0
    override val activityResultRegistry = object : ActivityResultRegistry() {
        override fun <I, O> onLaunch(requestCode: Int, contract: ActivityResultContract<I, O>, input: I,
                                    options: ActivityOptionsCompat?) {
            check(contract.createIntent(app, input).action == Intent.ACTION_OPEN_DOCUMENT_TREE)
            request = requestCode
        }
    }
    fun choose() = check(activityResultRegistry.dispatchResult(request, Activity.RESULT_OK, Intent().setData(tree)))
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w375dp-h834dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class LocalSharesTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val session = FolderSession(app)
    private val peer = Computer("0123456789abcdef".repeat(4), "Studio-MacBook-Air.local")
    private val state = BridgeState(Phase.LISTENING)

    private fun show(peers: List<PeerStatus>, picker: TestSharePicker = TestSharePicker(app), home: () -> Unit = {}) {
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides picker) {
                BridgeTheme {
                    Column(Modifier.fillMaxSize()) {
                        FolderWorkspace(state, peers, session, {}, home) { error("Local management must not contact peers") }
                    }
                }
            }
        }
    }

    private fun waitFor(label: String) {
        rule.waitUntil(5000) { rule.onAllNodesWithText(label).fetchSemanticsNodes().isNotEmpty() }
    }

    @Test fun localViewIsDistinctAndHasAWayForwardWithoutTrustedDevices() {
        var visits = 0
        show(emptyList()) { visits++ }
        rule.onNodeWithText(tr(R.string.no_trusted_devices)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.my_shares)).performClick()
        rule.onNodeWithText(tr(R.string.no_trusted_devices)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.no_local_shares)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.share_a_folder)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.go_to_devices)).assertIsEnabled().performClick()
        assertEquals(1, visits)
        assertSame(session.localScroll, session.activeScroll)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithText(tr(R.string.no_trusted_devices)).assertIsDisplayed()
        assertSame(session.scroll, session.activeScroll)
    }

    @Test fun existingShareDurationCanChangeWithoutReplacingTheGrant() {
        val picker = TestSharePicker(app)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            FolderShares.add(app, peer, picker.tree, "Design", false, 10)
            val original = FolderShares.grants(app, peer.pin).single()
            var saved = false
            rule.setContent {
                BridgeTheme {
                    FolderSharing(peer, true, FolderAction(peer.pin, FolderTool.Manage, original), { saved = true }, {})
                }
            }
            rule.onNodeWithText(tr(R.string.save_changes)).assertIsNotEnabled()
            rule.onNodeWithText(tr(R.string.share_duration)).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.permanent)).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.save_changes)).performScrollTo().performClick()
            rule.waitUntil(5000) { saved }
            assertEquals(original.copy(until = 0), FolderShares.grants(app, peer.pin).single())
        } finally { Computers.remove(app, peer.pin) }
    }

    @Test fun duplicateFolderExplainsHowToResolveTheConflict() {
        val picker = TestSharePicker(app)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            FolderShares.add(app, peer, picker.tree, "Design", false, 10)
            rule.setContent {
                CompositionLocalProvider(LocalActivityResultRegistryOwner provides picker) {
                    BridgeTheme { FolderSharing(peer, true, FolderAction(peer.pin, FolderTool.Add), {}, {}) }
                }
            }
            rule.runOnIdle { picker.choose() }
            waitFor(tr(R.string.confirm_share))
            rule.onNodeWithText(tr(R.string.confirm_share)).performScrollTo().performClick()
            waitFor(tr(R.string.share_duplicate_folder))
            rule.onNodeWithText(tr(R.string.share_duplicate_folder)).performScrollTo().assertIsDisplayed()
        } finally { Computers.remove(app, peer.pin) }
    }

    @Test fun offlineGrantUsesExplicitTargetAndPersistsOnlyOnConfirmation() {
        val picker = TestSharePicker(app)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            show(state.pairedStatuses(listOf(peer), emptySet()), picker)
            rule.onNodeWithText(tr(R.string.my_shares)).performClick()
            waitFor(tr(R.string.share_a_folder))
            rule.onNodeWithText(tr(R.string.share_a_folder)).assertIsDisplayed().performClick()
            rule.onNodeWithText(peer.name).assertIsEnabled().performClick()
            rule.runOnIdle { picker.choose() }
            waitFor(tr(R.string.confirm_share))
            rule.onNodeWithText("Internal storage / Documents / Sketches").assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.read_only)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.hour_one)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.allow_tail_access)).assertIsOff().assertIsNotEnabled()
            rule.onNodeWithText(peer.pin).assertDoesNotExist()
            rule.onNodeWithText(peer.name).performClick()
            rule.onNodeWithText(peer.pin).assertIsDisplayed()
            rule.onNodeWithText(peer.name).performClick()
            rule.onNodeWithText(tr(R.string.access_permissions)).performClick()
            rule.onNodeWithText(tr(R.string.drop_only)).performScrollTo().assertIsDisplayed().performClick()
            rule.onNodeWithText(tr(R.string.share_duration)).performClick()
            rule.onNodeWithText(tr(R.string.hours_day)).performScrollTo().assertIsDisplayed().performClick()
            rule.onNodeWithText("Sketches").performTextReplacement("Drafts")
            assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
            val start = System.currentTimeMillis()
            rule.onNodeWithText(tr(R.string.confirm_share)).performScrollTo().performClick()
            waitFor(tr(R.string.access_history))
            val grant = FolderShares.grants(app, peer.pin).single()
            assertEquals("Drafts", grant.name)
            assertEquals(picker.tree, grant.tree)
            assertEquals(FolderAccess.DROP, grant.access)
            assertFalse(grant.tail)
            assertTrue(grant.until in start + 86_400_000L..System.currentTimeMillis() + 86_400_000L)
            rule.onNodeWithText(tr(R.string.no_local_shares)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.access_history)).performClick()
            waitFor(tr(R.string.no_access_history))
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.onNodeWithText("Drafts").assertIsDisplayed()
            val deviceLeft = rule.onNodeWithText(peer.name, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.left
            val folderLeft = rule.onNodeWithText("Drafts", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.left
            assertTrue("local share $folderLeft should indent past device $deviceLeft", folderLeft > deviceLeft)
            rule.onNodeWithText("Drafts").performClick()
            rule.onNodeWithText(tr(R.string.revoke_share)).performScrollTo().performClick()
            waitFor(tr(R.string.no_local_shares))
            assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
        } finally { Computers.remove(app, peer.pin) }
    }

    private fun fits(label: String, lines: Int = 1) {
        val layouts = mutableListOf<TextLayoutResult>()
        val node = rule.onNodeWithText(label, useUnmergedTree = true)
        node.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        val text = layouts.single()
        assertTrue(label, text.lineCount in 1..lines)
        assertFalse(label, text.isLineEllipsized(text.lineCount - 1))
        val slot = node.fetchSemanticsNode().size
        if (text.lineCount == 1) assertTrue(label, text.multiParagraph.intrinsics.maxIntrinsicWidth <= slot.width + 1f)
        for (i in 0 until text.lineCount) {
            assertTrue(label, text.getLineRight(i) - text.getLineLeft(i) <= slot.width + 1f)
        }
        assertTrue(label, text.getLineBottom(text.lineCount - 1) <= slot.height + 1f)
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h600dp-mdpi", fontScale = 1.6f)
    fun largeTextCanReachEveryPermissionAndDurationInBothLanguages() {
        val picker = TestSharePicker(app)
        session.showingLocal = true
        show(state.pairedStatuses(listOf(peer), emptySet()), picker)
        waitFor(tr(R.string.share_a_folder))
        val share = rule.onNodeWithText(tr(R.string.share_a_folder)).performScrollTo()
        assertTrue(share.fetchSemanticsNode().boundsInRoot.height >= 48f)
        fits(tr(R.string.share_a_folder), 2)
        share.performClick()
        rule.onNodeWithText(peer.name).performScrollTo().performClick()
        rule.runOnIdle { picker.choose() }
        waitFor(tr(R.string.confirm_share))
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            rule.onNodeWithText(tr(R.string.access_permissions)).performScrollTo().performClick()
            for (id in listOf(R.string.read_only, R.string.allow_add, R.string.drop_only)) {
                rule.onNodeWithText(tr(id)).performScrollTo().assertIsDisplayed()
            }
            rule.onNodeWithText(tr(R.string.allow_add)).performScrollTo().performClick()
            fits(tr(R.string.allow_add), 2)
            rule.onNodeWithText(tr(R.string.share_duration)).performScrollTo().performClick()
            for (id in listOf(R.string.permanent, R.string.minutes_ten, R.string.hour_one, R.string.hours_day)) {
                rule.onNodeWithText(tr(id)).performScrollTo().assertIsDisplayed()
            }
            rule.onNodeWithText(tr(R.string.hours_day)).performScrollTo().performClick()
            fits(tr(R.string.hours_day))
            rule.onNodeWithText(tr(R.string.confirm_share)).performScrollTo().assertIsDisplayed()
            fits(tr(R.string.confirm_share), 2)
        }
        assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
    }

    @Test
    @Config(qualifiers = "zh-rCN-w375dp-h834dp-night-mdpi", fontScale = 1f)
    fun pausedSharesKeepActionsTogetherAndWrapBeforeTheNetworkDetails() {
        val grant = FolderGrant("a", Uri.EMPTY, "Sketches", false, 0, frozen = true)
        val info = LocalFolders(listOf(grant), FolderMode.PAUSED, 0)
        val device = PeerStatus(peer, true, true, HistoryValue.LAN.stored)
        rule.setContent {
            BridgeTheme {
                LocalShares(session.localScroll, listOf(device to info), true, true, false, {}, {}, {}, {}) {}
            }
        }
        for (language in listOf(AppLanguage.CHINESE, AppLanguage.ENGLISH)) {
            rule.runOnIdle { AppText.select(app, language) }
            val mode = rule.onNodeWithText(tr(R.string.sharing_paused)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val log = rule.onNodeWithText(tr(R.string.access_history)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertEquals(mode.center.y, log.center.y, 1f)
            assertTrue(mode.right <= log.left)
            val scope = tr(R.string.title_and_subtitle, tr(R.string.lan_only), tr(R.string.no_expiration))
            fits(tr(R.string.detail_lines, tr(R.string.both_paused), scope), 2)
        }
    }

    @Test
    @Config(qualifiers = "zh-rCN-w320dp-h600dp-night-mdpi", fontScale = 1.6f)
    fun pausedModeExplainsUnavailableTemporaryAccessAndOnlyConfirmsChanges() {
        val picker = TestSharePicker(app)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            FolderShares.add(app, peer, picker.tree, "Sketches", false, 0)
            FolderShares.update(app, peer, FolderShares.grants(app, peer.pin).single(), frozen = true)
            FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
            rule.setContent { BridgeTheme { FolderSharing(peer, true, FolderAction(peer.pin, FolderTool.Mode), {}, {}) } }
            waitFor(tr(R.string.open_ten))
            for (language in listOf(AppLanguage.CHINESE, AppLanguage.ENGLISH)) {
                rule.runOnIdle { AppText.select(app, language) }
                val pause = rule.onNodeWithText(tr(R.string.pause_sharing))
                pause.performScrollTo().assertIsDisplayed().assertIsSelected()
                rule.onNodeWithText(tr(R.string.open_ten)).performScrollTo().assertIsDisplayed().assertIsNotEnabled()
                    .assert(hasText(tr(R.string.resume_folder_first)))
                fits(tr(R.string.resume_folder_first), 4)
                val confirm = rule.onNodeWithText(tr(R.string.confirm))
                confirm.performScrollTo().assertIsDisplayed().assertIsNotEnabled()
                rule.onNodeWithText(tr(R.string.foreground_access)).performScrollTo().performClick().assertIsSelected()
                confirm.performScrollTo().assertIsDisplayed().assertIsEnabled()
                pause.performScrollTo().performClick()
            }
        } finally { Computers.remove(app, peer.pin) }
    }

    @Test fun temporaryAccessCanBeRenewedButNotAfterReceivingStops() {
        val picker = TestSharePicker(app)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        FolderShares.service(true)
        try {
            FolderShares.add(app, peer, picker.tree, "Sketches", false, 0)
            FolderShares.setMode(app, peer.pin, FolderMode.PAUSED, tenMinutes = true)
            rule.setContent {
                val state by Bridge.state.collectAsState()
                BridgeTheme { FolderSharing(peer, state.enabled, FolderAction(peer.pin, FolderTool.Mode), {}, {}) }
            }
            waitFor(tr(R.string.reopen_ten))
            val temporary = rule.onNodeWithText(tr(R.string.open_ten))
            temporary.assertIsSelected().assertIsEnabled().assert(hasText(tr(R.string.temporary_description)))
            val renew = rule.onNodeWithText(tr(R.string.reopen_ten))
            renew.assertIsDisplayed().assertIsEnabled()
            rule.runOnIdle { FolderShares.service(false); Bridge.stopped() }
            temporary.assertIsNotEnabled().assert(hasText(tr(R.string.enable_home)))
            renew.assertIsNotEnabled()
        } finally {
            FolderShares.service(false)
            Bridge.stopped()
            Computers.remove(app, peer.pin)
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h600dp-mdpi", fontScale = 1.6f)
    fun localPermissionsWrapWithoutSqueezingTheFolderOrHidingActions() {
        val grant = FolderGrant("a", Uri.EMPTY, "Weekend photos", true, 0L, FolderAccess.ADD)
        val info = LocalFolders(listOf(grant), FolderMode.FOREGROUND, 0)
        val device = state.pairedStatuses(listOf(peer), emptySet()).single()
        var action by mutableStateOf<FolderAction?>(null)
        rule.setContent {
            BridgeTheme {
                LocalShares(session.localScroll, listOf(device to info), true, true, false, {}, {}, {}, {}) { action = it }
            }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            fits(grant.name, 2)
            fits(grant.access.label, 2)
            rule.onNodeWithText(grant.name).performClick()
            assertEquals(FolderAction(peer.pin, FolderTool.Manage, grant), action)
            rule.onNodeWithText(tr(R.string.foreground_only)).performScrollTo().performClick()
            assertEquals(FolderAction(peer.pin, FolderTool.Mode), action)
            rule.onNodeWithText(tr(R.string.access_history)).performScrollTo().performClick()
            assertEquals(FolderAction(peer.pin, FolderTool.Log), action)
        }
    }
}
