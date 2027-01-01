package com.flitkin.bridge

import android.content.Context
import android.content.pm.ActivityInfo
import android.graphics.Bitmap
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsDraggedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.scale
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalAccessibilityManager
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import kotlin.math.abs
import kotlin.math.roundToInt
import kotlin.math.sign
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.delay

private val controlsTimeout = 3.seconds.inWholeMilliseconds
private val playerPadding = 16.dp
private val playButtonSize = 64.dp
private val transportMaxWidth = 224.dp
private val seekTrackHeight = 4.dp
private val seekThumbSize = 16.dp
private val footerShade = Brush.verticalGradient(
    0f to nightColors.scrim.copy(alpha = 0f),
    .15f to nightColors.scrim.copy(alpha = .60f),
    1f to nightColors.scrim.copy(alpha = .68f))

private class MovieSurface(context: Context) : SurfaceView(context), SurfaceHolder.Callback {
    private var output: Surface? = null
    private var movie: NativeMovie? = null

    init { holder.addCallback(this) }

    fun bind(next: NativeMovie) {
        if (movie === next) return
        val previous = movie
        movie = next
        if (output != null) previous?.detach()
        output?.let(next::attach)
    }

    override fun surfaceCreated(holder: SurfaceHolder) {
        output = holder.surface
        movie?.attach(holder.surface)
    }

    override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) = Unit

    override fun surfaceDestroyed(holder: SurfaceHolder) {
        output = null
        movie?.detach()
    }
}

