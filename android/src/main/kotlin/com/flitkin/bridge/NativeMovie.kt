package com.flitkin.bridge

import android.content.Context
import android.graphics.Bitmap
import android.media.AudioAttributes
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.media.MediaDataSource
import android.media.MediaPlayer
import android.media.PlaybackParams
import android.os.Handler
import android.os.HandlerThread
import android.view.Surface
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.LocalLifecycleOwner
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import java.io.Closeable
import java.util.concurrent.Executors
import kotlin.math.pow

internal class MovieLane : Closeable {
    private val thread = HandlerThread("flitkin-player").apply { start() }
    val handler = Handler(thread.looper)
    private val releases = Executors.newSingleThreadExecutor { Thread(it, "flitkin-player-release") }
    private var idle: MediaPlayer? = null
    private var inUse = 0
    private var closed = false

    fun warm() {
        handler.post {
            if (!closed && idle == null) {
                try { idle = MediaPlayer() } catch (_: Exception) { /* Retry on play. */ }
            }
        }
    }

    fun takePlayer(): MediaPlayer {
        val player = idle ?: MediaPlayer()
        idle = null
        inUse++
        return player
    }

    fun releasePlayer(player: MediaPlayer, source: MediaDataSource?) {
        releases.execute {
            try { player.release() } finally { runCatching { source?.close() } }
        }
        inUse--
        shutdownIfIdle()
    }

    private fun shutdownIfIdle() {
        // Revocation can be completing on another thread as the browser is disposed.
        if (!closed || inUse != 0) return
        releases.shutdown()
        thread.quitSafely()
    }

    override fun close() {
        handler.post {
            closed = true
            idle?.release()
            idle = null
            shutdownIfIdle()
        }
    }
}

internal interface MovieSession : Closeable {
    val item: FolderItem
    val ended: Deferred<Unit>
    val saveChoice: Boolean
    val accessVerified get() = true
    val canAdvance get() = !ended.isCompleted
    fun bind(player: MediaPlayer): MediaDataSource?
    fun checkpoint(stage: LanStage) {}
    fun markStarted() {}
}

