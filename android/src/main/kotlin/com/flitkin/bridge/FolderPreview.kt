package com.flitkin.bridge

import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.ColorSpace
import android.graphics.ImageDecoder
import android.graphics.pdf.PdfRenderer
import android.os.ParcelFileDescriptor
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.graphics.createBitmap
import java.io.File
import kotlinx.coroutines.*

internal object PreviewCache {
    private var initialized = false
    private val cleanup = CoroutineScope(SupervisorJob() + Dispatchers.IO.limitedParallelism(1))

    fun discard(file: File) {
        cleanup.launch { file.delete() }
    }

    @Synchronized fun prepare(cache: File): File {
        val dir = File(cache, "folder-previews")
        if (!initialized) {
            dir.listFiles()?.forEach { it.delete() }
            initialized = true
        }
        return dir
    }

    fun create(cache: File): File {
        val dir = prepare(cache)
        check(dir.isDirectory || dir.mkdirs() || dir.isDirectory)
        return File.createTempFile("preview-", ".tmp", dir)
    }
}

internal val FolderItem.previewable get() = size in 1L..(16L shl 20) &&
    name.substringAfterLast('.', "").lowercase() in listOf("jpg", "jpeg", "png", "webp", "pdf")

internal fun previewEdge(heap: Long = Runtime.getRuntime().maxMemory()): Int = when {
    heap <= 96L shl 20 -> 1024
    heap < 192L shl 20 -> MediaVariant.PREVIEW.edge
    else -> MediaVariant.DETAIL.edge
}

internal fun previewBudget(heap: Long = Runtime.getRuntime().maxMemory()): Int =
    (heap / 6).coerceIn(8L shl 20, 36L shl 20).toInt()

internal fun previewSize(width: Int, height: Int, pdf: Boolean, edge: Int = 2048): Pair<Int, Int> {
    require(width > 0 && height > 0 && edge in 1..2048)
    if (!pdf) require(width <= 32_768 && height <= 32_768 && width.toLong() * height <= 128_000_000L)
    val scale = edge.toDouble() / maxOf(width, height)
    if (!pdf && scale >= 1.0) return width to height
    return (width * scale).toInt().coerceIn(1, edge) to (height * scale).toInt().coerceIn(1, edge)
}

internal fun renderFolderFile(file: File, pdf: Boolean, index: Int): Pair<Bitmap, Int> {
    if (!pdf) return ImageDecoder.decodeBitmap(ImageDecoder.createSource(file)) { decoder, info, _ ->
        require(info.mimeType in setOf("image/jpeg", "image/png", "image/webp"))
        val (width, height) = previewSize(info.size.width, info.size.height, false, previewEdge())
        decoder.setTargetSize(width, height)
        decoder.setTargetColorSpace(ColorSpace.get(ColorSpace.Named.SRGB))
    } to 1
    file.inputStream().use { input ->
        val header = ByteArray(5)
        java.io.DataInputStream(input).readFully(header)
        require(header.contentEquals("%PDF-".encodeToByteArray()))
    }
    return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY).use { renderFolderPdf(it, index) }
}

internal fun renderFolderPdf(fd: ParcelFileDescriptor, index: Int): Pair<Bitmap, Int> =
    PdfRenderer(fd).use { renderer ->
        renderer.openPage(index).use { page ->
            val (width, height) = previewSize(page.width, page.height, true, previewEdge())
            val bitmap = createBitmap(width, height, Bitmap.Config.ARGB_8888)
            bitmap.eraseColor(Color.WHITE)
            page.render(bitmap, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
            bitmap to renderer.pageCount
        }
    }

@Composable
internal fun FolderPdfPreview(item: FolderItem, file: File, openWith: () -> Unit,
                              notice: @Composable () -> Unit, close: () -> Unit) {
    DisposableEffect(file) { onDispose { PreviewCache.discard(file) } }
    FolderPdfPages(item, openWith, notice, close) { renderFolderFile(file, true, it) }
}

@Composable
internal fun FolderPdfPages(item: FolderItem, openWith: () -> Unit, notice: @Composable () -> Unit,
                            close: () -> Unit, render: (Int) -> Pair<Bitmap, Int>) {
    var index by remember(item) { mutableIntStateOf(0) }
    var pages by remember(item) { mutableIntStateOf(1) }
    val image by produceState<Result<Bitmap>?>(null, item, index) {
        value = null
        try {
            val result = withContext(Dispatchers.IO) { render(index) }
            pages = result.second
            value = Result.success(result.first)
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) {
            Diagnostics.warn(LogEvent.FILE_OPEN, e)
            value = Result.failure(e)
        }
    }
    FolderPreviewDialog(item.name, close, action = { OpenWithButton(openWith) }) {
        Column(Modifier.padding(horizontal = 12.dp)) { notice() }
        Box(Modifier.padding(horizontal = 12.dp).fillMaxWidth().weight(1f), contentAlignment = Alignment.Center) {
            when {
                image == null -> CircularProgressIndicator()
                image?.isFailure == true -> Text(tr(R.string.cannot_preview))
                else -> key(index) { ZoomablePhoto(image!!.getOrThrow().asImageBitmap(), item.name) }
            }
        }
        if (pages > 1) Row(Modifier.padding(horizontal = 12.dp).fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically) {
            TextButton({ index-- }, enabled = index > 0) { Text(tr(R.string.previous_page)) }
            Text(tr(R.string.number_pair, index + 1, pages))
            TextButton({ index++ }, enabled = index + 1 < pages) { Text(tr(R.string.next_page)) }
        }
    }
}

@Composable
internal fun FolderPreviewDialog(
    name: String, close: () -> Unit, action: (@Composable () -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit
) {
    Dialog(onDismissRequest = close, properties = DialogProperties(
        usePlatformDefaultWidth = false, decorFitsSystemWindows = false
    )) {
        FullScreenBars()
        Surface(Modifier.fillMaxSize()) {
            Column(Modifier.safeDrawingPadding().padding(bottom = 12.dp)) {
                FolderFileBar(name, close, tr(R.string.close_preview)) {
                    if (action != null) Box(Modifier.size(48.dp), contentAlignment = Alignment.Center) { action() }
                }
                content()
            }
        }
    }
}
