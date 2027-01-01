package com.flitkin.bridge

import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.IOException
import java.text.Normalizer
import java.util.UUID

internal const val DECLINED = 3
internal const val TIMED_OUT = 4
internal const val RECEIVER_BUSY = 5
internal const val MAX_BATCH_FILES = 10000
internal const val MAX_FILE_BYTES = 64L shl 30
internal const val MAX_FILE_NAME_BYTES = 220
internal const val OFFER_FILE = 1
internal const val OFFER_BATCH = 2
internal const val OFFER_RECEIPT = 3
internal const val OFFER_TEXT = 4
internal const val OFFER_PNG = 5

internal fun DataInputStream.offerKind(): Int {
    val kind = readUnsignedByte()
    if (kind !in OFFER_FILE..OFFER_PNG) throw NegotiationFailure()
    ControlFrame(0).extensions(extensionBytes())
    return kind
}

internal class OfferDeclined(val code: Int) : IOException() {
    val reason get() = when (code) {
        TIMED_OUT -> R.string.approval_timeout
        RECEIVER_BUSY -> R.string.recipient_busy
        else -> R.string.recipient_declined
    }
    override val message get() = tr(reason)
}

internal fun FileMetadata.normalized(maxSize: Long = MAX_FILE_BYTES): FileMetadata {
    require(size in 0..maxSize)
    require(name.length <= 1024)
    val utf8 = Normalizer.normalize(name, Normalizer.Form.NFC).encodeToByteArray()
    return FileMetadata(validFileName(utf8), size)
}

internal data class Manifest(val id: UUID?, val count: Int, val index: Int, val files: List<FileMetadata>) {
    fun header(): ByteArray {
        val bytes = ByteArrayOutputStream()
        DataOutputStream(bytes).use { out ->
            out.writeByte(if (id == null) OFFER_FILE else OFFER_BATCH)
            out.writeShort(0)
            if (id != null) {
                require(count in 2..MAX_BATCH_FILES && index in 0 until count && files.size == count)
                out.writeInt(count)
                out.writeInt(index)
                out.writeLong(id.mostSignificantBits)
                out.writeLong(id.leastSignificantBits)
            }
            for (item in if (index == 0) files else listOf(files[index])) {
                val name = item.name.encodeToByteArray()
                out.writeShort(name.size)
                out.writeLong(item.size)
                out.write(name)
            }
        }
        return bytes.toByteArray()
    }
}

internal fun readManifest(input: DataInputStream, output: DataOutputStream, folderUpload: Boolean = false, firstKind: Int? = null): Manifest {
    if (!folderUpload && firstKind == null) {
        output.writeByte(1)
        output.flush()
    }
    val first = firstKind ?: input.offerKind()
    if (first != OFFER_FILE && first != OFFER_BATCH) throw NegotiationFailure()
    val batch = first == OFFER_BATCH
    require(!folderUpload || !batch)
    val count = if (batch) input.readInt() else 1
    val index = if (batch) input.readInt() else 0
    if (batch && (count !in 2..MAX_BATCH_FILES || index !in 0 until count)) throw IOException("Invalid batch")
    val id = if (batch) UUID(input.readLong(), input.readLong()) else null
    val items = List(if (index == 0) count else 1) {
        val length = input.readUnsignedShort()
        val size = input.readLong()
        if (length !in 1..MAX_FILE_NAME_BYTES || size !in 0..MAX_FILE_BYTES) throw IOException("Invalid file metadata")
        FileMetadata(validFileName(ByteArray(length).also(input::readFully)), size)
    }
    return Manifest(id, count, index, items)
}

internal class Continuations {
    private data class Next(val batch: Manifest, val until: Long)
    private val next = mutableMapOf<String, Next>()

    @Synchronized fun clear(pin: String) { next.remove(pin) }

    private fun expire(now: Long) {
        next.entries.removeAll { now >= it.value.until }
    }

    @Synchronized fun advance(pin: String, batch: Manifest, now: Long) {
        expire(now)
        if (batch.index + 1 < batch.count) next[pin] = Next(batch, now + 60_000)
    }

    @Synchronized fun claim(pin: String, request: Manifest, now: Long): Manifest {
        expire(now)
        val last = next[pin]?.batch
        if (last == null || request.id != last.id || request.count != last.count ||
            request.index != last.index + 1 || request.index !in last.files.indices ||
            request.files.singleOrNull() != last.files[request.index])
            throw OfferDeclined(DECLINED)
        next.remove(pin)
        return request.copy(files = last.files)
    }
}
