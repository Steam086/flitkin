package com.flitkin.bridge

import android.content.ContentResolver
import android.os.CancellationSignal
import android.os.SystemClock
import android.provider.DocumentsContract
import java.io.*
import java.text.Normalizer
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit

internal const val NAME_TREE = 9
internal const val STREAM_TREE = 10
internal const val FIND_CHILD = 11
private const val MAX_FRAME = 2 + 128 * (2 + MAX_FILE_NAME_BYTES + 16)
internal const val TREE_DEPTH = 64
internal const val TREE_PATH_BYTES = 4096
internal const val TREE_TIMEOUT_MS = 45_000L
internal class IncompleteTree : IOException()
internal typealias TreeSink = (List<SearchName>) -> Unit

internal fun readTree(input: DataInputStream, op: Int, check: () -> Unit, sink: TreeSink) {
    fun entry(source: DataInputStream, parent: String, names: MutableSet<String>): SearchName {
        val name = validFileName(ByteArray(source.readUnsignedByte()).also(source::readFully))
        require(Normalizer.isNormalized(name, Normalizer.Form.NFC) && names.add(name))
        val size = source.readLong()
        require(size in -1L..MAX_FILE_BYTES)
        return SearchName(parent, name, size < 0, size, source.readLong())
    }
    class Branch(val path: String) {
        val names = HashSet<String>()
    }
    val stack = mutableListOf<Branch?>(Branch(""))
    if (op == NAME_TREE) {
        when (input.readUnsignedByte()) {
            SORT_LIMIT -> throw IncompleteTree()
            0 -> Unit
            else -> error(tr(R.string.invalid_tree))
        }
        var budget = 8 shl 20
        var remaining = input.readUnsignedShort().also { require(it <= DIRECTORY_LIMIT) }
        while (remaining > 0) {
            check()
            val batch = List(minOf(remaining, 128)) {
                val parent = checkNotNull(stack.getOrNull(input.readUnsignedShort()))
                val row = entry(input, parent.path, parent.names)
                budget -= row.path.encodeToByteArray().size
                require(budget >= 0)
                stack.add(if (row.directory) Branch(row.path) else null)
                row
            }
            remaining -= batch.size
            sink(batch)
        }
        return
    }
    require(op == STREAM_TREE)
    val bytes = ByteArray(MAX_FRAME)
    while (true) {
        check()
        val length = input.readUnsignedShort()
        if (length == 0) return
        if (length == 65535) throw IncompleteTree()
        require(length in 2..MAX_FRAME)
        input.readFully(bytes, 0, length)
        val source = DataInputStream(ByteArrayInputStream(bytes, 0, length))
        val count = source.readUnsignedShort()
        require(count in 1..128)
        val batch = List(count) {
            val depth = source.readUnsignedByte()
            require(depth <= TREE_DEPTH && depth < stack.size)
            while (stack.lastIndex > depth) stack.removeAt(stack.lastIndex)
            val parent = checkNotNull(stack.last())
            val row = entry(source, parent.path, parent.names)
            if (row.directory) stack.add(Branch(row.path))
            row
        }
        require(source.available() == 0)
        check()
        sink(batch)
    }
}

internal class TreeFrames(private val out: DataOutputStream, private val authorize: () -> Unit) {
    private val buffer = ByteArrayOutputStream(MAX_FRAME)
    private val rows = DataOutputStream(buffer)
    private var count = 0
    private var start = System.nanoTime()

    fun add(depth: Int, item: FolderItem): Boolean {
        val name = item.name.encodeToByteArray()
        require(depth in 0..TREE_DEPTH && name.size in 1..MAX_FILE_NAME_BYTES)
        rows.writeByte(depth)
        rows.writeByte(name.size)
        rows.write(name)
        rows.writeLong(item.size)
        rows.writeLong(item.modified)
        if (++count < 128 && System.nanoTime() - start < 80_000_000L) return false
        flush()
        return true
    }

