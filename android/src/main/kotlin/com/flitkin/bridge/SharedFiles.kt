package com.flitkin.bridge

import android.content.ContentResolver
import android.content.Intent
import android.net.Uri
import android.provider.OpenableColumns
import androidx.core.content.IntentCompat
import java.io.InputStream
import java.security.DigestInputStream
import java.security.MessageDigest

internal const val MAX_INLINE_TEXT_UNITS = 1 shl 20

internal class InlineTextTooLong : IllegalArgumentException()

internal sealed class SendSource(private val expectedDigest: ByteArray? = null) {
    abstract fun metadata(resolver: ContentResolver): FileMetadata?
    abstract fun open(resolver: ContentResolver): InputStream?

    fun checkedMetadata(resolver: ContentResolver, maxSize: Long = MAX_FILE_BYTES): FileMetadata =
        readSource { metadata(resolver)?.normalized(maxSize) } ?: throw SourceChanged()

    // A selection, not a URI, owns the version across recipients and retries.
    private var version: DocumentVersion? = null

    @Synchronized private fun bind(resolver: ContentResolver, file: FileMetadata,
                                   attempt: SendAttempt?, checkRunning: () -> Unit): DocumentVersion {
        version?.let {
            if (it.file != file) throw SourceChanged()
            return it
        }
        val pinned = (readSource { open(resolver) } ?: throw SourceChanged()).use {
            attempt?.attach(it)
            if (expectedDigest == null) DocumentVersion(file, it, checkRunning) else {
                // Check the receipt against the same bytes used to pin the selection.
                val sha = MessageDigest.getInstance("SHA-256")
                DocumentVersion(file, DigestInputStream(it, sha), checkRunning).also {
                    if (!MessageDigest.isEqual(expectedDigest, sha.digest())) throw SourceChanged()
                }
            }
        }
        version = pinned
        return pinned
    }

    fun review(resolver: ContentResolver, maxSize: Long = MAX_FILE_BYTES, checkRunning: () -> Unit = {}): FileMetadata {
        val file = checkedMetadata(resolver, maxSize)
        if (this !is Text) bind(resolver, file, null, checkRunning)
        return file
    }

    fun openVerified(resolver: ContentResolver, file: FileMetadata, attempt: SendAttempt? = null,
                     checkRunning: () -> Unit = { attempt?.checkRunning() }): InputStream {
        if (this is Text) return open()
        val pinned = bind(resolver, file, attempt, checkRunning)
        return pinned.verified(readSource { open(resolver) } ?: throw SourceChanged(), checkRunning)
    }

    class Document(val uri: Uri, val persistable: Boolean = false, digest: ByteArray? = null) : SendSource(digest) {
        override fun metadata(resolver: ContentResolver): FileMetadata? {
            val columns = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
            return resolver.query(uri, columns, null, null, null)?.use {
                if (!it.moveToFirst() || it.isNull(0) || it.isNull(1)) null
                else FileMetadata(it.getString(0), it.getLong(1))
            }
        }

        override fun open(resolver: ContentResolver) = resolver.openInputStream(uri)
    }

    class Text(private val value: String, val sensitive: Boolean = false) : SendSource() {
        init { if (value.length > MAX_INLINE_TEXT_UNITS) throw InlineTextTooLong() }
        val preview = value.takeUtf16(160)
        private val name = NAME
        val metadata by lazy { FileMetadata(name, value.utf8Chunks().sumOf { it.size.toLong() }) }
        fun open(): InputStream = TextInput(value)
        override fun metadata(resolver: ContentResolver) = metadata
        override fun open(resolver: ContentResolver) = open()

        companion object {
            val NAME get() = tr(R.string.shared_text_file)
        }
    }
}

private fun String.utf8Chunks() = sequence {
    var from = 0
    while (from < length) {
        var end = minOf(from + 8192, length)
        if (end < length && this@utf8Chunks[end - 1].isHighSurrogate()) end--
        yield(encodeToByteArray(from, end))
        from = end
    }
}

private class TextInput(value: String) : InputStream() {
    private val chunks = value.utf8Chunks().iterator()
    private var current = ByteArray(0).inputStream()

    private fun ready(): Boolean {
        if (current.available() == 0 && chunks.hasNext()) current = chunks.next().inputStream()
        return current.available() != 0
    }

    override fun read() = if (ready()) current.read() else -1
    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (offset < 0 || length < 0 || length > buffer.size - offset) throw IndexOutOfBoundsException()
        if (length == 0) return 0
        return if (ready()) current.read(buffer, offset, length) else -1
    }
}

internal fun Intent.sharedFiles(): List<SendSource> {
    if (action == Intent.ACTION_PROCESS_TEXT) {
        return sharedText(Intent.EXTRA_PROCESS_TEXT)
    }
    val streams = when (action) {
        Intent.ACTION_SEND -> listOfNotNull(IntentCompat.getParcelableExtra(this, Intent.EXTRA_STREAM, Uri::class.java))
        Intent.ACTION_SEND_MULTIPLE ->
            IntentCompat.getParcelableArrayListExtra(this, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()
        else -> return emptyList()
    }
    val uris = streams.ifEmpty {
        clipData?.let { clip ->
            if (clip.itemCount > MAX_BATCH_FILES) return emptyList()
            (0 until clip.itemCount).mapNotNull { clip.getItemAt(it).uri }
        }.orEmpty()
    }
    if (uris.isNotEmpty()) {
        if (action == Intent.ACTION_SEND && uris.size != 1) return emptyList()
        return uris.pickedDocuments(flags and Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION != 0).orEmpty()
    }
    if (action == Intent.ACTION_SEND && type?.startsWith("text/") == true) {
        return sharedText(Intent.EXTRA_TEXT)
    }
    return emptyList()
}

private fun Intent.sharedText(extra: String): List<SendSource> {
    val text = getCharSequenceExtra(extra) ?: return emptyList()
    if (text.length > MAX_INLINE_TEXT_UNITS) throw InlineTextTooLong()
    return if (text.isBlank()) emptyList() else listOf(SendSource.Text(text.toString()))
}

internal fun List<Uri>.pickedDocuments(persistable: Boolean = false): List<SendSource.Document>? {
    if (size !in 1..MAX_BATCH_FILES) return null
    return map { it.pickedDocument(persistable) ?: return null }
}

// Android can prefix our own authority with a numeric profile ID.
internal fun Uri.pickedDocument(persistable: Boolean = false, digest: ByteArray? = null): SendSource.Document? {
    val provider = authority?.substringAfterLast('@')
    if (scheme != ContentResolver.SCHEME_CONTENT || provider.isNullOrBlank() ||
        provider.equals(trayAuthority, ignoreCase = true) || provider.equals(videoAuthority, ignoreCase = true)) return null
    return SendSource.Document(this, persistable, digest)
}
