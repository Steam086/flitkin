package com.flitkin.bridge

import android.app.Application
import android.content.ActivityNotFoundException
import android.content.ComponentCallbacks2
import android.content.ContentResolver
import android.content.ContextWrapper
import android.content.Intent
import android.graphics.Point
import android.os.Bundle
import android.provider.OpenableColumns
import android.system.ErrnoException
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.CountDownLatch
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.locks.LockSupport
import kotlin.concurrent.thread
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowSystemClock
import java.time.Duration

internal fun SemanticsNodeInteractionsProvider.previewVideo(name: String) {
    onNodeWithContentDescription(tr(R.string.more_actions, name)).performClick()
    onNode(hasText(tr(R.string.preview)) and hasAnyAncestor(isPopup())).performClick()
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class VideoPlaybackTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val address = InetAddress.getLoopbackAddress()
    private val peer = Computer("desktop", "电脑")
    private val movie = FolderItem("remoteHandle", "电影 01.MKV", (5L shl 30) + 37, 123456L)
    private val root = FolderItem("folder", "电影", -1, -1)
    private lateinit var power: PowerPolicy

    @Before fun setup() {
        Computers.savePair(app, peer.pin, peer.name, false, address, null, true)
        Bridge.started(RunMode.RESIDENT)
        power = PowerPolicy(app, RunMode.RESIDENT)
        app.folderDisplay.edit().putBoolean("builtInSharedVideo", false).apply()
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, { _, _ -> FolderPage(HistoryValue.LAN.stored, listOf(movie)) }) {}
            }
        }
        rule.waitForIdle()
        while (shadowOf(app).nextStartedActivity != null) { }
    }

    @After fun cleanup() {
        Bridge.stopped()
        Computers.remove(app, peer.pin)
        power.stop()
    }

    private fun withDesktop(accept: Boolean?, expected: FolderItem = movie, dropOffer: Boolean = false,
                            beforeReply: (Long, Int) -> Unit = { _, _ -> }, action: () -> Unit) {
        ServerSocket(0, 1, address).use { listener ->
            Socket(address, listener.localPort).use { phone ->
                listener.accept().use { server ->
                    server.tcpNoDelay = true
                    phone.tcpNoDelay = true
                    val reader = thread {
                        Computers.sessions.attach(phone, peer.pin) { true }
                        try {
                            Outbox.listen(app, phone, peer.pin, DataInputStream(phone.inputStream),
                                DataOutputStream(phone.outputStream), power, mobile = false, quiet = true)
                        } finally { Computers.sessions.detach(phone) }
                    }
                    val input = DataInputStream(server.inputStream)
                    val output = DataOutputStream(server.outputStream)
                    server.soTimeout = 10_000
                    rule.waitUntil(5000) { peer.pin in Outbox.ready.value }
                    val desktop = FutureTask<Unit> {
                        if (accept == null) {
                            assertEquals(-1, input.read())
                            return@FutureTask
                        }
                        assertEquals(StandbyFrame(OFFER, TAIL_BROWSE), input.standbyFrame())
                        if (dropOffer) {
                            server.shutdownOutput()
                            return@FutureTask
                        }
                        output.standby(ACCEPT, TAIL_BROWSE)
                        assertEquals(STREAM_FILE, input.read())
                        assertEquals(expected.id, String(input.readNBytes(input.readUnsignedByte())))
                        assertEquals(0, input.readInt())
                        if (!accept) {
                            output.writeByte(0)
                            return@FutureTask
                        }
                        output.writeByte(STREAM_FILE)
                        output.writeLong(expected.size)
                        output.writeLong(expected.modified)
                        try {
                            while (true) {
                                val start = input.readLong()
                                val count = input.readInt()
                                check(count in 1..STREAM_BLOCK && start in 0..expected.size - count)
                                beforeReply(start, count)
                                output.writeInt(count)
                                output.write(ByteArray(count) { ((start + it) % 251).toByte() })
                            }
                        } catch (_: IOException) { }
                    }
                    thread { desktop.run() }
                    try { action() } finally { phone.close() }
                    desktop.get(5, TimeUnit.SECONDS)
                    reader.join(5000)
                    assertFalse(reader.isAlive)
                }
            }
        }
    }

    private fun launchMovie() {
        rule.onNodeWithText(movie.name).performClick()
    }

    @Test fun builtInStartsTheSelectedRangeBeforeTheDecoderAndSharesItWithTheFirstRead() {
        val requested = CountDownLatch(1)
        val requests = AtomicInteger()
        withDesktop(true, beforeReply = { offset, count ->
            assertEquals(STREAM_BLOCK, count)
            assertEquals(0L, offset)
            requests.incrementAndGet()
            requested.countDown()
        }) {
            val session = checkNotNull(VideoPlayback.play(app, peer, movie, AppChoice(null, false, builtIn = true)))
            try {
                assertTrue(requested.await(3, TimeUnit.SECONDS))
                assertNull(VideoPlayback.active.value)
                session.openDataSource().use { source ->
                    val bytes = ByteArray(16)
                    assertEquals(bytes.size, source.readAt(0, bytes, 0, bytes.size))
                    assertArrayEquals(ByteArray(bytes.size) { it.toByte() }, bytes)
                    assertEquals(1, requests.get())
                    assertSame(session, VideoPlayback.active.value)
                    val events = businessEvents(LogEvent.STREAM)
                    assertEquals(listOf("select", "channel", "stream_header", "first_range", "first_read"),
                        events.map { it.getString("Stage") })
                    assertEquals(1, events.distinctBy { it.getInt("Task") }.size)
                    assertTrue(events.drop(1).map { it.getLong("ElapsedMS") }.zipWithNext().all { (a, b) -> a <= b })
                    session.queue.checkpoint(LanStage.PREPARED)
                    session.queue.checkpoint(LanStage.FIRST_FRAME)
                    val after = businessEvents(LogEvent.STREAM)
                    val prepared = after.single { it.optString("Stage") == "prepared" }
                    val firstFrame = after.single { it.optString("Stage") == "first_frame" }
                    assertEquals(1, prepared.optInt("Count"))
                    assertEquals(STREAM_BLOCK.toLong(), prepared.optLong("SizeBucket"))
                    assertEquals(1, firstFrame.optInt("Count"))
                    assertEquals(STREAM_BLOCK.toLong(), firstFrame.optLong("SizeBucket"))
                }
            } finally { session.close() }
        }
    }

    @Test fun inProcessSourceHonorsBoundsLongPositionsReaderLifetimeAndRevocation() {
        val far = (4L shl 30) + 23
        val seekBytes = AtomicInteger()
        withDesktop(true, beforeReply = { offset, length -> if (offset > 0) seekBytes.set(length) }) {
            val session = checkNotNull(VideoPlayback.play(app, peer, movie, AppChoice(null, false, builtIn = true)))
            val source = session.openDataSource()
            val other = session.openDataSource()
            val bytes = ByteArray(16) { -1 }
            try {
                assertEquals(movie.size, source.size)
                assertEquals(0, source.readAt(movie.size, bytes, bytes.size, 0))
                assertEquals(-1, source.readAt(movie.size, bytes, 0, 1))
                assertEquals(-1, source.readAt(Long.MAX_VALUE, bytes, 0, 1))
                assertThrows(IOException::class.java) { source.readAt(-1, bytes, 0, 0) }
                assertThrows(IOException::class.java) { source.readAt(0, bytes, -1, 1) }
                assertThrows(IOException::class.java) { source.readAt(0, bytes, 0, -1) }
                assertThrows(IOException::class.java) { source.readAt(0, bytes, Int.MAX_VALUE, 2) }
                assertThrows(IOException::class.java) { source.readAt(0, bytes, 1, bytes.size) }
                assertNull(VideoPlayback.active.value)
                assertEquals(8, source.readAt(0, bytes, 4, 8))
                assertArrayEquals(ByteArray(bytes.size) { if (it in 4..11) (it - 4).toByte() else -1 }, bytes)
                session.queue.markStarted()
                assertEquals(bytes.size, source.readAt(far, bytes, 0, bytes.size))
                assertArrayEquals(ByteArray(bytes.size) { ((far + it) % 251).toByte() }, bytes)
                assertTrue(seekBytes.get() in 1 until SMALL_FRAME)
                assertEquals(1, other.readAt(movie.size - 1, bytes, 0, bytes.size))
                source.close()
                source.close()
                assertThrows(IOException::class.java) { source.size }
                assertThrows(IOException::class.java) { source.readAt(0, bytes, 0, 0) }
                assertSame(session, VideoPlayback.active.value)
                Computers.remove(app, peer.pin)
                assertThrows(IOException::class.java) { other.size }
                assertThrows(IOException::class.java) { other.readAt(0, bytes, 0, 1) }
                assertThrows(IOException::class.java) { session.openDataSource() }
            } finally { source.close(); other.close(); session.close() }
        }
    }

    @Test fun concurrentCachedReadAndCloseDoNotWaitForAnotherReadOnTheSameSource() {
        val pending = CountDownLatch(1)
        val resume = CountDownLatch(1)
        withDesktop(true, beforeReply = { offset, _ ->
            if (offset > 0) {
                pending.countDown()
                check(resume.await(8, TimeUnit.SECONDS))
            }
        }) {
            val session = checkNotNull(VideoPlayback.play(app, peer, movie, AppChoice(null, false, builtIn = true)))
            val source = session.openDataSource()
            try {
                assertEquals(1, source.readAt(0, ByteArray(1), 0, 1))
                val cold = FutureTask { assertThrows(IOException::class.java) {
                    source.readAt(4L shl 30, ByteArray(1), 0, 1)
                } }
                thread { cold.run() }
                assertTrue(pending.await(3, TimeUnit.SECONDS))
                val hot = FutureTask {
                    val bytes = ByteArray(2)
                    assertEquals(1, source.readAt(1, bytes, 1, 1))
                    assertArrayEquals(byteArrayOf(0, 1), bytes)
                    source.close()
                }
                thread { hot.run() }
                hot.get(2, TimeUnit.SECONDS)
                assertSame(session, VideoPlayback.standby.value)
                resume.countDown()
                cold.get(3, TimeUnit.SECONDS)
                assertFalse(session.queue.ended.isCompleted)
                assertNull(VideoPlayback.active.value)
            } finally { resume.countDown(); source.close(); session.close() }
        }
    }

    @Test fun builtInCanClaimTheReplacementWhenTheStandbyRetiresDuringTheOffer() {
        withDesktop(true) {
            withDesktop(true, dropOffer = true) {
                val session = checkNotNull(VideoPlayback.play(app, peer, movie, AppChoice(null, false, builtIn = true)))
                val fd = session.acquire()
                try {
                    assertEquals(1, fd.onRead(0, 1, ByteArray(1)))
                    assertSame(session, VideoPlayback.active.value)
                } finally { fd.onRelease(); session.close() }
            }
        }
    }

    @Test fun rejectedBuiltInStreamDoesNotTryAnotherStandby() {
        withDesktop(null) {
            withDesktop(false) {
                val session = checkNotNull(VideoPlayback.play(app, peer, movie, AppChoice(null, false, builtIn = true)))
                rule.waitUntil(3000) { session.queue.ended.isCompleted }
                assertNull(VideoPlayback.find(session.uri))
                assertFalse(businessEvents(LogEvent.STREAM).any { it.optString("Reason") == "retry" })
            }
        }
    }

    @Test fun switchingCancelsBlockedStartupWithoutWaitingForTheOldRange() {
        val pending = CountDownLatch(1)
        val release = CountDownLatch(1)
        val next = movie.copy(id = "next", name = "Second.mp4")
        val choice = AppChoice(null, false, builtIn = true)
        withDesktop(true, beforeReply = { _, _ ->
            pending.countDown()
            check(release.await(8, TimeUnit.SECONDS))
        }) {
            val old = checkNotNull(VideoPlayback.play(app, peer, movie, choice))
            try {
                assertTrue(pending.await(3, TimeUnit.SECONDS))
                withDesktop(true, next) {
                    val selected = checkNotNull(VideoPlayback.play(app, peer, next, choice))
                    val fd = selected.acquire()
                    try {
                        assertTrue(old.queue.ended.isCompleted)
                        assertNull(VideoPlayback.find(old.uri))
                        assertEquals(1, fd.onRead(0, 1, ByteArray(1)))
                        assertSame(selected, VideoPlayback.active.value)
                    } finally { fd.onRelease(); selected.close() }
                }
            } finally { release.countDown(); old.close() }
        }
    }

    @Test fun builtInSessionSurvivesResumeWhilePreparingAndRechecksAccessOnSeek() {
        withDesktop(true) {
            val session = checkNotNull(VideoPlayback.play(app, peer, movie, AppChoice(null, false, builtIn = true)))
            assertNull(shadowOf(app).peekNextStartedActivity())
            VideoPlayback.returnedToApp()
            ShadowSystemClock.advanceBy(Duration.ofSeconds(3))
            assertSame(session, VideoPlayback.find(session.uri))
            val fd = session.acquire()
            try {
                val bytes = ByteArray(16)
                val offset = movie.size - bytes.size
                assertEquals(bytes.size, fd.onRead(offset, bytes.size, bytes))
                assertArrayEquals(ByteArray(bytes.size) { ((offset + it) % 251).toByte() }, bytes)
                Computers.remove(app, peer.pin)
                assertNull(VideoPlayback.find(session.uri))
                assertThrows(ErrnoException::class.java) { fd.onRead(offset, bytes.size, bytes) }
                rule.waitUntil(5000) { session.queue.ended.isCompleted }
            } finally { fd.onRelease() }
        }
    }

    @Test fun clickLaunchesViewerAndSeekReadsOnlyTheSelectedFile() {
        rule.onNode(isToggleable()).performClick()
        rule.onNodeWithText(tr(R.string.download_selection, 1), substring = true).assertExists()
        assertNull(VideoPlayback.active.value)
        rule.onNodeWithText(tr(R.string.deselect)).performClick()
        withDesktop(true) {
            launchMovie()
            rule.waitUntil(6000) { shadowOf(app).peekNextStartedActivity() != null }
            val request = shadowOf(app).nextStartedActivity
            val session = checkNotNull(VideoPlayback.find(request.data!!))
            assertNull(VideoPlayback.active.value)
            rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
            assertEquals(Intent.ACTION_VIEW, request.action)
            assertEquals("video/x-matroska", request.type)
            assertEquals("content", request.scheme)
            assertEquals(session.uri, request.data)
            assertEquals(session.uri, request.clipData!!.getItemAt(0).uri)
            assertFalse(session.uri.toString().contains(movie.id))
            assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, request.flags)
            val provider = VideoProvider()
            assertEquals(request.type, provider.getType(session.uri))
            val bad = session.uri.buildUpon().appendPath("other").build()
            assertNull(provider.query(bad, null, null, null, null))
            assertThrows(FileNotFoundException::class.java) { provider.openFile(bad, "r") }
            assertThrows(SecurityException::class.java) { provider.openFile(session.uri, "rw") }
            provider.query(session.uri, null, null, null, null)!!.use {
                assertTrue(it.moveToFirst())
                assertEquals(movie.size, it.getLong(it.getColumnIndexOrThrow(OpenableColumns.SIZE)))
                assertEquals(movie.name, it.getString(it.getColumnIndexOrThrow(OpenableColumns.DISPLAY_NAME)))
            }
            val probe = session.acquire()
            assertEquals(movie.size, probe.onGetSize())
            probe.onRelease()
            assertNull(VideoPlayback.active.value)
            assertTrue(peer.pin in Outbox.ready.value)
            val fd = session.acquire()
            for (offset in listOf(0L, STREAM_BLOCK - 4L, movie.size - 20, 107L, movie.size)) {
                val bytes = ByteArray(64)
                val n = fd.onRead(offset, bytes.size, bytes)
                assertEquals(minOf(64L, movie.size - offset).toInt(), n)
                assertArrayEquals(ByteArray(n) { ((offset + it) % 251).toByte() }, bytes.copyOf(n))
            }
            assertSame(session, VideoPlayback.active.value)
            VideoPlayback.returnedToApp()
            rule.onNodeWithContentDescription(tr(R.string.switch_player)).assertIsDisplayed()
            rule.onNodeWithContentDescription(tr(R.string.stop_streaming)).performClick()
            assertNull(provider.getType(session.uri))
            assertThrows(ErrnoException::class.java) { fd.onRead(0, 1, ByteArray(1)) }
            fd.onRelease()
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun previewStreamMenuKeepsTitleAndCoverInPlaceAcrossPlaybackStates() {
        rule.previewVideo(movie.name)
        val close = rule.onNodeWithContentDescription(tr(R.string.close_preview))
        val play = rule.onNodeWithContentDescription(tr(R.string.play_named, movie.name))
        fun positions() = rule.onAllNodesWithText(movie.name).fetchSemanticsNodes().map { it.boundsInRoot } +
            listOf(close.assertIsDisplayed().fetchSemanticsNode().boundsInRoot,
                play.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
        val initial = positions()
        val active = rule.onNodeWithContentDescription(tr(R.string.streaming))
        val idle = rule.onNodeWithContentDescription(tr(R.string.stream_standby))
        play.performClick()
        val session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
        active.assertDoesNotExist()
        idle.assertDoesNotExist()
        VideoPlayback.reading(session, true)
        val icon = active.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        assertTrue(close.fetchSemanticsNode().boundsInRoot.right <= icon.left)
        assertEquals(initial, positions())
        VideoPlayback.reading(session, false)
        assertEquals(icon, idle.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
        assertEquals(initial, positions())
        VideoPlayback.reading(session, true)
        assertEquals(icon, active.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
        active.performClick()
        rule.onNodeWithText(tr(R.string.stop_streaming)).performClick()
        active.assertDoesNotExist()
        idle.assertDoesNotExist()
        assertEquals(initial, positions())
    }

    @Test fun previewMenuControlsTheStreamEvenWhenViewingAnotherFile() {
        val player = app.installPlayer("other", "其他播放器")
        rule.previewVideo(movie.name)
        val other = movie.copy(id = "another", name = "另一个视频.mkv")
        lateinit var view: Intent
        val context = object : ContextWrapper(app) {
            override fun startActivity(intent: Intent) { view = intent }
        }
        VideoPlayback.play(context, peer, other)
        val session = checkNotNull(VideoPlayback.find(view.data!!))
        VideoPlayback.reading(session, true)
        rule.onNodeWithText(other.name).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.streaming)).performClick()
        rule.onNodeWithText(other.name).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.switch_player)).performClick()
        rule.onNodeWithText("其他播放器").performClick()
        rule.onNodeWithText(tr(R.string.open_once)).performClick()
        val request = shadowOf(app).nextStartedActivity
        assertEquals(player, request.component)
        val switched = checkNotNull(VideoPlayback.find(request.data!!))
        assertEquals(other, switched.item)
        VideoPlayback.reading(switched, true)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        rule.onNodeWithText(other.name).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.stop_streaming)).performClick()
        assertNull(VideoPlayback.active.value)
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun streamNamesKeepOneLineAndNeverMoveActionsOrFileGrid() {
        lateinit var request: Intent
        val context = object : ContextWrapper(app) {
            override fun startActivity(intent: Intent) { request = intent }
        }
        fun grid() = rule.onNodeWithTag("folder-items").fetchSemanticsNode().boundsInRoot
        val initial = grid()
        fun stream(name: String, truncated: Boolean): VideoSession {
            VideoPlayback.play(context, peer, movie.copy(name = name))
            val session = checkNotNull(VideoPlayback.find(request.data!!))
            VideoPlayback.reading(session, true)
            val layouts = mutableListOf<TextLayoutResult>()
            rule.onNodeWithText(name).assertIsDisplayed()
                .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
            assertEquals(1, layouts.single().lineCount)
            assertEquals(truncated, layouts.single().isLineEllipsized(0))
            return session
        }
        fun positions() = listOf(grid(),
            rule.onNodeWithContentDescription(tr(R.string.switch_player)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot,
            rule.onNodeWithContentDescription(tr(R.string.stop_streaming)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
        stream("A.mp4", false)
        val short = positions()
        assertEquals(56f, short.first().top - initial.top)
        val long = "旅行记录 🎬 ".repeat(20) + ".mp4"
        val session = stream(long, true)
        assertEquals(short, positions())
        VideoPlayback.reading(session, false)
        rule.onNodeWithText(long).assertDoesNotExist()
        assertEquals(initial, grid())
        rule.onNodeWithContentDescription(tr(R.string.stream_standby)).performClick()
        rule.onNodeWithText(long).assertIsDisplayed()
        assertEquals(initial, grid())
        VideoPlayback.reading(session, true)
        rule.onNodeWithContentDescription(tr(R.string.stream_standby)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.stop_streaming)).assertDoesNotExist()
        assertEquals(short, positions())
        stream("B.mp4", false)
        assertEquals(short, positions())
        rule.onNodeWithContentDescription(tr(R.string.stop_streaming)).performClick()
        assertEquals(initial, grid())
    }

    @Test fun playlistSwitchesOnReadAndLateCallbacksCannotStealTheChannel() {
        val mx = app.installPlayer("mx", "MX", pkg = "com.mxtech.videoplayer.pro")
        val next = movie.copy(id = "nextHandle", name = "电影 02.mp4", size = 77331)
        val caller = object : ContextWrapper(app) {
            lateinit var view: Intent
            override fun startActivity(intent: Intent) { view = intent }
        }
        VideoPlayback.play(caller, peer, movie, choice = AppChoice(mx, false), neighbors = listOf(movie, next))
        val first = checkNotNull(VideoPlayback.find(caller.view.data!!))
        val second = checkNotNull(VideoPlayback.find(caller.view.clipData!!.getItemAt(1).uri))
        withDesktop(true) {
            val old = first.acquire()
            assertEquals(16, old.onRead(0, 16, ByteArray(16)))
            val fd = second.acquire()
            assertEquals(next.size, fd.onGetSize())
            assertEquals(0, fd.onRead(next.size, 1, ByteArray(1)))
            assertSame(first, VideoPlayback.active.value)
            withDesktop(true, next) {
                assertEquals(16, fd.onRead(0, 16, ByteArray(16)))
                assertThrows(ErrnoException::class.java) { old.onRead(0, 1, ByteArray(1)) }
                old.onRelease()
                assertSame(second, VideoPlayback.active.value)
                fd.onRelease()
                assertSame(second, VideoPlayback.standby.value)
                ShadowSystemClock.advanceBy(Duration.ofMinutes(2))
                withDesktop(true) {
                    val back = checkNotNull(VideoPlayback.find(first.uri)).acquire()
                    assertEquals(16, back.onRead(0, 16, ByteArray(16)))
                    assertSame(first, VideoPlayback.active.value)
                    first.close()
                    assertNull(VideoPlayback.find(first.uri))
                    assertNull(VideoPlayback.find(second.uri))
                    assertThrows(ErrnoException::class.java) { back.onRead(0, 1, ByteArray(1)) }
                    back.onRelease()
                }
            }
        }
    }

    @Test fun unansweredOrDeniedSystemPromptNeverStartsStreaming() {
        withDesktop(null) {
            launchMovie()
            val uri = checkNotNull(shadowOf(app).nextStartedActivity.data)
            val session = checkNotNull(VideoPlayback.find(uri))
            val options = Bundle().apply { putParcelable(ContentResolver.EXTRA_SIZE, Point(80, 80)) }
            assertThrows(FileNotFoundException::class.java) {
                VideoProvider().openTypedAssetFile(uri, "image/*", options, null)
            }
            val handles = List(8) { session.acquire() }
            assertThrows(FileNotFoundException::class.java) { session.acquire() }
            handles.drop(1).forEach { it.onRelease() }
            val probe = handles.first()
            assertEquals(movie.size, probe.onGetSize())
            assertEquals(0, probe.onRead(0, 0, ByteArray(0)))
            assertEquals(0, probe.onRead(movie.size, 1, ByteArray(1)))
            probe.onRelease()
            assertNull(VideoPlayback.active.value)
            assertTrue(peer.pin in Outbox.ready.value)
            rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.stream_standby)).assertDoesNotExist()
            VideoPlayback.returnedToApp()
            ShadowSystemClock.advanceBy(Duration.ofSeconds(3))
            assertNull(VideoPlayback.find(uri))
            VideoPlayback.returnedToApp()
            assertFalse(VideoPlayback.opening.value)
            assertTrue(peer.pin in Outbox.ready.value)
        }
    }

    @Test fun previewChoosesAndChangesDefaultPlayerWithoutChangingItForOneOffPlayback() {
        val first = app.installPlayer("first", "播放器甲")
        val second = app.installPlayer("second", "播放器乙")
        app.installPlayer("mp4only", "仅支持 MP4", "video/mp4")
        rule.runOnIdle { FolderDisplay(choosePlayer = true).save(app) }
        rule.previewVideo(movie.name)
        fun pick(label: String, action: String): Intent {
            rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
            rule.onNodeWithText("仅支持 MP4").assertDoesNotExist()
            rule.onNodeWithText(label).performScrollTo().performClick().assertIsSelected()
            assertNull(shadowOf(app).peekNextStartedActivity())
            rule.onNodeWithText(action).performClick()
            rule.waitForIdle()
            return checkNotNull(shadowOf(app).nextStartedActivity)
        }
        fun play(): Intent {
            rule.onNodeWithContentDescription(tr(R.string.play_named, movie.name)).performClick()
            return checkNotNull(shadowOf(app).nextStartedActivity)
        }
        val request = pick("播放器甲", tr(R.string.set_default_app))
        assertEquals(first, request.component)
        assertEquals(Intent.ACTION_VIEW, request.action)
        assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, request.flags)
        assertEquals(request.data, request.clipData!!.getItemAt(0).uri)
        assertFalse(app.folderDisplay.getBoolean("choosePlayer", true))
        assertEquals(first, play().component)
        assertEquals(second, pick("播放器乙", tr(R.string.open_once)).component)
        assertEquals(first, play().component)
        assertEquals(second, pick("播放器乙", tr(R.string.set_default_app)).component)
        assertEquals(second, play().component)
        rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
        rule.onNodeWithText("播放器乙").assertIsSelected()
        rule.onNodeWithText("播放器甲").performClick()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertEquals(second, play().component)
        shadowOf(app.packageManager).removeActivity(second)
        assertNull(play().component)
        assertNull(pick(tr(R.string.system_default), tr(R.string.set_default_app)).component)
        assertFalse(app.folderDisplay.contains("videoPlayer"))
    }

    @Test fun chooserOverridesDefaultAndReplacesTheGrantWithoutOpeningTheChannel() {
        val target = app.installPlayer("viewer", "播放视频")
        withDesktop(null) {
            launchMovie()
            val original = shadowOf(app).nextStartedActivity
            assertEquals(Intent.ACTION_VIEW, original.action)
            rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.more_actions, movie.name)).performClick()
            rule.onNodeWithText(tr(R.string.open_with)).performClick()
            rule.onNodeWithText("播放视频").performClick()
            assertNotNull(VideoPlayback.find(original.data!!))
            assertNull(shadowOf(app).peekNextStartedActivity())
            rule.onNodeWithText(tr(R.string.open_once)).performClick()
            val view = shadowOf(app).nextStartedActivity
            assertEquals(target, view.component)
            assertEquals(Intent.ACTION_VIEW, view.action)
            assertEquals("video/x-matroska", view.type)
            assertNotEquals(original.data, view.data)
            assertNull(VideoPlayback.find(original.data!!))
            assertNotNull(VideoPlayback.find(view.data!!))
            assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, view.flags)
            assertEquals(1, view.clipData!!.itemCount)
            assertEquals(view.data, view.clipData!!.getItemAt(0).uri)
            assertNull(VideoPlayback.active.value)
            Bridge.stopped()
            assertNull(VideoPlayback.find(view.data!!))
            assertFalse(VideoPlayback.opening.value)
        }
    }

    @Test fun startupFailureExpiredAndRevokedPendingIntentsLeaveNoChannel() {
        val missing = object : ContextWrapper(app) {
            override fun startActivity(intent: Intent) { throw ActivityNotFoundException() }
        }
        assertThrows(ActivityNotFoundException::class.java) { VideoPlayback.play(missing, peer, movie) }
        assertFalse(VideoPlayback.opening.value)
        withDesktop(null) {
            launchMovie()
            val expired = shadowOf(app).nextStartedActivity.data!!
            ShadowSystemClock.advanceBy(Duration.ofSeconds(61))
            assertNull(VideoPlayback.find(expired))
            launchMovie()
            val revoked = shadowOf(app).nextStartedActivity.data!!
            assertNotNull(VideoPlayback.find(revoked))
            Computers.remove(app, peer.pin)
            assertNull(VideoPlayback.find(revoked))
            assertNull(VideoPlayback.active.value)
        }
    }

    @Test fun remoteRejectionIsReportedOnFirstReadWithoutAnnouncingAStream() {
        withDesktop(false) {
            launchMovie()
            val uri = shadowOf(app).nextStartedActivity.data!!
            val probe = checkNotNull(VideoPlayback.find(uri)).acquire()
            assertThrows(ErrnoException::class.java) { probe.onRead(0, 1, ByteArray(1)) }
            probe.onRelease()
            rule.waitUntil(6000) {
                rule.onAllNodesWithText("共享已失效", substring = true).fetchSemanticsNodes().isNotEmpty()
            }
            assertNull(VideoPlayback.active.value)
            assertNull(VideoPlayback.find(uri))
            val failed = businessEvents(LogEvent.STREAM).single { it.optString("Reason") == "read_failed" }
            assertEquals("read", failed.getString("Stage"))
            assertEquals("failed", failed.getString("Status"))
            rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
        }
    }

    @Test fun stopWhileTheFirstRangeIsPendingDoesNotAnnouncePlaybackOrLeaveAReader() {
        val requested = CountDownLatch(1)
        val released = CountDownLatch(1)
        withDesktop(true, beforeReply = { _, _ ->
            requested.countDown()
            check(released.await(8, TimeUnit.SECONDS))
        }) {
            try {
                launchMovie()
                val uri = shadowOf(app).nextStartedActivity.data!!
                val callback = checkNotNull(VideoPlayback.find(uri)).acquire()
                val blocked = FutureTask { assertThrows(ErrnoException::class.java) {
                    callback.onRead(0, 16, ByteArray(16))
                } }
                thread { blocked.run() }
                assertTrue(requested.await(4, TimeUnit.SECONDS))
                assertNull(VideoPlayback.active.value)
                rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
                rule.onNodeWithContentDescription(tr(R.string.stream_standby)).assertDoesNotExist()
                VideoPlayback.stop()
                blocked.get(3, TimeUnit.SECONDS)
                callback.onRelease()
                assertNull(VideoPlayback.find(uri))
                assertFalse(VideoPlayback.opening.value)
            } finally { released.countDown() }
        }
    }

    @Test fun backgroundPlayerReopensWarmLinkAfterEightSecondsWithoutAnotherFetch() {
        val requests = AtomicInteger()
        withDesktop(true, beforeReply = { _, _ -> requests.incrementAndGet() }) {
            launchMovie()
            val uri = shadowOf(app).nextStartedActivity.data!!
            val session = checkNotNull(VideoPlayback.find(uri))
            val first = session.acquire()
            assertEquals(16, first.onRead(0, 16, ByteArray(16)))
            first.onRelease()
            assertNull(VideoPlayback.active.value)
            assertSame(session, VideoPlayback.standby.value)
            app.onTrimMemory(ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN)
            ShadowSystemClock.advanceBy(Duration.ofMinutes(4))
            val resumed = checkNotNull(VideoPlayback.find(uri)).acquire()
            assertEquals(16, resumed.onRead(0, 16, ByteArray(16)))
            assertSame(session, VideoPlayback.active.value)
            assertNull(VideoPlayback.standby.value)
            assertEquals(1, requests.get())
            resumed.onRelease()
            ShadowSystemClock.advanceBy(Duration.ofMinutes(2))
            VideoPlayback.returnedToApp()
            assertTrue(peer.pin in Outbox.folderPeers.value)
            rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.stream_standby)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.stream_standby)).performClick()
            rule.onNodeWithText(tr(R.string.stream_standby)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.switch_player)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.stop_streaming)).performClick()
            rule.onNodeWithContentDescription(tr(R.string.stream_standby)).assertDoesNotExist()
            assertNull(VideoPlayback.find(uri))
            assertNull(VideoPlayback.standby.value)
        }
    }

    @Test fun fiveMinutesReturnsTheChannelAndColdReopenFetchesTheSameOffsetAgain() {
        lateinit var session: VideoSession
        val offset = (4L shl 30) + 23
        val bytes = ByteArray(16)
        withDesktop(true) {
            launchMovie()
            session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            val fd = session.acquire()
            assertEquals(16, fd.onRead(offset, 16, bytes))
            fd.onRelease()
            ShadowSystemClock.advanceBy(Duration.ofMinutes(5))
            VideoPlayback.returnedToApp()
            rule.waitUntil(5000) { peer.pin !in Outbox.folderPeers.value }
            assertFalse(VideoPlayback.opening.value)
            assertSame(session, VideoPlayback.standby.value)
        }
        ShadowSystemClock.advanceBy(Duration.ofMinutes(24))
        withDesktop(true) {
            val resumed = checkNotNull(VideoPlayback.find(session.uri)).acquire()
            assertEquals(movie.size, resumed.onGetSize())
            assertTrue(peer.pin in Outbox.ready.value)
            val actual = ByteArray(16)
            assertEquals(16, resumed.onRead(offset, 16, actual))
            assertArrayEquals(bytes, actual)
            assertSame(session, VideoPlayback.active.value)
            resumed.onRelease()
            ShadowSystemClock.advanceBy(Duration.ofMinutes(2))
            assertSame(session, VideoPlayback.find(session.uri))
            VideoPlayback.yieldIfReleased(peer.pin)
            rule.waitUntil(5000) { peer.pin !in Outbox.folderPeers.value }
            assertSame(session, VideoPlayback.find(session.uri))
            Computers.remove(app, peer.pin)
            assertNull(VideoPlayback.find(session.uri))
        }
    }

    @Test fun memoryPressureDropsIdleCacheButPreservesGrantAndRechecksRemoteAccess() {
        lateinit var session: VideoSession
        withDesktop(true) {
            launchMovie()
            session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            val fd = session.acquire()
            assertEquals(16, fd.onRead(0, 16, ByteArray(16)))
            fd.onRelease()
            app.onTrimMemory(ComponentCallbacks2.TRIM_MEMORY_BACKGROUND)
            rule.waitUntil(5000) { peer.pin !in Outbox.folderPeers.value }
            assertSame(session, VideoPlayback.find(session.uri))
        }
        withDesktop(false) {
            val fd = session.acquire()
            assertThrows(ErrnoException::class.java) { fd.onRead(0, 16, ByteArray(16)) }
            assertNull(VideoPlayback.find(session.uri))
            fd.onRelease()
        }
    }

    @Test fun sleepingPastTheWarmDeadlineRevalidatesEvenOnTheOriginalDescriptor() {
        withDesktop(true) {
            launchMovie()
            val session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            val fd = session.acquire()
            assertEquals(16, fd.onRead(0, 16, ByteArray(16)))
            ShadowSystemClock.advanceBy(Duration.ofMinutes(6))
            withDesktop(false) {
                assertThrows(ErrnoException::class.java) { fd.onRead(0, 16, ByteArray(16)) }
                assertNull(VideoPlayback.find(session.uri))
                fd.onRelease()
            }
        }
    }

    @Test fun oldDescriptorReleaseDoesNotStopANewReaderAfterIdleEviction() {
        lateinit var session: VideoSession
        lateinit var old: android.os.ProxyFileDescriptorCallback
        withDesktop(true) {
            launchMovie()
            session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            old = session.acquire()
            assertEquals(16, old.onRead(0, 16, ByteArray(16)))
            ShadowSystemClock.advanceBy(Duration.ofMinutes(5))
            VideoPlayback.returnedToApp()
            assertNull(VideoPlayback.active.value)
            assertSame(session, VideoPlayback.standby.value)
        }
        withDesktop(true) {
            val new = session.acquire()
            assertEquals(16, new.onRead(0, 16, ByteArray(16)))
            old.onRelease()
            VideoPlayback.yieldIfReleased(peer.pin)
            assertSame(session, VideoPlayback.active.value)
            new.onRelease()
            assertSame(session, VideoPlayback.standby.value)
        }
    }

    @Test fun stalledViewerCannotKeepItsGrantOrReadCachedBytesForever() {
        withDesktop(true) {
            launchMovie()
            val uri = shadowOf(app).nextStartedActivity.data!!
            val callback = checkNotNull(VideoPlayback.find(uri)).acquire()
            assertEquals(16, callback.onRead(0, 16, ByteArray(16)))
            ShadowSystemClock.advanceBy(Duration.ofMinutes(29))
            VideoPlayback.returnedToApp()
            assertEquals(movie.size, callback.onGetSize())
            assertEquals(0, callback.onRead(movie.size, 1, ByteArray(1)))
            ShadowSystemClock.advanceBy(Duration.ofMinutes(1))
            VideoPlayback.returnedToApp()
            assertNull(VideoPlayback.active.value)
            assertNull(VideoPlayback.standby.value)
            assertNull(VideoPlayback.find(uri))
            assertThrows(ErrnoException::class.java) { callback.onRead(0, 16, ByteArray(16)) }
            assertThrows(ErrnoException::class.java) { callback.onGetSize() }
            callback.onRelease()
        }
    }

    @Test fun documentCanReopenReadOnlyAndReleasingTheFinalReaderClearsStatusImmediately() {
        for (name in listOf("setup.APK", "update.apks", "update.apkm", "setup.xapk", "bundle.aab"))
            assertNull(movie.copy(name = name).externalType)
        assertNull(root.externalType)
        assertNull(movie.copy(size = 0).externalType)
        val document = FolderItem("doc", "文档.pdf", 128L, 123L)
        assertNotNull(document.externalType)
        val caller = object : ContextWrapper(app) {
            lateinit var launch: Intent
            override fun startActivity(intent: Intent) { launch = intent }
        }
        withDesktop(true, document) {
            val viewer = app.installPlayer("pdf", "阅读器", "application/pdf")
            VideoPlayback.play(caller, peer, document, choice = AppChoice(viewer, false))
            val view = caller.launch
            assertEquals(viewer, view.component)
            assertEquals(document.externalType, view.type)
            val uri = view.data!!
            val session = checkNotNull(VideoPlayback.find(uri))
            val first = session.acquire()
            val metadata = session.acquire()
            assertEquals(8, first.onRead(0, 8, ByteArray(8)))
            assertSame(session, VideoPlayback.active.value)
            first.onRelease()
            first.onRelease()
            assertNull(VideoPlayback.active.value)
            metadata.onRelease()
            val second = session.acquire()
            assertThrows(ErrnoException::class.java) { first.onRead(0, 1, ByteArray(1)) }
            assertEquals(8, second.onRead(9, 8, ByteArray(8)))
            assertSame(session, VideoPlayback.active.value)
            VideoPlayback.yieldIfReleased(peer.pin)
            assertSame(session, VideoPlayback.find(uri))
            second.onRelease()
            assertNull(VideoPlayback.active.value)
            assertNull(VideoPlayback.standby.value)
            ShadowSystemClock.advanceBy(Duration.ofSeconds(8))
            assertNull(VideoPlayback.find(uri))
        }
    }

    @Test fun disconnectRequiresAnotherRemoteGrantEvenForACachedRead() {
        lateinit var session: VideoSession
        lateinit var fd: VideoDescriptor
        withDesktop(true) {
            launchMovie()
            session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            fd = session.acquire()
            assertEquals(16, fd.onRead(0, 16, ByteArray(16)))
        }
        rule.waitUntil(5000) { peer.pin !in Outbox.folderPeers.value }
        try {
            withDesktop(false) {
                val data = ByteArray(16) { 73 }
                assertThrows(ErrnoException::class.java) { fd.onRead(0, data.size, data) }
                assertTrue(data.all { it == 73.toByte() })
                assertNull(VideoPlayback.find(session.uri))
            }
        } finally { fd.onRelease() }
    }

    @Test fun releasingARevokedDescriptorKeepsTheReplacementHandlerAlive() {
        launchMovie()
        val old = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!)).acquire()
        launchMovie()
        val replacement = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!)).acquire()
        val worker = replacement.handler.looper.thread
        try {
            assertSame(worker, old.handler.looper.thread)
            assertThrows(ErrnoException::class.java) { old.onGetSize() }
            old.onRelease()
            val metadata = FutureTask { replacement.onGetSize() }
            check(replacement.handler.post(metadata))
            assertEquals(movie.size, metadata.get(2, TimeUnit.SECONDS))
        } finally {
            old.onRelease()
            replacement.onRelease()
            VideoPlayback.stop()
        }
        worker.join(3000)
        assertFalse(worker.isAlive)
    }

    @Test fun reconnectReusesTheDescriptorAndTrustRemovalBlocksCachedReads() {
        lateinit var session: VideoSession
        lateinit var fd: android.os.ProxyFileDescriptorCallback
        withDesktop(true) {
            launchMovie()
            rule.waitUntil(6000) { shadowOf(app).peekNextStartedActivity() != null }
            session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            fd = session.acquire()
            assertEquals(8, fd.onRead(0, 8, ByteArray(8)))
        }
        withDesktop(true) {
            val bytes = ByteArray(12)
            val offset = movie.size - bytes.size
            assertEquals(12, fd.onRead(offset, bytes.size, bytes))
            assertArrayEquals(ByteArray(12) { ((offset + it) % 251).toByte() }, bytes)
            assertSame(session, VideoPlayback.active.value)
            Computers.remove(app, peer.pin)
            assertThrows(ErrnoException::class.java) { fd.onRead(offset, bytes.size, bytes) }
            fd.onRelease()
            assertNull(VideoPlayback.find(session.uri))
        }
    }

    @Test fun benchmarkCallback() {
        Assume.assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val requests = AtomicInteger()
        val scheduled = ArrayBlockingQueue<Long>(1)
        val network = StreamNetwork(100, 10)
        val targets = 2L shl 30
        val probes = 4L shl 30
        withDesktop(true, beforeReply = { at, size ->
            requests.incrementAndGet()
            if (at >= targets) {
                val frame = network.schedule(System.nanoTime(), at, size)
                if (at >= probes) scheduled.add(at)
                while (true) {
                    val left = frame.end - System.nanoTime()
                    if (left <= 0L) break
                    LockSupport.parkNanos(left)
                }
            }
        }) {
            launchMovie()
            val session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            val fd = session.acquire()
            val other = session.acquire()
            val data = ByteArray(32 * 1024)
            val prior = ByteArray(data.size)
            var probe = probes
            fun measure(label: String, count: Int, length: Int, queued: Boolean = false, at: (Int) -> Long) {
                val queue = LongArray(count)
                val callback = LongArray(count)
                val total = LongArray(count)
                val initial = requests.get()
                repeat(count) { index ->
                    val offset = at(index)
                    val pending = if (queued) {
                        val previous = probe
                        probe += 1L shl 20
                        val job = FutureTask { other.onRead(previous, prior.size, prior) }
                        check(other.handler.post(job))
                        check(scheduled.poll(3, TimeUnit.SECONDS) == previous)
                        job
                    } else null
                    val start = System.nanoTime()
                    val result = FutureTask {
                        val entered = System.nanoTime()
                        val n = fd.onRead(offset, length, data)
                        val end = System.nanoTime()
                        queue[index] = entered - start
                        callback[index] = end - entered
                        total[index] = end - start
                        check(n == length && data.first() == (offset % 251).toByte() &&
                            data[n - 1] == ((offset + n - 1) % 251).toByte())
                    }
                    check(fd.handler.post(result))
                    result.get(5, TimeUnit.SECONDS)
                    if (pending != null) {
                        check(pending.get() == prior.size)
                        check(prior[0] == ((probe - (1L shl 20)) % 251).toByte())
                    }
                }
                fun stats(times: LongArray): String {
                    times.sort()
                    return listOf(50, 95, 99, 100).joinToString("/") { times[(count * it - 1) / 100].div(1e6).toString() }
                }
                val previousRequests = if (queued) count else 0
                println("callback $label n=$count requests=${requests.get() - initial - previousRequests} " +
                    "prior=$previousRequests p50/95/99/max_ms " +
                    "dispatch=${stats(queue)} onRead=${stats(callback)} total=${stats(total)}")
            }
            try {
                measure("open", 1, 1024) { 0L }
                measure("cold", 100, data.size) { (it + 1L) shl 20 }
                measure("hot", 1000, 4096) { (99L + it % 2) shl 20 }
                assertEquals(101, requests.get())
                measure("queuedCold", 20, data.size, true) { targets + (it.toLong() shl 20) }
                measure("queuedHot", 20, 4096, true) { targets + (19L shl 20) }
                assertEquals(161, requests.get())
            } finally {
                other.onRelease()
                fd.onRelease()
            }
        }
    }

    @Test fun cachedReadAndReleaseOnAnotherDescriptorBypassABlockedFirstRead() {
        val requested = CountDownLatch(1)
        val resume = CountDownLatch(1)
        val far = (4L shl 30) + 9
        val requests = AtomicInteger()
        withDesktop(true, beforeReply = { at, _ ->
            requests.incrementAndGet()
            if (at > 0) {
                requested.countDown()
                check(resume.await(6, TimeUnit.SECONDS))
            }
        }) {
            launchMovie()
            val session = checkNotNull(VideoPlayback.find(shadowOf(app).nextStartedActivity.data!!))
            val probe = session.acquire()
            val player = session.acquire()
            val workers = listOf(probe, player).map { it.handler.looper.thread }
            assertNotSame(workers.first(), workers.last())
            val a = ByteArray(32 * 1024)
            val b = ByteArray(32 * 1024)
            try {
                assertEquals(a.size, probe.onRead(0, a.size, a))
                val cold = FutureTask { player.onRead(far, b.size, b) }
                check(player.handler.post(cold))
                assertTrue(requested.await(3, TimeUnit.SECONDS))
                val hot = FutureTask {
                    val n = probe.onRead(0, a.size, a)
                    probe.onRelease()
                    n
                }
                a.fill(0)
                check(probe.handler.post(hot))
                assertEquals(a.size, hot.get(2, TimeUnit.SECONDS))
                assertArrayEquals(ByteArray(a.size) { (it % 251).toByte() }, a)
                assertFalse(cold.isDone)
                VideoPlayback.yieldIfReleased(peer.pin)
                session.trimMemory()
                assertSame(session, VideoPlayback.active.value)
                resume.countDown()
                assertEquals(b.size, cold.get(3, TimeUnit.SECONDS))
                assertArrayEquals(ByteArray(b.size) { ((far + it) % 251).toByte() }, b)
                assertEquals(2, requests.get())
            } finally {
                resume.countDown()
                probe.onRelease()
                player.onRelease()
                VideoPlayback.stop()
            }
            for (worker in workers) {
                worker.join(3000)
                assertFalse(worker.isAlive)
            }
        }
    }

    private fun tailSender(remote: Computer, listener: ServerSocket, connections: AtomicInteger = AtomicInteger()) =
        object : TailSender {
            override fun send(peer: Computer, plain: Socket) = error("unexpected upload")
            override fun browse(call: FolderCall, plain: Socket) {
                check(call.streaming && call.peer == remote)
                connections.incrementAndGet()
                plain.connect(InetSocketAddress(address, listener.localPort))
                check(Computers.sessions.attach(plain, remote.pin) { true })
                try {
                    call.exchange(plain, "Tailscale", DataInputStream(plain.inputStream),
                        DataOutputStream(plain.outputStream), power) { error("unexpected download") }
                } finally { Computers.sessions.detach(plain) }
            }
        }

    @Test fun builtInPrimesOnlyASmallFrameOnTailscale() {
        for (mode in listOf(RouteMode.TAIL, RouteMode.AUTO)) {
            for (readBeforeConnect in listOf(false, true)) {
                Computers.configure(app, peer.pin, peer.name, TailRoute("100.64.0.7", mode), true)
                val remote = Computers.all.value.single { it.pin == peer.pin }
                ServerSocket(0, 1, address).use { listener ->
                    listener.soTimeout = 5000
                    val tail = tailSender(remote, listener)
                    Outbox.attach(tail)
                    var reader: android.media.MediaDataSource? = null
                    var pendingRead: FutureTask<Int>? = null
                    try {
                        val session = checkNotNull(VideoPlayback.play(app, remote, movie, AppChoice(null, false, builtIn = true)))
                        if (readBeforeConnect) {
                            reader = session.openDataSource()
                            val probe = ByteArray(32)
                            pendingRead = FutureTask { reader.readAt(0, probe, 0, probe.size) }.also { thread { it.run() } }
                        }
                        listener.accept().use { socket ->
                            socket.soTimeout = 5000
                            val input = DataInputStream(socket.inputStream)
                            val output = DataOutputStream(socket.outputStream)
                            assertEquals(STREAM_FILE, input.read())
                            assertEquals(movie.id, String(input.readNBytes(input.readUnsignedByte())))
                            assertEquals(0, input.readInt())
                            output.writeByte(STREAM_FILE)
                            output.writeLong(movie.size)
                            output.writeLong(movie.modified)
                            assertEquals(0L, input.readLong())
                            assertEquals(SMALL_FRAME, input.readInt())
                            if (readBeforeConnect) {
                                output.writeInt(SMALL_FRAME)
                                output.write(ByteArray(SMALL_FRAME) { (it % 251).toByte() })
                                output.flush()
                                assertEquals(32, checkNotNull(pendingRead).get(3, TimeUnit.SECONDS))
                            }
                            session.close()
                        }
                    } finally {
                        reader?.close()
                        VideoPlayback.stop()
                        Outbox.detach(tail)
                    }
                }
            }
        }
    }

    @Test fun tailRouteRetriesOnlyTheInterruptedReadOnTheSameHandle() {
        val route = TailRoute("100.64.0.7", RouteMode.TAIL)
        Computers.configure(app, peer.pin, peer.name, route, true)
        val remote = Computers.all.value.single { it.pin == peer.pin }
        val far = 4L shl 30
        val connections = AtomicInteger()
        ServerSocket(0, 2, address).use { listener ->
            listener.soTimeout = 5000
            val tail = tailSender(remote, listener, connections)
            val server = FutureTask {
                repeat(2) { attempt ->
                    listener.accept().use { socket ->
                        socket.soTimeout = 5000
                        val input = DataInputStream(socket.inputStream)
                        val output = DataOutputStream(socket.outputStream)
                        assertEquals(STREAM_FILE, input.read())
                        assertEquals(movie.id, String(input.readNBytes(input.readUnsignedByte())))
                        assertEquals(0, input.readInt())
                        output.writeByte(STREAM_FILE)
                        output.writeLong(movie.size)
                        output.writeLong(movie.modified)
                        fun reply(at: Long, short: Boolean = false) {
                            assertEquals(at, input.readLong())
                            val length = input.readInt()
                            output.writeInt(length)
                            output.write(ByteArray(if (short) 8192 else length) { ((at + it) % 251).toByte() })
                        }
                        if (attempt == 0) reply(0)
                        reply(far, short = attempt == 0)
                        if (attempt == 1) assertEquals(-1, input.read())
                    }
                }
            }
            Outbox.attach(tail)
            thread { server.run() }
            try {
                val caller = object : ContextWrapper(app) {
                    lateinit var view: Intent
                    override fun startActivity(intent: Intent) { view = intent }
                }
                VideoPlayback.play(caller, remote, movie)
                val fd = checkNotNull(VideoPlayback.find(caller.view.data!!)).acquire()
                val bytes = ByteArray(32 * 1024)
                assertEquals(1, fd.onRead(0, 1, bytes))
                assertEquals(bytes.size, fd.onRead(far, bytes.size, bytes))
                assertArrayEquals(ByteArray(bytes.size) { ((far + it) % 251).toByte() }, bytes)
                assertEquals(2, connections.get())
                fd.onRelease()
                VideoPlayback.stop()
                server.get(4, TimeUnit.SECONDS)
                val rows = businessEvents(LogEvent.STREAM)
                val retry = rows.single { it.optString("Reason") == "retry" }
                val task = rows.filter { it.optInt("Task") == retry.getInt("Task") }
                assertEquals(listOf("begin", "retry", "ok"), task.map { it.getString("Status") })
                assertTrue(task.none { it.toString().contains(movie.name) || it.toString().contains(movie.id) })
            } finally {
                VideoPlayback.stop()
                Outbox.detach(tail)
            }
        }
    }
}