    private fun flush() {
        authorize()
        if (count == 0) return
        out.writeShort(buffer.size() + 2)
        out.writeShort(count)
        buffer.writeTo(out)
        out.flush()
        count = 0
        buffer.reset()
        start = System.nanoTime()
    }

    fun finish(success: Boolean) {
        flush()
        out.writeShort(if (success) 0 else 65535)
        out.flush()
    }
}

private val treeSession = Semaphore(1)

internal fun sendTree(resolver: ContentResolver, grant: FolderGrant, root: String, signal: CancellationSignal,
                      out: DataOutputStream, authorize: () -> Unit) {
    authorize()
    out.writeByte(STREAM_TREE)
    out.flush()
    if (!treeSession.tryAcquire()) {
        out.writeShort(65535)
        out.flush()
        return
    }
    var held = false
    val deadline = SystemClock.elapsedRealtime() + TREE_TIMEOUT_MS
    fun release() {
        if (held) indexScanner.release()
        held = false
    }
    fun acquire() {
        while (!held) {
            signal.throwIfCanceled()
            check(SystemClock.elapsedRealtime() < deadline)
            held = indexScanner.tryAcquire(50, TimeUnit.MILLISECONDS)
        }
    }
    try {
        val frames = TreeFrames(out) {
            release()
            authorize()
        }
        fun visit(parent: String, depth: Int) {
            require(depth <= TREE_DEPTH)
            val children = DocumentsContract.buildChildDocumentsUriUsingTree(grant.tree, parent)
            val cursor = resolver.query(children, folderColumns, null, null, null, signal) ?: error(tr(R.string.directory_unavailable))
            cursor.use {
                while (it.moveToNext()) {
                    signal.throwIfCanceled()
                    check(SystemClock.elapsedRealtime() < deadline)
                    val item = it.entry(parent, "") ?: continue
                    val child = it.getString(0)
                    if (item.directory) {
                        val uri = DocumentsContract.buildDocumentUriUsingTree(grant.tree, child)
                        check(DocumentsContract.isChildDocument(resolver, grant.tree.treeDocument(), uri))
                    }
                    if (frames.add(depth, item)) acquire()
                    if (item.directory) visit(child, depth + 1)
                }
                check(!it.extras.getBoolean(DocumentsContract.EXTRA_LOADING) &&
                    it.extras.getString(DocumentsContract.EXTRA_ERROR) == null)
            }
        }
        val success = try { acquire(); visit(root, 0); true }
            catch (e: IOException) { throw e }
            catch (e: Exception) {
                Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                false
            }
        frames.finish(success)
    } finally {
        release()
        treeSession.release()
    }
}

internal class ChildLookupBusy : IOException()

private fun acquireLookup(signal: CancellationSignal) {
    repeat(20) {
        signal.throwIfCanceled()
        if (indexScanner.tryAcquire(50, TimeUnit.MILLISECONDS)) return
    }
    throw ChildLookupBusy()
}

internal fun findChild(resolver: ContentResolver, grant: FolderGrant, parent: String, name: String,
                       signal: CancellationSignal): Pair<SharedDocument, Int> {
    acquireLookup(signal)
    try {
        signal.throwIfCanceled()
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(grant.tree, parent)
        var found: Pair<SharedDocument, Int>? = null
        var offset = 0
        val cursor = resolver.query(children, folderColumns, null, null, null, signal) ?: error(tr(R.string.directory_unavailable))
        cursor.use {
            while (it.moveToNext()) {
                signal.throwIfCanceled()
                val item = it.entry(parent, "") ?: continue
                if (item.name == name) {
                    check(found == null)
                    val id = if (item.directory) folderId() else THUMBNAIL_PREFIX + folderId()
                    found = SharedDocument(grant.id, it.getString(0), item.copy(id = id)) to batchStart(offset)
                }
                offset++
            }
        }
        return checkNotNull(found)
    } finally { indexScanner.release() }
}
