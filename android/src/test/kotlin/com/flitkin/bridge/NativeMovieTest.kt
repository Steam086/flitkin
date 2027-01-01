package com.flitkin.bridge

import android.app.Application
import android.content.ContentProvider
import android.content.ContentValues
import android.content.Intent
import android.content.pm.ActivityInfo
import android.content.pm.ProviderInfo
import android.content.res.Configuration
import android.graphics.SurfaceTexture
import android.media.AudioManager
import android.media.MediaDataSource
import android.media.MediaPlayer
import android.media.PlaybackParams
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View.MeasureSpec
import androidx.activity.ComponentActivity
import androidx.activity.ComponentDialog
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.dp
import androidx.core.graphics.createBitmap
import androidx.core.view.allViews
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleRegistry
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.util.Collections
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import org.junit.*
import org.junit.Assert.*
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
import org.robolectric.util.ReflectionHelpers

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], shadows = [NativeMovieTest.Player::class], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.LEGACY)
class NativeMovieTest {
    @Implements(MediaPlayer::class)
    class Player : ShadowMediaPlayer() {
        val repeating get() = isLooping()
        @Volatile var source: MediaDataSource? = null
        @Volatile var output: Surface? = null
        @Volatile var beforeRelease: (() -> Unit)? = null
        @Volatile var onDataSource: (() -> Unit)? = null
        @Volatile var onSurface: ((Surface?) -> Unit)? = null
        @Volatile var speed = 1f
        @Volatile var pitch = 1f
        @Volatile var rejectedSpeed: Float? = null

        @Implementation fun setPlaybackParams(params: PlaybackParams) {
            if (params.speed == rejectedSpeed) throw IllegalArgumentException()
            // Android implicitly starts a prepared or paused player at nonzero speed.
            if (state != State.STARTED && params.speed > 0f) start()
            pitch = params.pitch
            speed = params.speed
        }

        @Implementation override fun setDataSource(source: MediaDataSource) {
            this.source = source
            onDataSource?.invoke()
            super.setDataSource(source)
        }

        lateinit var sizeListener: MediaPlayer.OnVideoSizeChangedListener

        @Implementation fun setOnVideoSizeChangedListener(listener: MediaPlayer.OnVideoSizeChangedListener) {
            sizeListener = listener
        }

        @Implementation fun setSurface(surface: Surface?) {
            output = surface
            onSurface?.invoke(surface)
        }

        @Implementation override fun _release() {
            beforeRelease?.invoke()
            super._release()
        }
    }

    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desktop", "Laptop")
    private val root = FolderItem("folder", "Movies", -1, -1)
    private val first = FolderItem("FKT1first", "Coast.mp4", 1234, 5678)
    private val second = first.copy(id = "second", name = "Forest.mp4")
    private val third = first.copy(id = "third", name = "Lake.mp4")
    private lateinit var lifecycle: Lifecycle
    private var configuration by mutableStateOf<Configuration?>(null)
    private var browserEnabled by mutableStateOf(true)
    private val current get() = ReflectionHelpers.getStaticField<VideoQueue?>(VideoPlayback::class.java, "current")?.selected
    @Volatile private var decoder: Player? = null

