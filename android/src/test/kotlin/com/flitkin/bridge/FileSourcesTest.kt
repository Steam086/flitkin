package com.flitkin.bridge

import android.app.Application
import android.content.ContentResolver
import android.content.Intent
import android.graphics.SurfaceTexture
import android.net.Uri
import android.os.CancellationSignal
import android.provider.DocumentsContract
import android.util.Size
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View.MeasureSpec
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.style.TextOverflow
import androidx.core.view.allViews
import androidx.core.view.drawToBitmap
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleRegistry
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowContentResolver
import org.robolectric.shadows.ShadowDialog
import org.robolectric.shadows.ShadowMediaPlayer

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FileSourcesTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val session = FolderSession(app)
    private val picker = TestSharePicker(app)
    private val docs = LocalDocuments(app)
    private val peer = Computer("studio", "Studio laptop")
    private lateinit var lifecycle: LifecycleRegistry
    private var sent: SendSource.Document? = null
    private val requests = mutableListOf<Computer>()

    @After fun clearHistory() = runBlocking {
        val history = TransferHistory.get(app)
        val rows = history.files().first().orEmpty().filter { it.devicePin == "sources-test" }
        if (rows.isNotEmpty()) history.remove(rows)
    }

    private fun show(state: BridgeState = BridgeState(), peers: List<Computer> = emptyList(),
                     devices: () -> List<PeerStatus> = { state.pairedStatuses(peers, emptySet()) },
                     onRead: suspend (Computer) -> Unit = {}) {
        session.select("")
        if (state.enabled) session.devicesExpanded = false
        rule.setContent {
            lifecycle = LocalLifecycleOwner.current.lifecycle as LifecycleRegistry
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides picker,
                LocalReceiptChecks provides remember { ReceiptChecks() }) {
                BridgeTheme {
                    Column(Modifier.fillMaxSize()) {
                        FolderWorkspace(state, devices(), session,
                            { error("Receiver must not start") }, {}, send = { sent = it }) {
                            requests.add(it)
                            onRead(it)
                            FolderPage("LAN")
                        }
                    }
                }
            }
        }
    }

    private fun waitFor(text: String) = rule.waitUntil(5000) {
        rule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty()
    }

    @Test fun returningToFilesKeepsOtherDevicesAtTheSamePositionOnTheFirstLayout() {
        PrivateFolders.add(app, docs.root)
        val visible = mutableStateOf(true)
        val positions = mutableListOf<Int>()
        fun deviceTop() = session.scroll.layoutInfo.visibleItemsInfo.first { it.key == "devices" }.offset
        rule.setContent {
            BridgeTheme {
                if (visible.value) Column(Modifier.fillMaxSize().onGloballyPositioned { positions.add(deviceTop()) }) {
                    FolderWorkspace(BridgeState(), emptyList(), session, {}, {})
                }
            }
        }
        waitFor("Sketches")
        val expected = rule.runOnIdle { deviceTop() }
        rule.runOnIdle { visible.value = false }
        rule.onNodeWithText("Sketches").assertDoesNotExist()
        rule.runOnIdle { positions.clear(); visible.value = true }
        waitFor("Sketches")
        rule.runOnIdle {
            assertEquals(expected, positions.first())
            assertEquals(expected, deviceTop())
        }
    }

    @Test fun searchCanShowAndCollapseTheRestOfTheGroup() {
        PrivateFolders.add(app, docs.root)
        docs.extraFiles = List(7) { "Sketch $it.txt" }
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("Sketch")
        val more = qty(R.plurals.show_more_matches, 2)
        waitFor(more)
        rule.onNodeWithText("Sketch 6.txt").assertDoesNotExist()
        rule.onNodeWithText(more).performClick()
        val list = rule.onNode(hasScrollToIndexAction())
        list.performScrollToNode(hasText("Sketch 6.txt"))
        rule.onNodeWithText("Sketch 6.txt").assertIsDisplayed()
        list.performScrollToIndex(0)
        rule.onNodeWithContentDescription(tr(R.string.collapse)).performClick()
        rule.onNodeWithText("Sketch 6.txt").assertDoesNotExist()
        rule.onNodeWithText(more).assertIsDisplayed()
    }

    @Test fun localFoldersFoldAcrossSearchAndLongPressShowsPathWithoutOpening() {
        PrivateFolders.add(app, docs.root)
        show()
        waitFor("Sketches")
        val folder = rule.onNodeWithText("Sketches")
        folder.performTouchInput { longClick() }
        rule.onNode(hasText(Destination.storageLabel(docs.root)) and hasAnyAncestor(isDialog())).assertIsDisplayed()
        assertEquals(0, docs.scans)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        val group = rule.onNodeWithText(tr(R.string.local_folders))
        group.performClick()
        folder.assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.add_local_folder)).assertIsEnabled()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        folder.assertDoesNotExist()
        group.performClick()
        waitFor("Sketches")
    }

    @Test fun longPressOnLocalChildShowsItsParentWithoutEnteringIt() {
        PrivateFolders.add(app, docs.root)
        show()
        waitFor("Sketches")
        rule.onNodeWithText("Sketches").performClick()
        waitFor("Notes")
        val scans = docs.scans
        rule.onNodeWithText("Notes").performTouchInput { longClick() }
        rule.onNodeWithText(tr(R.string.folder_details)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.location_value, Destination.storageLabel(docs.root))).assertIsDisplayed()
        assertEquals(scans, docs.scans)
        rule.onNodeWithText(tr(R.string.open_folder)).performClick()
        waitFor(docs.name)
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun searchKeepsSourceAndSendActionReachableAboveTheToolbar() {
        PrivateFolders.add(app, docs.root)
        docs.extraFiles = List(8) { "Field notes from the afternoon walk $it.txt" }
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("txt")
        waitFor(docs.name)
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val title = rule.onNodeWithText("Sketches", useUnmergedTree = true)
            title.performScrollTo().assertIsDisplayed()
            val results = mutableListOf<TextLayoutResult>()
            title.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(results) }
            assertFalse(results.single().hasVisualOverflow)
            val action = rule.onNodeWithContentDescription(tr(R.string.send_local_file, docs.name))
            val bounds = action.performScrollTo().assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue("$language $bounds", bounds.width >= 48 && bounds.right <= 320 && bounds.bottom <= 640 - 104)
            rule.onNodeWithText(docs.name).performTouchInput { longClick() }
            rule.onNodeWithText(tr(R.string.location_value, Destination.storageLabel(docs.root) + "/Notes"))
                .performScrollTo().assertIsDisplayed()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        }
    }

    @Test fun globalSearchShowsOneEmptyStateAndSkipsEmptySources() {
        PrivateFolders.add(app, docs.root)
        PrivateFolders.add(app, docs.other)
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        val field = rule.onNode(hasSetTextAction())
        field.performTextReplacement("absent")
        waitFor(tr(R.string.no_history_matches))
        rule.onNodeWithText(qty(R.plurals.found_items, 0)).assertDoesNotExist()
        field.performTextReplacement("caf")
        rule.waitUntil(5000) { rule.onAllNodesWithText(docs.name).fetchSemanticsNodes().size == 2 }
        rule.onNodeWithText(tr(R.string.no_history_matches)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.transfer_history)).assertDoesNotExist()
        rule.onAllNodesWithText(docs.name).assertCountEquals(2)
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun longLocalPathStaysOnOneLineAndIsReadableInTheMenu() {
        val tree = docs.tree("primary:Documents/Photography/Field trips/2026/Sketches")
        PrivateFolders.add(app, tree)
        show()
        waitFor("Sketches")
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val path = Destination.storageLabel(tree)
            fun layout(matcher: SemanticsMatcher): TextLayoutResult {
                val results = mutableListOf<TextLayoutResult>()
                rule.onNode(matcher, useUnmergedTree = true).performSemanticsAction(
                    SemanticsActions.GetTextLayoutResult) { it(results) }
                return results.single()
            }
            val parent = tr(R.string.internal_storage) + " / Documents / Photography / Field trips / 2026"
            val label = layout(hasText(parent))
            assertEquals(1, label.lineCount)
            assertTrue(label.isLineEllipsized(0))
            assertEquals(TextOverflow.StartEllipsis, label.layoutInput.overflow)
            val menu = rule.onNodeWithContentDescription(tr(R.string.more_actions, "Sketches"))
            val target = menu.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue("$language $target", target.width >= 48 && target.height >= 48 && target.right <= 320)
            menu.performClick()
            val full = layout(hasText(path) and hasAnyAncestor(isDialog()))
            assertTrue(full.lineCount > 1 && !full.hasVisualOverflow)
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        }
        assertEquals(listOf(tree), PrivateFolders.trees(app))
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun localPathStartsAtTheCurrentFolderAndScrollsBackToStorage() {
        val tree = docs.tree("primary:Documents/Photography/Field trips/2026/Sketches")
        PrivateFolders.add(app, tree)
        show()
        waitFor("Sketches")
        rule.onNodeWithText("Sketches").performClick()
        waitFor("Notes")
        val path = rule.onNode(SemanticsMatcher.keyIsDefined(SemanticsProperties.HorizontalScrollAxisRange))
        val buttons = listOf(R.string.parent_folder, R.string.search_files, R.string.refresh, R.string.view_sort)
        fun controls() = buttons.map {
            rule.onNodeWithContentDescription(tr(it)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        }
        val initial = controls()
        fun checkPath(name: String) {
            val bar = path.fetchSemanticsNode()
            val range = bar.config[SemanticsProperties.HorizontalScrollAxisRange]
            assertTrue(range.reverseScrolling && range.value() == 0f && range.maxValue() > 0f)
            val current = rule.onNodeWithText(name, useUnmergedTree = true).fetchSemanticsNode()
            assertEquals(current.size.width.toFloat(), current.boundsInRoot.width, 1f)
            assertTrue(bar.boundsInRoot.bottom <= initial.first().top)
            assertEquals(initial, controls())
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val up = rule.onNodeWithContentDescription(tr(R.string.parent_folder))
            val badge = mutableListOf<TextLayoutResult>()
            rule.onNodeWithText(tr(R.string.local_folder_badge), useUnmergedTree = true)
                .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(badge) }
            assertEquals(tr(R.string.local_folder_badge).length, badge.single().getLineEnd(0, visibleEnd = true))
            up.assertIsNotEnabled()
            checkPath("Sketches")
            val parent = tr(R.string.internal_storage) + " / Documents / Photography / Field trips / 2026"
            rule.onNodeWithText(parent).performScrollTo().assertIsDisplayed().assertHasNoClickAction()
            rule.onNodeWithText("Notes").performClick()
            waitFor(docs.name)
            checkPath("Notes")
            rule.onNodeWithText("Sketches").performScrollTo().assertHasClickAction()
            up.assertIsEnabled().performClick()
            rule.waitUntil(5000) { rule.onAllNodes(hasText("Notes") and hasClickAction()).fetchSemanticsNodes().isNotEmpty() }
            checkPath("Sketches")
        }
    }

    @Test fun noPeersOrReceiverNeededToPickBrowseSendOrForget() {
        show()
        rule.onNodeWithText(tr(R.string.local_folders)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.add_local_folder)).performClick()
        rule.runOnIdle { picker.choose() }
        waitFor("Sketches")
        rule.onNodeWithText("Sketches").performClick()
        waitFor("Notes")
        rule.onNodeWithText("Notes").performClick()
        waitFor(docs.name)
        rule.onNodeWithContentDescription(tr(R.string.send_local_file, docs.name)).performClick()
        rule.waitUntil(5000) { rule.runOnIdle { sent != null } }
        val uri = checkNotNull(sent).uri
        assertEquals("primary:Documents/Sketches/Notes/${docs.name}", DocumentsContract.getDocumentId(uri))
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.remove_named, "Sketches")).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, "Sketches")).performClick()
        rule.onNodeWithText(tr(R.string.remove_from_list)).performClick()
        assertEquals(listOf(docs.root), PrivateFolders.trees(app))
        rule.onNodeWithText(tr(R.string.remove_local_details)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.remove)).performClick()
        rule.waitUntil(5000) { PrivateFolders.trees(app).isEmpty() }
        assertTrue(requests.isEmpty())
        assertTrue(Computers.all.value.isEmpty())
        assertTrue(app.contentResolver.persistedUriPermissions.isEmpty())
    }

    private fun browseNotes(tree: Uri = docs.root) {
        PrivateFolders.add(app, tree)
        show()
        waitFor("Sketches")
        rule.onNodeWithText("Sketches").performClick()
        waitFor("Notes")
        rule.onNodeWithText("Notes").performClick()
        waitFor(docs.name)
    }

    // The old breadcrumb stays visible while the parent directory is revalidated.
    private val notesFolder = hasText("Notes") and hasClickAction() and isEnabled()

    private fun waitForNotesFolder(): SemanticsNodeInteraction {
        rule.waitUntil(notesFolder.description, 5000) { rule.onAllNodes(notesFolder).fetchSemanticsNodes().isNotEmpty() }
        return rule.onNode(notesFolder)
    }

    @Test fun backAndReentryReuseValidatedLocalDirectories() {
        browseNotes()
        val scans = docs.scans
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        waitForNotesFolder().performClick()
        waitFor(docs.name)
        assertEquals(scans, docs.scans)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        val folder = waitForNotesFolder()
        docs.allowChild = false
        folder.performClick()
        waitFor(tr(R.string.local_unavailable))
        rule.onNodeWithText(docs.name).assertDoesNotExist()
    }

    @Test fun reopeningLocalRootReusesOnlyUnchangedThumbnails() {
        localPhoto()
        docs.supportsThumbnail = true
        PrivateFolders.add(app, docs.root)
        show()
        fun openAndSearch() {
            waitFor("Sketches")
            rule.onNodeWithText("Sketches").performClick()
            waitFor("Notes")
            rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
            rule.onNode(hasSetTextAction()).performTextReplacement("pg")
            rule.waitUntil(5000) {
                rule.onAllNodesWithContentDescription(tr(R.string.thumbnail_named, docs.name)).fetchSemanticsNodes().isNotEmpty()
            }
            rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
            waitFor("Notes")
            rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        }
        openAndSearch()
        assertEquals(1, docs.thumbnailRequests)
        openAndSearch()
        assertEquals(1, docs.thumbnailRequests)
        docs.modified++
        openAndSearch()
        assertEquals(2, docs.thumbnailRequests)
    }

    @Test fun returningToParentKeepsTheChildVisibleButInactiveDuringValidation() {
        browseNotes(docs.tree("primary:Pictures/Field trips/2026/Autumn/Sketches"))
        val tile = rule.onNodeWithText(docs.name).fetchSemanticsNode().boundsInRoot
        val path = rule.onNode(SemanticsMatcher.keyIsDefined(SemanticsProperties.HorizontalScrollAxisRange))
        val bounds = path.fetchSemanticsNode().boundsInRoot
        fun image(area: Rect) = rule.runOnIdle {
            val frame = ShadowDialog.getLatestDialog().window!!.decorView.drawToBitmap()
            android.graphics.Bitmap.createBitmap(frame, area.left.toInt(), area.top.toInt(), area.width.toInt(), area.height.toInt())
        }
        val heading = image(bounds)
        val before = image(tile)
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        docs.modified++
        docs.onScan = {
            started.countDown()
            check(release.await(10, TimeUnit.SECONDS))
        }
        try {
            rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
            rule.waitUntil(5000) { started.count == 0L }
            rule.onNodeWithText(docs.name).assertDoesNotExist()
            assertTrue(before.sameAs(image(tile)))
            assertEquals(bounds, path.fetchSemanticsNode().boundsInRoot)
            assertTrue(heading.sameAs(image(bounds)))
            rule.onNodeWithText("Notes").assertIsDisplayed()
            rule.onNode(notesFolder).assertDoesNotExist()
        } finally { release.countDown() }
        waitForNotesFolder().assertIsDisplayed()
    }

    @Test fun resumingLocalFolderReusesOnlyUnchangedValidatedThumbnails() {
        localPhoto()
        FolderDisplay(grid = true).save(app)
        browseNotes()
        fun waitForThumbnail() {
            val item = FolderItem("", docs.name, docs.bytes.size.toLong(), docs.modified)
            val key = ThumbnailDirectory("local", "/Notes", docs.root).key(item)
            rule.waitUntil(5000) { session.localThumbnails.get(key) != null }
        }
        fun resume() {
            rule.runOnIdle { lifecycle.currentState = Lifecycle.State.CREATED }
            rule.waitForIdle()
            rule.onNodeWithText(docs.name).assertDoesNotExist()
            rule.runOnIdle { lifecycle.currentState = Lifecycle.State.RESUMED }
            waitFor(docs.name)
            rule.mainClock.advanceTimeBy(500)
            rule.waitForIdle()
        }
        waitForThumbnail()
        assertEquals(1, docs.opens)
        val readAgain = CountDownLatch(1)
        docs.onScan = { readAgain.countDown() }
        resume()
        assertEquals(0L, readAgain.count)
        assertEquals(1, docs.opens)
        docs.modified++
        resume()
        waitForThumbnail()
        assertEquals(2, docs.opens)
    }

    @Test fun localRefreshInvalidatesEvenFreshSnapshots() {
        browseNotes()
        val scans = docs.scans
        val original = docs.name
        docs.name = "Revised.txt"
        rule.onNodeWithContentDescription(tr(R.string.refresh)).performClick()
        waitFor(docs.name)
        rule.onNodeWithText(original).assertDoesNotExist()
        assertEquals(scans + 1, docs.scans)
    }

    @Test fun localBrowserSharesDisplayAndBreadcrumbsButNotDownloadActions() {
        FolderDisplay(grid = true, thumbnails = false).save(app)
        browseNotes()
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.grid_view)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.list_view)).performClick()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        assertFalse(app.folderDisplay.getBoolean("grid", true))
        rule.onNodeWithContentDescription(tr(R.string.send_local_file, docs.name)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.select_named, docs.name)).assertDoesNotExist()
        rule.onNodeWithText("Sketches").performClick()
        waitFor("Notes")
        rule.onNodeWithText(docs.name).assertDoesNotExist()
        assertTrue(requests.isEmpty())
    }

    @Test fun innerFolderSearchStaysInScopeAndReturnsToTheChosenGrid() {
        FolderDisplay(thumbnails = false).save(app)
        browseNotes()
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.grid_view)).performClick()
        rule.onNodeWithText(tr(R.string.columns_three)).performClick()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.send_local_file, docs.name)).assertDoesNotExist()
        val scans = docs.scans
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        val field = rule.onNode(hasSetTextAction())
        field.performTextReplacement("?")
        rule.mainClock.advanceTimeBy(500)
        assertEquals(scans, docs.scans)
        field.performTextReplacement("cf")
        waitFor(docs.name)
        rule.onNodeWithText(tr(R.string.root_directory)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.transfer_history)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.search_scope)).assertDoesNotExist()
        field.performTextReplacement("café")
        rule.waitUntil(5000) { rule.onAllNodes(hasText(docs.name) and isEnabled()).fetchSemanticsNodes().isNotEmpty() }
        assertEquals(scans + 1, docs.scans)
        rule.onNodeWithText(tr(R.string.root_directory)).performClick()
        waitFor(tr(R.string.located, docs.name))
        rule.onNodeWithText(docs.name).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        field.assertTextContains("café")
        rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        waitFor(docs.name)
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.grid_view)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.columns_three)).assertIsSelected()
        assertTrue(requests.isEmpty())
    }

    @Test fun localSearchLocatesDescendantsAndRechecksBeforeSending() {
        PrivateFolders.add(app, docs.root)
        show()
        waitFor("Sketches")
        rule.onNodeWithText("Sketches").performClick()
        waitFor("Notes")
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("txt")
        waitFor("/Notes")
        rule.onNodeWithText("/Notes").performClick()
        waitFor(tr(R.string.located, docs.name))
        rule.onNodeWithText("Notes").assertIsDisplayed()
        rule.onNodeWithText("Sketches").assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        waitFor("/Notes")
        val menu = hasContentDescription(tr(R.string.more_actions, docs.name)) and isEnabled()
        rule.waitUntil(5000) { rule.onAllNodes(menu).fetchSemanticsNodes().isNotEmpty() }
        rule.onNode(menu).performClick()
        rule.mainClock.advanceTimeByFrame()
        val sendLocal = tr(R.string.send_local_file, docs.name)
        waitFor(sendLocal)
        rule.onNodeWithText(sendLocal).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.download_to_phone)).assertDoesNotExist()
        docs.modified++
        rule.onNodeWithText(sendLocal).performClick()
        waitFor(tr(R.string.search_changed))
        assertNull(sent)
        assertTrue(requests.isEmpty())
    }

    @Test fun scopedSearchRefreshesNamesAndDropsResultsWhenAncestorAccessIsLost() {
        browseNotes()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("txt")
        waitFor(docs.name)
        val old = docs.name
        docs.name = "Review.txt"
        rule.onNodeWithContentDescription(tr(R.string.refresh_index)).performClick()
        waitFor(docs.name)
        rule.onNodeWithText(old).assertDoesNotExist()
        docs.allowChild = false
        rule.mainClock.advanceTimeBy(FOLDER_ACCESS_CHECK_MS + 100)
        waitFor(tr(R.string.local_unavailable))
        rule.onNodeWithText(docs.name).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        waitFor(tr(R.string.local_unavailable))
        rule.onNodeWithText(docs.name).assertDoesNotExist()
        rule.onNodeWithText(old).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).assertDoesNotExist()
        assertTrue(requests.isEmpty())
    }

    private fun localPhoto() {
        docs.name = "Page.png"
        docs.bytes = java.io.ByteArrayOutputStream().use { output ->
            androidx.core.graphics.createBitmap(72, 48).compress(android.graphics.Bitmap.CompressFormat.PNG, 100, output)
            output.toByteArray()
        }
    }

    @Implements(ContentResolver::class)
    class Covers : ShadowContentResolver() {
        @Implementation fun loadThumbnail(uri: Uri, size: Size, signal: CancellationSignal): android.graphics.Bitmap {
            check(DocumentsContract.getDocumentId(uri).endsWith("/Page.png"))
            signal.throwIfCanceled()
            return androidx.core.graphics.createBitmap(size.width * 2, size.height)
        }
    }

    @Test
    @Config(shadows = [Covers::class])
    fun providerCoverDoesNotOpenTheOriginalPhoto() = runBlocking {
        docs.name = "Page.png"
        docs.supportsThumbnail = true
        PrivateFolders.add(app, docs.root)
        val snapshot = LocalDirectory(docs.root, SearchName("/Notes", true)).read(app, FolderOrder())
        val art = LocalListing(app, docs.root, "/Notes", snapshot).artwork
        art.load(snapshot.items, null)
        val image = checkNotNull(art.image(snapshot.items.single()))
        assertEquals(THUMBNAIL_EDGE, image.width)
        assertEquals(THUMBNAIL_EDGE / 2, image.height)
        assertEquals(0, docs.opens)
    }

    @Test fun providerFallbackSurvivesNavigationAndSearchButNeverCrossesDirectoriesOrVersions() = runBlocking {
        localPhoto()
        docs.supportsThumbnail = true
        PrivateFolders.add(app, docs.root)
        val cache = LocalDirectoryCache(docs.root)
        val folder = LocalDirectory(docs.root, SearchName("/Notes", true))
        val snapshot = folder.read(app, FolderOrder())
        val item = snapshot.items.single()
        fun artwork(path: String) = LocalListing(app, docs.root, path, snapshot, thumbnails = cache.thumbnails).artwork
        val initial = artwork("/Notes")
        initial.load(listOf(item), null)
        val image = checkNotNull(initial.image(item))
        assertEquals(1, docs.thumbnailRequests)
        initial.retain(setOf("local:other"))
        val next = artwork("/Notes")
        next.load(listOf(item), null)
        assertSame(image, next.image(item))
        assertNull(artwork("/Other").image(item))
        assertNull(next.image(item.copy(modified = item.modified + 1)))
        val hit = SearchName("/Notes", item.name, false, item.size, item.modified)
        val view = LocalSearchView(app, listOf(folder), cache)
        view.loadCovers(listOf(hit), FolderOrder())
        assertSame(image, view.cover(hit))
        assertEquals(1, docs.thumbnailRequests)
        cache.clear()
        assertNull(next.image(item))
    }

    @Test fun scopedSearchPreviewsAndSendsOnlyTheSelectedDocument() {
        localPhoto()
        browseNotes()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("pg")
        waitFor(docs.name)
        rule.waitUntil(5000) {
            rule.onAllNodesWithContentDescription(tr(R.string.thumbnail_named, docs.name)).fetchSemanticsNodes().isNotEmpty()
        }
        rule.onNodeWithContentDescription(tr(R.string.preview_named, docs.name)).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(tr(R.string.close_preview)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        rule.onNode(hasSetTextAction()).assertTextContains("pg")
        rule.onNodeWithContentDescription(tr(R.string.more_actions, docs.name)).performClick()
        rule.onNodeWithText(tr(R.string.send_local_file, docs.name)).performClick()
        rule.waitUntil(5000) { rule.runOnIdle { sent != null } }
        assertEquals("primary:Documents/Sketches/Notes/${docs.name}", DocumentsContract.getDocumentId(checkNotNull(sent).uri))
        assertTrue(requests.isEmpty())
    }

    @Test fun localVideoVerificationNeverMovesTheListAndCanBeCancelled() {
        docs.name = "Studio.mp4"
        FolderDisplay(thumbnails = false).save(app)
        browseNotes()
        val row = rule.onNodeWithText(docs.name)
        val before = row.fetchSemanticsNode().boundsInRoot
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        val cancelled = CountDownLatch(1)
        docs.onFileQuery = { signal ->
            signal?.setOnCancelListener { cancelled.countDown() }
            started.countDown()
            check(release.await(10, TimeUnit.SECONDS))
        }
        try {
            row.performClick()
            rule.waitUntil(5000) { started.count == 0L }
            rule.mainClock.advanceTimeBy(100)
            assertEquals(before, row.fetchSemanticsNode().boundsInRoot)
            rule.onNodeWithText(tr(R.string.locating)).assertDoesNotExist()
            rule.mainClock.advanceTimeBy(500)
            rule.onNodeWithText(tr(R.string.locating)).assertIsDisplayed()
            assertEquals(before, row.fetchSemanticsNode().boundsInRoot)
            rule.onNodeWithText(tr(R.string.cancel)).performClick()
            rule.waitUntil(5000) { cancelled.count == 0L }
        } finally { release.countDown() }
        rule.onNodeWithText(tr(R.string.locating)).assertDoesNotExist()
        assertEquals(before, row.assertIsEnabled().fetchSemanticsNode().boundsInRoot)
        assertEquals(0, docs.opens)
    }

    @Test fun localVideoUsesSamePlayerChoiceAndRechecksAfterPicking() {
        docs.name = "Studio.mp4"
        FolderDisplay(choosePlayer = true, thumbnails = false).save(app)
        browseNotes()
        rule.onNodeWithText(docs.name).performClick()
        waitFor(tr(R.string.built_in_player))
        rule.onNodeWithText(tr(R.string.built_in_player)).assertIsSelected()
        docs.modified++
        rule.onNodeWithText(tr(R.string.open_once)).performClick()
        waitFor(tr(R.string.search_changed))
        assertNull(shadowOf(app).peekNextStartedActivity())
        assertTrue(requests.isEmpty())
    }

    @Test
    @Config(shadows = [NativeMovieTest.Player::class])
    @GraphicsMode(GraphicsMode.Mode.LEGACY)
    fun localVideoPreparesAndReleasesTheBuiltInPlayerWithoutAStream() {
        docs.name = "Studio.mp4"
        docs.extraFiles = listOf("Trip.mp4")
        FolderDisplay(grid = true, thumbnails = false).save(app)
        val decoder = java.util.concurrent.atomic.AtomicReference<ShadowMediaPlayer>()
        ShadowMediaPlayer.setCreateListener { _, player -> decoder.set(player) }
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(60_000, 0) }
        browseNotes()
        val sibling = rule.onNodeWithText(docs.extraFiles.single())
        val before = sibling.fetchSemanticsNode().boundsInRoot
        rule.onNodeWithText(docs.name).performClick()
        rule.waitUntil(5000) { decoder.get()?.state == ShadowMediaPlayer.State.PREPARED }
        assertEquals(before, sibling.fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithText(tr(R.string.locating)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.waitUntil(5000) { decoder.get()?.state == ShadowMediaPlayer.State.END }
        assertEquals(before, sibling.fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithText(docs.name).assertIsDisplayed()
        assertNull(VideoPlayback.active.value)
        assertNull(shadowOf(app).peekNextStartedActivity())
        assertTrue(requests.isEmpty())
    }

    @Test
    @Config(shadows = [NativeMovieTest.Player::class])
    @GraphicsMode(GraphicsMode.Mode.LEGACY)
    fun localGridReturnsToTheSameRowAndOffsetAfterWidePlayback() {
        docs.name = "Studio.mp4"
        docs.extraFiles = List(4) { "Album$it.txt" } + List(40) { "Trip$it.txt" }
        FolderDisplay(grid = true, thumbnails = false).save(app)
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(60_000, 0) }
        browseNotes()
        val decor = ShadowDialog.getLatestDialog().window!!.decorView
        val width = decor.width
        val height = decor.height
        fun size(w: Int, h: Int) = rule.runOnIdle {
            decor.measure(MeasureSpec.makeMeasureSpec(w, MeasureSpec.EXACTLY), MeasureSpec.makeMeasureSpec(h, MeasureSpec.EXACTLY))
            decor.layout(0, 0, w, h)
        }
        rule.onNodeWithTag("folder-items").performScrollToIndex(4)
        val row = rule.onNodeWithText(docs.name)
        val before = row.fetchSemanticsNode().boundsInRoot
        row.performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(tr(R.string.close)).fetchSemanticsNodes().isNotEmpty() }
        size(height, width)
        rule.waitForIdle()
        size(width, height)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertEquals(before, row.fetchSemanticsNode().boundsInRoot)
    }

    private fun openLocalVideo(): ShadowMediaPlayer {
        docs.name = "Studio.mp4"
        FolderDisplay(grid = true, thumbnails = false).save(app)
        val decoder = java.util.concurrent.atomic.AtomicReference<ShadowMediaPlayer>()
        ShadowMediaPlayer.setCreateListener { _, player -> decoder.set(player) }
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(60_000, 0) }
        browseNotes()
        rule.onNodeWithText(docs.name).performClick()
        rule.waitUntil(5000) { decoder.get()?.state == ShadowMediaPlayer.State.PREPARED }
        return decoder.get()
    }

    @Test
    @Config(shadows = [NativeMovieTest.Player::class])
    @GraphicsMode(GraphicsMode.Mode.LEGACY)
    fun localVideoChangedWhileStoppedIsRejectedOnReturn() {
        val player = openLocalVideo()
        try {
            rule.runOnIdle { lifecycle.currentState = Lifecycle.State.CREATED }
            rule.waitForIdle()
            docs.modified++
        } finally { rule.runOnUiThread { lifecycle.currentState = Lifecycle.State.RESUMED } }
        waitFor(tr(R.string.search_changed))
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.END }
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).assertDoesNotExist()
    }

    @Test
    @Config(shadows = [NativeMovieTest.Player::class])
    @GraphicsMode(GraphicsMode.Mode.LEGACY)
    fun localVideoCancelsPendingRecheckAndRejectsRevokedAccessOnNextReturn() {
        val player = openLocalVideo()
        val checking = CountDownLatch(1)
        val cancelled = CountDownLatch(1)
        val release = CountDownLatch(1)
        try {
            rule.runOnIdle { lifecycle.currentState = Lifecycle.State.CREATED }
            rule.waitForIdle()
            docs.onFileQuery = { signal ->
                signal?.setOnCancelListener { cancelled.countDown() }
                checking.countDown()
                check(release.await(10, TimeUnit.SECONDS))
            }
            rule.runOnUiThread { lifecycle.currentState = Lifecycle.State.RESUMED }
            rule.waitUntil(5000) { checking.count == 0L }
            rule.runOnIdle { lifecycle.currentState = Lifecycle.State.CREATED }
            rule.waitUntil(5000) { cancelled.count == 0L }
            app.contentResolver.releasePersistableUriPermission(docs.root, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        } finally {
            release.countDown()
            rule.runOnUiThread { lifecycle.currentState = Lifecycle.State.RESUMED }
        }
        waitFor(tr(R.string.search_changed))
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.END }
        assertEquals(1, docs.opens)
    }

    @Test
    @Config(shadows = [NativeMovieTest.Player::class])
    @GraphicsMode(GraphicsMode.Mode.LEGACY)
    fun localVideoStaysPausedAtTheSamePositionAfterReturningFromHome() {
        val player = openLocalVideo()
        val dialog = rule.runOnIdle { ShadowDialog.getLatestDialog() }
        val texture = SurfaceTexture(0)
        val surface = object : Surface(texture) { override fun isValid() = !texture.isReleased }
        try {
            val holder = shadowOf(dialog.window!!.decorView.allViews.filterIsInstance<SurfaceView>().single()).fakeSurfaceHolder
            val output = object : SurfaceHolder by holder { override fun getSurface() = surface }
            rule.runOnIdle { holder.callbacks.forEach { it.surfaceCreated(output) } }
            rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.STARTED }
            player.setCurrentPosition(12_000)
            rule.runOnIdle { lifecycle.currentState = Lifecycle.State.STARTED }
            rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.PAUSED }
            val pausedAt = player.currentPositionRaw
            assertTrue(pausedAt >= 12_000)
            rule.runOnIdle {
                holder.callbacks.forEach { it.surfaceDestroyed(output) }
                lifecycle.currentState = Lifecycle.State.CREATED
            }
            rule.waitForIdle()
            val checking = CountDownLatch(1)
            val release = CountDownLatch(1)
            docs.onFileQuery = {
                checking.countDown()
                check(release.await(10, TimeUnit.SECONDS))
            }
            val play = rule.onNodeWithContentDescription(tr(R.string.play))
            try {
                rule.runOnUiThread { lifecycle.currentState = Lifecycle.State.RESUMED }
                rule.waitUntil(5000) { checking.count == 0L }
                play.assertDoesNotExist()
            } finally { release.countDown() }
            rule.waitUntil(5000) { play.isDisplayed() }
            assertSame(dialog, ShadowDialog.getLatestDialog())
            assertEquals(ShadowMediaPlayer.State.PAUSED, player.state)
            assertEquals(pausedAt, player.currentPositionRaw)
            rule.runOnIdle { holder.callbacks.forEach { it.surfaceCreated(output) } }
            play.performClick()
            rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.STARTED }
            assertEquals(1, docs.opens)
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.END }
        } finally {
            rule.runOnUiThread { lifecycle.currentState = Lifecycle.State.RESUMED }
            surface.release()
            texture.release()
        }
    }

    @Test fun localGridVideoPreviewOpensOnlyTheSelectedDocumentAndRemembersPlayer() {
        docs.name = "Sketch.mp4"
        val target = app.installPlayer("studio", "Studio player")
        app.rememberBuiltInPlayer()
        FolderDisplay(grid = true, thumbnails = false).save(app)
        browseNotes()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, docs.name)).performClick()
        rule.onNodeWithText(tr(R.string.download_to_phone)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.send_local_file, docs.name)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.preview)).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(tr(R.string.close_preview)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(tr(R.string.play_named, docs.name)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
        rule.onNodeWithText("Studio player").performClick()
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        rule.waitUntil(5000) { rule.runOnIdle { shadowOf(app).peekNextStartedActivity() != null } }
        val intent = shadowOf(app).nextStartedActivity
        assertEquals(target, intent.component)
        assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, intent.flags)
        assertEquals(1, intent.clipData!!.itemCount)
        assertEquals("primary:Documents/Sketches/Notes/${docs.name}", DocumentsContract.getDocumentId(intent.data!!))
        assertFalse(app.prefersBuiltInPlayer)
        assertTrue(requests.isEmpty())
    }

    @Test fun localPhotoUsesPreviewEvenWithoutThumbnailsAndRejectsChangedFiles() {
        localPhoto()
        FolderDisplay(thumbnails = false).save(app)
        browseNotes()
        rule.onNodeWithText(docs.name).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(docs.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        docs.modified++
        rule.onNodeWithText(docs.name).performClick()
        waitFor(tr(R.string.search_changed))
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
        assertNull(shadowOf(app).peekNextStartedActivity())
    }

    private fun chooseScope(vararg labels: String) {
        rule.onNodeWithContentDescription(tr(R.string.search_scope)).performClick()
        for (label in labels) rule.onNode(hasText(label) and isToggleable()).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.done)).performClick()
    }

    @Test fun searchReusesLocalNamesAndKeepsDeviceChoiceOnlyUntilExit() {
        PrivateFolders.add(app, docs.root)
        TransferHistory.get(app).record(TransferRecord("", "Cafe receipt.txt", peer.name, 10, 42, sent = true, devicePin = "sources-test"))
        val temporary = Computer("temporary", "Guest", expires = Long.MAX_VALUE)
        show(BridgeState(Phase.ONLINE, online = setOf(peer.pin)), listOf(peer, temporary))
        val search = rule.onNodeWithContentDescription(tr(R.string.search_all_files))
        search.performClick()
        val field = rule.onNode(hasSetTextAction())
        field.performTextReplacement("ca")
        waitFor(docs.name)
        waitFor("Cafe receipt.txt")
        assertTrue(requests.isEmpty())
        assertEquals(2, docs.scans)
        rule.onNodeWithContentDescription(tr(R.string.search_scope)).performClick()
        rule.onNodeWithText(tr(R.string.search_device_notice)).assertIsDisplayed()
        rule.onNodeWithText(temporary.name).assertDoesNotExist()
        rule.onNode(hasText(peer.name) and isToggleable()).performClick()
        assertTrue(requests.isEmpty())
        rule.onNodeWithText(tr(R.string.done)).performClick()
        waitFor(tr(R.string.no_search_shares))
        field.performTextReplacement("caf")
        waitFor(docs.name)
        rule.waitUntil(5000) { requests.size == 2 }
        assertEquals(2, docs.scans)
        field.performTextClearance()
        rule.waitForIdle()
        field.performTextReplacement("Nts")
        waitFor("Notes")
        rule.waitUntil(5000) { requests.size == 3 }
        rule.onNodeWithText("Notes").performClick()
        waitFor(docs.name)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        waitFor(tr(R.string.no_search_shares))
        rule.onNodeWithContentDescription(tr(R.string.refresh_index)).performClick()
        rule.waitUntil(5000) { requests.size == 4 }
        rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        search.performClick()
        field.performTextReplacement("caf")
        waitFor(docs.name)
        rule.mainClock.advanceTimeBy(500)
        assertEquals(List(4) { peer }, requests)
    }

    @Test fun searchCanSelectOnlyMultipleDevicesBeforeTyping() {
        PrivateFolders.add(app, docs.root)
        val other = Computer("desk", "Office")
        val peers = listOf(peer, other)
        show(BridgeState(Phase.ONLINE, online = peers.map { it.pin }.toSet()), peers)
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        chooseScope(tr(R.string.local_folders), tr(R.string.transfer_history), peer.name, other.name)
        rule.mainClock.advanceTimeBy(500)
        assertTrue(requests.isEmpty())
        rule.onNode(hasSetTextAction()).performTextReplacement("caf")
        rule.waitUntil(5000) { requests.size == 2 }
        assertEquals(peers.toSet(), requests.toSet())
        assertEquals(0, docs.scans)
        rule.onNodeWithText(docs.name).assertDoesNotExist()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun scopeSheetKeepsNoticeAndLastDeviceReachableAtLargeText() {
        val peers = List(8) { Computer("desk$it", "Studio laptop $it") }
        show(BridgeState(Phase.ONLINE, online = peers.map { it.pin }.toSet()), peers)
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            rule.onNodeWithContentDescription(tr(R.string.search_scope)).performClick()
            val notice = rule.onNodeWithText(tr(R.string.search_device_notice))
            val layouts = mutableListOf<TextLayoutResult>()
            notice.assertIsDisplayed().performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
            assertFalse(layouts.single().hasVisualOverflow)
            val last = hasText(peers.last().name) and isToggleable()
            rule.onNode(hasScrollToIndexAction()).performScrollToNode(last)
            val device = rule.onNode(last).assertIsDisplayed()
            val done = rule.onNodeWithText(tr(R.string.done)).assertIsDisplayed()
            assertTrue(device.fetchSemanticsNode().boundsInRoot.bottom <= done.fetchSemanticsNode().boundsInRoot.top)
            device.performClick()
            done.performClick()
        }
        assertTrue(requests.isEmpty())
    }

    @Test fun allLocationsRetainsOfflineSelectionButNeverAddsNewOrRevokedDevices() {
        val other = Computer("desk", "Office")
        val connected = PeerStatus(peer, false, true)
        val disconnected = PeerStatus(other, false, false)
        val devices = mutableStateOf(listOf(connected, disconnected))
        show(BridgeState(Phase.ONLINE), devices = { devices.value })
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        chooseScope(tr(R.string.search_all_locations))
        rule.onNode(hasSetTextAction()).performTextReplacement("report")
        waitFor(tr(R.string.no_search_shares))
        rule.runOnIdle { devices.value = listOf(connected.copy(online = false), disconnected.copy(online = true)) }
        waitFor(tr(R.string.offline))
        rule.runOnIdle { devices.value = listOf(connected, disconnected.copy(online = true)) }
        rule.waitUntil(5000) { requests.size == 2 }
        assertEquals(listOf(peer, peer), requests)
        rule.runOnIdle { devices.value = listOf(disconnected) }
        waitFor(tr(R.string.search_default_scope))
        rule.runOnIdle { devices.value = listOf(connected, disconnected) }
        rule.mainClock.advanceTimeBy(500)
        assertEquals(listOf(peer, peer), requests)
    }

    @Test fun searchBoundsParallelDevicesAndRetriesOnlyTheFailedOne() {
        val peers = listOf(peer, Computer("desk", "Office"), Computer("tablet", "Tablet"))
        val first = CompletableDeferred<Unit>()
        val second = CompletableDeferred<Unit>()
        show(BridgeState(Phase.ONLINE, online = peers.map { it.pin }.toSet()), peers) {
            when (it) {
                peer -> first.await()
                peers[1] -> second.await()
                else -> if (requests.count { it == peers[2] } == 1) throw FolderError(msg(R.string.refresh_search))
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        chooseScope(tr(R.string.search_all_locations))
        rule.onNode(hasSetTextAction()).performTextReplacement("report")
        rule.waitUntil(5000) { requests.size >= 2 }
        rule.mainClock.advanceTimeBy(500)
        assertEquals(peers.take(2), requests)
        first.complete(Unit)
        waitFor(tr(R.string.retry))
        rule.onNodeWithText(tr(R.string.no_search_shares)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.search_pending)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.retry)).performClick()
        rule.waitUntil(5000) { requests.size == 4 }
        second.complete(Unit)
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.no_search_shares)).fetchSemanticsNodes().size == 3 }
        assertEquals(peers + peers.last(), requests)
    }

    @Test fun historyOnlySkipsLocalFoldersAndCancelsRemoteSearchOnScopeChange() {
        PrivateFolders.add(app, docs.root)
        TransferHistory.get(app).record(TransferRecord("", "Cafe receipt.txt", peer.name, 10, 42, sent = true, devicePin = "sources-test"))
        val canceled = CompletableDeferred<Unit>()
        show(BridgeState(Phase.ONLINE, online = setOf(peer.pin)), listOf(peer)) {
            try { kotlinx.coroutines.awaitCancellation() } finally { canceled.complete(Unit) }
        }
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        chooseScope(tr(R.string.local_folders), peer.name)
        val field = rule.onNode(hasSetTextAction())
        field.performTextReplacement("caf")
        waitFor("Cafe receipt.txt")
        rule.waitUntil(5000) { requests.size == 1 }
        chooseScope(peer.name)
        rule.waitUntil(5000) { canceled.isCompleted }
        field.performTextReplacement("cafe")
        waitFor("Cafe receipt.txt")
        rule.mainClock.advanceTimeBy(500)
        assertEquals(0, docs.scans)
        assertEquals(listOf(peer), requests)
    }

    @Test fun globalLocalResultHasRealParentsButReturnsToSearch() {
        PrivateFolders.add(app, docs.root)
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("Nts")
        waitFor("Notes")
        rule.onNodeWithText("Notes").performClick()
        waitFor(docs.name)
        val up = rule.onNodeWithContentDescription(tr(R.string.parent_folder))
        up.assertIsEnabled().performClick()
        rule.waitUntil(5000) { rule.onAllNodes(hasText("Notes") and hasClickAction()).fetchSemanticsNodes().isNotEmpty() }
        up.assertIsNotEnabled()
        rule.onNodeWithText("Notes").performClick()
        waitFor(docs.name)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.waitUntil(5000) { rule.onAllNodes(hasText("Notes") and hasClickAction()).fetchSemanticsNodes().isNotEmpty() }
        up.assertIsNotEnabled()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNode(hasSetTextAction()).assertTextContains("Nts").assertIsNotFocused()
        up.assertDoesNotExist()
    }

    @Test fun searchOpensOnlyTheRevalidatedFileWithReadAccess() {
        PrivateFolders.add(app, docs.root)
        app.installPlayer("text", "Text editor", "text/plain")
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("txt")
        waitFor(docs.name)
        rule.onNodeWithText(docs.name).performClick()
        rule.waitUntil(5000) { rule.runOnIdle { shadowOf(app).peekNextStartedActivity() != null } }
        val intent = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, intent.action)
        assertEquals("primary:Documents/Sketches/Notes/${docs.name}", DocumentsContract.getDocumentId(checkNotNull(intent.data)))
        assertNotEquals(0, intent.flags and Intent.FLAG_GRANT_READ_URI_PERMISSION)
        assertEquals(0, intent.flags and (Intent.FLAG_GRANT_WRITE_URI_PERMISSION or Intent.FLAG_GRANT_PREFIX_URI_PERMISSION))
        assertTrue(requests.isEmpty())
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h520dp-mdpi", fontScale = 1.6f)
    fun bothSourceActionsAndAddFolderStayReachableAtLargeText() {
        show()
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val browse = rule.onNodeWithText(tr(R.string.local_folders))
            val search = rule.onNodeWithContentDescription(tr(R.string.search_all_files))
            val heading = browse.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val action = search.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue(action.bottom <= heading.top && action.right <= 320)
            rule.onNodeWithText(tr(R.string.add_local_folder)).performScrollTo().assertIsDisplayed().assertIsEnabled()
            search.performClick()
            rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        }
    }

    @Test fun failedRevalidationCannotSendFromAnIndexedResult() {
        PrivateFolders.add(app, docs.root)
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_all_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("txt")
        waitFor(docs.name)
        app.contentResolver.releasePersistableUriPermission(docs.root, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        rule.onNodeWithContentDescription(tr(R.string.send_local_file, docs.name)).performClick()
        waitFor(tr(R.string.search_changed))
        assertNull(sent)
        assertTrue(requests.isEmpty())
    }

    @Test fun existingShareIsDisclosedBeforeAddingPrivateReference() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            FolderShares.add(app, peer, docs.root, "Work", false, 0)
            val grant = FolderShares.grants(app, peer.pin).single()
            show(peers = listOf(peer))
            rule.onNodeWithText(tr(R.string.add_local_folder)).performClick()
            rule.runOnIdle { picker.choose() }
            waitFor(tr(R.string.local_overlap))
            assertTrue(PrivateFolders.trees(app).isEmpty())
            rule.onNodeWithText(tr(R.string.cancel)).performClick()
            assertTrue(PrivateFolders.trees(app).isEmpty())
            assertEquals(grant, FolderShares.grants(app, peer.pin).single())
        } finally { Computers.remove(app, peer.pin) }
    }
}
