package com.flitkin.bridge

import android.content.ContentResolver
import android.content.Context
import android.graphics.Bitmap
import android.graphics.ColorSpace
import android.graphics.ImageDecoder
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.os.CancellationSignal
import android.os.SystemClock
import android.provider.DocumentsContract.Document
import android.provider.MediaStore
import android.util.Size
import androidx.core.graphics.scale
import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.nio.ByteBuffer
import kotlin.math.roundToInt
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.channelFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit

private val localCoverSlots = Semaphore(4)
private val decoderSlot = Semaphore(1)
private val imageTypes = setOf("image/jpeg", "image/png", "image/webp", "image/heic", "image/heif",
    "image/gif", "image/avif")

internal fun thumbnailSize(width: Int, height: Int, variant: MediaVariant = MediaVariant.THUMB): Pair<Int, Int> {
    require(width in 1..32_768 && height in 1..32_768 && width.toLong() * height <= 128_000_000L)
    val scale = minOf(1.0, variant.edge.toDouble() / maxOf(width, height))
    return maxOf(1, (width * scale).roundToInt()) to maxOf(1, (height * scale).roundToInt())
}

private class ArtworkDecoder(private val item: FolderItem, private val variant: MediaVariant) {
    var header = MediaHeader(MediaStatus.DECODE_FAILED, !item.photo)
        private set

    private fun target(w: Int, h: Int, swap: Boolean = false): Pair<Int, Int> {
        val pixels = if (item.photo) 128_000_000L else 36_000_000L
        if (w !in 1..32768 || h !in 1..32768 || w.toLong() * h > pixels) {
            header = header.copy(status = MediaStatus.TOO_LARGE)
            error("oversized media")
        }
        header = header.copy(sourceWidth = if (swap) h else w, sourceHeight = if (swap) w else h)
        return thumbnailSize(w, h, variant)
    }

    private fun read(resolver: ContentResolver, uri: Uri, signal: CancellationSignal? = null): Bitmap? {
        signal?.throwIfCanceled()
        if (item.photo) {
            if (item.size > 64L shl 20) {
                header = header.copy(status = MediaStatus.TOO_LARGE)
                return null
            }
            return ImageDecoder.decodeBitmap(ImageDecoder.createSource(resolver, uri)) { decoder, info, _ ->
                if (info.mimeType !in imageTypes) {
                    header = header.copy(status = MediaStatus.UNSUPPORTED)
                    error("unsupported format")
                }
                val (width, height) = target(info.size.width, info.size.height)
                decoder.setTargetSize(width, height)
                decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                decoder.setTargetColorSpace(ColorSpace.get(ColorSpace.Named.SRGB))
            }
        }
        if (item.videoType == null || variant == MediaVariant.DETAIL) {
            header = header.copy(status = MediaStatus.UNSUPPORTED)
            return null
        }
        return resolver.openFileDescriptor(uri, "r", signal)?.use { fd ->
            signal?.throwIfCanceled()
            check(fd.statSize == item.size)
            MediaMetadataRetriever().use { media ->
                media.setDataSource(fd.fileDescriptor)
                val millis = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)
                    ?.toLongOrNull()?.takeIf { it in 1L..(1L shl 53) } ?: 0L
                header = header.copy(duration = millis)
                val w = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)?.toIntOrNull() ?: return null
                val h = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)?.toIntOrNull() ?: return null
                val rotation = media.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_ROTATION)
                val (width, height) = target(w, h, rotation == "90" || rotation == "270")
                val timeUs = millis.coerceAtMost(30_000L) * 100L
                signal?.throwIfCanceled()
                media.getScaledFrameAtTime(timeUs, MediaMetadataRetriever.OPTION_CLOSEST_SYNC, width, height)
            }
        }
    }

    private fun systemThumbnail(app: Context, uri: Uri, thumbnail: Boolean, signal: CancellationSignal): Bitmap? {
        fun load(target: Uri): Bitmap {
            signal.throwIfCanceled()
            val image = app.contentResolver.loadThumbnail(target, Size(variant.edge, variant.edge), signal)
            if (image.width <= variant.edge && image.height <= variant.edge) return image
            val (width, height) = thumbnailSize(image.width, image.height)
            return image.scale(width, height)
        }
        try {
            MediaStore.getMediaUri(app, uri)?.let { media ->
                if (!item.photo) {
                    val duration = try {
                        app.contentResolver.query(media, arrayOf(MediaStore.Video.Media.DURATION), null, null, null, signal)
                            ?.use { if (it.moveToFirst()) it.getLong(0) else null }
                    } catch (_: Exception) {
                        signal.throwIfCanceled()
                        null
                    }
                    if (duration != null && duration in 1L..(1L shl 53)) header = header.copy(duration = duration)
                }
                return load(media)
            }
        } catch (_: Exception) {
            // The document grant can still work when its media URI is unavailable.
            signal.throwIfCanceled()
        }
        if (!thumbnail && item.photo) return null
        return try { load(uri) }
        catch (_: java.io.IOException) { null }
        catch (_: UnsupportedOperationException) { null }
    }

    suspend fun local(app: Context, file: LocalDocument, uri: Uri, thumbnail: Boolean,
                      signal: CancellationSignal): Pair<MediaHeader, Bitmap?> {
        val bitmap = try {
            val automatic = variant == MediaVariant.THUMB
            val supplied = if (automatic) systemThumbnail(app, uri, thumbnail, signal) else null
            signal.throwIfCanceled()
            when {
                supplied != null -> supplied
                automatic && !item.photo -> null
                else -> {
                    val queued = !decoderSlot.tryAcquire()
                    if (queued) decoderSlot.acquire()
                    try {
                        if (queued) check(file.verify(app, signal) == uri)
                        read(app.contentResolver, uri, signal)
                    } finally { decoderSlot.release() }
                }
            }
        } catch (_: Exception) { null }
        return if (bitmap == null) header to null else header.copy(status = MediaStatus.OK,
            width = bitmap.width, height = bitmap.height) to bitmap
    }

    fun extract(resolver: ContentResolver, tree: Uri, child: SharedDocument, frame: ThumbnailFrame,
                conserve: Boolean, signal: CancellationSignal?): MediaHeader {
        val stale = MediaHeader(MediaStatus.STALE, !item.photo)
        var thumbnail = false
        val uri = try {
            child.verify(resolver, tree, signal) { thumbnail = it and Document.FLAG_SUPPORTS_THUMBNAIL != 0 }
        } catch (_: Exception) {
            signal?.throwIfCanceled()
            return stale
        }
        try {
            val automatic = variant == MediaVariant.THUMB
            val supplied = if (automatic && thumbnail) try {
                resolver.loadThumbnail(uri, Size(variant.edge, variant.edge), signal)
            } catch (_: java.io.IOException) { null } else null
            signal?.throwIfCanceled()
            val bitmap = when {
                supplied != null -> supplied
                automatic && (!item.photo || conserve && item.size > (2L shl 20)) -> {
                    header = header.copy(status = MediaStatus.UNSUPPORTED)
                    null
                }
                else -> read(resolver, uri, signal)
            }
            if (bitmap != null) try {
                signal?.throwIfCanceled()
                header = if (frame.encode(bitmap, variant)) header.copy(status = MediaStatus.OK,
                    width = bitmap.width, height = bitmap.height) else header.copy(status = MediaStatus.TOO_LARGE)
            } finally { bitmap.recycle() }
        } catch (_: Exception) {
            signal?.throwIfCanceled()
        }
        try {
            child.verify(resolver, tree, signal)
        } catch (_: Exception) {
            signal?.throwIfCanceled()
            return stale
        }
        return header
    }
}

