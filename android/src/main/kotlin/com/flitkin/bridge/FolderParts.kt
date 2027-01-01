package com.flitkin.bridge

import android.content.Context
import android.os.Environment
import android.os.storage.StorageManager
import java.io.*
import java.net.Socket
import java.nio.file.Files
import java.nio.file.LinkOption
import java.nio.file.attribute.BasicFileAttributes
import java.security.MessageDigest
import kotlinx.coroutines.*

internal const val PUT_FILE = 3
internal const val MAKE_DIR = 4
internal const val RESUME_GET = 5
internal const val RESUME_MIN = 8L shl 20
internal const val FINALIZE_TIMEOUT = 15 * 60 * 1000

internal class DownloadSpace(val checkpoint: ResumeCheckpoint?) : IOException("Insufficient storage")

internal class ResumeCheckpoint(val name: String, val bytes: Long, val discard: () -> Boolean)

internal const val DOWNLOAD_RESERVE = 64L shl 20

internal object FolderParts {
    private val busy = mutableSetOf<String>()
    private fun directory(app: Context) = File(app.noBackupFilesDir, "folder-parts")
    private fun key(value: String) = MessageDigest.getInstance("SHA-256").digest(value.encodeToByteArray())
        .joinToString("") { "%02x".format(it) }
    private const val LIFE = 24 * 60 * 60 * 1000L
    private fun expired(file: File) = System.currentTimeMillis() - file.lastModified() >= LIFE

    private fun slot(pin: String, upload: Boolean, inbox: Boolean) = key(if (inbox) "$pin:inbox" else "$pin:$upload")
    private fun part(dir: File, slot: String, scope: String, file: FileMetadata) =
        File(dir, slot + "-" + key("$scope\u0000${file.name}\u0000${file.size}"))

    fun retainedBytes(app: Context, pin: String, scope: String, file: FileMetadata): Long {
        if (file.size < RESUME_MIN) return 0
        val slot = slot(pin, upload = false, inbox = false)
        val part = part(directory(app), slot, scope, file)
        return synchronized(this) {
            if (slot in busy || expired(part)) 0L
            else stamp(part)?.size()?.takeIf { it in 1..file.size } ?: 0L
        }
    }

    // Different mount points can share the same free space.
    private fun sameVolume(app: Context): Boolean = try {
        val storage = app.getSystemService(StorageManager::class.java)
        val privateVolume = storage.getUuidForPath(app.noBackupFilesDir)
        privateVolume == storage.getUuidForPath(Environment.getExternalStorageDirectory())
    } catch (_: Exception) {
        false
    }

    private fun stamp(part: File) = runCatching {
        Files.readAttributes(part.toPath(), BasicFileAttributes::class.java, LinkOption.NOFOLLOW_LINKS)
            .takeIf { it.isRegularFile && it.fileKey() != null }
    }.getOrNull()

    fun reclaimable(app: Context, pin: String, scope: String, file: FileMetadata, inbox: Boolean,
                    free: Long): ResumeCheckpoint? {
        val missing = file.size + DOWNLOAD_RESERVE - free
        if (file.size < RESUME_MIN || missing !in 1..file.size || !sameVolume(app)) return null
        val slot = slot(pin, upload = false, inbox = inbox)
        val part = part(directory(app), slot, scope, file)
        val original = synchronized(this) {
            if (slot in busy) return null
            stamp(part)?.takeIf { it.size() in missing..file.size && !expired(part) } ?: return null
        }
        var used = false
        return ResumeCheckpoint(file.name, original.size()) {
            synchronized(this) {
                val current = if (!used && slot !in busy) stamp(part) else null
                used = true
                current != null && current.fileKey() == original.fileKey() &&
                    current.size() == original.size() && current.creationTime() == original.creationTime() &&
                    current.lastModifiedTime() == original.lastModifiedTime() &&
                    !expired(part) && part.delete()
            }
        }
    }

    private var expiry: Job? = null
    @Synchronized fun expire(app: Context) {
        expiry?.cancel()
        var next = Long.MAX_VALUE
        directory(app).listFiles()?.forEach { file ->
            val slot = file.name.substringBefore('-')
            if (slot !in busy) {
                if (expired(file)) file.delete()
                else next = minOf(next, file.lastModified() + LIFE)
            }
        }
        if (next != Long.MAX_VALUE) expiry = CoroutineScope(Dispatchers.IO).launch {
            delay((next - System.currentTimeMillis()).coerceAtLeast(1000))
            expire(app.applicationContext)
        }
    }

    // A staging URI may later identify a published file. Never persist it.
    class Pending(val stream: OutputStream, val reopen: () -> InputStream)

