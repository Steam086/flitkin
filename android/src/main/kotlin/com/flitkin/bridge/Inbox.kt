package com.flitkin.bridge

import android.app.NotificationManager
import android.content.ContentResolver
import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Environment
import android.os.SystemClock
import android.provider.DocumentsContract
import android.provider.MediaStore
import java.io.*
import java.security.DigestOutputStream
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive

private val unsafeName = Regex("""[\p{Cc}\p{Cf}/\\:*?"<>|]""")

internal fun validFileName(raw: ByteArray, limit: Int = MAX_FILE_NAME_BYTES): String {
    if (raw.isEmpty()) throw IOException("Empty filename")
    if (raw.size > limit) throw IOException("Filename exceeds $limit UTF-8 bytes")
    val name = raw.decodeToString()
    if (!name.encodeToByteArray().contentEquals(raw)) throw IOException("Invalid UTF-8 in filename")
    unsafeName.find(name)?.let {
        throw IOException("Unsupported character U+%04X".format(it.value.codePointAt(0)))
    }
    if (name.startsWith('.') || name.endsWith('.') || name != name.trim())
        throw IOException("Dot or whitespace at filename boundary")
    return name
}

internal data class FileMetadata(val name: String, val size: Long)

internal fun readMetadata(input: DataInputStream, output: DataOutputStream) =
    readManifest(input, output).files.single()

internal fun readPayload(input: DataInputStream, output: DataOutputStream?, size: Long,
                         stream: OutputStream, includeOffset: Boolean = false, progress: (Long) -> Unit): ByteArray = withPayload { buf ->
    val sha = MessageDigest.getInstance("SHA-256")
    (if (size > DISK_BLOCK) stream.buffered(DISK_BLOCK) else stream).use {
        if (output != null) {
            if (includeOffset) output.write(java.nio.ByteBuffer.allocate(9).put(1).array())
            else output.writeByte(1)
            output.flush()
        }
        var left = size
        while (left > 0) {
            val len = input.read(buf, 0, minOf(buf.size.toLong(), left).toInt())
            if (len < 0) throw EOFException()
            it.write(buf, 0, len)
            sha.update(buf, 0, len)
            left -= len
            progress(size - left)
        }
    }
    val expected = ByteArray(32).also(input::readFully)
    if (!MessageDigest.isEqual(expected, sha.digest())) throw IOException("Digest mismatch")
    expected
}

private fun receiptName(display: String): ByteArray {
    if (display.length !in 1..255) throw IOException("Invalid receipt filename length")
    return display.encodeToByteArray().also { validFileName(it, 255) }
}

private fun writeReceipt(output: DataOutputStream, expected: ByteArray, actual: ByteArray) {
    if (expected.size != 32) throw IOException("Invalid receipt digest length")
    output.write(java.nio.ByteBuffer.allocate(35 + actual.size).put(1).put(expected)
        .putShort(actual.size.toShort()).put(actual).array())
    output.flush()
}

internal fun sendReceipt(output: DataOutputStream, expected: ByteArray, display: String) =
    writeReceipt(output, expected, receiptName(display))

// A lost receipt must never undo a published download.
internal fun confirmDownload(output: DataOutputStream, expected: ByteArray, requestedName: String,
                             displayName: () -> String, onSaved: (String) -> Unit,
                             remember: (String) -> Unit = {}) {
    val display: String
    val actual = try {
        display = displayName()
        receiptName(display)
    } catch (e: Exception) {
        onSaved(requestedName)
        throw e
    }
    remember(display)
    onSaved(display)
    writeReceipt(output, expected, actual)
}

internal fun ContentResolver.fileDigest(file: Uri): ByteArray = withPayload { buf ->
    val sha = MessageDigest.getInstance("SHA-256")
    val saved = openInputStream(file) ?: throw IOException("Cannot verify file")
    saved.use {
        while (true) {
            val len = it.read(buf)
            if (len < 0) break
            sha.update(buf, 0, len)
        }
    }
    sha.digest()
}

internal class InboxBatch {
    var previous: Manifest? = null
    val names = DirectoryNames()
    var query = false
    var feedback: InboxProgress? = null
}

