package com.flitkin.bridge

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import java.io.DataInputStream
import java.io.DataOutputStream
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.channelFlow
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

internal const val THUMBNAIL_PREFIX = "FKT1"
internal const val THUMBNAILS = 7
internal const val THUMBNAIL_BATCH = 12
internal const val THUMBNAIL_EDGE = 320
internal const val THUMBNAIL_BYTES = 64 * 1024

private val photoExtensions = setOf("jpg", "jpeg", "png", "webp", "heic", "heif", "gif", "avif")
private val movieExtensions = setOf("mp4", "m4v", "mov", "mkv", "webm", "avi", "3gp", "3gpp", "ts", "m2ts", "mts", "mpeg", "mpg")
internal val FolderItem.photo get() = size > 0 && name.substringAfterLast('.', "").lowercase() in photoExtensions
internal val FolderItem.hasThumbnail get() = size > 0 && (id.startsWith(THUMBNAIL_PREFIX) || id.startsWith("local:")) &&
    name.substringAfterLast('.', "").lowercase().let { it in photoExtensions || it in movieExtensions }

internal fun String.isFolderHandle() = length in 1..64 &&
    all { it in 'a'..'z' || it in 'A'..'Z' || it in '0'..'9' }

internal fun readThumbnailIds(input: DataInputStream): List<String> {
    val count = input.readUnsignedByte()
    require(count in 1..THUMBNAIL_BATCH)
    return List(count) {
        val length = input.readUnsignedByte()
        require(length in 1..64)
        ByteArray(length).also(input::readFully).decodeToString().also { require(it.isFolderHandle()) }
    }.also { require(it.distinct().size == count) }
}

internal class ThumbnailBatch(
    items: List<FolderItem>, tail: Boolean,
    private val received: (FolderItem, ByteArray?) -> Unit
) : ArtworkBatch(items, tail, THUMBNAILS) {
    override fun read(input: DataInputStream, checkActive: () -> Unit) {
        check(input.readUnsignedByte() == items.size)
        for (item in items) {
            val length = input.readInt()
            check(length in 0..THUMBNAIL_BYTES)
            val bytes = if (length == 0) null else ByteArray(length).also(input::readFully)
            checkActive()
            received(item, bytes)
        }
    }
}

internal fun decodeThumbnail(bytes: ByteArray, variant: MediaVariant = MediaVariant.THUMB,
                             width: Int? = null, height: Int? = null): Bitmap? {
    if (bytes.size !in 4..variant.bytes || bytes[0] != 0xff.toByte() || bytes[1] != 0xd8.toByte()) return null
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
    if (options.outMimeType != "image/jpeg" || options.outWidth !in 1..variant.edge ||
        options.outHeight !in 1..variant.edge || width != null && width != options.outWidth ||
        height != null && height != options.outHeight) return null
    options.inJustDecodeBounds = false
    if (variant == MediaVariant.THUMB) options.inPreferredConfig = Bitmap.Config.RGB_565
    return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
}

internal typealias ThumbnailLoader = suspend (List<FolderItem>, (FolderItem, Bitmap?) -> Unit) -> Unit

internal fun thumbnailLoader(peer: Computer, parent: String, tail: Boolean): ThumbnailLoader = { items, show ->
    withTimeoutOrNull(12_000L) {
        channelFlow {
            val batch = ThumbnailBatch(items, tail) { item, bytes -> trySend(item to bytes) }
            FolderCall(peer, parent, thumbnails = batch).run()
        }.buffer(THUMBNAIL_BATCH).collect { (item, bytes) ->
            val image = bytes?.let { withContext(Dispatchers.Default) { decodeThumbnail(it) } }
            show(item, image)
        }
    }
}