internal fun localMediaLoader(app: Context, document: (FolderItem) -> LocalDocument): MediaLoader = { items, variant, show ->
    suspend fun load(item: FolderItem) = localQuery { signal ->
        val file = document(item)
        try {
            var thumbnail = false
            val uri = file.verify(app, signal) { flags, _ -> thumbnail = flags and Document.FLAG_SUPPORTS_THUMBNAIL != 0 }
            ensureActive()
            val result = ArtworkDecoder(item, variant).local(app, file, uri, thumbnail, signal)
            ensureActive()
            check(file.verify(app, signal) == uri)
            result
        } catch (e: Exception) {
            ensureActive()
            MediaHeader(MediaStatus.STALE, !item.photo) to null
        }
    }
    if (variant == MediaVariant.THUMB) {
        // Publish in completion order on the caller, never concurrently into the artwork cache.
        channelFlow {
            for (item in items) launch {
                send(item to localCoverSlots.withPermit { load(item) })
            }
        }.collect { (item, result) -> show(item, result.first, result.second) }
    } else for (item in items) {
        val (header, bitmap) = load(item)
        show(item, header, bitmap)
    }
}

internal class ThumbnailFrame : ByteArrayOutputStream(16 * 1024) {
    private var limit = MediaVariant.THUMB.bytes + 4
    private var overflow = false

    private fun reserve(bytes: Int): Boolean {
        if (overflow || bytes > limit - count) {
            overflow = true
            return false
        }
        if (count + bytes > buf.size)
            buf = buf.copyOf(minOf(limit, maxOf(buf.size * 2, count + bytes)))
        return true
    }

    override fun write(b: Int) {
        if (reserve(1)) buf[count++] = b.toByte()
    }

    override fun write(b: ByteArray, off: Int, len: Int) {
        if (off < 0 || len < 0 || off > b.size - len) throw IndexOutOfBoundsException()
        if (reserve(len)) {
            b.copyInto(buf, count, off, off + len)
            count += len
        }
    }

    fun encode(bitmap: Bitmap, variant: MediaVariant = MediaVariant.THUMB): Boolean {
        require(bitmap.width in 1..variant.edge && bitmap.height in 1..variant.edge)
        for (quality in if (variant == MediaVariant.THUMB) intArrayOf(80, 55) else intArrayOf(87, 75, 55)) {
            limit = variant.bytes + 4
            overflow = false
            count = 4
            if (bitmap.compress(Bitmap.CompressFormat.JPEG, quality, this) && !overflow && count - 4 in 1..variant.bytes) {
                ByteBuffer.wrap(buf).putInt(count - 4)
                return true
            }
        }
        reset()
        return false
    }
}

internal fun sendThumbnails(resolver: ContentResolver, tree: Uri, children: List<SharedDocument>,
                            output: DataOutputStream, op: Int, variant: MediaVariant, conserve: Boolean = false,
                            signal: CancellationSignal? = null, checkActive: () -> Unit) {
    require(children.size in 1..variant.count)
    val until = SystemClock.elapsedRealtime() + 8000L
    signal?.throwIfCanceled()
    checkActive()
    output.write(byteArrayOf(op.toByte(), children.size.toByte()))
    output.flush()
    val frame = ThumbnailFrame()
    for (child in children) {
        checkActive()
        val header = if (SystemClock.elapsedRealtime() < until && decoderSlot.tryAcquire()) {
            try {
                ArtworkDecoder(child.item, variant).extract(resolver, tree, child, frame, conserve, signal)
            } finally { decoderSlot.release() }
        } else MediaHeader(MediaStatus.BUSY, !child.item.photo)
        signal?.throwIfCanceled()
        checkActive()
        if (op == MEDIA) header.write(output)
        if (header.status == MediaStatus.OK) frame.writeTo(output) else output.writeInt(0)
        output.flush()
    }
}