    fun receive(app: Context, socket: Socket?, input: DataInputStream, output: DataOutputStream, pin: String,
                upload: Boolean, scope: String, file: FileMetadata, progress: (Long) -> Unit,
                pending: Pending? = null, inbox: Boolean = false, offsetSent: (Long) -> Unit = {},
                publish: (File, ByteArray) -> Unit): ByteArray {
        val slot = slot(pin, upload, inbox)
        synchronized(this) { check(busy.add(slot)) }
        try {
            val dir = directory(app)
            check(dir.isDirectory || dir.mkdirs() || dir.isDirectory)
            val part = part(dir, slot, scope, file)
            val extended = socket.batchWire()
            val others = dir.listFiles().orEmpty().filter { it.name.startsWith("$slot-") && it != part }
            others.sortedByDescending { it.lastModified() }.drop(if (extended) 3 else 0).forEach { check(it.delete()) }
            if (part.exists() && (expired(part) || part.length() > file.size || file.size < RESUME_MIN))
                check(part.delete())
            val offset = part.length()
            if (pending == null) check(dir.usableSpace >= file.size - offset + DOWNLOAD_RESERVE)
            val hash = MessageDigest.getInstance("SHA-256")
            var keep = offset > 0
            val direct = pending
            var done = 0L
            val digest = ByteArray(32)
            try {
                output.write(java.nio.ByteBuffer.allocate(9).put(1).putLong(offset).array())
                output.flush()
                withPayload { buf ->
                    offsetSent(offset)
                    if (offset > 0) {
                        val proof = part.inputStream().use { src ->
                            readPrefix(src, buf, hash, offset, extended, direct?.stream, progress)
                        }
                        done = offset
                        socket?.soTimeout = FINALIZE_TIMEOUT
                        if (extended) {
                            val expected = ByteArray(proof.size).also(input::readFully)
                            val mismatch = proof.indices.firstOrNull { expected[it] != proof[it] }
                            if (mismatch != null) {
                                val good = (mismatch / 32).toLong() * CHECKPOINT
                                keep = false
                                if (good > 0) {
                                    RandomAccessFile(part, "rw").use { it.setLength(good) }
                                    keep = true
                                }
                            }
                            output.writeByte(if (mismatch == null) 1 else 0)
                            output.flush()
                            if (mismatch != null) throw IOException("Resume prefix changed")
                            socket?.soTimeout = 45_000
                        }
                    }
                    keep = false
                    val dest = direct?.stream ?: FileOutputStream(part, true)
                    val sink = if (file.size - offset > DISK_BLOCK) dest.buffered(DISK_BLOCK) else dest
                    try {
                        sink.use {
                            while (done < file.size) {
                                val count = try {
                                    input.read(buf, 0, minOf(buf.size.toLong(), file.size - done).toInt())
                                        .also { if (it <= 0) throw EOFException() }
                                } catch (e: IOException) {
                                    keep = file.size >= RESUME_MIN && done > 0
                                    throw e
                                }
                                if (offset > 0 && done == offset) socket?.soTimeout = 45_000
                                sink.write(buf, 0, count)
                                hash.update(buf, 0, count)
                                done += count
                                try {
                                    progress(done)
                                } catch (cancel: CancellationException) {
                                    keep = file.size >= RESUME_MIN
                                    throw cancel
                                }
                            }
                        }
                        try {
                            input.readFully(digest)
                        } catch (e: IOException) {
                            keep = extended && file.size >= RESUME_MIN
                            throw e
                        }
                    } catch (failure: Exception) {
                        if (keep && direct != null) {
                            keep = offset > 0
                            if (done > offset && dir.usableSpace >= done - offset + DOWNLOAD_RESERVE) {
                                direct.reopen().use { source ->
                                    var skipped = 0L
                                    while (skipped < offset) {
                                        val n = source.skip(offset - skipped)
                                        if (n <= 0) throw EOFException()
                                        skipped += n
                                    }
                                    FileOutputStream(part, true).use { dst ->
                                        var copied = offset
                                        while (copied < done) {
                                            val n = source.read(buf, 0, minOf(done - copied, buf.size.toLong()).toInt())
                                            if (n <= 0) throw EOFException()
                                            dst.write(buf, 0, n)
                                            copied += n
                                        }
                                    }
                                }
                                keep = true
                            }
                        }
                        throw failure
                    }
                }
                if (!MessageDigest.isEqual(digest, hash.digest())) throw IOException("Digest mismatch")
                if (direct == null) publish(part, digest)
                return digest
            } finally {
                if (!keep) part.delete()
            }
        } finally {
            synchronized(this) { busy.remove(slot) }
            expire(app.applicationContext)
        }
    }
}

internal fun File.copyVerified(stream: OutputStream, digest: ByteArray, checkActive: () -> Unit) {
    val hash = MessageDigest.getInstance("SHA-256")
    withPayload { buf ->
        stream.use { sink ->
            inputStream().use { src ->
                while (true) {
                    checkActive()
                    val n = src.read(buf)
                    if (n < 0) break
                    sink.write(buf, 0, n)
                    hash.update(buf, 0, n)
                }
            }
        }
    }
    check(MessageDigest.isEqual(hash.digest(), digest))
}
