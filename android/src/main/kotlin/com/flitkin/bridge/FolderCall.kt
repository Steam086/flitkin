package com.flitkin.bridge

import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.EOFException
import java.io.File
import java.io.IOException
import java.net.Socket
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first

internal const val FOLDER_CHANNEL = TAIL_BROWSE
internal const val BROWSE_OFFER = TAIL_BROWSE
internal const val FOLDER_PAGE_SIZE = 128

internal data class FolderItem(val id: String, val name: String, val size: Long, val modified: Long,
                               val access: FolderAccess = FolderAccess.READ, val resume: Boolean = false) {
    val directory get() = size == -1L
}

internal data class FolderPage(val route: String, val items: List<FolderItem> = emptyList(), val more: Boolean = false, val saved: String? = null,
                               val token: String = "", val total: Int = items.size, val treeOp: Int = 0, val foundOffset: Int = 0,
                               val media: Boolean = false, val providerSearch: Boolean = false,
                               val matches: ProviderMatches? = null)

internal class FolderError(val detail: UiMessage, val invalidated: Boolean = false, val retryable: Boolean = false) : IOException() {
    override val message get() = detail.render()
}

internal fun readFolderPage(input: DataInputStream, route: String, sorted: Boolean = false,
                            roots: Boolean = false, resume: Boolean = false): FolderPage {
    val count = input.readUnsignedByte()
    val more = input.readUnsignedByte()
    require(count <= FOLDER_PAGE_SIZE && more <= 1 && (more == 0 || count == FOLDER_PAGE_SIZE))
    val seen = mutableSetOf<String>()
    val items = List(count) {
        val length = input.readUnsignedByte()
        require(length in 1..64)
        val id = ByteArray(length).also(input::readFully).decodeToString()
        require(id.isFolderHandle() && seen.add(id))
        val name = validFileName(ByteArray(input.readUnsignedByte()).also(input::readFully))
        val size = input.readLong()
        require(size in -1L..MAX_FILE_BYTES)
        val modified = input.readLong()
        if (!roots) return@List FolderItem(id, name, size, modified)
        require(size == -1L && modified == 0L)
        val code = input.readUnsignedByte()
        FolderAccess.entries.find { it.code == code }?.let { FolderItem(id, name, size, modified, it, resume) }
    }.filterNotNull()
    return FolderPage(route, if (sorted) items else items.sortedWith(compareBy({ !it.directory }, { it.name.lowercase() })), more == 1)
}