internal class NativeMovie(private val context: Context, val session: MovieSession,
                           private val lane: MovieLane, previous: NativeMovie? = null,
                           private val initialRatio: Float? = null, private val canAutoStart: () -> Boolean = { true }) {
    private val handler = lane.handler
    var rendered by mutableStateOf(false)
        private set
    private var surfaceReady by mutableStateOf(false)
    val ready get() = surfaceReady && session.accessVerified
    var playing by mutableStateOf(false)
        private set
    var buffering by mutableStateOf(false)
        private set
    var volume: Int by mutableIntStateOf(previous?.volume ?: 100)
        private set
    private var audibleVolume: Int = previous?.audibleVolume ?: 100
    val muted get() = volume == 0
    var speed: Float by mutableFloatStateOf(previous?.speed ?: 1f)
        private set
    var boosting by mutableStateOf(false)
        private set
    var speedErrors by mutableIntStateOf(0)
        private set
    var repeatOne: Boolean by mutableStateOf(previous?.repeatOne ?: false)
        private set
    var completed by mutableStateOf(false)
        private set
    var failed by mutableStateOf(false)
        private set
    var videoRatio by mutableStateOf<Float?>(null)
        private set
    val surfaceRatio get() = videoRatio ?: initialRatio ?: (16f / 9f)
    var duration by mutableIntStateOf(0)
        private set
    var position by mutableIntStateOf(0)
        private set
    private var notSeekable by mutableStateOf(false)
    val canSeek get() = ready && duration > 0 && !notSeekable

    private val audio = context.getSystemService(AudioManager::class.java)
    private val attributes = AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_MEDIA)
        .setContentType(AudioAttributes.CONTENT_TYPE_MOVIE).build()
    private val focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN).setAudioAttributes(attributes)
        .setOnAudioFocusChangeListener({ if (it < 0) pausePlayback() }, handler).build()
    private var player: MediaPlayer? = null
    private var dataSource: MediaDataSource? = null
    private var autoStart = false
    private var surface: Surface? = null
    private var boundSurface: Surface? = null
    private var sourceSet = false
    private var prepared = false
    private var seeking = false
    private var focused = false
    private var appliedSpeed = 1f

    private val tick = object : Runnable {
        override fun run() = runPlayer {
            if (!playing) return@runPlayer
            if (!seeking) position = checkNotNull(player).currentPosition.coerceAtLeast(0)
            handler.postDelayed(this, 400)
        }
    }

    init {
        session.ended.invokeOnCompletion {
            handler.post {
                val wasPlaying = playing
                stopped()
                val media = player ?: return@post
                val source = dataSource
                if (wasPlaying) runCatching { media.pause() }
                runCatching { media.setVolume(0f, 0f) }
                // The next movie can reuse this Surface before the old codec finishes releasing.
                if (boundSurface != null) runCatching { media.setSurface(null) }
                player = null
                boundSurface = null
                sourceSet = false
                dataSource = null
                lane.releasePlayer(media, source)
            }
        }
    }

    private fun dispatch(action: () -> Unit) {
        if (!session.ended.isCompleted) handler.post { runPlayer(action) }
    }

    private fun runPlayer(action: () -> Unit) {
        if (session.ended.isCompleted) return
        try { action() } catch (_: Exception) { fail() }
    }

    private fun fail() {
        if (session.ended.isCompleted) return
        failed = true
        session.close()
    }

    fun prepare(autoplay: Boolean) {
        dispatch {
            autoStart = autoplay
            val media = lane.takePlayer()
            player = media
            media.setAudioAttributes(attributes)
            applyVolume(volume)
            media.setOnErrorListener { _, _, _ -> fail(); true }
            media.setOnVideoSizeChangedListener { _, width, height ->
                if (width > 0 && height > 0) videoRatio = width.toFloat() / height
            }
            media.setOnPreparedListener {
                runPlayer {
                    session.checkpoint(LanStage.PREPARED)
                    duration = it.duration.coerceAtLeast(0)
                    it.isLooping = repeatOne
                    prepared = true
                    bindSurface()
                }
            }
            media.setOnInfoListener { _, what, _ ->
                if (session.ended.isCompleted) return@setOnInfoListener true
                when (what) {
                    MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START -> if (!rendered) {
                        session.markStarted()
                        rendered = true
                        session.checkpoint(LanStage.FIRST_FRAME)
                    }
                    MediaPlayer.MEDIA_INFO_BUFFERING_START -> buffering = true
                    MediaPlayer.MEDIA_INFO_BUFFERING_END -> buffering = false
                    MediaPlayer.MEDIA_INFO_NOT_SEEKABLE -> {
                        notSeekable = true
                        seeking = false
                    }
                    MediaPlayer.MEDIA_INFO_VIDEO_NOT_PLAYING -> fail()
                }
                true
            }
            media.setOnSeekCompleteListener {
                runPlayer {
                    seeking = false
                    position = it.currentPosition.coerceAtLeast(0)
                }
            }
            media.setOnCompletionListener {
                if (!playing || session.ended.isCompleted) return@setOnCompletionListener
                if (duration > 0) position = duration
                buffering = false
                stopped()
                completed = true
            }
            dataSource = session.bind(media)
            sourceSet = true
            bindSurface()
            if (!session.ended.isCompleted) {
                session.checkpoint(LanStage.PLAYER_SOURCE)
                media.prepareAsync()
            }
        }
    }

    fun attach(output: Surface) {
        dispatch {
            surface = output
            bindSurface()
        }
    }

    // The surface and the prepared callback can arrive in either order.
    private fun bindSurface() {
        val output = surface ?: return
        val media = player ?: return
        if (!sourceSet || !output.isValid) return
        if (boundSurface !== output) {
            media.setSurface(output)
            boundSurface = output
        }
        if (!prepared) return
        if (!surfaceReady) {
            session.checkpoint(LanStage.SURFACE_BOUND)
            if (session.saveChoice) context.rememberBuiltInPlayer()
            surfaceReady = true
        }
        if (autoStart) start()
    }

    fun detach() {
        // Post unconditionally so surface detach stays ordered ahead of an incoming attach.
        handler.post {
            surface = null
            if (boundSurface != null) {
                runCatching { player?.setSurface(null) }
                boundSurface = null
            }
        }
    }

    private fun start() {
        val automatic = autoStart
        autoStart = false
        if (!ready || surface?.isValid != true || boundSurface !== surface || playing) return
        if (automatic && !canAutoStart()) return
        focused = audio.requestAudioFocus(focus) == AudioManager.AUDIOFOCUS_REQUEST_GRANTED
        if (!focused) return
        checkNotNull(player).start()
        if (completed) position = 0
        completed = false
        playing = true
        applySpeed()
        handler.post(tick)
    }

    private fun stopped() {
        playing = false
        boosting = false
        handler.removeCallbacks(tick)
        if (focused) audio.abandonAudioFocusRequest(focus)
        focused = false
    }

    private fun pause() {
        autoStart = false
        if (playing) checkNotNull(player).pause()
        stopped()
    }

    fun pausePlayback() = dispatch { pause() }
    fun toggle() = dispatch { if (playing) pause() else start() }

    fun toggleRepeat() {
        repeatOne = !repeatOne
        dispatch { if (prepared) checkNotNull(player).isLooping = repeatOne }
    }

    fun selectSpeed(value: Float) {
        speed = value
        dispatch { applySpeed() }
    }

    fun boost(held: Boolean) = dispatch {
        boosting = held && playing && speed < 2f
        applySpeed()
    }

    private fun applySpeed() {
        // A nonzero playback parameter starts a paused or prepared MediaPlayer.
        if (!playing) return
        val target = if (boosting) 2f else speed
        if (target == appliedSpeed) return
        val media = checkNotNull(player)
        try {
            media.playbackParams = PlaybackParams().setSpeed(target).setPitch(1f)
            appliedSpeed = target
        } catch (_: RuntimeException) {
            if (!boosting && speed == target) speed = appliedSpeed
            boosting = false
            speedErrors++
        }
    }

    fun mute() {
        if (!muted) audibleVolume = volume
        adjustVolume(if (muted) audibleVolume else 0)
    }

    fun adjustVolume(value: Int) {
        val next = value.coerceIn(0, 100)
        if (next == volume) return
        volume = next
        dispatch { if (volume == next) applyVolume(next) }
    }

    fun finishVolumeChange() {
        if (!muted) audibleVolume = volume
    }

    private fun applyVolume(percent: Int) {
        // Keep the slider linear in decibels across a 40 dB range, with zero fully silent.
        val gain = if (percent == 0) 0f else 10f.pow((percent - 100) / 50f)
        player?.setVolume(gain, gain)
    }

    fun seek(millis: Int) {
        dispatch {
            if (!canSeek) return@dispatch
            position = millis.coerceIn(0, duration)
            completed = false
            seeking = true
            checkNotNull(player).seekTo(position.toLong(), MediaPlayer.SEEK_CLOSEST_SYNC)
        }
    }
}

