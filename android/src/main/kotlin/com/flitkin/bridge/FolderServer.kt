package com.flitkin.bridge

import android.content.ContentResolver
import android.content.Context
import android.database.Cursor
import android.net.Uri
import android.os.CancellationSignal
import android.os.SystemClock
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.widget.Toast
import java.io.*
import java.net.Socket
import java.nio.ByteBuffer
import java.text.Normalizer
import kotlinx.coroutines.*

internal data class SharedDocument(val grant: String, val doc: String, val item: FolderItem)

internal val folderColumns = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
    Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS)

internal const val DOCUMENT_ID_CHARS = 4096

internal fun safeTree(tree: Uri): Boolean {
    if (tree.scheme != "content" || tree.authority != "com.android.externalstorage.documents" ||
        !DocumentsContract.isTreeUri(tree) || tree.pathSegments.size != 2) return false
    val id = DocumentsContract.getTreeDocumentId(tree)
    val parts = id.substringAfter(':', "").split('/')
    val volume = id.substringBefore(':')
    if (volume.isEmpty() || volume.any { !it.isLetterOrDigit() && it != '-' && it != '_' }) return false
    if (parts.any { it.isEmpty() || it.startsWith('.') || '\\' in it || ':' in it || '\u0000' in it }) return false
    return !parts.first().equals("Android", true) ||
        (parts.size > 1 && !parts[1].equals("data", true) && !parts[1].equals("obb", true))
}

internal fun validateTree(resolver: ContentResolver, tree: Uri, writable: Boolean = false,
                          signal: CancellationSignal? = null, modified: (Long) -> Unit = {}): String {
    require(safeTree(tree))
    return resolver.query(tree.treeDocument(), folderColumns, null, null, null, signal)?.use {
        check(it.moveToFirst() && it.getString(0) == DocumentsContract.getTreeDocumentId(tree) &&
            it.getString(2) == Document.MIME_TYPE_DIR)
        check(!writable || it.getInt(5) and Document.FLAG_DIR_SUPPORTS_CREATE != 0)
        modified(it.getLong(4))
        it.getString(1)
    } ?: error(tr(R.string.read_directory_failed))
}

internal fun Cursor.entry(parent: String, id: String, exactName: Boolean = false): FolderItem? {
    val doc = getString(0) ?: return null
    val name = getString(1) ?: return null
    if (pendingShare.matches(name) || doc != "$parent/$name" || doc.length > DOCUMENT_ID_CHARS ||
        getInt(5) and (Document.FLAG_VIRTUAL_DOCUMENT or Document.FLAG_PARTIAL) != 0) return null
    val dir = getString(2) == Document.MIME_TYPE_DIR
    if (!dir && (isNull(3) || getLong(3) !in 0L..MAX_FILE_BYTES)) return null
    val display = Normalizer.normalize(name, Normalizer.Form.NFC)
    try { validFileName(display.encodeToByteArray()) } catch (_: IOException) { return null }
    return FolderItem(id, if (exactName) name else display, if (dir) -1L else getLong(3), getLong(4))
}

internal fun SharedDocument.verify(resolver: ContentResolver, tree: Uri, signal: CancellationSignal? = null,
                                   flags: (Int) -> Unit = {}): Uri =
    verifyTreeItem(resolver, tree, doc, item, signal) { value, _ -> flags(value) }

internal fun verifyTreeItem(resolver: ContentResolver, tree: Uri, doc: String, item: FolderItem,
                            signal: CancellationSignal? = null, metadata: (Int, Long) -> Unit): Uri {
    check(doc.startsWith(DocumentsContract.getTreeDocumentId(tree) + "/"))
    val uri = DocumentsContract.buildDocumentUriUsingTree(tree, doc)
    signal?.throwIfCanceled()
    check(DocumentsContract.isChildDocument(resolver, tree.treeDocument(), uri))
    signal?.throwIfCanceled()
    resolver.query(uri, folderColumns, null, null, null, signal)?.use {
        check(it.moveToFirst() && it.getString(0) == doc)
        val current = checkNotNull(it.entry(doc.substringBeforeLast('/'), item.id))
        check(if (item.directory) current.directory && current.name == item.name else current == item)
        metadata(it.getInt(5), current.modified)
    } ?: throw IOException(tr(R.string.moved))
    return uri
}

