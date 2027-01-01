package com.flitkin.bridge

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import kotlin.math.roundToInt
import kotlinx.coroutines.delay

private val speeds = listOf(.5f, .75f, 1f, 1.25f, 1.5f, 1.75f, 2f)
private fun speedLabel(value: Float) = tr(R.string.video_speed_value, value.toString().removeSuffix(".0"))

@Composable
internal fun videoLabelWidth(label: String): Dp {
    val style = LocalTextStyle.current.merge(MaterialTheme.typography.labelLarge)
    val pixels = rememberTextMeasurer().measure(label, style).size.width
    return with(LocalDensity.current) { pixels.toDp() }
}

internal val speedButtonWidth: Dp
    @Composable get() = maxOf(LocalViewConfiguration.current.minimumTouchTargetSize.width,
        videoLabelWidth(speedLabel(1.25f)) + 8.dp)

@Composable
internal fun SpeedButton(movie: NativeMovie, modifier: Modifier, adjust: () -> Unit) {
    val label = tr(R.string.video_speed)
    val value = speedLabel(movie.speed)
    Box(modifier.heightIn(min = LocalViewConfiguration.current.minimumTouchTargetSize.height)
        .clip(RoundedCornerShape(10.dp)).clickable(role = Role.Button,
            onClickLabel = tr(R.string.video_adjustments), onClick = adjust)
        .semantics { contentDescription = label; stateDescription = value }, contentAlignment = Alignment.Center) {
        Text(value, Modifier.background(nightColors.surfaceContainerHighest.copy(alpha = .8f), RoundedCornerShape(6.dp))
            .padding(horizontal = 4.dp, vertical = 2.dp), style = MaterialTheme.typography.labelLarge,
            color = if (movie.speed == 1f) nightColors.onSurface else nightColors.tertiary, maxLines = 1)
    }
}

@Composable
internal fun VolumeButton(movie: NativeMovie, adjust: (() -> Unit)?, mute: () -> Unit) {
    val percent = tr(R.string.percentage, movie.volume)
    Box(Modifier.size(LocalViewConfiguration.current.minimumTouchTargetSize).clip(CircleShape)
        .combinedClickable(role = Role.Button, onClick = mute, onLongClick = adjust,
            onLongClickLabel = adjust?.let { tr(R.string.video_adjustments) })
        .semantics { stateDescription = percent }, contentAlignment = Alignment.Center) {
        if (movie.muted) Icon(painterResource(R.drawable.ic_muted), tr(R.string.unmute_video), tint = nightColors.tertiary)
        else Icon(painterResource(R.drawable.ic_volume), tr(R.string.mute_video))
    }
}

@Composable
internal fun VideoAdjustments(movie: NativeMovie, done: () -> Unit) {
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 8.dp, vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally) {
        BoxWithConstraints(Modifier.fillMaxWidth()) {
            val target = LocalViewConfiguration.current.minimumTouchTargetSize
            val width = speedButtonWidth
            FlowRow(Modifier.fillMaxWidth().selectableGroup(), horizontalArrangement = Arrangement.Center,
                maxItemsInEachRow = if (width * speeds.size <= maxWidth) speeds.size else 4) {
                for (rate in speeds) {
                    val selected = movie.speed == rate
                    Box(Modifier.width(width).heightIn(min = target.height).clip(RoundedCornerShape(12.dp))
                        .selectable(selected, role = Role.RadioButton, onClick = { movie.selectSpeed(rate); done() }),
                        contentAlignment = Alignment.Center) {
                        val highlight = if (selected) Modifier.background(nightColors.tertiary, RoundedCornerShape(12.dp)) else Modifier
                        Text(speedLabel(rate), highlight.padding(horizontal = 4.dp, vertical = 4.dp),
                            color = if (selected) nightColors.onTertiary else nightColors.onSurface,
                            style = MaterialTheme.typography.labelLarge, maxLines = 1)
                    }
                }
            }
        }
        Row(Modifier.widthIn(max = 520.dp).fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            VolumeButton(movie, null, movie::mute)
            val label = tr(R.string.video_volume)
            val percent = tr(R.string.percentage, movie.volume)
            VideoSlider(movie.volume.toFloat(), 100f,
                Modifier.weight(1f).semantics { contentDescription = label; stateDescription = percent },
                { movie.adjustVolume(it.roundToInt()) }, movie::finishVolumeChange)
            Text(percent, Modifier.padding(horizontal = 8.dp).width(videoLabelWidth(tr(R.string.percentage, 100))),
                textAlign = TextAlign.End, style = MaterialTheme.typography.labelLarge)
            IconButton(done) { Icon(painterResource(R.drawable.ic_check), tr(R.string.done)) }
        }
        Spacer(Modifier.windowInsetsBottomHeight(WindowInsets.mandatorySystemGestures))
    }
}

@Composable
internal fun VideoFeedback(movie: NativeMovie, swiping: Boolean, modifier: Modifier) {
    var unsupported by remember { mutableStateOf(false) }
    LaunchedEffect(movie.speedErrors) {
        if (movie.speedErrors > 0) {
            unsupported = true
            delay(1800)
            unsupported = false
        }
    }
    val chip = Modifier.background(nightColors.scrim.copy(alpha = .74f), CircleShape)
        .padding(horizontal = 14.dp, vertical = 6.dp)
    Box(modifier.padding(12.dp)) {
        if (unsupported) Text(tr(R.string.video_speed_unavailable), chip, style = MaterialTheme.typography.labelLarge)
        else if (movie.boosting) Text(speedLabel(2f), chip, style = MaterialTheme.typography.labelLarge)
        else AnimatedVisibility(swiping, enter = fadeIn(tween(80)), exit = fadeOut(tween(180, 450))) {
            Row(chip, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                val speaker = if (movie.muted) R.drawable.ic_muted else R.drawable.ic_volume
                Icon(painterResource(speaker), tr(R.string.video_volume), Modifier.size(18.dp))
                Text(tr(R.string.percentage, movie.volume), style = MaterialTheme.typography.labelLarge)
            }
        }
    }
}
