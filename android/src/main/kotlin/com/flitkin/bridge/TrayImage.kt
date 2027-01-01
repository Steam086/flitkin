package com.flitkin.bridge

import android.content.Context
import android.graphics.ColorSpace
import android.graphics.ImageDecoder
import android.media.MediaMetadataRetriever
import android.net.Uri
import androidx.compose.animation.core.EaseOutCubic
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private val imageWorkers = Dispatchers.IO.limitedParallelism(if (previewEdge() < 2048) 1 else 2)

@Composable
private fun photoBitmap(edge: Int, source: () -> ImageDecoder.Source): Result<ImageBitmap>? {
    val bitmap by produceState<Result<ImageBitmap>?>(null, edge) {
        value = withContext(imageWorkers) {
            try {
                val image = ImageDecoder.decodeBitmap(source()) { decoder, info, _ ->
                    val (w, h) = previewSize(info.size.width, info.size.height, false, edge)
                    decoder.setTargetSize(w, h)
                    decoder.setTargetColorSpace(ColorSpace.get(ColorSpace.Named.SRGB))
                }
                Result.success(image.asImageBitmap())
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.FILE_OPEN, e)
                Result.failure(e)
            }
        }
    }
    return bitmap
}

internal class VideoFrame(val image: ImageBitmap?, val duration: Long)

private fun readVideoFrame(context: Context, uri: Uri): VideoFrame? {
    if (uri.scheme != "content") return null
    return MediaMetadataRetriever().use { media ->
        media.setDataSource(context, uri)
        val duration = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)
            ?.toLongOrNull()?.takeIf { it in 1L..(1L shl 53) } ?: 0
        val width = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)?.toIntOrNull() ?: 0
        val height = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)?.toIntOrNull() ?: 0
        if (width !in 1..32768 || height !in 1..32768 || width.toLong() * height > 36_000_000L)
            return@use VideoFrame(null, duration)
        val (w, h) = thumbnailSize(width, height)
        val image = media.getScaledFrameAtTime(duration.coerceAtMost(30_000L) * 100L,
            MediaMetadataRetriever.OPTION_CLOSEST_SYNC, w, h)
        VideoFrame(image?.asImageBitmap(), duration)
    }
}