internal fun writePage(output: DataOutputStream, items: List<FolderItem>, more: Boolean, roots: Boolean = false) {
    require(items.size <= FOLDER_PAGE_SIZE)
    val bytes = ByteArrayOutputStream()
    DataOutputStream(bytes).use { page ->
        page.writeByte(2)
        page.writeByte(items.size)
        page.writeBoolean(more)
        items.forEach { item ->
            for (field in listOf(item.id, item.name)) {
                val raw = field.encodeToByteArray()
                require(raw.size in 1..MAX_FILE_NAME_BYTES)
                page.writeByte(raw.size)
                page.write(raw)
            }
            page.writeLong(item.size)
            page.writeLong(item.modified)
            if (roots) page.writeByte(item.access.code)
        }
    }
    output.write(bytes.toByteArray())
    output.flush()
}

private fun listDocuments(resolver: ContentResolver, grant: FolderGrant, key: DirectoryKey, skip: Int,
                          attempt: SendAttempt, signal: android.os.CancellationSignal, deadline: Long,
                          retain: (FolderIndex) -> Unit): List<SharedDocument> {
    val children = DocumentsContract.buildChildDocumentsUriUsingTree(grant.tree, key.parent)
    val entries = mutableListOf<SharedDocument>()
    var offset = skip
    resolver.query(children, folderColumns, null, null, null, signal)?.use { cursor ->
        // Only continued browsing justifies enumerating beyond the requested page.
        if (skip == FOLDER_PAGE_SIZE && cursor.count in (2 * FOLDER_PAGE_SIZE + 1)..DIRECTORY_LIMIT &&
            indexScanner.tryAcquire()) {
            val index = try {
                cursor.scanIndex(key, true) {
                    attempt.checkRunning()
                    if (SystemClock.elapsedRealtime() >= deadline) throw DirectoryUnavailable(SORT_LIMIT)
                }
            } catch (_: DirectoryUnavailable) {
                cursor.moveToPosition(-1)
                null
            } finally { indexScanner.release() }
            if (index != null) {
                if (index.rows.size <= skip) return emptyList()
                if (index.rows.size > 2 * FOLDER_PAGE_SIZE) retain(index)
                return index.documents(skip)
            }
        }
        while (entries.size <= FOLDER_PAGE_SIZE && cursor.moveToNext()) {
            attempt.checkRunning()
            val item = cursor.entry(key.parent, "") ?: continue
            if (offset > 0) { offset--; continue }
            val id = if (item.directory) folderId() else THUMBNAIL_PREFIX + folderId()
            entries.add(SharedDocument(grant.id, cursor.getString(0), item.copy(id = id)))
        }
    } ?: throw IOException(tr(R.string.list_folder_failed))
    return entries
}

internal fun folderCheckDelay(elapsed: Long, now: Long, lastProgress: Long, waiting: Boolean,
                              temporaryUntil: Long?, grantUntil: Long): Long {
    var next = if (waiting || lastProgress < 0L) TRANSFER_STALL_MILLIS
        else TRANSFER_STALL_MILLIS - (elapsed - lastProgress)
    if (temporaryUntil != null) next = minOf(next, temporaryUntil - elapsed)
    if (grantUntil > 0L) next = minOf(next, grantUntil - now)
    return next.coerceIn(1L, TRANSFER_STALL_MILLIS)
}

internal fun serveFolder(app: Context, socket: Socket, input: DataInputStream, output: DataOutputStream,
                         pin: String, power: PowerPolicy, tail: Boolean, transport: Socket = socket) {
    val batch = SharedBatch(app)
    do {
        batch.more = false
        serveFolderItem(app, socket, input, output, pin, power, tail, transport, batch)
        batch.count++
    } while (batch.more && batch.count < MAX_BATCH_FILES)
    if (batch.history.failed) app.mainExecutor.execute {
        Toast.makeText(app, tr(R.string.shot_history_failed), Toast.LENGTH_LONG).show()
    }
}

internal class SharedBatch(app: Context) {
    var count = 0
    var more = false
    val names = DirectoryNames()
    val history = HistoryBuffer(app)
}

