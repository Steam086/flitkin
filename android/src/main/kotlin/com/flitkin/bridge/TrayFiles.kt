package com.flitkin.bridge

import java.io.EOFException
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream

internal data class TrayItem(
    val id: Long, val name: String, val size: Long,
    val uri: String? = null, val preview: String? = null
)

internal fun List<TrayItem>.selection(ids: Set<Long>) = filter { it.id in ids }

internal class TraySpaceError : IOException()

internal data class CopyPlan(val files: List<FileMetadata>, val copies: Int, val bytes: Long, val fits: Boolean) {
    val needsReview get() = !fits || bytes >= (100L shl 20)
}

internal fun hasCopySpace(bytes: Long, usable: Long) = bytes <= usable - (4L shl 20)

internal fun copyPlan(items: List<TrayItem>, usable: Long): CopyPlan {
    var copies = 0
    var bytes = 0L
    val files = items.map { item ->
        require(item.size in 0..MAX_FILE_BYTES)
        if (item.uri == null) {
            copies++
            bytes = Math.addExact(bytes, item.size)
        }
        FileMetadata(item.name, item.size)
    }
    return CopyPlan(files, copies, bytes, copies == 0 || hasCopySpace(bytes, usable))
}

internal fun copyExact(input: InputStream, output: OutputStream, size: Long, progress: (Long) -> Unit) {
    val buffer = ByteArray(128 * 1024)
    var copied = 0L
    while (copied < size) {
        val count = input.read(buffer, 0, minOf(size - copied, buffer.size.toLong()).toInt())
        if (count <= 0) throw EOFException()
        output.write(buffer, 0, count)
        copied += count
        progress(copied)
    }
    if (input.read() != -1) throw IOException("Source changed")
}

internal fun traySendLabel(total: Int, selected: Int): String? = when {
    total == 0 -> null
    selected > 0 -> tr(R.string.send_selected, selected)
    else -> tr(R.string.send_all_count, total)
}
