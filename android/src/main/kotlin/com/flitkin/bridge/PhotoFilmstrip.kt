package com.flitkin.bridge

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.pager.PagerState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.floor
import kotlin.math.roundToInt
import kotlinx.coroutines.launch

@Composable
internal fun PhotoFilmstrip(strip: MediaStrip, before: MediaStrip?, after: MediaStrip?, pager: PagerState,
                            artwork: FolderArtwork, enabled: Boolean,
                            viewport: (List<FolderItem>, Int) -> Unit, cross: (MediaStrip, Int) -> Unit) {
    val first = strip.first - (before?.entries?.size ?: 0)
    val last = strip.last + (after?.entries?.size ?: 0)
    if (first == last) return
    DisposableEffect(Unit) { onDispose { viewport(emptyList(), 0) } }
    fun locate(index: Int) = when {
        index < strip.first -> checkNotNull(before).let { it to (it.last + 1 + index - strip.first) }
        index > strip.last -> checkNotNull(after).let { it to (it.first - 1 + index - strip.last) }
        else -> strip to index
    }
    suspend fun select(index: Int, animate: Boolean) {
        val (target, page) = locate(index)
        if (target !== strip) cross(target, page)
        else if (animate) pager.animateScrollToPage(page)
        else pager.scrollToPage(page)
    }
    val scope = rememberCoroutineScope()
    val step = 52.dp
    val pixels = with(LocalDensity.current) { step.toPx() }
    var drag by remember(pager) { mutableStateOf<Float?>(null) }
    val state = rememberDraggableState { delta ->
        drag = ((drag ?: pager.currentPage.toFloat()) - delta / pixels).coerceIn(first.toFloat(), last.toFloat())
    }
    BoxWithConstraints(Modifier.fillMaxWidth().height(64.dp).clipToBounds().draggable(state, Orientation.Horizontal,
        enabled = enabled && !pager.isScrollInProgress, reverseDirection = LocalLayoutDirection.current == LayoutDirection.Rtl,
        onDragStopped = {
            val target = drag?.roundToInt()
            drag = null
            if (target != null && enabled) select(target, false)
        }), contentAlignment = Alignment.Center) {
        val selected by remember(pager) { derivedStateOf { drag?.roundToInt() ?: pager.currentPage } }
        val half = maxWidth / step / 2 + .5f
        val visible by remember(pager, first, last, half) {
            derivedStateOf {
                val center = drag ?: (pager.currentPage + pager.currentPageOffsetFraction)
                maxOf(first, floor(center - half).toInt() + 1)..minOf(last, ceil(center + half).toInt() - 1)
            }
        }
        val items = remember(strip, before, after, selected, visible) {
            visible.reversed().sortedBy { abs(it - selected) }.map { index ->
                val (section, page) = locate(index)
                checkNotNull(section[page])
            }
        }
        SideEffect { viewport(items, ceil(half).toInt() - 1) }
        val radius = (maxWidth / step / 2).roundToInt() + 1
        for (index in maxOf(first, selected - radius)..minOf(last, selected + radius)) key(index) {
            val (section, page) = locate(index)
            val item = checkNotNull(section[page])
            val bitmap = artwork.image(item)
            val amount by animateFloatAsState(if (index == selected) 1f else 0f, tween(160), label = "Thumbnail selection")
            val shape = RoundedCornerShape(6.dp)
            val label = tr(R.string.thumbnail_named, item.name)
            Box(Modifier.offset {
                val position = drag ?: (pager.currentPage + pager.currentPageOffsetFraction)
                IntOffset(((index - position) * pixels).roundToInt(), 0)
            }.size(step, 60.dp).selectable(index == selected, enabled = enabled, role = Role.Button) {
                scope.launch { select(index, true) }
            }.semantics { contentDescription = label }, contentAlignment = Alignment.Center) {
                Box(Modifier.size(50.dp, 56.dp).graphicsLayer {
                    scaleX = .84f + .16f * amount
                    scaleY = scaleX
                }.clip(shape).background(MaterialTheme.colorScheme.surfaceContainerHigh),
                    contentAlignment = Alignment.Center) {
                    if (bitmap != null) Image(bitmap.asImageBitmap(), null, Modifier.fillMaxSize(), contentScale = ContentScale.Crop)
                    else Icon(painterResource(if (item.photo) R.drawable.ic_photo else R.drawable.ic_video), null)
                    if (!item.photo && bitmap != null) Icon(painterResource(R.drawable.ic_play), null,
                        Modifier.size(22.dp).background(Color.Black.copy(alpha = .6f), CircleShape).padding(3.dp))
                    Box(Modifier.matchParentSize().graphicsLayer { alpha = amount }.border(2.dp, MaterialTheme.colorScheme.tertiary, shape))
                }
            }
        }
    }
}