    @Before fun setup() {
        browserEnabled = true
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        val provider = object : ContentProvider() {
            override fun onCreate() = true
            override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
                error("Built-in playback must not open the provider")
            }
            override fun query(uri: Uri, columns: Array<out String>?, selection: String?, args: Array<out String>?, order: String?) = null
            override fun getType(uri: Uri) = "video/mp4"
            override fun insert(uri: Uri, values: ContentValues?) = error("no writes")
            override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?) = error("no writes")
            override fun delete(uri: Uri, where: String?, args: Array<out String>?) = error("no writes")
        }
        provider.attachInfo(app, ProviderInfo().apply { authority = videoAuthority })
        ShadowContentResolver.registerProviderInternal(videoAuthority, provider)
        ShadowMediaPlayer.setCreateListener { _, shadow -> decoder = shadow as Player }
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(60_000, 0) }
        rule.setContent {
            lifecycle = LocalLifecycleOwner.current.lifecycle
            CompositionLocalProvider(LocalConfiguration provides (configuration ?: LocalConfiguration.current)) {
                BridgeTheme {
                    FolderBrowser(peer, browserEnabled, root, {}, { _, _ -> FolderPage("LAN", listOf(first, second, third)) },
                        loadArtwork = { items, publish -> items.forEach { publish(it, createBitmap(240, 180)) } }) {}
                }
            }
        }
        rule.waitForIdle()
        while (shadowOf(app).nextStartedActivity != null) { }
    }

    @After fun cleanup() {
        Bridge.stopped()
        surface.release()
        texture.release()
        Computers.remove(app, peer.pin)
    }

    private val texture = SurfaceTexture(0)
    // Native graphics has no hardware buffer behind this test texture.
    private val surface = object : Surface(texture) {
        override fun isValid() = !texture.isReleased
    }

    private fun videoView() = ShadowDialog.getLatestDialog().window!!.decorView.allViews.filterIsInstance<SurfaceView>().single()

    private fun createSurface() = rule.runOnIdle {
        val view = videoView()
        val holder = shadowOf(view).fakeSurfaceHolder
        val output = object : SurfaceHolder by holder {
            override fun getSurface() = this@NativeMovieTest.surface
        }
        holder.callbacks.forEach { it.surfaceCreated(output) }
    }

    private fun reportVideoSize(width: Int, height: Int, firstFrame: Boolean = false) {
        val player = checkNotNull(decoder)
        val reported = CountDownLatch(1)
        player.postEvent { media, _ ->
            player.sizeListener.onVideoSizeChanged(media, width, height)
            if (firstFrame) player.invokeInfoListener(MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START, 0)
            reported.countDown()
        }
        rule.waitUntil(3000) { reported.count == 0L }
    }

    private fun assertOrientation(expected: Int) = rule.runOnIdle {
        assertEquals(expected, rule.activity.requestedOrientation)
    }

    private fun play() {
        rule.onNodeWithText(first.name).performClick()
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
        createSurface()
        rule.waitUntil(5000) { decoder?.state == ShadowMediaPlayer.State.STARTED }
        assertNull(shadowOf(app).peekNextStartedActivity())
        assertEquals(first, current?.item)
    }

    @Test fun tappingVideoPlaysDirectlyAndClosingReturnsToTheFolder() {
        play()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
        rule.onNodeWithText(first.name).assertIsDisplayed()
        assertNull(current)
    }

    private fun assertBackReturnsToFolder(original: Int) {
        val player = checkNotNull(decoder)
        val dialog = ShadowDialog.getLatestDialog() as ComponentDialog
        rule.runOnIdle { dialog.onBackPressedDispatcher.onBackPressed() }
        assertOrientation(original)
        assertFalse(dialog.isShowing)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
        rule.onNodeWithText(first.name).assertIsDisplayed()
        assertNull(current)
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.END }
    }

    @Test fun backFromAutomaticLandscapeClosesPlaybackAndReturnsToTheFolder() {
        val original = rule.activity.requestedOrientation
        play()
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.mainClock.advanceTimeBy(1000)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed()
        assertBackReturnsToFolder(original)
    }

    @Test fun builtInPlaybackKeepsFolderRowsStillWhileEnteringFullscreen() {
        val original = rule.activity.requestedOrientation
        val row = rule.onNodeWithText(second.name)
        val before = row.fetchSemanticsNode().boundsInRoot
        play()
        val session = checkNotNull(current)
        rule.runOnIdle { VideoPlayback.reading(session, true) }
        rule.waitForIdle()
        assertSame(session, VideoPlayback.active.value)
        assertEquals(before, row.fetchSemanticsNode().boundsInRoot)
        rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        assertEquals(before, row.fetchSemanticsNode().boundsInRoot)
        rule.runOnIdle { VideoPlayback.reading(session, false) }
        rule.onNodeWithContentDescription(tr(R.string.stream_standby)).assertDoesNotExist()
        assertBackReturnsToFolder(original)
        assertEquals(before, row.fetchSemanticsNode().boundsInRoot)
    }

    @Test fun switchingTracksKeepsTheOldSurfaceRatioUntilTheNewFrameArrives() {
        play()
        reportVideoSize(720, 1280, firstFrame = true)
        val view = rule.runOnIdle { videoView() }
        val old = checkNotNull(decoder)
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(5000) { decoder !== old && decoder?.state == ShadowMediaPlayer.State.STARTED }
        reportVideoSize(1280, 720)
        rule.runOnIdle {
            assertSame(view, videoView())
            assertEquals(9f / 16f, view.width.toFloat() / view.height, .01f)
        }
        reportVideoSize(1280, 720, firstFrame = true)
        rule.runOnIdle { assertEquals(16f / 9f, view.width.toFloat() / view.height, .01f) }
    }

    @Test fun backKeepsThePlayerOverTheFolderUntilPortraitIsRestored() {
        val original = rule.activity.requestedOrientation
        play()
        reportVideoSize(1920, 1080, firstFrame = true)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.runOnIdle {
            configuration = Configuration(app.resources.configuration).apply { orientation = Configuration.ORIENTATION_LANDSCAPE }
        }
        rule.waitForIdle()
        val dialog = ShadowDialog.getLatestDialog() as ComponentDialog
        rule.runOnIdle { dialog.onBackPressedDispatcher.onBackPressed() }
        rule.mainClock.advanceTimeBy(100)
        assertOrientation(original)
        assertTrue(dialog.isShowing)
        rule.runOnIdle { configuration = null }
        rule.mainClock.advanceTimeBy(100)
        rule.waitForIdle()
        assertFalse(dialog.isShowing)
        assertNull(current)
    }

    @Test fun landscapeKeepsThePortraitFrameStableOnAutomaticAndManualEntry() {
        play()
        val view = rule.runOnIdle { videoView() }
        fun centerY() = rule.runOnIdle {
            assertSame(view, videoView())
            val location = IntArray(2)
            view.getLocationInWindow(location)
            location[1] + view.height / 2f
        }
        val initial = centerY()
        fun assertTransition() {
            assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
            rule.mainClock.advanceTimeBy(100)
            assertEquals(initial, centerY(), 1f)
            rule.onNodeWithContentDescription(tr(R.string.close)).assertIsDisplayed()

            // Robolectric leaves the window in portrait even after the orientation request.
            rule.mainClock.advanceTimeBy(1000)
            rule.onNodeWithContentDescription(tr(R.string.close)).assertDoesNotExist()
            assertTrue(centerY() < initial)
            rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed()
        }
        reportVideoSize(1920, 1080, firstFrame = true)
        assertTransition()
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).performClick()
        assertEquals(initial, centerY(), 1f)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        rule.onNodeWithTag("video-cover").assertDoesNotExist()
        assertTransition()
        assertEquals(ShadowMediaPlayer.State.STARTED, decoder?.state)
    }

    @Test fun automaticLandscapeUsesTheFirstWideLayoutWithoutWaitingForFallback() {
        play()
        val view = rule.runOnIdle { videoView() }
        val cover = rule.onNodeWithTag("video-cover")
        val initial = cover.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        reportVideoSize(1920, 1080, firstFrame = true)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        assertEquals(initial, cover.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
        rule.runOnIdle {
            val decor = ShadowDialog.getLatestDialog().window!!.decorView
            val width = decor.height
            val height = decor.width
            assertTrue(width > height)
            decor.measure(MeasureSpec.makeMeasureSpec(width, MeasureSpec.EXACTLY),
                MeasureSpec.makeMeasureSpec(height, MeasureSpec.EXACTLY))
            decor.layout(0, 0, width, height)
            assertSame(view, videoView())
            assertEquals(height, view.height)
        }
        cover.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.close)).assertDoesNotExist()
    }

    @Test fun automaticLandscapeFollowsTheDecoderAndRespectsManualExit() {
        val original = ActivityInfo.SCREEN_ORIENTATION_USER
        rule.runOnIdle { rule.activity.requestedOrientation = original }
        play()
        assertOrientation(original)
        reportVideoSize(0, 0)
        assertOrientation(original)
        reportVideoSize(720, 1280)
        assertOrientation(original)
        reportVideoSize(1280, 720)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(5000) { current?.item == second && decoder?.state == ShadowMediaPlayer.State.STARTED }
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        reportVideoSize(720, 720)
        assertOrientation(original)
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).performClick()
        assertOrientation(original)
        reportVideoSize(1024, 768)
        assertOrientation(original)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertOrientation(original)
    }

    @Test fun sequentialPlaybackRestoresOrientationForPortraitAndOnClose() {
        val original = ActivityInfo.SCREEN_ORIENTATION_SENSOR
        rule.runOnIdle { rule.activity.requestedOrientation = original }
        play()
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        fun advanceTo(item: FolderItem) {
            val player = checkNotNull(decoder)
            player.handler.post { player.invokeCompletionListener() }
            rule.waitUntil(5000) { current?.item == item && decoder !== player && decoder?.state == ShadowMediaPlayer.State.STARTED }
        }
        advanceTo(second)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        reportVideoSize(1080, 1920)
        assertOrientation(original)
        advanceTo(third)
        assertOrientation(original)
        reportVideoSize(1280, 720)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertOrientation(original)
        play()
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
    }

    @Test fun videoPreviewWarmsOnlyTheLocalPlayerAndReleasesItOnPause() {
        rule.previewVideo(first.name)
        rule.waitForIdle()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.IDLE }
        val player = checkNotNull(decoder)
        assertNull(current)
        assertFalse(VideoPlayback.opening.value)
        assertTrue(businessEvents(LogEvent.STREAM).isEmpty())
        assertNull(shadowOf(app.getSystemService(AudioManager::class.java)).lastAudioFocusRequest)
        val registry = lifecycle as LifecycleRegistry
        try {
            rule.runOnIdle { registry.handleLifecycleEvent(Lifecycle.Event.ON_PAUSE) }
            rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.END }
        } finally { rule.runOnUiThread { registry.handleLifecycleEvent(Lifecycle.Event.ON_RESUME) } }
    }

    @Test fun playSubmitsTheInProcessSourceBeforeTheDialogComposesAndUsesTheCachedRatio() {
        rule.previewVideo(first.name)
        val click = rule.onNodeWithContentDescription(tr(R.string.play_named, first.name)).fetchSemanticsNode()
            .config[SemanticsActions.OnClick].action!!
        rule.waitUntil(3000) { decoder != null }
        val player = checkNotNull(decoder)
        rule.runOnIdle {
            val preview = ShadowDialog.getLatestDialog()
            click()
            val barrier = CountDownLatch(1)
            player.handler.post { barrier.countDown() }
            assertTrue(barrier.await(3, TimeUnit.SECONDS))
            assertEquals(first.size, checkNotNull(player.source).size)
            assertSame(preview, ShadowDialog.getLatestDialog())
        }
        rule.runOnIdle {
            val view = videoView()
            assertEquals(4f / 3f, view.width.toFloat() / view.height, .01f)
        }
    }

    @Test fun closingBackToPreviewReplenishesThePlayerUntilPause() {
        rule.previewVideo(first.name)
        rule.onNodeWithContentDescription(tr(R.string.play_named, first.name)).performClick()
        createSurface()
        rule.waitUntil(5000) { decoder?.state == ShadowMediaPlayer.State.STARTED }
        val used = checkNotNull(decoder)
        rule.onNodeWithContentDescription(tr(R.string.video_playback_mode)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.mute_video)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.waitUntil(3000) { decoder !== used && decoder?.state == ShadowMediaPlayer.State.IDLE }
        val idle = checkNotNull(decoder)
        assertNull(idle.source)
        assertFalse(VideoPlayback.opening.value)
        val registry = lifecycle as LifecycleRegistry
        try {
            rule.runOnIdle { registry.handleLifecycleEvent(Lifecycle.Event.ON_PAUSE) }
            rule.waitUntil(3000) { idle.state == ShadowMediaPlayer.State.END }
        } finally { rule.runOnUiThread { registry.handleLifecycleEvent(Lifecycle.Event.ON_RESUME) } }
        rule.onNodeWithContentDescription(tr(R.string.play_named, first.name)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.mute_video)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.video_playback_mode)).assert(hasStateDescription(tr(R.string.play_in_order)))
    }

    @Test fun nextPlayerPreparesAndTakesTheSurfaceWhileOldReleaseIsBlocked() {
        play()
        val old = checkNotNull(decoder)
        val releasing = CountDownLatch(1)
        val resume = CountDownLatch(1)
        old.beforeRelease = {
            releasing.countDown()
            resume.await(10, TimeUnit.SECONDS)
        }
        var middle: Player? = null
        try {
            rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
            rule.waitForIdle()
            assertTrue(releasing.await(3, TimeUnit.SECONDS))
            assertNull(old.output)
            assertEquals(ShadowMediaPlayer.State.PAUSED, old.state)
            assertEquals(0f, old.leftVolume)
            assertEquals(0f, old.rightVolume)
            rule.waitUntil(3000) { decoder !== old && decoder?.state == ShadowMediaPlayer.State.STARTED }
            middle = checkNotNull(decoder)
            assertSame(surface, middle.output)
            assertNotEquals(ShadowMediaPlayer.State.END, old.state)
            // Switch again while the first release still holds the single-threaded release worker.
            rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
            rule.waitForIdle()
            rule.waitUntil(3000) { decoder !== middle && decoder?.state == ShadowMediaPlayer.State.STARTED }
            assertEquals(third, current?.item)
            assertSame(surface, decoder?.output)
            assertNull(middle.output)
            assertEquals(ShadowMediaPlayer.State.PAUSED, middle.state)
            assertEquals(0f, middle.leftVolume)
            assertEquals(0f, middle.rightVolume)
            assertNotEquals(ShadowMediaPlayer.State.END, middle.state)
        } finally { resume.countDown() }
        rule.waitUntil(3000) { old.state == ShadowMediaPlayer.State.END && middle?.state == ShadowMediaPlayer.State.END }
    }

    @Test fun surfaceDetachesBeforeIncomingAttachEvenWhenOldTerminationIsDelayed() {
        play()
        val old = checkNotNull(decoder)
        val oldQueue = checkNotNull(current).queue
        val events = Collections.synchronizedList(mutableListOf<Pair<Player, Surface?>>())
        old.onSurface = { events.add(old to it) }
        ShadowMediaPlayer.setCreateListener { _, shadow ->
            val created = shadow as Player
            created.onSurface = { events.add(created to it) }
            decoder = created
        }
        // Mirror a concurrent finish() that has set closed=true before completing ended.
        ReflectionHelpers.setField(oldQueue, "closed", true)
        try {
            rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
            rule.waitForIdle()
            rule.waitUntil(3000) { decoder !== old && decoder?.state == ShadowMediaPlayer.State.STARTED }
            val next = checkNotNull(decoder)
            assertEquals(second, current?.item)
            val detachIndex = events.indexOfFirst { it.first === old && it.second == null }
            val attachIndex = events.indexOfFirst { it.first === next && it.second === surface }
            assertTrue("Expected old surface detach before new attach: $events", detachIndex >= 0 && attachIndex > detachIndex)
        } finally {
            ReflectionHelpers.setField(oldQueue, "closed", false)
            oldQueue.close()
        }
        rule.waitUntil(3000) { old.state == ShadowMediaPlayer.State.END }
    }

    @Test fun replacingPageDismissesOpenPlayerPickerAndPreventsLeakingALane() {
        app.installPlayer("viewer", "Viewer")
        rule.previewVideo(first.name)
        rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
        rule.onNodeWithText(tr(R.string.built_in_player)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.set_default_app)).assertIsDisplayed()
        val warmed = decoder
        rule.runOnIdle { browserEnabled = false }
        rule.waitForIdle()
        rule.onNodeWithText(tr(R.string.set_default_app)).assertDoesNotExist()
        if (warmed != null) rule.waitUntil(3000) { warmed.state == ShadowMediaPlayer.State.END }
        assertNull(current)
        rule.runOnIdle { browserEnabled = true }
        rule.waitForIdle()
        rule.onNodeWithText(tr(R.string.set_default_app)).assertDoesNotExist()
        assertNull(current)
    }

    @Test fun firstOpenPreparesWhileTheWindowIsWaitingForItsSurface() {
        assertNull(current)
        rule.onNodeWithText(first.name).performClick()
        rule.waitForIdle()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PREPARED }
        val player = checkNotNull(decoder)
        assertEquals(first, current?.item)
        assertNull(shadowOf(app.getSystemService(AudioManager::class.java)).lastAudioFocusRequest)
        rule.onNodeWithContentDescription(tr(R.string.video_preparing)).assertIsDisplayed()
        createSurface()
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.STARTED }
        assertSame(player, decoder)
    }

    @Test fun pausingInTheSameTurnAsFirstPlayPreventsLateAutoplay() {
        val click = rule.onNodeWithText(first.name).fetchSemanticsNode()
            .config[SemanticsActions.OnClick].action!!
        val registry = lifecycle as LifecycleRegistry
        try {
            rule.runOnIdle {
                click()
                registry.handleLifecycleEvent(Lifecycle.Event.ON_PAUSE)
            }
            rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PREPARED }
            val player = checkNotNull(decoder)
            createSurface()
            val bound = CountDownLatch(1)
            player.handler.post { bound.countDown() }
            rule.waitUntil(3000) { bound.count == 0L }
            assertEquals(ShadowMediaPlayer.State.PREPARED, player.state)
            assertNull(shadowOf(app.getSystemService(AudioManager::class.java)).lastAudioFocusRequest)
        } finally { rule.runOnUiThread { registry.handleLifecycleEvent(Lifecycle.Event.ON_RESUME) } }
        rule.onNodeWithContentDescription(tr(R.string.play)).performClick()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.STARTED }
    }

    @Test fun closingBeforeTheFirstSurfaceReleasesThePreparedPlayer() {
        rule.onNodeWithText(first.name).performClick()
        rule.waitForIdle()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PREPARED }
        val player = checkNotNull(decoder)
        val session = checkNotNull(current)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.waitForIdle()
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.END }
        assertTrue(session.queue.ended.isCompleted)
        assertNull(VideoPlayback.find(session.uri))
        assertNull(shadowOf(app.getSystemService(AudioManager::class.java)).lastAudioFocusRequest)
    }

    @Test fun manualFullscreenWaitsForVideoSizeAndOnlyBackClosesPlayback() {
        play()
        val player = checkNotNull(decoder)
        val session = checkNotNull(current)
        rule.runOnIdle { rule.activity.requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_USER }
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_USER)
        reportVideoSize(1080, 1920)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT)
        reportVideoSize(1080, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_USER)
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).performClick()
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_USER)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).assertIsDisplayed()
        assertSame(player, decoder)
        assertSame(session, current)
        assertEquals(ShadowMediaPlayer.State.STARTED, player.state)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        assertBackReturnsToFolder(ActivityInfo.SCREEN_ORIENTATION_USER)
    }

    @Test fun nativePlaybackPausesSeeksAndReleasesTheSessionWhenClosed() {
        play()
        val player = checkNotNull(decoder)
        val session = checkNotNull(current)
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.PAUSED }
        rule.onNode(timeline).performSemanticsAction(SemanticsActions.SetProgress) { it(10_000f) }
        rule.waitUntil(5000) { player.currentPositionRaw >= 10_000 }
        rule.onNodeWithContentDescription(tr(R.string.mute_video)).performClick()
        rule.waitUntil(5000) { player.leftVolume == 0f && player.rightVolume == 0f }
        val original = rule.activity.requestedOrientation
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed().performClick()
        assertOrientation(original)
        assertSame(player, decoder)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.waitForIdle()
        assertTrue(session.queue.ended.isCompleted)
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.END }
        assertNull(VideoPlayback.find(session.uri))
        rule.onNodeWithText(first.name).assertIsDisplayed()
    }

    private val timeline get() = SemanticsMatcher.keyIsDefined(SemanticsActions.SetProgress) and
        hasContentDescription(tr(R.string.video_position))
    private val speedButton get() = rule.onNodeWithContentDescription(tr(R.string.video_speed))
    private val volumeSlider get() = rule.onNode(hasContentDescription(tr(R.string.video_volume)) and
        SemanticsMatcher.keyIsDefined(SemanticsActions.SetProgress))
    private val videoDialog get() = rule.onNode(isDialog() and hasAnyDescendant(hasContentDescription(tr(R.string.close))))

    private fun selectSpeed(value: String) {
        speedButton.performClick()
        rule.onNodeWithText(tr(R.string.video_speed_value, value)).performClick()
    }

    @Config(sdk = [31, 35])
    @Test fun changingSpeedWhilePausedWaitsForPlayAndUnsupportedSpeedKeepsTheStream() {
        play()
        val player = checkNotNull(decoder)
        val session = checkNotNull(current)
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.PAUSED }
        selectSpeed("1.25")
        speedButton.assert(hasStateDescription(tr(R.string.video_speed_value, "1.25")))
        val applied = CountDownLatch(1)
        player.handler.post { applied.countDown() }
        assertTrue(applied.await(3, TimeUnit.SECONDS))
        assertEquals(ShadowMediaPlayer.State.PAUSED, player.state)
        assertEquals(1f, player.speed)
        rule.onNodeWithContentDescription(tr(R.string.play)).performClick()
        rule.waitUntil(3000) { player.speed == 1.25f }
        assertEquals(1f, player.pitch)
        player.rejectedSpeed = 2f
        selectSpeed("2")
        rule.waitUntil(3000) { rule.onAllNodesWithText(tr(R.string.video_speed_unavailable)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(tr(R.string.video_speed_unavailable)).assertIsDisplayed()
        speedButton.assert(hasStateDescription(tr(R.string.video_speed_value, "1.25")))
        assertEquals(1.25f, player.speed)
        assertEquals(ShadowMediaPlayer.State.STARTED, player.state)
        assertSame(session, current)
        selectSpeed("0.75")
        rule.waitUntil(3000) { player.speed == .75f }
    }

    @Config(sdk = [31, 35])
    @Test fun volumeRestoresAfterMuteAndFollowsSpeedAcrossVideosUntilClose() {
        play()
        val player = checkNotNull(decoder)
        val audio = app.getSystemService(AudioManager::class.java)
        val systemVolume = audio.getStreamVolume(AudioManager.STREAM_MUSIC)
        rule.onNodeWithContentDescription(tr(R.string.mute_video)).performTouchInput { longClick() }
        volumeSlider.performSemanticsAction(SemanticsActions.SetProgress) { it(60f) }
        volumeSlider.assert(hasStateDescription(tr(R.string.percentage, 60)))
        rule.waitUntil(3000) { player.leftVolume > 0f && player.leftVolume < 1f }
        val gain = player.leftVolume
        assertEquals(gain, player.rightVolume)
        rule.onNodeWithContentDescription(tr(R.string.done)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.mute_video)).performClick()
        rule.waitUntil(3000) { player.leftVolume == 0f && player.rightVolume == 0f }
        selectSpeed("1.5")
        rule.waitUntil(3000) { player.speed == 1.5f }
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(5000) { current?.item == second && decoder !== player && decoder?.speed == 1.5f }
        val next = checkNotNull(decoder)
        speedButton.assert(hasStateDescription(tr(R.string.video_speed_value, "1.5")))
        assertEquals(ShadowMediaPlayer.State.STARTED, next.state)
        assertEquals(0f, next.leftVolume)
        rule.onNodeWithContentDescription(tr(R.string.unmute_video)).performClick()
        rule.waitUntil(3000) { next.leftVolume == gain && next.rightVolume == gain }
        next.handler.post { next.invokeCompletionListener() }
        rule.waitUntil(5000) { current?.item == third && decoder !== next && decoder?.speed == 1.5f }
        assertEquals(ShadowMediaPlayer.State.STARTED, decoder?.state)
        assertEquals(gain, decoder?.leftVolume)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        play()
        assertEquals(1f, decoder?.speed)
        assertEquals(1f, decoder?.leftVolume)
        assertEquals(systemVolume, audio.getStreamVolume(AudioManager.STREAM_MUSIC))
    }

    @Config(sdk = [31, 35])
    @Test fun holdingRightTemporarilyDoublesSpeedAndReleasesOnCancelOrFocusLoss() {
        play()
        val player = checkNotNull(decoder)
        selectSpeed("1.25")
        rule.waitUntil(3000) { player.speed == 1.25f }
        speedButton.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        speedButton.assertDoesNotExist()
        val dialog = videoDialog
        fun hold() {
            dialog.performTouchInput { down(center.copy(x = width * .75f)) }
            rule.mainClock.advanceTimeBy(800)
            rule.waitUntil(3000) { player.speed == 2f }
            rule.onNodeWithText(tr(R.string.video_speed_value, "2")).assertIsDisplayed()
            speedButton.assertDoesNotExist()
        }
        hold()
        dialog.performTouchInput { moveTo(center.copy(x = width * .75f, y = height * .75f)) }
        rule.mainClock.advanceTimeBy(100)
        assertEquals(1f, player.leftVolume)
        assertEquals(2f, player.speed)
        dialog.performTouchInput { up() }
        rule.waitUntil(3000) { player.speed == 1.25f }
        hold()
        dialog.performTouchInput { cancel() }
        rule.waitUntil(3000) { player.speed == 1.25f }
        hold()
        val focus = shadowOf(app.getSystemService(AudioManager::class.java)).lastAudioFocusRequest
        focus.listener.onAudioFocusChange(AudioManager.AUDIOFOCUS_LOSS_TRANSIENT)
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.PAUSED }
        dialog.performTouchInput { up() }
        rule.onNodeWithContentDescription(tr(R.string.play)).performClick()
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.STARTED && player.speed == 1.25f }
    }

    @Test fun temporarySpeedDoesNotCarryIntoTheNextVideoOrStartAPausedVideo() {
        play()
        val player = checkNotNull(decoder)
        selectSpeed("1.5")
        rule.waitUntil(3000) { player.speed == 1.5f }
        val dialog = videoDialog
        dialog.performTouchInput { down(center.copy(x = width * .75f)) }
        rule.mainClock.advanceTimeBy(800)
        rule.waitUntil(3000) { player.speed == 2f }
        rule.mainClock.advanceTimeBy(4000)
        speedButton.assertDoesNotExist()
        assertEquals(2f, player.speed)
        val completed = CountDownLatch(1)
        player.handler.post { player.invokeCompletionListener(); completed.countDown() }
        assertTrue(completed.await(3, TimeUnit.SECONDS))
        rule.waitForIdle()
        assertEquals(second, current?.item)
        rule.waitUntil(5000) { current?.item == second && decoder !== player && decoder?.speed == 1.5f }
        dialog.performTouchInput { up() }
        val next = checkNotNull(decoder)
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(3000) { next.state == ShadowMediaPlayer.State.PAUSED }
        dialog.performTouchInput { longClick(center.copy(x = width * .75f)) }
        rule.mainClock.advanceTimeBy(600)
        rule.onNodeWithContentDescription(tr(R.string.play)).assertIsDisplayed()
        assertEquals(ShadowMediaPlayer.State.PAUSED, next.state)
        assertEquals(1.5f, next.speed)
    }

    @Test fun rightSwipeToSilencePreservesTheLastChosenVolume() {
        play()
        val player = checkNotNull(decoder)
        speedButton.performClick()
        volumeSlider.performSemanticsAction(SemanticsActions.SetProgress) { it(65f) }
        rule.waitUntil(3000) { player.leftVolume in 0.01f..0.9f }
        val gain = player.leftVolume
        rule.onNodeWithContentDescription(tr(R.string.done)).performClick()
        videoDialog.performTouchInput {
            swipe(center.copy(x = width * .75f, y = height * .25f), center.copy(x = width * .75f, y = height * .65f))
        }
        rule.waitUntil(3000) { player.leftVolume == 0f && player.rightVolume == 0f }
        rule.onNodeWithContentDescription(tr(R.string.unmute_video)).performClick()
        rule.waitUntil(3000) { player.leftVolume == gain && player.rightVolume == gain }
    }

    @Config(sdk = [31, 35])
    @Test fun rightSwipeAdjustsOnlyVolumeWithNoPersistentOverlayOrAccidentalTap() {
        play()
        val player = checkNotNull(decoder)
        speedButton.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        speedButton.assertDoesNotExist()
        val dialog = videoDialog
        dialog.performTouchInput {
            swipe(center.copy(x = width / 4f, y = height * .3f), center.copy(x = width / 4f, y = height * .6f))
            swipe(center.copy(x = width * .8f), center.copy(x = width * .2f))
        }
        rule.mainClock.advanceTimeBy(1000)
        speedButton.assertDoesNotExist()
        assertEquals(1f, player.leftVolume)
        dialog.performTouchInput {
            down(center.copy(x = width * .75f, y = height * .3f))
            moveTo(center.copy(x = width * .75f, y = height * .45f))
        }
        rule.mainClock.advanceTimeBy(800)
        rule.waitUntil(3000) { player.leftVolume > 0f && player.leftVolume < 1f }
        assertEquals(1f, player.speed)
        assertEquals(ShadowMediaPlayer.State.STARTED, player.state)
        rule.onNodeWithContentDescription(tr(R.string.video_volume)).assertIsDisplayed()
        dialog.performTouchInput { up() }
        rule.mainClock.advanceTimeBy(2000)
        speedButton.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.video_volume)).assertDoesNotExist()
        dialog.performTouchInput {
            swipe(center.copy(x = width * .75f, y = height * .8f), center.copy(x = width * .75f, y = height * .2f))
        }
        rule.waitUntil(3000) { player.leftVolume == 1f && player.rightVolume == 1f }
        assertTrue(player.currentPositionRaw < 15_000)
    }

    @Test fun aSecondPointerDoesNotTriggerSpeedVolumeOrTap() {
        play()
        val player = checkNotNull(decoder)
        val dialog = videoDialog
        dialog.performTouchInput {
            down(0, center.copy(x = width * .75f))
            down(1, center.copy(x = width * .25f))
        }
        rule.mainClock.advanceTimeBy(800)
        assertEquals(1f, player.speed)
        dialog.performTouchInput { up(1); up(0) }
        dialog.performTouchInput {
            down(0, center.copy(x = width * .75f))
            down(1, center.copy(x = width * .25f))
            moveTo(0, center.copy(x = width * .85f, y = height * .7f))
            up(0)
            up(1)
        }
        rule.mainClock.advanceTimeBy(500)
        speedButton.assertIsDisplayed()
        assertEquals(1f, player.leftVolume)
        assertEquals(ShadowMediaPlayer.State.STARTED, player.state)
    }

    @Test fun hiddenControlsAndAdjustmentsHaveAccessibleActions() {
        play()
        speedButton.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        val show = rule.onNodeWithContentDescription(tr(R.string.show_video_controls))
        show.performSemanticsAction(SemanticsActions.OnClick)
        show.assertDoesNotExist()
        speedButton.assert(hasStateDescription(tr(R.string.video_speed_value, "1")))
        val speaker = rule.onNodeWithContentDescription(tr(R.string.mute_video))
        assertEquals(tr(R.string.video_adjustments), speaker.fetchSemanticsNode().config[SemanticsActions.OnLongClick].label)
        speaker.performSemanticsAction(SemanticsActions.OnLongClick)
        volumeSlider.assertIsDisplayed().assert(hasStateDescription(tr(R.string.percentage, 100)))
        rule.onNodeWithText(tr(R.string.video_speed_value, "1")).assertIsSelected()
    }

    @Test fun adjustmentsStayOpenWhileInUseAndDismissBeforeFullScreen() {
        play()
        val player = checkNotNull(decoder)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        speedButton.performClick()
        volumeSlider.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        volumeSlider.assertIsDisplayed().performTouchInput {
            down(center.copy(x = width * .8f))
            moveTo(center)
        }
        rule.mainClock.advanceTimeBy(5000)
        volumeSlider.assertIsDisplayed().performTouchInput { up() }
        rule.waitUntil(3000) { player.leftVolume in 0.01f..0.9f }
        val dialog = ShadowDialog.getLatestDialog() as ComponentDialog
        rule.runOnIdle { dialog.onBackPressedDispatcher.onBackPressed() }
        volumeSlider.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed()
        speedButton.performClick()
        rule.onNode(isDialog() and hasAnyDescendant(hasContentDescription(tr(R.string.video_volume))))
            .performTouchInput { click(center) }
        speedButton.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        speedButton.assertDoesNotExist()
        assertEquals(ShadowMediaPlayer.State.STARTED, player.state)
    }

    @Test fun adjustmentsFadeAfterInactivityButNeverUnderAFingerOrWhilePaused() {
        play()
        val speaker = rule.onNodeWithContentDescription(tr(R.string.mute_video))
        speaker.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(2800)
        speaker.performTouchInput { down(center) }
        rule.mainClock.advanceTimeBy(1000)
        volumeSlider.assertIsDisplayed()
        videoDialog.performTouchInput { up() }
        volumeSlider.performTouchInput {
            down(center.copy(x = width * .8f))
            moveTo(center)
        }
        rule.mainClock.advanceTimeBy(9000)
        volumeSlider.assertIsDisplayed().performTouchInput { up() }
        rule.waitForIdle()
        rule.mainClock.advanceTimeBy(9000)
        volumeSlider.assertDoesNotExist()
        speedButton.assertDoesNotExist()
        videoDialog.performTouchInput { click(center) }
        rule.mainClock.advanceTimeBy(1000)
        speedButton.assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PAUSED }
        speedButton.performClick()
        volumeSlider.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(9000)
        volumeSlider.assertIsDisplayed()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-port-mdpi", fontScale = 1.6f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun narrowPlayerFitsSpeedAndVolume() = checkAdjustments()

    @Test
    @Config(qualifiers = "zh-rCN-w640dp-h320dp-land-mdpi", fontScale = 1.6f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun landscapePlayerFitsSpeedAndVolume() = checkAdjustments()

    @Test
    @Config(qualifiers = "zh-rCN-w390dp-h844dp-port-mdpi", fontScale = 1f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun portraitPlayerFitsSpeedAndVolume() = checkAdjustments()

    @Test
    @Config(sdk = [31, 35], qualifiers = "en-rUS-w320dp-h640dp-port-mdpi", fontScale = 2f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun largeTextPlayerFitsSpeedAndVolume() = checkAdjustments()

    @Test
    @Config(sdk = [31, 35], qualifiers = "zh-rCN-w600dp-h280dp-land-mdpi", fontScale = 2f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun shortPlayerFitsSpeedAndVolume() = checkAdjustments()

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h720dp-port-mdpi", fontScale = 1f)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun mediumPlayerFitsSpeedAndVolume() = checkAdjustments()

    private fun checkAdjustments() {
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(7_200_000, 0) }
        play()
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PAUSED }
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        val center = app.resources.displayMetrics.heightPixels / 2f
        fun fits(label: String) {
            val layouts = mutableListOf<TextLayoutResult>()
            rule.onNodeWithText(label, useUnmergedTree = true).assertIsDisplayed()
                .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
            val text = layouts.single()
            assertEquals(label, 1, text.lineCount)
            assertFalse(label, text.isLineEllipsized(0))
            val width = text.multiParagraph.intrinsics.maxIntrinsicWidth
            assertTrue("$label $width in ${text.size}", width <= text.size.width + 1f)
            assertTrue("$label ${text.getLineBottom(0)} in ${text.size}", text.getLineBottom(0) <= text.size.height + 1f)
        }
        val button = speedButton.fetchSemanticsNode().touchBoundsInRoot
        val play = rule.onNodeWithContentDescription(tr(R.string.play)).fetchSemanticsNode().touchBoundsInRoot
        speedButton.performClick()
        val targets = listOf("0.5", "0.75", "1", "1.25", "1.5", "1.75", "2").map { rate ->
            val label = tr(R.string.video_speed_value, rate)
            fits(label)
            val node = rule.onNodeWithText(label).assertHasClickAction()
            if (rate == "1") node.assertIsSelected() else node.assertIsNotSelected()
            node.fetchSemanticsNode().touchBoundsInRoot.also {
                assertTrue("$label $it", it.top >= center && it.width >= 48f && it.height >= 48f)
            }
        }
        val slider = volumeSlider.assertIsDisplayed().fetchSemanticsNode().touchBoundsInRoot
        assertTrue(targets.all { it.bottom <= slider.top })
        assertTrue(targets.all { a -> targets.none { b -> a !== b && a.overlaps(b) } })
        volumeSlider.performSemanticsAction(SemanticsActions.SetProgress) { it(9f) }
        fits(tr(R.string.percentage, 9))
        assertEquals(slider, volumeSlider.fetchSemanticsNode().touchBoundsInRoot)
        rule.onNodeWithText(tr(R.string.video_speed_value, "1.25")).performClick()
        fits(tr(R.string.video_speed_value, "1.25"))
        assertEquals(button, speedButton.fetchSemanticsNode().touchBoundsInRoot)
        assertEquals(play, rule.onNodeWithContentDescription(tr(R.string.play)).fetchSemanticsNode().touchBoundsInRoot)
        assertTrue("button $button", button.top >= center && button.width >= 48f && button.height >= 48f)
        assertFalse(button.overlaps(play))
        assertTrue("play $play", play.top >= center)
        rule.onNode(timeline).performSemanticsAction(SemanticsActions.SetProgress) { it(4_680_000f) }
        rule.waitUntil(5000) { decoder?.currentPositionRaw == 4_680_000 }
        fits(tr(R.string.video_time, "1:18:00", "2:00:00"))
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-port-mdpi", fontScale = 1.6f)
    fun narrowPlayerKeepsControlsReachable() = checkControlLayout(inline = false)

    @Test
    @Config(qualifiers = "zh-rCN-w640dp-h320dp-land-mdpi", fontScale = 1.6f)
    fun landscapePlayerKeepsControlsReachable() = checkControlLayout(inline = true)

    @Test
    @Config(qualifiers = "en-rUS-w800dp-h360dp-land-mdpi", fontScale = 1f)
    fun widePlayerKeepsTheCenterClear() = checkControlLayout(inline = true)

    @Test
    @Config(qualifiers = "zh-rCN-w376dp-h812dp-port-xxxhdpi", fontScale = 1.1f)
    fun portraitClockShowsBothTimestampsBetweenTheButtonsAndSlider() {
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(216_000, 0) }
        play()
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PAUSED }
        rule.onNode(timeline).performSemanticsAction(SemanticsActions.SetProgress) { it(29_000f) }
        rule.waitUntil(3000) { decoder?.currentPositionRaw == 29_000 }
        val clock = rule.onNodeWithText(tr(R.string.video_time, "00:29", "03:36"))
        val layouts = mutableListOf<TextLayoutResult>()
        clock.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        assertFalse(layouts.single().hasVisualOverflow)
        assertFalse(layouts.single().isLineEllipsized(0))
        assertEquals(1, layouts.single().lineCount)
        val bounds = clock.fetchSemanticsNode().boundsInRoot
        assertTrue(bounds.top >= rule.onNodeWithContentDescription(tr(R.string.play)).fetchSemanticsNode().touchBoundsInRoot.bottom)
        assertTrue(bounds.bottom <= rule.onNode(timeline).fetchSemanticsNode().boundsInRoot.top)
    }

    private fun checkControlLayout(inline: Boolean) {
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(7_200_000, 0) }
        play()
        fun bounds(label: String) = rule.onNodeWithContentDescription(label).assertIsDisplayed()
            .fetchSemanticsNode().touchBoundsInRoot.also { assertTrue(it.width >= 48f && it.height >= 48f) }
        val center = bounds(tr(R.string.pause_video)).center
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(5000) { current?.item == second && decoder?.state == ShadowMediaPlayer.State.STARTED }
        val row = listOf(tr(R.string.previous_video), tr(R.string.pause_video), tr(R.string.next_video)).map(::bounds)
        val pause = row[1]
        assertTrue(row.zipWithNext().all { (a, b) -> a.right <= b.left })
        assertEquals(center, pause.center)
        val slider = rule.onNode(timeline).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val seekTop = slider.center.y - 24f
        assertTrue(row.all { it.bottom <= seekTop })
        assertTrue(pause.width >= 64f && pause.height >= 64f)
        val mode = bounds(tr(R.string.video_playback_mode))
        val mute = bounds(tr(R.string.mute_video))
        val fullscreen = bounds(tr(R.string.fullscreen))
        assertTrue(mute.right <= fullscreen.left)
        assertTrue(maxOf(mute.bottom, fullscreen.bottom) <= seekTop)
        assertEquals(pause.center.y, mute.center.y, 1f)
        assertTrue(row.last().right <= mode.left && mode.right <= mute.left)
        assertEquals(pause.center.y, mode.center.y, 1f)
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performTouchInput { click() }
        rule.waitUntil(5000) { decoder?.state == ShadowMediaPlayer.State.PAUSED }
        rule.onNode(timeline).performSemanticsAction(SemanticsActions.SetProgress) { it(4_680_000f) }
        rule.waitUntil(5000) { decoder?.currentPositionRaw == 4_680_000 }
        val time = tr(R.string.video_time, "1:18:00", "2:00:00")
        rule.onNode(timeline).assertContentDescriptionEquals(tr(R.string.video_position)).assert(hasStateDescription(time))
        val layouts = mutableListOf<TextLayoutResult>()
        val text = rule.onNodeWithText(time).performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        assertFalse(layouts.single().hasVisualOverflow)
        assertFalse(layouts.single().isLineEllipsized(0))
        assertEquals(1, layouts.single().lineCount)
        val clock = text.fetchSemanticsNode().boundsInRoot
        if (inline) assertTrue(clock.right <= row.first().left)
        else assertTrue(clock.top >= pause.bottom && clock.bottom <= seekTop)
        assertEquals(center, bounds(tr(R.string.play)).center)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        val full = bounds(tr(R.string.play))
        val fullSlider = rule.onNode(timeline).fetchSemanticsNode().boundsInRoot
        val exit = bounds(tr(R.string.exit_fullscreen))
        assertTrue(full.right <= bounds(tr(R.string.video_playback_mode)).left)
        val screenHeight = app.resources.displayMetrics.heightPixels
        assertTrue(full.top > screenHeight / 2f)
        assertTrue(maxOf(full.bottom, exit.bottom) <= fullSlider.center.y - 24f)
        assertTrue(screenHeight - fullSlider.center.y <= 48f)
        assertEquals(full.center.y, exit.center.y, 1f)
    }

    @Test fun scrubbingKeepsControlsVisibleAndOnlySeeksOnRelease() {
        play()
        val player = checkNotNull(decoder)
        val slider = rule.onNode(timeline)
        slider.performTouchInput {
            down(center.copy(x = width / 8f, y = center.y - 20.dp.toPx()))
            moveTo(center.copy(x = width / 4f))
            moveTo(center)
        }
        slider.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        slider.assertIsDisplayed()
        assertTrue(player.currentPositionRaw < 10_000)
        slider.performTouchInput { up() }
        rule.waitUntil(5000) { player.currentPositionRaw in 25_000..35_000 }
    }

    @Test fun doubleTapPausesWithHiddenControlsAndResumesWithVisibleControls() {
        play()
        val player = checkNotNull(decoder)
        val dialog = videoDialog
        val pause = rule.onNodeWithContentDescription(tr(R.string.pause_video))
        pause.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        pause.assertDoesNotExist()
        dialog.performTouchInput { doubleClick(center) }
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.PAUSED }
        rule.onNodeWithContentDescription(tr(R.string.play)).assertIsDisplayed()
        dialog.performTouchInput { doubleClick(center) }
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.STARTED }
        pause.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        pause.assertDoesNotExist()
    }

    @Test fun controlsHideDuringPlaybackButStayAvailableDuringBufferingAndPause() {
        play()
        val player = checkNotNull(decoder)
        val pause = rule.onNodeWithContentDescription(tr(R.string.pause_video))
        pause.assertIsDisplayed()
        rule.mainClock.advanceTimeBy(5000)
        pause.assertDoesNotExist()
        player.handler.post { player.invokeInfoListener(MediaPlayer.MEDIA_INFO_BUFFERING_START, 0) }
        val buffering = tr(R.string.video_buffering)
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(buffering).fetchSemanticsNodes().isNotEmpty() }
        rule.mainClock.advanceTimeBy(5000)
        pause.assertIsDisplayed().performClick()
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.PAUSED }
        player.handler.post { player.invokeInfoListener(MediaPlayer.MEDIA_INFO_BUFFERING_END, 0) }
        rule.mainClock.advanceTimeBy(5000)
        rule.onNodeWithContentDescription(buffering).assertDoesNotExist()
        val resume = rule.onNodeWithContentDescription(tr(R.string.play))
        resume.assertIsDisplayed()
        val dialog = videoDialog
        dialog.performTouchInput { click(center.copy(y = height / 4f)) }
        rule.mainClock.advanceTimeBy(1000)
        resume.assertDoesNotExist()
        dialog.performTouchInput { click(center) }
        rule.mainClock.advanceTimeBy(1000)
        resume.assertIsDisplayed()
        assertEquals(ShadowMediaPlayer.State.PAUSED, player.state)
    }

    @Test fun nonSeekableMovieKeepsItsTimeButRemovesSeekActions() {
        play()
        val player = checkNotNull(decoder)
        rule.onNodeWithContentDescription(tr(R.string.pause_video)).performClick()
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.PAUSED }
        rule.onNode(timeline).performSemanticsAction(SemanticsActions.SetProgress) { it(850f) }
        rule.waitUntil(5000) { player.currentPositionRaw == 850 }
        player.handler.post { player.invokeInfoListener(MediaPlayer.MEDIA_INFO_NOT_SEEKABLE, 0) }
        rule.waitUntil(5000) { rule.onAllNodes(timeline).fetchSemanticsNodes().isEmpty() }
        rule.onNodeWithText(tr(R.string.video_time, "00:00", "01:00")).assertIsDisplayed()
    }

    @Test fun savesBuiltInOnlyAfterPreparationAndPausesOnFocusLoss() {
        ShadowMediaPlayer.setMediaInfoProvider { ShadowMediaPlayer.MediaInfo(60_000, -1) }
        val external = app.installPlayer("viewer", "Viewer")
        app.folderDisplay.edit().putString("videoPlayer", external.flattenToString()).apply()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, first.name)).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).performClick()
        rule.onNodeWithText("Viewer").assertIsSelected()
        assertNull(decoder)
        rule.onNodeWithText(tr(R.string.built_in_player)).performClick()
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        createSurface()
        rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.PREPARING }
        rule.waitUntil(3000) { decoder?.output === surface }
        assertFalse(businessEvents(LogEvent.STREAM).any { it.optString("Stage") == "surface_bound" })
        assertFalse(app.folderDisplay.contains("builtInSharedVideo"))
        val player = checkNotNull(decoder)
        player.handler.post { player.invokePreparedListener() }
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.STARTED }
        assertTrue(app.folderDisplay.getBoolean("builtInSharedVideo", false))
        assertEquals(external.flattenToString(), app.folderDisplay.getString("videoPlayer", null))
        val audio = shadowOf(app.getSystemService(AudioManager::class.java))
        val focus = audio.lastAudioFocusRequest
        focus.listener.onAudioFocusChange(AudioManager.AUDIOFOCUS_LOSS_TRANSIENT)
        rule.waitUntil(5000) { decoder?.state == ShadowMediaPlayer.State.PAUSED && audio.lastAbandonedAudioFocusRequest === focus.audioFocusRequest }
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(first.name).performClick()
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).assertIsDisplayed()
        assertNull(shadowOf(app).peekNextStartedActivity())
    }

    @Test fun playInOrderAdvancesOnCompletionAndStopsAfterTheLastVideo() {
        play()
        rule.onNodeWithContentDescription(tr(R.string.video_playback_mode)).assert(hasStateDescription(tr(R.string.play_in_order)))
        for (item in listOf(second, third)) {
            val player = checkNotNull(decoder)
            assertFalse(player.repeating)
            player.handler.post { player.invokeCompletionListener() }
            rule.waitUntil(5000) { current?.item == item && decoder !== player && decoder?.state == ShadowMediaPlayer.State.STARTED }
            rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.END }
        }
        val last = checkNotNull(decoder)
        last.handler.post { last.invokeCompletionListener() }
        rule.waitUntil(3000) { last.state == ShadowMediaPlayer.State.PLAYBACK_COMPLETED }
        rule.onNodeWithContentDescription(tr(R.string.play)).assertIsDisplayed()
        assertEquals(third, current?.item)
        assertSame(last, decoder)
    }

    @Test fun repeatOneFollowsManualSwitchesAndCanReturnToPlayInOrder() {
        play()
        val mode = rule.onNodeWithContentDescription(tr(R.string.video_playback_mode))
        mode.performClick()
        rule.waitUntil(3000) { decoder?.repeating == true }
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(5000) { current?.item == second && decoder?.state == ShadowMediaPlayer.State.STARTED }
        val player = checkNotNull(decoder)
        mode.assert(hasStateDescription(tr(R.string.repeat_one)))
        assertTrue(player.repeating)
        mode.performClick()
        rule.waitUntil(3000) { !player.repeating }
        player.handler.post { player.invokeCompletionListener() }
        rule.waitUntil(5000) { current?.item == third && decoder?.state == ShadowMediaPlayer.State.STARTED }
    }

    @Test fun completionAfterBackgroundPauseDoesNotAdvance() {
        play()
        val player = checkNotNull(decoder)
        val registry = lifecycle as LifecycleRegistry
        try {
            rule.runOnIdle { registry.handleLifecycleEvent(Lifecycle.Event.ON_PAUSE) }
            rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.PAUSED }
            player.handler.post { player.invokeCompletionListener() }
            rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.PLAYBACK_COMPLETED }
            rule.waitForIdle()
        } finally { rule.runOnIdle { registry.handleLifecycleEvent(Lifecycle.Event.ON_RESUME) } }
        rule.waitForIdle()
        assertSame(player, decoder)
        assertEquals(first, current?.item)
    }

    @Test fun repeatedNextInOneTurnSkipsTheIntermediateDecoderAndPreviousStillWorks() {
        play()
        val player = checkNotNull(decoder)
        val click = rule.onNodeWithContentDescription(tr(R.string.next_video)).fetchSemanticsNode()
            .config[SemanticsActions.OnClick].action!!
        rule.runOnIdle { click(); click() }
        rule.waitForIdle()
        rule.waitUntil(3000) { current?.item == third && decoder?.state == ShadowMediaPlayer.State.STARTED }
        rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.END }
        assertEquals(2, businessEvents(LogEvent.STREAM).count { it.optString("Stage") == "select" })
        rule.onNodeWithContentDescription(tr(R.string.previous_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(3000) { current?.item == second && decoder?.state == ShadowMediaPlayer.State.STARTED }
    }

    @Test fun pausingDuringAQueuedSwitchCannotAutoplayInTheBackground() {
        play()
        val player = checkNotNull(decoder)
        val registry = lifecycle as LifecycleRegistry
        val click = rule.onNodeWithContentDescription(tr(R.string.next_video)).fetchSemanticsNode()
            .config[SemanticsActions.OnClick].action!!
        try {
            rule.runOnIdle {
                click()
                registry.handleLifecycleEvent(Lifecycle.Event.ON_PAUSE)
            }
            rule.waitForIdle()
            assertSame(player, decoder)
            rule.waitUntil(3000) { player.state == ShadowMediaPlayer.State.PAUSED }
        } finally { rule.runOnIdle { registry.handleLifecycleEvent(Lifecycle.Event.ON_RESUME) } }
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.waitForIdle()
        rule.waitUntil(3000) { current?.item == second && decoder?.state == ShadowMediaPlayer.State.STARTED }
    }

    @Test fun surfaceIsBoundAfterDataSourceEvenWhenAttachedEarly() {
        val events = Collections.synchronizedList(mutableListOf<String>())
        ShadowMediaPlayer.setCreateListener { _, shadow ->
            val created = shadow as Player
            created.onDataSource = { events.add("source") }
            created.onSurface = { if (it != null) events.add("surface") }
            decoder = created
        }
        val session = checkNotNull(VideoPlayback.play(app, peer, first, AppChoice(null, false, builtIn = true)))
        val lane = MovieLane()
        try {
            val movie = NativeMovie(app, session, lane)
            movie.attach(surface)
            movie.prepare(true)
            rule.waitUntil(3000) { decoder?.state == ShadowMediaPlayer.State.STARTED }
            val sourceIndex = events.indexOf("source")
            val surfaceIndex = events.indexOf("surface")
            assertTrue("Expected setDataSource before setSurface: $events",
                sourceIndex >= 0 && surfaceIndex > sourceIndex)
        } finally {
            session.close()
            lane.close()
        }
    }

    @Test fun firstFrameTimingIsNotPreparationOrRepeatedRendering() {
        play()
        val player = checkNotNull(decoder)
        val before = businessEvents(LogEvent.STREAM)
        val prepared = before.single { it.optString("Stage") == "prepared" }
        val setup = before.filter { it.optString("Stage") in listOf("player_source", "prepared", "surface_bound") }
        assertEquals(listOf("player_source", "prepared", "surface_bound"), setup.map { it.getString("Stage") })
        assertTrue(setup.all { it.getInt("Task") == prepared.getInt("Task") })
        assertFalse(before.any { it.optString("Stage") == "first_frame" })
        val rendered = CountDownLatch(1)
        player.handler.post {
            repeat(2) { player.invokeInfoListener(MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START, 0) }
            rendered.countDown()
        }
        rule.waitUntil(3000) { rendered.count == 0L }
        val frame = businessEvents(LogEvent.STREAM).single { it.optString("Stage") == "first_frame" }
        assertEquals(prepared.getInt("Task"), frame.getInt("Task"))
        assertTrue(frame.getLong("ElapsedMS") >= prepared.getLong("ElapsedMS"))
    }

    @Test fun switchingVideosRevokesTheOldSessionAndRemovingThePeerStopsTheDecoder() {
        play()
        val old = checkNotNull(current)
        val view = rule.runOnIdle { videoView() }
        val previous = checkNotNull(decoder)
        val original = rule.activity.requestedOrientation
        reportVideoSize(720, 1280)
        rule.onNodeWithContentDescription(tr(R.string.fullscreen)).performClick()
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT)
        rule.onNodeWithContentDescription(tr(R.string.close)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.mute_video)).performClick()
        rule.waitUntil(5000) { decoder?.leftVolume == 0f }
        rule.onNodeWithContentDescription(tr(R.string.next_video)).performClick()
        rule.runOnIdle { assertSame(view, videoView()) }
        rule.waitUntil(5000) { current?.item == second && decoder?.state == ShadowMediaPlayer.State.STARTED }
        rule.waitUntil(3000) { previous.state == ShadowMediaPlayer.State.END }
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT)
        reportVideoSize(1280, 720)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        assertNull(VideoPlayback.find(old.uri))
        assertEquals(0f, checkNotNull(decoder).leftVolume)
        assertEquals(0f, checkNotNull(decoder).rightVolume)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.unmute_video)).assertIsDisplayed()
        val next = checkNotNull(current)
        old.close()
        assertSame(next, VideoPlayback.find(next.uri))
        val active = checkNotNull(decoder)
        Computers.remove(app, peer.pin)
        rule.waitUntil(5000) { active.state == ShadowMediaPlayer.State.END }
        assertNull(VideoPlayback.find(next.uri))
        rule.onNodeWithContentDescription(tr(R.string.previous_video)).assertDoesNotExist()
        assertOrientation(original)
    }

    @Test fun decoderFailureReleasesStreamAndAllowsExplicitExternalFallback() {
        val target = app.installPlayer("viewer", "Viewer")
        play()
        val session = checkNotNull(current)
        val player = checkNotNull(decoder)
        val original = rule.activity.requestedOrientation
        reportVideoSize(1920, 1080)
        assertOrientation(ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE)
        rule.onNodeWithContentDescription(tr(R.string.exit_fullscreen)).assertIsDisplayed()
        player.handler.post { player.invokeErrorListener(MediaPlayer.MEDIA_ERROR_UNKNOWN, MediaPlayer.MEDIA_ERROR_UNSUPPORTED) }
        rule.waitUntil(5000) { player.state == ShadowMediaPlayer.State.END }
        assertNull(VideoPlayback.find(session.uri))
        assertNull(shadowOf(app).peekNextStartedActivity())
        rule.onNodeWithText(tr(R.string.video_decode_failed)).assertIsDisplayed()
        assertOrientation(original)
        rule.onNodeWithContentDescription(tr(R.string.close)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.switch_player)).performClick()
        rule.onNodeWithText(tr(R.string.built_in_player)).assertDoesNotExist()
        rule.onNodeWithText("Viewer").performClick()
        rule.onNodeWithText(tr(R.string.open_once)).performClick()
        val request = checkNotNull(shadowOf(app).nextStartedActivity)
        assertEquals(target, request.component)
        assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, request.flags)
        assertEquals(first, VideoPlayback.find(checkNotNull(request.data))?.item)
    }
}