@Composable
internal fun NativeVideoDialog(movie: NativeMovie, videos: List<FolderItem>, cover: Bitmap?,
                               select: (Int) -> Unit, switch: () -> Unit, close: () -> Unit) {
    val session = movie.session
    DisposableEffect(movie) { onDispose { session.close() } }
    LaunchedEffect(movie) {
        session.ended.await()
        if (!movie.failed) close()
    }
    // Keep the previous layout between tracks until the decoder reports the new size.
    var lastRatio by remember { mutableStateOf<Float?>(null) }
    val ratio = movie.videoRatio ?: lastRatio
    SideEffect { lastRatio = ratio }
    var fullscreen by remember { mutableStateOf<Boolean?>(null) }
    val full = !movie.failed && (fullscreen ?: (ratio != null && ratio > 1f))
    val activity = LocalActivity.current
    var closing by remember { mutableStateOf(false) }
    val screen = LocalConfiguration.current.orientation
    val originalScreen = remember { screen }
    if (closing) LaunchedEffect(screen) {
        // Keep the folder covered until the window returns, unless rotation is locked.
        if (screen != originalScreen) delay(500)
        close()
    }
    if (full && activity != null && !closing) {
        val previous = remember(activity) { activity.requestedOrientation }
        DisposableEffect(activity) {
            onDispose { activity.requestedOrientation = previous }
        }
        if (ratio != null) {
            val orientation = when {
                ratio > 1f -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                ratio < 1f -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
                else -> previous
            }
            LaunchedEffect(activity, orientation) {
                if (activity.requestedOrientation != orientation) activity.requestedOrientation = orientation
            }
        }
    }
    fun choose() { movie.pausePlayback(); switch() }
    fun dismiss() {
        if (full && activity != null && !activity.isInMultiWindowMode) {
            movie.pausePlayback()
            closing = true
        } else close()
    }
    Dialog(onDismissRequest = ::dismiss, properties = DialogProperties(
        usePlatformDefaultWidth = false, decorFitsSystemWindows = false
    )) {
        Surface(Modifier.fillMaxSize(), color = nightColors.scrim, contentColor = nightColors.onSurface) {
            BoxWithConstraints(Modifier.fillMaxSize()) {
                var awaitingRotation by remember(full) { mutableStateOf(full) }
                val rotating = awaitingRotation && activity != null && !activity.isInMultiWindowMode &&
                    ratio != null && (ratio > 1f && maxHeight > maxWidth || ratio < 1f && maxWidth > maxHeight)
                if (awaitingRotation) {
                    LaunchedEffect(rotating) {
                        // Some windows ignore orientation requests.
                        if (rotating) delay(500)
                        awaitingRotation = false
                    }
                }
                val fullLayout = full && !rotating
                VideoSystemBars(fullLayout)
                Column(if (fullLayout) Modifier else Modifier.safeDrawingPadding()) {
                    if (!fullLayout) FolderFileBar(session.item.name, ::dismiss, tr(R.string.close)) {
                        if (!movie.failed) OpenWithButton(::choose)
                    }
                    Box(Modifier.fillMaxWidth().weight(1f), contentAlignment = Alignment.Center) {
                        if (movie.failed) {
                            Column(Modifier.verticalScroll(rememberScrollState()).padding(playerPadding),
                                verticalArrangement = Arrangement.spacedBy(playerPadding),
                                horizontalAlignment = Alignment.CenterHorizontally) {
                                Icon(painterResource(R.drawable.ic_video), null, Modifier.size(48.dp), tint = nightColors.onSurfaceVariant)
                                Text(tr(R.string.video_decode_failed), textAlign = TextAlign.Center)
                                Button(::choose, colors = ButtonDefaults.buttonColors(containerColor = nightColors.tertiaryContainer,
                                    contentColor = nightColors.onTertiaryContainer)) { Text(tr(R.string.switch_player)) }
                            }
                        } else {
                            // The shared surface can still contain the previous decoder's last frame.
                            var frameRatio by remember { mutableStateOf<Float?>(null) }
                            val ready = movie.rendered || movie.position > 0
                            val surfaceRatio = if (ready) movie.surfaceRatio else frameRatio ?: movie.surfaceRatio
                            if (ready) SideEffect { frameRatio = surfaceRatio }
                            AndroidView(factory = ::MovieSurface, modifier = Modifier.aspectRatio(surfaceRatio)) {
                                it.bind(movie)
                                it.keepScreenOn = movie.playing
                            }
                            var revealed by remember(movie) { mutableStateOf(false) }
                            if (!revealed) {
                                if (rotating || !ready) {
                                    Box(Modifier.fillMaxSize().background(nightColors.scrim).testTag("video-cover")) {
                                        if (cover != null) Image(cover.asImageBitmap(), null, Modifier.fillMaxSize())
                                    }
                                } else SideEffect { revealed = true }
                            }
                            if (!closing) key(movie) {
                                val index = videos.indexOf(session.item)
                                VideoControls(movie, full, { fullscreen = !full }, index > 0, index < videos.lastIndex, select)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun VideoSystemBars(full: Boolean) {
    FullScreenBars(dark = true)
    val window = (LocalView.current.parent as? DialogWindowProvider)?.window
    DisposableEffect(window, full) {
        val bars = window?.let { WindowCompat.getInsetsController(it, it.decorView) }
        if (full) {
            bars?.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            bars?.hide(WindowInsetsCompat.Type.systemBars())
        }
        onDispose { if (full) bars?.show(WindowInsetsCompat.Type.systemBars()) }
    }
}

@Composable
private fun VideoControls(movie: NativeMovie, full: Boolean, toggleFull: () -> Unit,
                          previous: Boolean, next: Boolean, select: (Int) -> Unit) {
    var visible by remember { mutableStateOf(true) }
    var adjusting by remember { mutableStateOf(false) }
    var touching by remember { mutableStateOf(false) }
    var interaction by remember { mutableIntStateOf(0) }
    val drag = remember(movie.canSeek) { mutableStateOf<Float?>(null) }
    val canToggle = movie.ready && !movie.buffering && drag.value == null
    val autoHide = movie.playing && canToggle && !touching
    val panelOpen = visible && adjusting
    val accessibility = LocalAccessibilityManager.current
    fun showControls() { adjusting = false; visible = true }
    BackHandler(panelOpen, ::showControls)
    LaunchedEffect(movie.playing, movie.buffering) { if (!visible) showControls() }
    val timeout = if (panelOpen) controlsTimeout * 2 else controlsTimeout
    val interactionKey = if (panelOpen && !touching) movie.volume else interaction
    LaunchedEffect(visible, interactionKey, autoHide, timeout, accessibility) {
        if (visible && autoHide) {
            delay(accessibility?.calculateRecommendedTimeoutMillis(timeout, true, true, true) ?: timeout)
            if (!touching) visible = false
        }
    }
    Column(Modifier.fillMaxSize()) {
        val reveal = if (visible) Modifier else Modifier.semantics {
            contentDescription = tr(R.string.show_video_controls)
            onClick { showControls(); true }
        }
        VideoGestures(movie, full, canToggle, panelOpen, Modifier.fillMaxWidth().weight(1f).then(reveal)) {
            if (!visible || adjusting) showControls() else visible = false
        }
        AnimatedVisibility(visible, enter = fadeIn(), exit = fadeOut()) {
            val insets = if (full) Modifier.safeDrawingPadding() else Modifier
            Box(insets.background(footerShade).pointerInput(Unit) {
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false)
                    touching = true
                    try {
                        do {
                            val event = awaitPointerEvent()
                        } while (event.changes.any { it.pressed })
                    } finally { touching = false }
                }
            }) {
                if (adjusting) VideoAdjustments(movie, ::showControls)
                else VideoFooter(movie, full, toggleFull, drag, { interaction++ }, { visible = true; adjusting = true }) {
                    TransportControls(movie, previous, next, select) { interaction++ }
                }
            }
        }
    }
}

@Composable
private fun VideoGestures(movie: NativeMovie, full: Boolean, enabled: Boolean, adjusting: Boolean,
                          modifier: Modifier, tap: () -> Unit) {
    var swiping by remember { mutableStateOf(false) }
    val onTap by rememberUpdatedState(tap)
    // Keep gestures outside the timeline's expanded touch target.
    Box(modifier.pointerInput(enabled, adjusting, full) {
        if (!enabled || adjusting) return@pointerInput
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            val initialVolume = movie.volume
            val distance = (size.height * .6f).coerceIn(160.dp.toPx(), 280.dp.toPx())
            var startY = down.position.y
            try {
                while (true) {
                    val event = awaitPointerEvent()
                    if (event.changes.size != 1) {
                        event.changes.forEach { it.consume() }
                        movie.boost(false)
                        break
                    }
                    val change = event.changes.single()
                    if (!change.pressed || change.isConsumed) break
                    val delta = change.position - down.position
                    if (!swiping) {
                        val slop = viewConfiguration.touchSlop
                        if (maxOf(abs(delta.x), abs(delta.y)) <= slop) continue
                        // Cancel taps and holds even when this drag is not a volume gesture.
                        change.consume()
                        if (down.position.x < size.width / 2f || abs(delta.y) <= abs(delta.x)) break
                        startY += sign(delta.y) * slop
                        swiping = true
                    }
                    change.consume()
                    val percent = ((startY - change.position.y) * 100 / distance).roundToInt()
                    movie.adjustVolume(initialVolume + percent)
                }
            } finally {
                if (swiping) movie.finishVolumeChange()
                swiping = false
            }
        }
    }.pointerInput(enabled, adjusting, full) {
        if (adjusting) detectTapGestures { onTap() }
        else if (enabled) {
            var held = false
            detectTapGestures(
                onPress = {
                    try { tryAwaitRelease() } finally {
                        if (held) movie.boost(false)
                        held = false
                    }
                },
                onLongPress = {
                    if (movie.playing && it.x >= size.width / 2f) {
                        held = true
                        movie.boost(true)
                    }
                },
                onDoubleTap = { movie.toggle() },
                onTap = { onTap() }
            )
        }
    }, contentAlignment = Alignment.TopCenter) {
        VideoFeedback(movie, swiping, if (full) Modifier.safeDrawingPadding() else Modifier)
    }
}

@Composable
private fun VideoFooter(movie: NativeMovie, full: Boolean, toggleFull: () -> Unit,
                        dragState: MutableState<Float?>, interact: () -> Unit, adjust: () -> Unit,
                        transport: @Composable () -> Unit) {
    var drag by dragState
    val elapsed = formatVideoTime(drag?.toLong() ?: movie.position.toLong())
    val total = formatDuration(movie.duration.toLong())
    val time = if (total == null) elapsed else tr(R.string.video_time, elapsed, total)
    Column(Modifier.fillMaxWidth()) {
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            val buttonWidth = LocalViewConfiguration.current.minimumTouchTargetSize.width
            val minTransport = buttonWidth * 2 + playButtonSize
            val style = MaterialTheme.typography.labelLarge
            val label = if (movie.ready) time else tr(R.string.video_preparing)
            // Reserve both timestamps so seeking across an hour never moves the buttons.
            val sample = total?.let { tr(R.string.video_time, it, it) } ?: label
            val speedWidth = speedButtonWidth
            val actionsWidth = buttonWidth * 3 + speedWidth
            val sideWidth = maxOf(actionsWidth, videoLabelWidth(sample) + playerPadding / 2)
            val inline = maxWidth >= sideWidth * 2 + minTransport
            val splitButtons = maxWidth < buttonWidth * 3 + minTransport
            val rowWidth = actionsWidth + if (splitButtons) 0.dp else minTransport
            val speedByTime = maxWidth < rowWidth
            val needed = when {
                inline -> sideWidth * 2 + minTransport
                speedByTime -> rowWidth - speedWidth
                else -> rowWidth
            }
            val padding = ((maxWidth - needed) / 2).coerceIn(0.dp, playerPadding / 2)
            Column(Modifier.padding(horizontal = padding), horizontalAlignment = Alignment.CenterHorizontally) {
                if (splitButtons) transport()
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center) {
                    if (inline) Text(label, Modifier.width(sideWidth).padding(start = playerPadding / 2), style = style)
                    if (!inline && !speedByTime) SpeedButton(movie, Modifier.width(speedWidth), adjust)
                    if (!splitButtons) Box(Modifier.weight(1f), contentAlignment = Alignment.Center) { transport() }
                    if (inline) Spacer(Modifier.width(sideWidth - actionsWidth))
                    if (inline) SpeedButton(movie, Modifier.width(speedWidth), adjust)
                    val mode = tr(if (movie.repeatOne) R.string.repeat_one else R.string.play_in_order)
                    IconButton({ interact(); movie.toggleRepeat() }, Modifier.semantics { stateDescription = mode }) {
                        val icon = if (movie.repeatOne) R.drawable.ic_repeat_one else R.drawable.ic_play_in_order
                        Icon(painterResource(icon), tr(R.string.video_playback_mode))
                    }
                    VolumeButton(movie, adjust) { interact(); movie.mute() }
                    IconButton({ interact(); toggleFull() }) {
                        if (full) Icon(painterResource(R.drawable.ic_exit_fullscreen), tr(R.string.exit_fullscreen))
                        else Icon(painterResource(R.drawable.ic_fullscreen), tr(R.string.fullscreen))
                    }
                }
                if (!inline) Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Text(label, Modifier.weight(1f), style = style, textAlign = TextAlign.Center)
                    if (speedByTime) SpeedButton(movie, Modifier.width(speedWidth), adjust)
                }
            }
        }
        if (movie.canSeek) {
            val label = tr(R.string.video_position)
            val end = movie.duration.toFloat()
            VideoSlider(drag ?: movie.position.toFloat().coerceIn(0f, end), end,
                Modifier.fillMaxWidth().padding(horizontal = playerPadding - seekThumbSize / 2)
                    .semantics { contentDescription = label; stateDescription = time }, { drag = it }) {
                drag?.let { movie.seek(it.toInt()) }
                drag = null
                interact()
            }
            Spacer(Modifier.windowInsetsBottomHeight(WindowInsets.mandatorySystemGestures))
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun VideoSlider(value: Float, end: Float, modifier: Modifier, change: (Float) -> Unit, finish: () -> Unit) {
    val interactions = remember { MutableInteractionSource() }
    val dragging by interactions.collectIsDraggedAsState()
    val colors = SliderDefaults.colors(activeTrackColor = nightColors.onSurface,
        inactiveTrackColor = nightColors.onSurface.copy(alpha = .35f))
    val state = remember(end) { SliderState(value, 0, 0f..end) }
    state.value = value
    Slider(state, change, modifier, onValueChangeFinished = finish,
        interactionSource = interactions, thumb = {
            Spacer(Modifier.size(seekThumbSize).scale(if (dragging) 1.25f else 1f)
                .background(colors.activeTrackColor, CircleShape))
        }, track = {
            SliderDefaults.Track(it, Modifier.height(seekTrackHeight), colors = colors,
                drawStopIndicator = null, thumbTrackGapSize = 0.dp)
        })
}

@Composable
private fun TransportControls(movie: NativeMovie, previous: Boolean, next: Boolean,
                              select: (Int) -> Unit, interact: () -> Unit) {
    val target = Modifier.size(LocalViewConfiguration.current.minimumTouchTargetSize)
    @Composable fun button(show: Boolean, icon: Int, label: String, action: () -> Unit) {
        if (!show) Spacer(target)
        else IconButton({ interact(); action() }, target) {
            Icon(painterResource(icon), label)
        }
    }
    Row(Modifier.widthIn(max = transportMaxWidth).fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
        button(previous, R.drawable.ic_previous_video, tr(R.string.previous_video)) { select(-1) }
        Box(Modifier.size(playButtonSize), contentAlignment = Alignment.Center) {
            if (movie.ready) IconButton({ interact(); movie.toggle() }, Modifier.fillMaxSize()) {
                val icon = if (movie.playing) R.drawable.ic_pause else R.drawable.ic_play
                Icon(painterResource(icon), tr(if (movie.playing) R.string.pause_video else R.string.play),
                    Modifier.size(playButtonSize / 2))
            }
            if (!movie.ready || movie.buffering) {
                val status = tr(if (movie.ready) R.string.video_buffering else R.string.video_preparing)
                CircularProgressIndicator(Modifier.size(48.dp).semantics { contentDescription = status },
                    color = nightColors.tertiary)
            }
        }
        button(next, R.drawable.ic_next_video, tr(R.string.next_video)) { select(1) }
    }
}