internal class FolderCall(
    val peer: Computer,
    private val parent: String = "",
    private val offset: Int = 0,
    private val file: FolderItem? = null,
    val batchId: String? = null,
    private val preview: File? = null,
    private val upload: FolderUpload? = null,
    private val mkdir: String? = null,
    resume: Boolean = false,
    private val stream: StreamBuffer? = null,
    private val thumbnails: ArtworkBatch? = null,
    private val sorted: SortedQuery? = null,
    private val find: String? = null,
    private val search: ProviderQuery? = null,
    private val treeRoute: String? = null,
    private val tree: TreeSink? = null,
    private val treeAccepted: ((Int) -> Unit)? = null,
    private val listingTail: Boolean? = null,
    val gallery: Boolean = false,
    val downloadKey: String? = null,
    val offsetSent: (Long) -> Unit = {},
    val onDownloaded: ((TransferRecord) -> Unit)? = null,
    private val onProgress: (Long) -> Unit = {}
) {
    var resumable = resume && preview == null && (file?.size ?: 0L) >= RESUME_MIN
        private set
    val streaming get() = stream != null
    @Volatile var awaitingLanOffer = false
        private set
    val resumeScope get() = checkNotNull(file).modified.toString()
    @Volatile private var receiving = false
    private val receiveDone = CompletableDeferred<Unit>()
    private val started = CompletableDeferred<Unit>()
    private val result = CompletableDeferred<FolderPage>()
    private var last = 0L
    internal var inboxBatch = InboxBatch()
        private set
    private var next: FolderCall? = null
    private var lookup: Proof? = null
    private var originalRoute: String? = null
    private var continuing = false
    private var onSaved: ((FolderPage) -> Unit)? = null

    companion object {
        suspend fun transfer(calls: List<FolderCall>, saved: (Int, FolderPage) -> Unit): Unit = Bridge.withClientTransfer {
            require(calls.size in 1..MAX_BATCH_FILES)
            val event = if (calls.first().upload != null) LogEvent.UPLOAD else LogEvent.DOWNLOAD
            val task = Diagnostics.begin(event, calls.size, peer = calls.first().peer.pin)
            var count = 0
            var bytes = 0L
            try {
                transferBatch(calls, task) { index, page ->
                    saved(index, page)
                    val call = calls[index]
                    count++
                    bytes += (call.file?.size ?: call.upload?.meta?.size ?: 0L).coerceAtLeast(0L)
                }
                task?.finish(count = count, bytes = bytes)
            } catch (e: Exception) {
                task?.finish(e, count = count, bytes = bytes,
                    stage = if (e is MissingReceipt) LanStage.RECEIPT else LanStage.PAYLOAD,
                    reason = if (e is MissingReceipt) "receipt_missing" else null)
                throw e
            }
        }

        private suspend fun transferBatch(calls: List<FolderCall>, task: DiagnosticTask?, saved: (Int, FolderPage) -> Unit) {
            var confirmed = 0
            val inbox = InboxBatch()
            calls.forEachIndexed { i, call ->
                require(call.peer == calls.first().peer && (call.file != null || call.upload != null) &&
                    call.stream == null && call.preview == null && call.thumbnails == null)
                call.inboxBatch = inbox
                call.next = calls.getOrNull(i + 1)
                call.onSaved = { saved(i, it); confirmed++ }
            }
            while (confirmed < calls.size) {
                try {
                    calls[confirmed].run()
                } catch (lost: MissingReceipt) {
                    val call = calls[confirmed]
                    val proof = lost.proof ?: throw lost
                    val source = call.upload ?: throw lost
                    val query = FolderCall(call.peer, call.parent, upload = source,
                        treeRoute = call.treeRoute, listingTail = call.listingTail)
                    query.lookup = proof
                    Diagnostics.note(LogEvent.RECEIPT, LanStage.QUERY, "receipt_missing", lost, task, timeoutMs = RECEIPT_QUERY_MS)
                    val page = try {
                        withTimeoutOrNull(RECEIPT_QUERY_MS.toLong()) { query.run() } ?: throw lost
                    } catch (cancel: CancellationException) { throw cancel }
                    catch (e: Exception) {
                        Diagnostics.note(LogEvent.RECEIPT, LanStage.QUERY, "receipt_failed", e, task, timeoutMs = RECEIPT_QUERY_MS)
                        throw lost
                    }
                    Diagnostics.note(LogEvent.RECEIPT, LanStage.QUERY, "receipt_recovered", task = task, level = LogLevel.INFO)
                    val route = checkNotNull(call.originalRoute)
                    source.record(call.peer, route, call.batchId, checkNotNull(page.saved), 0)
                    saved(confirmed, page.copy(route = route))
                    confirmed++
                }
            }
        }
    }

    fun progress(done: Long) {
        val now = System.nanoTime()
        if (done == (file?.size ?: upload?.meta?.size) || now - last > 100_000_000L) {
            last = now
            onProgress(done)
        }
    }

    fun validate(manifest: Manifest) {
        val selected = checkNotNull(file)
        check(manifest.id == null && manifest.files.single() == FileMetadata(selected.name, selected.size))
    }

    fun sendRequest(destination: DataOutputStream, treeOp: Int = 0) {
        val frame = ByteArrayOutputStream()
        val output = DataOutputStream(frame)
        val id = (file?.id ?: parent).encodeToByteArray()
        require(id.size <= 64 && offset >= 0 && file?.directory != true)
        val op = when {
            search != null -> {
                require(parent.isFolderHandle() && offset == 0 && treeOp == PROVIDER_SEARCH && !peer.mobile)
                PROVIDER_SEARCH
            }
            find != null -> {
                require(parent.isFolderHandle() && offset == 0 && treeOp == STREAM_TREE)
                FIND_CHILD
            }
            tree != null -> {
                require(parent.isFolderHandle() && file == null && offset == 0 && sorted == null)
                treeOp
            }
            thumbnails != null -> {
                require(parent.isFolderHandle() && offset == 0 && file == null && stream == null &&
                    preview == null && upload == null && mkdir == null)
                thumbnails.op
            }
            stream != null -> {
                require(file == stream.item && offset == 0 && !resumable && preview == null && upload == null && mkdir == null)
                STREAM_FILE
            }
            upload != null -> PUT_FILE
            mkdir != null -> MAKE_DIR
            sorted != null -> {
                require(parent.isFolderHandle() && file == null && preview == null)
                SORTED_LIST
            }
            file == null -> 0
            preview != null -> 2
            resumable -> RESUME_GET
            else -> 1
        }
        if (op == PUT_FILE || op == MAKE_DIR) require(parent.isNotEmpty() && offset == 0 && file == null)
        output.writeByte(if (continuing) op or 128 else op)
        output.writeByte(id.size)
        output.write(id)
        output.writeInt(offset)
        if (mkdir != null) {
            val name = mkdir.encodeToByteArray()
            validFileName(name)
            output.writeByte(name.size)
            output.write(name)
        }
        if (find != null) {
            val name = find.encodeToByteArray()
            validFileName(name)
            output.writeByte(name.size)
            output.write(name)
        }
        search?.write(output)
        sorted?.write(output, offset)
        thumbnails?.write(output)
        frame.writeTo(destination)
        destination.flush()
    }

    fun disconnected() {
        started.complete(Unit)
        result.completeExceptionally(FolderError(msg(R.string.connection_lost), retryable = true))
    }

    fun requireActive() {
        if (result.isCancelled) throw CancellationException("Download stopped")
        check(result.isActive)
    }

    fun exchange(socket: Socket, via: String, input: DataInputStream, output: DataOutputStream,
                 power: PowerPolicy? = null, receive: (FolderCall) -> Boolean) {
        var item = this
        while (true) {
            val following = item.next?.takeIf { socket.batchWire() }
            item.continuing = following != null
            item.exchangeOne(socket, via, input, output, power, receive)
            if (following == null || item.result.isCancelled) return
            item = following
        }
    }

    private fun exchangeOne(socket: Socket, via: String, input: DataInputStream, output: DataOutputStream,
                            power: PowerPolicy?, receive: (FolderCall) -> Boolean) {
        awaitingLanOffer = false
        started.complete(Unit)
        try {
            check(result.isActive)
            if (onSaved != null) progress(0)
            originalRoute = via
            if (lookup != null) check(socket.batchWire())
            if (!socket.batchWire()) resumable = false
            Computers.sessions.authorizedPeer(socket, peer.pin) {}
            socket.soTimeout = if (thumbnails == null) TRANSFER_STALL_MILLIS.toInt() else 6000
            if (treeRoute != null && treeRoute != via) throw FolderError(msg(R.string.route_changed))
            if (thumbnails != null && thumbnails.tail != (via == "Tailscale"))
                throw FolderError(msg(R.string.route_changed))
            if (thumbnails?.op == MEDIA && !socket.mediaWire())
                throw FolderError(msg(R.string.capabilities_changed))
            val op = when {
                search != null -> {
                    if (!socket.searchWire()) throw FolderError(msg(R.string.capabilities_changed))
                    PROVIDER_SEARCH
                }
                tree != null || find != null -> socket.treeOp()
                else -> 0
            }
            if (stream != null && !stream.connectedOnce) stream.startup?.checkpoint(LanStage.CHANNEL)
            sendRequest(output, op)
            val reply = input.read()
            if (search != null && reply != 0) {
                if (reply == RECEIVER_BUSY) throw FolderError(msg(R.string.folder_busy))
                require(reply == PROVIDER_SEARCH)
                val matches = readProviderMatches(input, search.text)
                Computers.sessions.requireActive(socket)
                result.complete(FolderPage(via, matches = matches))
                return
            }
            if (find != null && reply != 0) {
                if (reply == RECEIVER_BUSY) throw FolderError(msg(R.string.folder_busy))
                require(reply == FIND_CHILD)
                val offset = input.readInt()
                require(offset >= 0 && offset % FOLDER_PAGE_SIZE == 0 && input.read() == 2)
                val found = readFolderPage(input, via)
                require(found.items.single().name == find)
                Computers.sessions.requireActive(socket)
                result.complete(found.copy(foundOffset = offset, media = socket.mediaWire()))
                return
            }
            if (op != 0 && reply != 0) {
                require(reply == op)
                treeAccepted?.invoke(op)
                receiveTree(socket, input, op)
                Computers.sessions.requireActive(socket)
                result.complete(FolderPage(via, treeOp = op))
                return
            }
            if (thumbnails != null) {
                if (reply == -1) throw EOFException()
                if (reply == 0) throw DirectoryUnavailable(SORT_EXPIRED)
                check(reply == thumbnails.op)
                thumbnails.read(input) {
                    requireActive()
                    Computers.sessions.requireActive(socket)
                }
                result.complete(FolderPage(via))
                return
            }
            if (stream != null) {
                if (reply == 0) throw FolderError(msg(R.string.share_unavailable))
                if (reply != STREAM_FILE) throw FolderError(msg(R.string.streaming_unavailable))
                val prime = if (via != "Tailscale" && !peer.mobile) STREAM_BLOCK else SMALL_FRAME
                fun play() = stream.exchange(socket, input, output, prime) { power?.progress() }
                if (power == null) play() else power.duringTransfer(::play)
                disconnected()
                return
            }
            if (sorted != null && reply != 0) {
                check(reply == SORTED_LIST)
                val page = sorted.readPage(input, via, offset)
                Computers.sessions.requireActive(socket)
                result.complete(page.copy(media = socket.mediaWire(), providerSearch = !peer.mobile && socket.searchWire()))
                return
            }
            when (reply) {
                0 -> throw FolderError(msg(R.string.share_expired_refresh), invalidated = true)
                1 -> {
                    check(file != null)
                    if (preview != null) {
                        check(file.previewable)
                        validate(readManifest(input, output))
                        val digest = readPayload(input, output, file.size, preview.outputStream(), progress = ::progress)
                        Computers.sessions.requireActive(socket)
                        requireActive()
                        sendReceipt(output, digest, file.name)
                    } else try {
                        receiving = true
                        requireActive()
                        if (!receive(this)) throw FolderError(msg(R.string.save_failed))
                    } finally {
                        receiveDone.complete(Unit)
                    }
                    result.complete(FolderPage(via))
                }
                MAKE_DIR -> {
                    check(mkdir != null)
                    result.complete(FolderPage(via, saved = mkdir))
                }
                PUT_FILE -> {
                    val task = checkNotNull(upload)
                    fun send() {
                        val actual = lookup?.query(input, output) ?: task.send(socket, input, output, peer, via, batchId) {
                            requireActive()
                            power?.progress()
                            progress(it)
                        }
                        result.complete(FolderPage(via, saved = actual))
                    }
                    if (power == null) send() else power.duringTransfer(::send)
                }
                2 -> {
                    check(file == null && mkdir == null && upload == null)
                    val page = readFolderPage(input, via, roots = parent.isEmpty(), resume = socket.batchWire())
                    Computers.sessions.requireActive(socket)
                    result.complete(page.copy(media = socket.mediaWire(), providerSearch = !peer.mobile && socket.searchWire()))
                }
                else -> disconnected()
            }
        } catch (e: Exception) {
            if (result.isActive && e !is CancellationException) {
                Diagnostics.warn(if (upload != null || mkdir != null) LogEvent.SHARE_WRITE else LogEvent.SHARE_LOAD, e)
            }
            result.completeExceptionally(e)
        }
    }

    private fun receiveTree(socket: Socket, input: DataInputStream, op: Int) {
        val progress = java.util.concurrent.atomic.AtomicLong(System.nanoTime())
        val watchdog = CoroutineScope(Dispatchers.IO).launch {
            while (isActive) {
                delay(5000)
                if (System.nanoTime() - progress.get() > TRANSFER_STALL_NANOS) {
                    socket.closeQuietly()
                    break
                }
            }
        }
        try {
            readTree(input, op, {
                requireActive()
                Computers.sessions.requireActive(socket)
            }) { rows ->
                checkNotNull(tree)(rows)
                progress.set(System.nanoTime())
            }
        } finally { watchdog.cancel() }
    }

    private suspend fun reserveLan(tail: Boolean): Socket? {
        val timeout = if (tail) 500L else 5000L
        val start = System.nanoTime()
        while (true) {
            val remaining = timeout - (System.nanoTime() - start) / 1_000_000
            withTimeoutOrNull(remaining) { Outbox.ready.first { peer.pin in it } } ?: return null
            currentCoroutineContext().ensureActive()
            val socket = Outbox.reserve(this)
            // Two cover batches can wake for one standby. Wait for the next one within the same deadline.
            if (socket != null || thumbnails == null || peer.pin in Outbox.ready.value) return socket
        }
    }

    suspend fun run(): FolderPage = withContext(Dispatchers.IO) {
        // Background artwork must never switch a LAN request to mobile data.
        val work = if (thumbnails == null) Bridge.beginWork() ?: throw FolderError(msg(R.string.turn_on_first)) else null
        work.use {
            check(Bridge.state.value.enabled)
            check(peer.permanent && Computers.all.value.any {
                it.pin == peer.pin && it.permanent && it.mobile == peer.mobile && it.route == peer.route
            })
            val tail = peer.route?.enabled == true && thumbnails?.tail != false && listingTail != false
            val lan = if (peer.lanAllowed && !peer.mobile && thumbnails?.tail != true && listingTail != true) {
                if (stream == null && thumbnails == null) VideoPlayback.yieldIfReleased(peer.pin)
                reserveLan(tail)
            } else null
            if (lan == null && !tail && !peer.mobile) throw FolderError(msg(R.string.desktop_busy), retryable = true)
            val socket = lan ?: Socket()
            var current = this@FolderCall
            var finished = false
            try {
                if (lan != null) {
                    ensureActive()
                    Computers.sessions.requireActive(lan)
                    awaitingLanOffer = true
                    synchronized(lan) { lan.getOutputStream().standby(OFFER, TAIL_BROWSE) }
                } else {
                    val links = Outbox.remoteBrowser()
                    val phones = Outbox.phoneBrowser()
                    launch {
                        try {
                            socket.use {
                                if (peer.mobile) checkNotNull(phones).browse(this@FolderCall, it)
                                else checkNotNull(links).browse(this@FolderCall, it)
                            }
                        } catch (e: Exception) {
                            Diagnostics.warn(LogEvent.SHARE_LOAD, e)
                            result.completeExceptionally(FolderError(msg(if (peer.mobile) R.string.phones_same_lan else R.string.tail_failed)))
                        } finally { disconnected() }
                    }
                }
                withTimeoutOrNull(20_000) { started.await() } ?: throw FolderError(msg(R.string.reconnect_timeout), retryable = true)
                var page: FolderPage
                do {
                    page = current.result.await()
                    current.onSaved?.let { notify ->
                        if (current.onDownloaded != null) notify(page)
                        else withContext(Dispatchers.Main.immediate) { notify(page) }
                    }
                    if (!current.continuing) break
                    current = checkNotNull(current.next)
                } while (true)
                finished = true
                page
            } finally {
                if (!finished) {
                    val unfinished = generateSequence(current) { it.next }.toList()
                    current.result.cancel()
                    if (!currentCoroutineContext().isActive) unfinished.forEach { it.result.cancel() }
                    socket.closeQuietly()
                    // A reverse socket may still be copying a retained prefix out of MediaStore.
                    withContext(NonCancellable) {
                        unfinished.filter { it.receiving }.forEach { it.receiveDone.await() }
                    }
                }
            }
        }
    }
}
