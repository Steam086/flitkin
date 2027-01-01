package com.flitkin.bridge

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class FolderPlacesTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("first", "Studio")
    private val other = peer.copy(pin = "second")
    private val root = FolderItem("grant", "Archive", -1, 0, FolderAccess.READ)
    private val nested = FolderPlace(root.id, "/Trips")
    private val report = FolderPlace(root.id, "/Trips/Notes.txt", 18, 123)

    private fun pair(device: Computer, again: Boolean = false) = Computers.savePair(app, device.pin, device.name, again,
        InetAddress.getLoopbackAddress(), null, true)

    private fun places(device: Computer = peer, share: FolderItem = root) = checkNotNull(FolderPlaces.open(app, device, share))

    @Before fun setup() = pair(peer)

    @After fun cleanup() {
        for (device in listOf(peer, other)) if (Computers.all.value.any { it.pin == device.pin }) Computers.remove(app, device.pin)
    }

    @Test fun listsPersistWithoutCrossingSameNamedPeersOrGrants() {
        pair(other)
        val next = root.copy(id = "replacement")
        val saved = places()
        saved.add(nested)
        saved.add(report)
        saved.add(report)
        saved.visit("")
        saved.visit(nested.path)
        assertEquals(listOf(report, nested), places().favorites)
        assertEquals(listOf(nested.path, ""), places().recents.map { it.path })
        assertTrue(places(other).favorites.isEmpty())
        assertTrue(places(share = next).recents.isEmpty())
        places(other).add(report)
        places(share = next).add(report.copy(grant = next.id))
        places(share = next).visit(nested.path)
        saved.remove(false, report)
        saved.clear(true)
        assertEquals(listOf(nested), places().favorites)
        assertTrue(places().recents.isEmpty())
        assertEquals(listOf(report), places(other).favorites)
        assertEquals(nested.path, places(share = next).recents.single().path)
        assertEquals(next.id, places(share = next).favorites.single().grant)
        assertNull(FolderPlaces.open(app, peer, root.copy(access = FolderAccess.DROP)))
    }

    @Test fun limitsDoNotSilentlyEvictAFavoriteAndVisitsMoveToTheFront() {
        val saved = places()
        repeat(MAX_FOLDER_FAVORITES) { saved.add(FolderPlace(root.id, "/$it")) }
        val original = saved.favorites
        assertThrows(FolderError::class.java) { saved.add(report) }
        assertEquals(original, places().favorites)
        saved.remove(false, original.last())
        saved.add(report)
        saved.add(report.copy(modified = 456))
        assertEquals(MAX_FOLDER_FAVORITES, places().favorites.size)
        assertEquals(456L, saved.favorites.single { it.path == report.path }.modified)
        repeat(MAX_RECENT_FOLDERS + 1) { saved.visit("/$it") }
        saved.visit("/1")
        val recent = places().recents.map { it.path }
        assertEquals(MAX_RECENT_FOLDERS, recent.distinct().size)
        assertEquals("/1", recent.first())
        assertEquals("/$MAX_RECENT_FOLDERS", recent[1])
        assertFalse("/0" in recent)
    }

    @Test fun invalidPathsAreNeverPersistedOrUsed() {
        val saved = places()
        for (path in listOf("relative", "/bad//path", "/../file", "/.hidden", "/a/", "/a".repeat(TREE_DEPTH + 2),
            "/x" + "a".repeat(221), ("/" + "a".repeat(220)).repeat(19))) {
            assertThrows(FolderError::class.java) { saved.add(nested.copy(path = path)) }
            saved.visit(path)
        }
        assertTrue(places().favorites.isEmpty())
        assertTrue(places().recents.isEmpty())
    }

    @Test fun lateActionsCannotRestoreDataAfterTrustRemovalOrRePairing() {
        for (reset in listOf<() -> Unit>(
            { pair(peer, again = true) },
            { Computers.remove(app, peer.pin); pair(peer) },
            {
                Computers.configure(app, peer.pin, peer.name, null, false)
                assertNull(FolderPlaces.open(app, peer, root))
                Computers.configure(app, peer.pin, peer.name, null, true)
            }
        )) {
            val old = places()
            old.add(report)
            old.visit(nested.path)
            reset()
            assertFalse(old.current())
            assertTrue(old.favorites.isEmpty())
            assertTrue(old.recents.isEmpty())
            old.visit(nested.path)
            old.add(report)
            assertTrue(places().favorites.isEmpty())
            assertTrue(places().recents.isEmpty())
        }
    }

    @Test fun openingRebindsEachSegmentAndValidatesTheGrantAgainBeforeReturning() = runBlocking {
        val saved = places()
        saved.add(report)
        var grant = root
        var reads = 0
        var revoke = false
        val lookup = FolderPlaceReader(saved, "LAN", FolderOrder(), null) { id, _ ->
            FolderPage("LAN", listOf(when (id) {
                "" -> grant
                root.id -> FolderItem("dir${++reads}", nested.name, -1, 0)
                "dir$reads" -> {
                    if (revoke) grant = grant.copy(id = "new")
                    FolderItem("file$reads", report.name, report.size, report.modified)
                }
                else -> error("stale handle")
            }))
        }
        repeat(2) {
            val result = lookup.locate(report)
            assertEquals("dir${it + 1}", result.directories.single().id)
            assertEquals("file${it + 1}", result.page!!.items.single().id)
        }
        revoke = true
        val error = runCatching { lookup.locate(report) }.exceptionOrNull()
        assertTrue(error is FolderError && error.invalidated)
        assertEquals(listOf(report), places().favorites)
    }

    @Test fun aSavedPathCannotBeReplayedAgainstAnotherPeerWithTheSameGrantId() = runBlocking {
        pair(other)
        places().add(report)
        val lookup = FolderPlaceReader(places(other), "LAN", FolderOrder(), null) { _, _ -> error("wrong peer queried") }
        assertTrue(runCatching { lookup.locate(report) }.exceptionOrNull() is FolderError)
    }

    @Test fun missingChangedDropOnlyAndReroutedGrantsFailBeforeReadingChildren() = runBlocking {
        val saved = places()
        saved.visit(nested.path)
        for (roots in listOf(FolderPage("LAN"), FolderPage("LAN", listOf(root.copy(id = "renewed"))),
            FolderPage("LAN", listOf(root.copy(access = FolderAccess.DROP))), FolderPage("Tailscale", listOf(root)))) {
            val lookup = FolderPlaceReader(saved, "LAN", FolderOrder(), null) { id, _ ->
                assertEquals("", id)
                roots
            }
            val error = runCatching { lookup.locate(nested) }.exceptionOrNull()
            assertTrue(error is FolderError && error.invalidated)
        }
    }

    @Test fun missingAmbiguousOrReplacedItemsNeverBecomeAnOpenAction() = runBlocking {
        val saved = places()
        saved.add(report)
        val folder = FolderItem("dir", nested.name, -1, 123)
        val file = FolderItem("file", report.name, report.size, report.modified)
        var directories = listOf(folder)
        var children = listOf(file)
        val lookup = FolderPlaceReader(saved, "LAN", FolderOrder(), null) { id, _ ->
            FolderPage("LAN", when (id) { "" -> listOf(root); root.id -> directories; else -> children })
        }
        for (rows in listOf(emptyList(), listOf(file, file.copy(id = "copy")), listOf(file.copy(size = -1)),
            listOf(file.copy(size = 19)), listOf(file.copy(modified = 124)))) {
            children = rows
            assertTrue(runCatching { lookup.locate(report) }.exceptionOrNull() is FolderError)
        }
        children = listOf(file)
        for (rows in listOf(emptyList(), listOf(folder, folder.copy(id = "duplicate")), listOf(folder.copy(size = 3)))) {
            directories = rows
            assertTrue(runCatching { lookup.locate(report) }.exceptionOrNull() is FolderError)
        }
    }
}