@Composable
internal fun LocalFileThumbnail(uri: Uri, name: String, modifier: Modifier,
                                initial: VideoFrame? = null, onFrame: (VideoFrame?) -> Unit = {}) {
    val context = LocalContext.current
    val kind = remember(name) { historyFileKind(name) }
    val dark = LocalAppearance.current.isDark()
    val video = if (kind == HistoryFileKind.Video) key(uri, name) {
        produceState(initial) {
            value = try {
                withContext(imageWorkers) { readVideoFrame(context, uri) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Diagnostics.warn(LogEvent.FILE_OPEN, e)
                null
            }
            onFrame(value)
        }.value
    } else null
    Box(modifier.clip(RoundedCornerShape(12.dp)), contentAlignment = Alignment.Center) {
        val image = video?.image
        if (image != null) Image(image, tr(R.string.thumbnail_named, name),
            Modifier.fillMaxSize().background(kind.palette.container(dark)), contentScale = ContentScale.Crop)
        else Icon(painterResource(kind.icon), name, tint = kind.palette.icon(dark))
        if (video != null) VideoDuration(video.duration, Modifier.align(Alignment.BottomEnd).padding(2.dp))
    }
}

@Composable
internal fun SourceThumbnail(source: SendSource, name: String) {
    val uri = when (source) {
        is SendSource.Document -> source.uri
        is TraySource -> source.item.uri?.toUri() ?: source.item.copyUri()
        is SendSource.Text -> return
    }
    val context = LocalContext.current
    key(uri, name) {
        if (name.imageFormat != null) PhotoThumbnail(name, Modifier.size(54.dp)) {
            ImageDecoder.createSource(context.contentResolver, uri)
        } else LocalFileThumbnail(uri, name, Modifier.size(54.dp))
        Spacer(Modifier.width(10.dp))
    }
}

@Composable
internal fun TrayThumbnail(store: TrayStore, file: TrayItem, details: () -> Unit, openWith: () -> Unit) {
    key(file) {
        PhotoThumbnail(file.name, Modifier.size(60.dp), details, openWith) { store.imageSource(file) }
    }
}

@Composable
internal fun PhotoThumbnail(name: String, modifier: Modifier, details: (() -> Unit)? = null,
                            openWith: (() -> Unit)? = null, source: () -> ImageDecoder.Source) {
    val colors = MaterialTheme.colorScheme
    var open by rememberSaveable { mutableStateOf(false) }
    val thumbnail = photoBitmap(256, source)?.getOrNull()
    Box(modifier.clip(RoundedCornerShape(12.dp))
        .combinedClickable(onClickLabel = tr(R.string.preview_image), onLongClickLabel = details?.let { tr(R.string.view_file_details) },
            onLongClick = details, onClick = { open = true }), contentAlignment = Alignment.Center) {
        if (thumbnail != null) Image(thumbnail, name, Modifier.fillMaxSize().background(colors.surfaceContainer),
            contentScale = ContentScale.Crop)
        else Icon(painterResource(R.drawable.ic_photo), name,
            tint = HistoryFileKind.Image.palette.icon(LocalAppearance.current.isDark()))
    }
    if (open) {
        var controls by remember { mutableStateOf(true) }
        PhotoDialog(controls, { open = false }, top = {
            Row(Modifier.padding(start = 18.dp, end = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(tr(R.string.image_preview), Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                if (openWith != null) OpenWithButton(openWith)
                IconButton(onClick = { open = false }) { Icon(painterResource(R.drawable.ic_close), tr(R.string.close_preview)) }
            }
        }, bottom = {
            SelectionContainer {
                Text(name, Modifier.fillMaxWidth().heightIn(max = 100.dp).verticalScroll(rememberScrollState())
                    .padding(horizontal = 18.dp, vertical = 12.dp), style = MaterialTheme.typography.bodyMedium)
            }
        }) {
            val image = photoBitmap(previewEdge(), source)
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                when {
                    image == null -> CircularProgressIndicator(color = Color.White)
                    image.isFailure -> Text(tr(R.string.image_access_failed), Modifier.padding(20.dp))
                    else -> ZoomablePhoto(image.getOrThrow(), name, onTap = { controls = !controls })
                }
            }
        }
    }
}

@Composable
internal fun ZoomablePhoto(bitmap: ImageBitmap, name: String, identity: Any = bitmap,
                           onTap: (() -> Unit)? = null, onZoom: () -> Unit = {}) {
    BoxWithConstraints(Modifier.fillMaxSize().clipToBounds()) {
        val width = constraints.maxWidth.toFloat()
        val height = constraints.maxHeight.toFloat()
        val fit = minOf(width / bitmap.width, height / bitmap.height)
        val fitted by rememberUpdatedState(Offset(bitmap.width * fit, bitmap.height * fit))
        val center by rememberUpdatedState(Offset(width / 2, height / 2))
        var zoom by remember(identity) { mutableFloatStateOf(1f) }
        var offset by remember(identity) { mutableStateOf(Offset.Zero) }
        var motion by remember(identity) { mutableStateOf<Job?>(null) }
        val tap by rememberUpdatedState(onTap)
        val requestDetail by rememberUpdatedState(onZoom)
        fun bounded(position: Offset, scale: Float): Offset {
            val x = (fitted.x * scale / 2 - center.x).coerceAtLeast(0f)
            val y = (fitted.y * scale / 2 - center.y).coerceAtLeast(0f)
            return Offset(position.x.coerceIn(-x, x), position.y.coerceIn(-y, y))
        }
        val gestures = rememberTransformableState { factor, pan, _ ->
            motion?.cancel()
            if (zoom == 1f && factor > 1f) requestDetail()
            zoom = (zoom * factor).coerceIn(1f, 6f)
            offset = bounded(offset + pan, zoom)
        }
        Image(bitmap, name, Modifier.fillMaxSize().transformable(gestures, canPan = { zoom > 1f })
            .pointerInput(identity) {
                coroutineScope {
                    detectTapGestures(onTap = { tap?.invoke() }, onDoubleTap = { point ->
                        motion?.cancel()
                        val start = zoom
                        val from = offset
                        val target = if (start > 1f) 1f else 2.5f
                        val to = if (target == 1f) Offset.Zero else bounded((center - point) * target, target)
                        if (target > 1f) requestDetail()
                        motion = launch {
                            animate(0f, 1f, animationSpec = tween(if (target > 1f) 280 else 240, easing = EaseOutCubic)) { t, _ ->
                                zoom = start + (target - start) * t
                                offset = bounded(from + (to - from) * t, zoom)
                            }
                        }
                    })
                }
            }.graphicsLayer {
                scaleX = zoom
                scaleY = zoom
                val translation = bounded(offset, zoom)
                translationX = translation.x
                translationY = translation.y
            }, contentScale = ContentScale.Fit)
    }
}
