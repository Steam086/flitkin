package com.flitkin.bridge

import android.app.Application
import android.content.ContextWrapper
import android.content.Intent
import android.net.Uri
import android.os.Parcel
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class VideoPlaylistTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desktop", "电脑")
    private val root = FolderItem("folder", "电影", -1, -1)
    private val start = FolderItem("secretHandle", "第 2 集.mkv", 1234, 5678)
    private val before = start.copy(id = "before", name = "第 1 集.mp4")
    private val after = start.copy(id = "after", name = "第 10 集.webm")
    private val files = listOf(after, root, start.copy(id = "s", name = "字幕.srt"), before, start,
        start.copy(id = "empty", name = "空.mp4", size = 0), start.copy(id = "pic", name = "封面.jpg"))
    private val caller = object : ContextWrapper(app) {
        lateinit var view: Intent
        override fun startActivity(intent: Intent) { view = intent }
    }

    @Before fun setup() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
    }

    @After fun cleanup() {
        Bridge.stopped()
        Computers.remove(app, peer.pin)
    }

    @Test fun previewSendsSortedQueueStartingAtTheTappedVideoToMxAndCx() {
        val mx = app.installPlayer("mx", "MX", pkg = "com.mxtech.videoplayer.ad")
        val cx = app.installPlayer("cx", "CX", pkg = "com.cxinventor.file.explorer")
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, { _, _ -> FolderPage(HistoryValue.LAN.stored, files) }) {}
            }
        }
        rule.waitForIdle()
        while (shadowOf(app).nextStartedActivity != null) { }
        rule.previewVideo(start.name)
        var previous = emptyList<Uri>()
        for ((label, target) in listOf("MX" to mx, "CX" to cx)) {
            rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
            rule.onNodeWithText(label).performClick()
            rule.onNodeWithText(tr(R.string.open_once)).performClick()
            val view = checkNotNull(shadowOf(app).nextStartedActivity)
            assertEquals(target, view.component)
            assertEquals(Intent.ACTION_VIEW, view.action)
            assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, view.flags)
            assertTrue(view.getBooleanExtra("video_list_is_explicit", false))
            val videos = listOf(before, start, after)
            val uris = view.getParcelableArrayExtra("video_list", Uri::class.java)!!.toList()
            assertEquals(videos.map { it.name }, view.getStringArrayExtra("video_list.name")!!.toList())
            assertEquals(uris[1], view.data)
            val clip = checkNotNull(view.clipData)
            assertEquals(uris, List(clip.itemCount) { clip.getItemAt(it).uri })
            assertEquals(videos, uris.map { VideoPlayback.find(it)?.item })
            assertEquals(videos.map { it.videoType }, uris.map { VideoProvider().getType(it) })
            assertFalse(uris.any { it.toString().contains(start.id) })
            assertNull(VideoPlayback.active.value)
            previous.forEach { assertNull(VideoPlayback.find(it)) }
            previous = uris
        }
        Computers.remove(app, peer.pin)
        previous.forEach { assertNull(VideoPlayback.find(it)) }
    }

    @Test fun switchingPlayersAwayFromTheOriginalFolderReissuesOnlyTheOriginalQueue() {
        val mx = app.installPlayer("mx", "MX", pkg = "com.mxtech.videoplayer.ad")
        val cx = app.installPlayer("cx", "CX", pkg = "com.cxinventor.file.explorer")
        VideoPlayback.play(caller, peer, start, choice = AppChoice(mx, false), neighbors = files)
        val old = checkNotNull(caller.view.getParcelableArrayExtra("video_list", Uri::class.java))
        VideoPlayback.play(caller, peer, start, choice = AppChoice(cx, false))
        val fresh = checkNotNull(caller.view.getParcelableArrayExtra("video_list", Uri::class.java))
        assertEquals(listOf(after, before, start), fresh.map { VideoPlayback.find(it)?.item })
        old.forEach { assertNull(VideoPlayback.find(it)) }
    }

    @Test fun otherPlayersAndUnresolvedSystemDefaultOnlyGetTheRequestedFile() {
        val other = app.installPlayer("other", "Other")
        VideoPlayback.play(caller, peer, start, choice = AppChoice(other, false), neighbors = files)
        assertEquals(1, caller.view.clipData!!.itemCount)
        assertFalse(caller.view.hasExtra("video_list"))
        app.installPlayer("mx", "MX", pkg = "com.mxtech.videoplayer.ad")
        shadowOf(app.packageManager).setShouldShowActivityChooser(true)
        VideoPlayback.play(caller, peer, start, choice = AppChoice(null, false), neighbors = files)
        assertNull(caller.view.component)
        assertEquals(1, caller.view.clipData!!.itemCount)
        assertFalse(caller.view.hasExtra("video_list"))
    }

    @Test fun largeDirectoryKeepsImmediateNeighborsAndBoundsTheIntent() {
        val mx = app.installPlayer("mx", "MX", pkg = "com.mxtech.videoplayer.pro")
        val rows = List(384) { start.copy(id = "id$it", name = "影".repeat(80) + "$it.mp4") }
        VideoPlayback.play(caller, peer, rows[200], choice = AppChoice(mx, true), neighbors = rows)
        val view = caller.view
        val names = view.getStringArrayExtra("video_list.name")!!.toList()
        assertTrue(names.size in 3..FOLDER_PAGE_SIZE)
        val index = names.indexOf(rows[200].name)
        assertEquals(rows.slice(199..201).map { it.name }, names.slice(index - 1..index + 1))
        val parcel = Parcel.obtain()
        try {
            view.writeToParcel(parcel, 0)
            assertTrue(parcel.dataSize() < 256 * 1024)
        } finally { parcel.recycle() }
        VideoPlayback.play(caller, peer, start, neighbors = files)
        assertEquals(mx, caller.view.component)
        assertEquals(3, caller.view.clipData!!.itemCount)
    }

    @Test fun independentlyPagedPreviewKeepsOrderingAndDoesNotMixDirectories() {
        val grid = List(FOLDER_PAGE_SIZE) { before.copy(id = "id$it", name = "$it.mp4") }
        val window = FolderWindow(FolderPage("LAN", grid, token = "token", total = grid.size + 2))
        val strip = MediaStrip(grid.size, listOf(after, start), false, true, false)
        MediaNavigator(window).retain(strip)
        assertEquals(listOf(grid.last(), after, start), videoPlaylist(after, window.videoNeighbors(after)).takeLast(3))
        assertTrue(window.videoNeighbors(start.copy(id = "elsewhere")).isEmpty())
    }
}
