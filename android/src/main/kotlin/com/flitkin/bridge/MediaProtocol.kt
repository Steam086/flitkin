package com.flitkin.bridge

import android.graphics.Bitmap
import java.io.DataInputStream
import java.io.DataOutputStream
import java.nio.ByteBuffer
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.channelFlow
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

internal const val MEDIA = 12
private const val MEDIA_JPEG = 1 // 2 and 3 are reserved for WebP and AVIF.

internal enum class MediaVariant(val code: Int, val edge: Int, val bytes: Int, val count: Int) {
    THUMB(0, THUMBNAIL_EDGE, THUMBNAIL_BYTES, THUMBNAIL_BATCH),
    PREVIEW(1, 1280, 512 shl 10, 3),
    DETAIL(2, 2048, 1536 shl 10, 1);

    companion object {
        fun read(input: DataInputStream): MediaVariant {
            val code = input.readUnsignedByte()
            return entries.first { it.code == code }
        }
    }
}

internal enum class MediaStatus(val code: Int) {
    OK(0), BUSY(1), UNSUPPORTED(2), NOT_LOCAL(3), DECODE_FAILED(4), STALE(5), TOO_LARGE(6)
}

internal data class MediaHeader(
    val status: MediaStatus, val video: Boolean, val sourceWidth: Int = 0, val sourceHeight: Int = 0,
    val width: Int = 0, val height: Int = 0, val duration: Long = 0
) {
    fun write(output: DataOutputStream) {
        output.write(ByteBuffer.allocate(19).put(status.code.toByte()).put(if (video) 2 else 1)
            .putShort(sourceWidth.toShort()).putShort(sourceHeight.toShort())
            .putShort(width.toShort()).putShort(height.toShort()).putLong(duration)
            .put(if (status == MediaStatus.OK) MEDIA_JPEG.toByte() else 0).array())
    }

    companion object {
        fun read(input: DataInputStream, item: FolderItem, variant: MediaVariant): MediaHeader {
            val code = input.readUnsignedByte()
            val status = MediaStatus.entries.find { it.code == code } ?: MediaStatus.UNSUPPORTED
            val video = !item.photo
            check(input.readUnsignedByte() == if (video) 2 else 1)
            val sw = input.readUnsignedShort()
            val sh = input.readUnsignedShort()
            val w = input.readUnsignedShort()
            val h = input.readUnsignedShort()
            val duration = input.readLong()
            check(input.readUnsignedByte() == if (status == MediaStatus.OK) MEDIA_JPEG else 0)
            check((sw == 0 && sh == 0) || (sw in 1..32768 && sh in 1..32768 &&
                sw.toLong() * sh <= if (video) 36_000_000L else 128_000_000L))
            check(duration in 0L..(1L shl 53) && (video || duration == 0L))
            if (status == MediaStatus.OK) check(w in 1..variant.edge && h in 1..variant.edge)
            else check(w == 0 && h == 0)
            return MediaHeader(status, video, sw, sh, w, h, duration)
        }
    }
}

internal abstract class ArtworkBatch(
    protected val items: List<FolderItem>, val tail: Boolean, val op: Int
) {
    init {
        require(items.size in 1..THUMBNAIL_BATCH && items.distinctBy { it.id }.size == items.size)
        require(items.all { it.id.isFolderHandle() && it.hasThumbnail })
    }

    open fun write(output: DataOutputStream) {
        output.writeByte(items.size)
        for (item in items) {
            output.writeByte(item.id.length)
            output.writeBytes(item.id)
        }
    }

    abstract fun read(input: DataInputStream, checkActive: () -> Unit)
}

internal class MediaBatch(
    items: List<FolderItem>, tail: Boolean, private val variant: MediaVariant,
    private val received: (FolderItem, MediaHeader, ByteArray?) -> Unit
) : ArtworkBatch(items, tail, MEDIA) {
    init {
        require(items.size <= variant.count && (variant != MediaVariant.DETAIL || items.all { it.photo }))
    }

    override fun write(output: DataOutputStream) {
        output.writeByte(variant.code)
        super.write(output)
    }

    override fun read(input: DataInputStream, checkActive: () -> Unit) {
        check(input.readUnsignedByte() == items.size)
        for (item in items) {
            val header = MediaHeader.read(input, item, variant)
            val length = input.readInt()
            check(if (header.status == MediaStatus.OK) length in 4..variant.bytes else length == 0)
            val bytes = if (length == 0) null else ByteArray(length).also(input::readFully)
            checkActive()
            received(item, header, bytes)
        }
    }
}

internal typealias MediaLoader = suspend (
    List<FolderItem>, MediaVariant, (FolderItem, MediaHeader, Bitmap?) -> Unit
) -> Unit

internal fun mediaLoader(peer: Computer, parent: String, tail: Boolean): MediaLoader = { items, variant, show ->
    val sample = when (variant) {
        MediaVariant.THUMB -> PreviewSample.THUMBNAIL_BATCH
        MediaVariant.PREVIEW -> PreviewSample.PREVIEW_BATCH
        MediaVariant.DETAIL -> PreviewSample.DETAIL_BATCH
    }
    val start = System.nanoTime()
    var status = LogStatus.OK
    try {
        withTimeoutOrNull(12_000L) {
            channelFlow {
                val batch = MediaBatch(items, tail, variant) { item, header, bytes -> trySend(Triple(item, header, bytes)) }
                FolderCall(peer, parent, thumbnails = batch).run()
            }.buffer(variant.count).collect { (item, header, bytes) ->
                val bitmap = bytes?.let { withContext(Dispatchers.Default) {
                    decodeThumbnail(it, variant, header.width, header.height)
                } }
                if (header.status != MediaStatus.OK || bitmap == null) status = LogStatus.PARTIAL
                show(item, header, bitmap)
            }
            true
        } ?: throw FolderError(msg(R.string.media_timeout), retryable = true)
    } catch (e: Exception) {
        status = if (e is kotlinx.coroutines.CancellationException) LogStatus.CANCELLED else LogStatus.FAILED
        throw e
    } finally {
        Diagnostics.preview(sample, items.size, (System.nanoTime() - start) / 1_000_000, status)
    }
}