internal class FolderPlayer(private val context: Context, private val lifecycle: Lifecycle) {
    var movie by mutableStateOf<NativeMovie?>(null)
        private set
    var videoPreview by mutableStateOf(false)
    private var lane: MovieLane? = null
    private fun resumed() = lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)
    private fun playerLane() = lane ?: MovieLane().also { lane = it }
    fun closeLane() { lane?.close(); lane = null }
    fun warm() { if (resumed()) playerLane().warm() }
    fun close() {
        movie?.session?.close()
        movie = null
    }

    fun play(session: MovieSession?, cover: Bitmap?, previous: NativeMovie? = movie) {
        close()
        if (session == null) return
        try {
            val ratio = cover?.takeIf { it.width > 0 && it.height > 0 }?.let { it.width.toFloat() / it.height }
            val next = NativeMovie(context, session, playerLane(), previous, ratio, ::resumed)
            next.prepare(resumed())
            movie = next
        } catch (e: Exception) {
            session.close()
            closeLane()
            throw e
        }
    }

    @Composable fun Dialog(picker: FileAppPicker, cover: (FolderItem) -> Bitmap?, neighbors: (FolderItem) -> List<FolderItem>,
                           select: (FolderItem, Long) -> Unit, switch: (FolderItem) -> Unit) {
        val active = movie ?: return
        val scope = rememberCoroutineScope()
        val session = active.session
        val videos = remember(session) { videoPlaylist(session.item, neighbors(session.item)) }
        val index = remember(session) { videos.indexOf(session.item) }
        var requested by remember(session) { mutableIntStateOf(index) }
        LaunchedEffect(active, active.completed) {
            if (!active.completed || active.repeatOne || movie !== active || requested != index) return@LaunchedEffect
            val next = videos.getOrNull(index + 1) ?: return@LaunchedEffect
            if (resumed() && !picker.showing && session.canAdvance) select(next, System.nanoTime())
        }
        NativeVideoDialog(active, videos, cover(session.item), select = { step ->
            val target = requested + step
            if (target in videos.indices) {
                val selectedAt = System.nanoTime()
                requested = target
                // Coalesce taps in the same main-loop turn without a debounce timer.
                scope.launch(Dispatchers.Main) {
                    if (movie !== active || session.ended.isCompleted || requested != target) return@launch
                    if (!resumed()) {
                        requested = index
                        return@launch
                    }
                    if (videos[target] != session.item) select(videos[target], selectedAt)
                }
            }
        }, switch = { switch(session.item) }, close = { if (movie === active) close() })
    }
}

@Composable
internal fun rememberFolderPlayer(key: Any?, display: FolderDisplay): FolderPlayer {
    val context = LocalContext.current.applicationContext
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val player = remember(key, lifecycle) { FolderPlayer(context, lifecycle) }
    DisposableEffect(player) { onDispose { player.close(); player.closeLane() } }
    LifecycleEventEffect(Lifecycle.Event.ON_PAUSE) {
        player.movie?.pausePlayback() ?: player.closeLane()
    }
    val warm = player.videoPreview && !display.choosePlayer && context.prefersBuiltInPlayer
    LaunchedEffect(player, warm, player.movie) {
        if (player.movie == null) {
            if (warm) player.warm() else player.closeLane()
        }
    }
    return player
}
