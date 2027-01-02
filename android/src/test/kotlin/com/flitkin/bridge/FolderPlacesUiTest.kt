package com.flitkin.bridge

import android.app.Application
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import kotlinx.coroutines.CompletableDeferred
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h800dp-mdpi", fontScale = 1f)
class FolderPlacesUiTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desk", "Workshop")
    private val root = FolderItem("share", "Projects", -1, 0, FolderAccess.READ)
    private val folder = FolderItem("before", "Drafts", -1, 42)
    private val report = FolderItem("file", "Notes.txt", 13, 456)
    private fun saved() = checkNotNull(FolderPlaces.open(app, peer, root))

    @Before fun setup() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
    }

    @After fun cleanup() {
        Bridge.stopped()
        Computers.remove(app, peer.pin)
    }

    private fun show(read: SearchPage) {
        rule.setContent {
            BridgeTheme { FolderBrowser(peer, true, root, {}, readPage = read) {} }
        }
    }

    private fun openPlaces() = rule.onNodeWithContentDescription(tr(R.string.folder_places)).assertIsDisplayed().performClick()

    @Test fun fileMenuAndFolderDetailsSaveReopenAndRemoveWithoutEnteringSelection() {
        var rebound = false
        show { id, _ ->
            FolderPage("LAN", listOf(when (id) {
                "" -> root
                root.id -> if (rebound) folder.copy(id = "after") else folder
                "after" -> report.copy(id = "fresh")
                else -> report
            }))
        }
        rule.onNodeWithText(folder.name).performClick()
        val select = rule.onNodeWithContentDescription(tr(R.string.select_named, report.name))
        select.performClick().assertIsOn()
        rule.onNodeWithContentDescription(tr(R.string.folder_places)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.exit_selection)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, report.name)).performClick()
        rule.onNodeWithText(tr(R.string.add_folder_favorite)).performClick()
        rule.onNodeWithText(tr(R.string.folder_favorite_added)).assertIsDisplayed()
        select.assertIsOff()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.details_named, folder.name)).performClick()
        rule.onNodeWithText(tr(R.string.add_folder_favorite)).performScrollTo().performClick()
        rule.runOnIdle { rebound = true }
        openPlaces()
        rule.onNode(hasText(report.name) and hasText("/${folder.name}")).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.located, report.name)).fetchSemanticsNodes().isNotEmpty() }
        select.assertIsOff()
        rule.onNodeWithText(folder.name).assertIsDisplayed()
        openPlaces()
        rule.onNodeWithContentDescription(tr(R.string.remove_named, report.name)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.remove_named, report.name)).assertDoesNotExist()
        assertEquals(listOf("/${folder.name}"), saved().favorites.map { it.path })
        rule.onNodeWithText(tr(R.string.recent_folders)).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.clear_recent_list)).performScrollTo().performClick()
        rule.onNode(hasText(tr(R.string.clear)) and hasAnyAncestor(hasAnyDescendant(hasText(tr(R.string.keep_files)))))
            .performClick()
        rule.onNodeWithText(tr(R.string.no_recent_folders)).assertIsDisplayed()
        assertTrue(saved().recents.isEmpty())
        assertEquals(1, saved().favorites.size)
    }

    @Test @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi", fontScale = 1.3f)
    fun currentFolderAndRecentNavigationUseFreshHandlesEvenWithACachedFolder() {
        var changed = false
        show { id, _ ->
            FolderPage("LAN", listOf(when (id) {
                "" -> root
                root.id -> if (changed) folder.copy(id = "new") else folder
                "new" -> report.copy(name = "New.txt")
                else -> report
            }))
        }
        rule.onNodeWithText(folder.name).performClick()
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.folder_places)).performClick()
        rule.onNodeWithText(tr(R.string.favorite_current_folder)).assertIsDisplayed().performClick()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.runOnIdle { changed = true }
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.folder_places)).performClick()
        rule.onNodeWithText(tr(R.string.recent_folders)).assertIsDisplayed().performClick()
        rule.onNode(hasText(folder.name) and hasText(tr(R.string.root_directory))).performScrollTo().performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithText("New.txt").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(report.name).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.folder_places)).performClick()
        rule.onNodeWithText(tr(R.string.unfavorite_current_folder)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.folder_favorite_removed)).assertIsDisplayed()
        assertTrue(saved().favorites.isEmpty())
    }

    @Test fun switchingFromEmptyFavoritesToLongRecentsKeepsHeaderAndTabsInPlace() {
        val places = saved()
        repeat(18) { places.visit("/Project $it") }
        show { _, _ -> FolderPage("LAN", listOf(root)) }
        openPlaces()
        rule.onNodeWithText(tr(R.string.no_folder_favorites)).assertIsDisplayed()
        val recent = rule.onNodeWithText(tr(R.string.recent_folders))
        val before = recent.fetchSemanticsNode().boundsInRoot
        recent.performClick().assertIsSelected()
        rule.onNodeWithText("Project 17").assertIsDisplayed()
        assertEquals(before, recent.fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithText(tr(R.string.folder_favorites)).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.no_folder_favorites)).assertIsDisplayed()
        assertEquals(before, recent.fetchSemanticsNode().boundsInRoot)
        recent.performClick()
        rule.onNode(hasScrollToNodeAction() and hasAnyDescendant(hasText("Project 17")))
            .performScrollToIndex(places.recents.size)
        rule.onNodeWithText(tr(R.string.clear_recent_list)).performClick()
        rule.onNodeWithText(tr(R.string.clear)).performClick()
        rule.onNodeWithText(tr(R.string.no_recent_folders)).assertIsDisplayed()
        assertEquals(before, recent.fetchSemanticsNode().boundsInRoot)
    }

    @Test fun aRevokedGrantCannotExposeSavedNamesWhileCheckingOrKeepTheOldGrid() {
        val gate = CompletableDeferred<FolderPage>()
        saved().add(FolderPlace(root.id, "/Private.txt", 17, 1))
        show { id, _ -> if (id.isEmpty()) gate.await() else FolderPage("LAN", listOf(report)) }
        openPlaces()
        rule.mainClock.advanceTimeBy(350)
        rule.onNodeWithText("Private.txt").assertDoesNotExist()
        rule.runOnIdle { gate.complete(FolderPage("LAN", listOf(root.copy(id = "replacement")))) }
        rule.onNodeWithText(tr(R.string.refresh_share_route)).assertIsDisplayed()
        rule.onNodeWithText(report.name).assertDoesNotExist()
        rule.onNodeWithText("Private.txt").assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.folder_places)).assertDoesNotExist()
    }

    @Test fun expirationWhileTheListIsOpenHidesBothTheListAndTheGrid() {
        var granted = true
        saved().add(FolderPlace(root.id, "/Plan.txt", 17, 1))
        show { id, _ ->
            if (id.isEmpty()) FolderPage("LAN", if (granted) listOf(root) else emptyList())
            else FolderPage("LAN", listOf(report))
        }
        openPlaces()
        rule.onNodeWithText("Plan.txt").assertIsDisplayed()
        rule.runOnIdle { granted = false }
        rule.mainClock.advanceTimeBy(5100)
        rule.onNodeWithText(tr(R.string.refresh_share_route)).assertIsDisplayed()
        rule.onNodeWithText("Plan.txt").assertDoesNotExist()
        rule.onNodeWithText(report.name).assertDoesNotExist()
    }

    @Test fun favoriteVideoPlaysOnlyTheNewlyVerifiedHandle() {
        Bridge.started(RunMode.RESIDENT)
        val player = app.installPlayer("viewer", "Viewer")
        app.folderDisplay.edit().putString("videoPlayer", player.flattenToString()).apply()
        val video = FolderItem("fresh", "Field.mp4", 123, 42)
        saved().add(FolderPlace(root.id, "/${video.name}", video.size, video.modified))
        var reads = 0
        show { id, _ -> FolderPage("LAN", listOf(when {
            id.isEmpty() -> root
            ++reads == 1 -> video.copy(id = "old")
            reads == 2 -> video.copy(modified = video.modified + 1)
            else -> video
        })) }
        val favorite = rule.onNode(hasText(video.name) and hasText(tr(R.string.root_directory)))
        openPlaces()
        favorite.performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.folder_place_changed)).fetchSemanticsNodes().isNotEmpty() }
        assertNull(shadowOf(app).peekNextStartedActivity())
        openPlaces()
        favorite.performClick()
        rule.waitUntil(5000) { shadowOf(app).peekNextStartedActivity() != null }
        val view = shadowOf(app).nextStartedActivity
        assertEquals(player, view.component)
        assertEquals(video, VideoPlayback.find(checkNotNull(view.data))?.item)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
    }
}