private fun serveFolderItem(app: Context, socket: Socket, input: DataInputStream, output: DataOutputStream,
                            pin: String, power: PowerPolicy, tail: Boolean, transport: Socket, batch: SharedBatch) {
    var work: Closeable? = null
    val signal = android.os.CancellationSignal()
    val attempt = SendAttempt(transport, signal::cancel)
    var responding = false
    var timer: Job? = null
    var disconnect: Job? = null
    try {
        socket.soTimeout = if (batch.count == 0) 15_000 else 45_000
        if (batch.count == 0 && !socket.directChannel(TAIL_BROWSE)) {
            output.standby(ACCEPT, TAIL_BROWSE)
        }
        val request = input.readUnsignedByte()
        val op = request and 127
        val more = request and 128 != 0
        require(op != RESUME_GET || socket.batchWire())
        if (more || batch.count != 0) {
            require(socket.batchWire() && (op == 1 || op == PUT_FILE || op == RESUME_GET))
        }
        val length = input.readUnsignedByte()
        require((op in 0..SORTED_LIST || op in STREAM_TREE..FIND_CHILD && socket.treeOp() == STREAM_TREE ||
            op == MEDIA && socket.mediaWire()) && length <= 64)
        val id = ByteArray(length).also(input::readFully).decodeToString()
        require(id.isFolderHandle() || (op == 0 && id.isEmpty()))
        val offset = input.readInt()
        require(offset >= 0 && (op == 0 || op == SORTED_LIST || offset == 0))
        if (op == 0 && id.isEmpty() && offset == 0) {
            val roots = FolderShares.roots(app, socket, pin, tail)
            responding = true
            writePage(output, roots, false, roots = true)
            return
        }
        val find = if (op == FIND_CHILD) validFileName(ByteArray(input.readUnsignedByte()).also(input::readFully)) else null
        val query = if (op == SORTED_LIST) SortedQuery.read(input, offset) else null
        val artwork = op == THUMBNAILS || op == MEDIA
        val route = if (tail) "Tailscale" else Bridge.state.value.localRoute
        fun denied(label: String) {
            val action = when (op) {
                1, RESUME_GET -> HistoryValue.DOWNLOAD
                2 -> HistoryValue.PREVIEW
                PUT_FILE -> HistoryValue.UPLOAD
                MAKE_DIR -> HistoryValue.CREATE_FOLDER
                STREAM_FILE -> HistoryValue.STREAM
                THUMBNAILS, MEDIA -> HistoryValue.THUMBNAIL
                else -> HistoryValue.BROWSE
            }
            FolderShares.note(app, pin, route, action.stored, label, denied = true)
        }
        val (grant, doc, until) = try {
            FolderShares.begin(app, socket, pin, tail, id, attempt, artwork = artwork)
        } catch (e: FolderError) {
            denied(FolderShares.grants(app, pin).firstOrNull { it.id == id.removePrefix(SORT_PREFIX) }?.name.orEmpty())
            throw e
        }
        val root = DocumentsContract.getTreeDocumentId(grant.tree)
        val label = grant.name + doc?.doc?.removePrefix(root).orEmpty()
        val write = op == PUT_FILE || op == MAKE_DIR
        if ((write && !(grant.access.writable && (doc == null || doc.item.directory))) ||
            (grant.access == FolderAccess.DROP && !(op == PUT_FILE && doc == null))) {
            denied(label)
            throw FolderError(msg(R.string.unauthorized))
        }
        if (!artwork) work = Bridge.beginWork() ?: return
        val waitingForRange = java.util.concurrent.atomic.AtomicBoolean(false)
        // SO_TIMEOUT cannot interrupt a blocked write when a grant expires.
        attempt.lastProgress = SystemClock.elapsedRealtime()
        val listingDeadline = attempt.lastProgress + 12_000L
        timer = CoroutineScope(Dispatchers.IO).launch {
            while (isActive) {
                val elapsed = SystemClock.elapsedRealtime()
                val next = try {
                    FolderShares.checkRead(app, socket, tail)
                    val waiting = waitingForRange.get() || attempt.finalizing ||
                        (op == PUT_FILE && socket.soTimeout == FINALIZE_TIMEOUT) ||
                        (op == RESUME_GET && attempt.digestStarted)
                    if (!waiting) check(!attempt.stalled(elapsed))
                    var timeout = folderCheckDelay(elapsed, System.currentTimeMillis(), attempt.lastProgress,
                        waiting, until, grant.until)
                    if (artwork || query != null) {
                        check(elapsed < listingDeadline)
                        timeout = minOf(timeout, listingDeadline - elapsed)
                    }
                    timeout
                } catch (e: Exception) {
                    if (isActive) {
                        if (e is SecurityException) Diagnostics.denied(LogEvent.SHARE_DENIED, e)
                        else Diagnostics.warn(if (write) LogEvent.SHARE_WRITE else LogEvent.SHARE_LOAD, e)
                        attempt.abort()
                        signal.cancel()
                    }
                    break
                }
                delay(next)
            }
        }
        val resolver = app.contentResolver
        validateTree(resolver, grant.tree, write, signal)
        val uri = doc?.verify(resolver, grant.tree, signal)
        if (write) {
            val target = FolderTarget(app, grant, doc, socket, pin, tail, route, label, attempt, batch, signal)
            if (op == MAKE_DIR) target.mkdir(input, output)
            else {
                responding = true
                socket.soTimeout = 45000
                power.duringTransfer { target.receive(input, output, power) }
                batch.more = more
            }
            return
        }
        if (op == STREAM_TREE || find != null) {
            check(doc == null || doc.item.directory)
            socket.soTimeout = 0
            if (socket.isConnected) disconnect = CoroutineScope(Dispatchers.IO).launch {
                runCatching { input.read() }
                if (isActive) {
                    signal.cancel()
                    attempt.abort()
                }
            }
            FolderShares.note(app, pin, route, HistoryValue.BROWSE.stored, label)
            if (find != null) {
                val (child, start) = try {
                    findChild(resolver, grant, doc?.doc ?: root, find, signal)
                } catch (_: ChildLookupBusy) {
                    FolderShares.checkRead(app, socket, tail)
                    responding = true
                    output.writeByte(RECEIVER_BUSY)
                    output.flush()
                    return
                }
                FolderShares.checkRead(app, socket, tail, listOf(child))
                responding = true
                output.writeByte(FIND_CHILD)
                output.writeInt(start)
                writePage(output, listOf(child.item), false)
                return
            }
            responding = true
            sendTree(resolver, grant, doc?.doc ?: root, signal, output) {
                FolderShares.checkRead(app, socket, tail)
                signal.throwIfCanceled()
                attempt.lastProgress = SystemClock.elapsedRealtime()
            }
            return
        }
        if (artwork) {
            check(doc == null || doc.item.directory)
            val variant = if (op == MEDIA) MediaVariant.read(input) else MediaVariant.THUMB
            val ids = readThumbnailIds(input)
            require(ids.size <= variant.count)
            val children = FolderShares.thumbnailDocuments(app, socket, tail, doc?.doc ?: root, ids)
            if (variant == MediaVariant.THUMB) FolderShares.note(app, pin, route, HistoryValue.THUMBNAIL.stored, label)
            else children.forEach { FolderShares.note(app, pin, route, HistoryValue.PREVIEW.stored, "$label/${it.item.name}") }
            responding = true
            sendThumbnails(resolver, grant.tree, children, output, op, variant, power.conserveFolders, signal) {
                attempt.lastProgress = SystemClock.elapsedRealtime()
                FolderShares.checkRead(app, socket, tail)
            }
            return
        }
        if (query != null) {
            check(doc == null || doc.item.directory)
            val key = DirectoryKey(pin, grant.id, doc?.doc ?: root, tail)
            fun checkScan() {
                attempt.checkRunning()
                signal.throwIfCanceled()
                if (SystemClock.elapsedRealtime() >= listingDeadline - 2_000L)
                    throw DirectoryUnavailable(SORT_LIMIT)
            }
            if (query.token.isEmpty() && socket.isConnected) {
                disconnect = CoroutineScope(Dispatchers.IO).launch {
                    runCatching { input.read() }
                    if (isActive) {
                        signal.cancel()
                        attempt.abort()
                    }
                }
            }
            val response = try {
                val index = FolderShares.beginIndex(app, socket, key, query.token)
                    ?: scanFolder(resolver, grant, key, signal, ::checkScan)
                val page = index.page(query.order, offset, ::checkScan)
                checkScan()
                FolderShares.publish(app, socket, index, query, page)
                FolderShares.note(app, pin, route, HistoryValue.BROWSE.stored, label)
                index.response(page, offset)
            } catch (e: DirectoryUnavailable) {
                FolderShares.checkRead(app, socket, tail)
                byteArrayOf(SORTED_LIST.toByte(), e.status.toByte())
            }
            responding = true
            output.write(response)
            output.flush()
            return
        }
        if (op == 0) {
            check(doc == null || doc.item.directory)
            val key = DirectoryKey(pin, grant.id, doc?.doc ?: root, tail)
            val cached = FolderShares.beginListing(app, socket, key, offset)
            var snapshot: FolderIndex? = null
            val entries = cached?.documents(offset) ?: listDocuments(resolver, grant, key, offset, attempt, signal,
                listingDeadline - 2_000L) { snapshot = it }
            val page = entries.take(FOLDER_PAGE_SIZE)
            FolderShares.publishListing(app, socket, key, page, snapshot)
            FolderShares.note(app, pin, route, HistoryValue.BROWSE.stored, label)
            responding = true
            writePage(output, page.map { it.item }, entries.size > page.size)
            return
        }
        val item = checkNotNull(doc).item
        val preview = op == 2
        require(!item.directory && (!preview || item.previewable))
        val sender = Computers.all.value.first { it.pin == pin && it.permanent }
        if (op == STREAM_FILE) {
            val descriptor = traceStream("FlitKin.SAF.open") {
                resolver.openFileDescriptor(checkNotNull(uri), "r", signal) ?: throw IOException()
            }
            ParcelFileDescriptor.AutoCloseInputStream(descriptor).use { file ->
                attempt.attach(file)
                val channel = file.channel
                check(channel.size() == item.size)
                doc.verify(resolver, grant.tree)
                FolderShares.checkRead(app, socket, tail)
                responding = true
                FolderShares.note(app, pin, route, HistoryValue.STREAM.stored, label)
                socket.soTimeout = 360_000
                power.duringTransfer {
                    val header = ByteBuffer.allocate(17).put(STREAM_FILE.toByte()).putLong(item.size).putLong(item.modified)
                    output.write(header.array())
                    output.flush()
                    var buffer = header
                    while (true) {
                        waitingForRange.set(true)
                        val start = input.readLong()
                        val count = input.readInt()
                        attempt.lastProgress = SystemClock.elapsedRealtime()
                        waitingForRange.set(false)
                        require(count in 1..STREAM_BLOCK && start in 0..item.size - count)
                        attempt.checkRunning()
                        if (buffer.capacity() < count + 4) {
                            val size = if (buffer === header && count <= 64 * 1024) count else STREAM_BLOCK
                            buffer = ByteBuffer.allocate(4 + size)
                        }
                        buffer.clear().limit(4 + count)
                        buffer.putInt(count)
                        traceStream("FlitKin.SAF.readAt") {
                            while (buffer.hasRemaining()) check(channel.read(buffer, start + buffer.position() - 4) > 0)
                        }
                        traceStream("FlitKin.SAF.size") { check(channel.size() == item.size) }
                        traceStream("FlitKin.SAF.verify") { doc.verify(resolver, grant.tree) }
                        traceStream("FlitKin.checkRead") { FolderShares.checkRead(app, socket, tail) }
                        traceStream("FlitKin.write") { output.write(buffer.array(), 0, count + 4) }
                        traceStream("FlitKin.flush") { output.flush() }
                        power.progress()
                    }
                }
            }
            return
        }
        socket.soTimeout = 45000
        power.duringTransfer {
            val source = resolver.openInputStream(checkNotNull(uri)) ?: throw IOException()
            source.use {
                FolderShares.checkRead(app, socket, tail)
                responding = true
                output.writeByte(1)
                output.flush()
                check(input.read() == 1)
                FolderShares.note(app, pin, route, if (preview) HistoryValue.PREVIEW.stored else HistoryValue.DOWNLOAD.stored, label)
                val started = SystemClock.elapsedRealtime()
                val checked = object : FilterInputStream(it) {
                    override fun read(b: ByteArray, off: Int, len: Int): Int {
                        val count = super.read(b, off, len)
                        check(grant.active(System.currentTimeMillis()))
                        check(until == null || SystemClock.elapsedRealtime() < until)
                        return count
                    }

                    override fun read(): Int {
                        val end = super.read()
                        doc.verify(resolver, grant.tree)
                        FolderShares.checkRead(app, socket, tail)
                        return end
                    }
                }
                val actual = sendDocument(input, output, checked, item.name, item.size, attempt, resume = op == RESUME_GET,
                    extended = socket.batchWire(), download = true, socket = socket) {
                    attempt.lastProgress = SystemClock.elapsedRealtime()
                    power.progress()
                }
                if (!preview) batch.history.add(TransferRecord("", actual, sender.name, item.size,
                    System.currentTimeMillis(), sent = true, devicePin = pin, route = route,
                    elapsedMillis = SystemClock.elapsedRealtime() - started))
            }
        }
        batch.more = more
    } catch (e: Exception) {
        if (e is SecurityException) Diagnostics.denied(LogEvent.SHARE_DENIED, e)
        else if (!socket.isClosed && e !is EOFException && e !is CancellationException)
            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
        if (!responding) runCatching { output.writeByte(0); output.flush() }
    } finally {
        disconnect?.cancel()
        timer?.cancel()
        FolderShares.finish(socket)
        work?.close()
    }
}