internal object Inbox {
    val directory = "${Environment.DIRECTORY_DOWNLOADS}/FlitKin/"

    private fun pending(resolver: ContentResolver, name: String, gallery: Boolean): Uri {
        val target = if (gallery) requireNotNull(galleryTarget(name)) else null
        val values = ContentValues().apply {
            put(MediaStore.MediaColumns.DISPLAY_NAME, name)
            put(MediaStore.MediaColumns.RELATIVE_PATH, target?.directory ?: directory)
            put(MediaStore.MediaColumns.IS_PENDING, 1)
            put(MediaStore.MediaColumns.MIME_TYPE, target?.mime ?: inboxMime(name))
        }
        return resolver.insert(target?.collection ?: MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
            ?: throw IOException("Cannot create download")
    }

    private fun nextName(resolver: ContentResolver, tree: Uri, name: String, session: InboxBatch): String {
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
        return session.names.next(resolver, children, name, shared = false)
    }

    fun receive(app: Context, socket: Closeable, sender: Computer, input: DataInputStream, output: DataOutputStream,
                power: PowerPolicy, pull: FolderCall? = null, session: InboxBatch = InboxBatch(), onSaved: (String, String, Long, ByteArray, Long, String?) -> Unit,
                publish: (() -> Unit) -> Unit) {
        val resolver = app.contentResolver
        val gallery = pull?.gallery == true
        val tree = if (gallery) null else Destination.tree(app)
        val extended = pull == null && socket.batchWire()
        val previous = session.previous
        val direct = socket.directChannel(TAIL_UPLOAD)
        if (previous == null && !direct && pull == null) output.standby(ACCEPT, TAIL_UPLOAD)
        val manifest = if (pull != null) readManifest(input, output) else {
            val kind = input.offerKind()
            if (extended && kind == OFFER_RECEIPT && previous == null) {
                check(Computers.sessions.belongsTo(socket, sender.pin) && !sender.expired)
                session.query = true
                SavedReceipts.answer(sender.pin, input, output)
                return
            }
            readManifest(input, output, firstKind = kind).also {
                if (previous != null) check(it.id == previous.id && it.index == previous.index + 1)
            }
        }
        val token = if (extended) input.token() else null
        pull?.validate(manifest)
        val batch = Incoming.approve(socket, sender, manifest, app::notifyRequest, input) {
            app.getSystemService(NotificationManager::class.java).cancel(REQUEST_NOTIFICATION_ID)
        }
        val meta = batch.files[batch.index]
        val (name, size) = meta
        val resume = extended && size >= RESUME_MIN
        val usePart = pull?.resumable == true || (resume && sender.permanent)
        val scope = pull?.resumeScope ?: (tree?.toString() ?: directory)
        session.feedback?.begin(batch)
        save(resolver, tree, name, size, session, publish, gallery = gallery, checkpoint = { free ->
            if (usePart) FolderParts.reclaimable(app, sender.pin, scope, meta, pull == null, free) else null
        }, afterPublish = {
            if (pull == null) Incoming.saved(sender, batch)
        }, saved = { file, display, expected, elapsed, displayName ->
            confirmDownload(output, expected, display, displayName, onSaved = { actual ->
                session.names.published(actual)
                onSaved(file.toString(), actual, size, expected, elapsed, pull?.batchId ?: batch.id?.toString())
            }, remember = { actual ->
                if (token != null) SavedReceipts.remember(sender.pin, Proof(token, expected), actual)
            })
        }) { file, stream ->
            if (usePart) stream.use {
                val direct = if (tree == null) FolderParts.Pending(stream) {
                    checkNotNull(resolver.openInputStream(file))
                } else null
                FolderParts.receive(app, socket as? java.net.Socket, input, output, sender.pin, false,
                    scope, meta, { done ->
                        Computers.sessions.requireActive(socket)
                        pull?.requireActive()
                        power.progress()
                        pull?.progress(done)
                        session.feedback?.progress(done)
                    }, pending = direct, inbox = pull == null, offsetSent = { pull?.offsetSent?.invoke(it) }) { part, digest ->
                    part.copyVerified(stream, digest) {
                        Computers.sessions.requireActive(socket)
                        pull?.requireActive()
                        power.progress()
                    }
                }
            } else readPayload(input, output, size, stream, resume) { done ->
                power.progress()
                pull?.progress(done)
                session.feedback?.progress(done)
            }
        }
        session.previous = batch.takeIf { extended && it.index + 1 < it.count }
    }

    fun receiveOneShot(app: Context, meta: FileMetadata, session: InboxBatch, input: DataInputStream,
                       progress: (Long) -> Unit, active: () -> Unit, tree: Uri? = Destination.tree(app),
                       onSaved: (String, String, ByteArray, Long) -> Unit): String {
        var result = meta.name
        save(app.contentResolver, tree, meta.name, meta.size, session,
            publish = { commit -> active(); commit() }, saved = { file, display, digest, elapsed, displayName ->
                result = try {
                    displayName().also { receiptName(it) }
                } catch (e: Exception) {
                    onSaved(file.toString(), display, digest, elapsed)
                    throw e
                }
                session.names.published(result)
                onSaved(file.toString(), result, digest, elapsed)
            }) { _, stream -> readPayload(input, null, meta.size, stream, progress = progress) }
        return result
    }

    suspend fun copyToGallery(resolver: ContentResolver, row: TransferRecord) {
        val context = currentCoroutineContext()
        check(row.canSaveToGallery && row.receivedFile.availableType(resolver) != null)
        save(resolver, null, row.name, row.size, InboxBatch(), gallery = true,
            publish = { commit -> context.ensureActive(); commit() }, saved = { _, _, _, _, _ -> }) { _, output ->
            val sha = MessageDigest.getInstance("SHA-256")
            DigestOutputStream(output, sha).use { sink ->
                checkNotNull(resolver.openInputStream(row.receivedFile.location)).use { input ->
                    copyExact(input, sink, row.size) { context.ensureActive() }
                }
            }
            sha.digest().also { actual ->
                row.digest?.let { check(MessageDigest.isEqual(Base64.getDecoder().decode(it), actual)) }
            }
        }
    }

    private fun save(resolver: ContentResolver, tree: Uri?, name: String, size: Long, session: InboxBatch,
                     publish: (() -> Unit) -> Unit, gallery: Boolean = false, afterPublish: () -> Unit = {},
                     checkpoint: (Long) -> ResumeCheckpoint? = { null },
                     saved: (Uri, String, ByteArray, Long, () -> String) -> Unit,
                     read: (Uri, OutputStream) -> ByteArray) {
        check(!gallery || tree == null)
        if (tree == null) {
            val free = Environment.getExternalStorageDirectory().usableSpace
            if (free < size + DOWNLOAD_RESERVE) throw DownloadSpace(checkpoint(free))
        }
        val staged = tree?.let { SafInbox.stage(resolver, it, inboxMime(name)) }
        var file = staged?.uri ?: pending(resolver, name, gallery)
        var published = false
        try {
            val stream = staged?.open() ?: resolver.openOutputStream(file, "w") ?: throw IOException("Cannot open download")
            val startedAt = SystemClock.elapsedRealtime()
            val expected = read(file, stream)
            if (size <= 16L shl 20 && !MessageDigest.isEqual(expected, resolver.fileDigest(file)))
                throw IOException("Readback failed")
            var display = if (tree == null) name else nextName(resolver, tree, name, session)
            publish {
                if (staged != null) {
                    val (uri, actual) = staged.publish(display)
                    file = uri
                    display = actual
                } else {
                    val values = ContentValues().apply { put(MediaStore.MediaColumns.IS_PENDING, 0) }
                    if (resolver.update(file, values, null, null) != 1) throw IOException("Publish failed")
                }
                published = true
                afterPublish()
            }
            val elapsed = SystemClock.elapsedRealtime() - startedAt
            saved(file, display, expected, elapsed) {
                if (staged != null) display
                else resolver.query(file, arrayOf(MediaStore.MediaColumns.DISPLAY_NAME), null, null, null)
                    ?.use { if (it.moveToFirst()) it.getString(0) else null }
                    ?: throw IOException("Missing published filename")
            }
        } finally {
            if (!published) {
                if (staged != null) staged.discard()
                else resolver.delete(file, null, null)
            }
        }
    }
}
