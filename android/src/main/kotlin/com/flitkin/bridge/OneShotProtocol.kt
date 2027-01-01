package com.flitkin.bridge

import android.content.Context
import java.io.*
import java.net.*
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import java.util.UUID
import java.util.concurrent.Semaphore
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow

internal const val SHOT_LIMIT = MAX_FILE_BYTES
private const val SHOT_CONFIRM_SECONDS = 45
private const val SHOT_OFFER_SECONDS = 60
internal fun shotNow() = System.currentTimeMillis() / 1000
internal fun InetSocketAddress.shotAddress() =
    if (address is Inet6Address) "[${address.hostAddress}]:$port" else "${address.hostAddress}:$port"

internal class OneShotQR(val endpoints: List<InetSocketAddress>, val pin: String, val token: ByteArray, val expires: Long) {
    fun format(): String {
        fun InetSocketAddress.fields() = "${address.hostAddress}|$port"
        return "FKT1|${endpoints.first().fields()}|$pin|${token.toHexString()}|$expires" +
            (endpoints.getOrNull(1)?.let { "|${it.fields()}" } ?: "")
    }

    companion object {
        fun parse(text: String, now: Long = shotNow()): OneShotQR {
            require(text.length <= 512)
            val f = text.trim().split('|')
            require(f[0] == "FKT1" && f.size in setOf(6, 8))
            fun endpoint(i: Int): InetSocketAddress {
                val port = f[i + 1]
                require(port.matches(Regex("[0-9]{1,5}")) && port.toInt() in 1024..65535)
                return InetSocketAddress(pairAddress(f[i]), port.toInt())
            }
            val hex = Regex("[0-9a-f]{64}")
            require(f[3].matches(hex) && f[4].matches(hex) && f[5].matches(Regex("[0-9]+")))
            val expires = f[5].toLong()
            require(expires > now)
            val addresses = if (f.size == 6) listOf(endpoint(1)) else listOf(endpoint(1), endpoint(6))
            return OneShotQR(addresses, f[3], f[4].hexToByteArray(), expires)
        }
    }
}

@ConsistentCopyVisibility
internal data class OneShotManifest private constructor(val sender: String, val files: List<FileMetadata>) {
    val total = files.fold(0L) { total, item -> Math.addExact(total, item.size) }

    companion object {
        operator fun invoke(sender: String, files: List<FileMetadata>): OneShotManifest {
            require(sender.encodeToByteArray(throwOnInvalidSequence = true).size <= 128 && files.size in 1..MAX_BATCH_FILES)
            return OneShotManifest(sender, files.map { it.normalized(SHOT_LIMIT) })
        }
    }
}

private fun DataInputStream.bytes(length: Int) = ByteArray(length).also(::readFully)
private fun DataInputStream.field(min: Int, max: Int) =
    bytes(readUnsignedShort().also { require(it in min..max) })

private fun DataOutputStream.field(text: String) {
    val bytes = text.encodeToByteArray()
    writeShort(bytes.size)
    write(bytes)
}

internal class OneShotWire(val input: DataInputStream, val output: DataOutputStream) {
    constructor(socket: SSLSocket) : this(DataInputStream(socket.inputStream.buffered()),
        DataOutputStream(socket.outputStream.buffered()))

    fun status(value: Int) {
        output.writeByte(value)
        output.flush()
    }

    fun clientProof(exporter: ByteArray, token: ByteArray?, code: String) {
        if (token != null) output.write(oneShotQRProof(exporter, token))
        else {
            val exchange = OneShotSpake2.Exchange(exporter, code, server = false)
            output.write(exchange.element)
            output.flush()
            val confirm = exchange.confirmations(input.bytes(OneShotSpake2.WIDTH))
            if (!MessageDigest.isEqual(confirm.server, input.bytes(32))) throw ShotError(R.string.shot_wrong_code)
            output.write(confirm.client)
        }
        output.flush()
        if (input.readUnsignedByte() != 1) throw ShotError(R.string.shot_rejected)
    }

    fun checkQR(exporter: ByteArray, token: ByteArray) =
        MessageDigest.isEqual(oneShotQRProof(exporter, token), input.bytes(32))

    // Reserve attempts before replying so concurrent requests share the limit.
    fun checkCode(exporter: ByteArray, code: String, attempts: ShotAttempts): Boolean {
        val a = input.bytes(OneShotSpake2.WIDTH)
        if (!attempts.reserve()) return false
        var valid = false
        try {
            val exchange = OneShotSpake2.Exchange(exporter, code, server = true)
            val confirm = exchange.confirmations(a)
            output.write(exchange.element)
            output.write(confirm.server)
            output.flush()
            valid = MessageDigest.isEqual(confirm.client, input.bytes(32))
            return valid
        } finally {
            if (!valid) attempts.failed()
        }
    }

    fun offer(manifest: OneShotManifest) {
        output.field(manifest.sender)
        output.writeInt(manifest.files.size)
        for (item in manifest.files) {
            output.field(item.name)
            output.writeLong(item.size)
        }
        output.flush()
    }

    fun manifest(): OneShotManifest {
        val sender = input.field(0, 128).decodeToString(throwOnInvalidSequence = true)
        val count = input.readInt().also { require(it in 1..MAX_BATCH_FILES) }
        return OneShotManifest(sender, List(count) {
            FileMetadata(validFileName(input.field(1, MAX_FILE_NAME_BYTES)), input.readLong().also { require(it in 0..SHOT_LIMIT) })
        })
    }

    fun send(source: InputStream, size: Long, awaitingReceipt: () -> Unit = {}, progress: (Long) -> Unit) = withPayload { buffer ->
        val sha = MessageDigest.getInstance("SHA-256")
        var sent = 0L
        while (sent < size) {
            val n = source.read(buffer, 0, minOf(size - sent, buffer.size.toLong()).toInt())
            if (n <= 0) throw EOFException()
            output.write(buffer, 0, n)
            sha.update(buffer, 0, n)
            sent += n
            progress(sent)
        }
        check(source.read() == -1)
        output.write(sha.digest())
        output.flush()
        awaitingReceipt()
        check(input.readUnsignedByte() == 1)
        validFileName(input.field(1, 255), 255)
    }

    fun receipt(name: String) {
        validFileName(name.encodeToByteArray(), 255)
        output.writeByte(1)
        output.field(name)
        output.flush()
    }
}

internal class ShotAttempts(private val exhausted: () -> Unit) {
    private val available = Semaphore(5)
    private val failures = AtomicInteger()
    fun reserve() = available.tryAcquire()
    fun failed() { if (failures.incrementAndGet() == 5) exhausted() }
}

internal class ShotError(val label: Int) : IOException()

internal sealed interface ShotStage {
    class Message(val label: Int, val finished: Boolean = false) : ShotStage
    class Ready(val qr: OneShotQR, val id: String, val code: String) : ShotStage
    class Prompt(val peer: String, val offer: OneShotManifest?, val expires: Long) : ShotStage {
        val answer = CompletableDeferred<Boolean>()
    }
    class Progress(val file: String, val index: Int, val count: Int, val done: Long, val total: Long) : ShotStage
}

internal class ShotRequest(val documents: List<SendSource.Document> = emptyList(),
                           val offer: OneShotManifest? = null, val confirm: Boolean = false,
                           val qr: OneShotQR? = null, val endpoints: List<InetSocketAddress> = emptyList(),
                           val code: String = "")

internal suspend fun <T> Closeable.guarded(block: suspend CoroutineScope.() -> T): T = coroutineScope {
    val guard = launch(Dispatchers.IO, start = CoroutineStart.UNDISPATCHED) {
        try { awaitCancellation() } finally { closeQuietly() }
    }
    try { block() } finally { guard.cancel() }
}

internal suspend fun <T : Any> serveOneShot(
    listeners: List<ServerSocket>, expires: Long,
    authenticate: (Socket, ShotAttempts) -> T?, task: DiagnosticTask? = null, serve: suspend (T) -> Unit
) = coroutineScope {
    val claimed = CompletableDeferred<Socket>()
    val attempts = ShotAttempts { claimed.completeExceptionally(ShotError(R.string.shot_attempts)) }
    val pending = mutableSetOf<Socket>()
    val authReported = AtomicBoolean()
    fun authFailed(error: Exception? = null) {
        if (isActive && !claimed.isCompleted && authReported.compareAndSet(false, true))
            Diagnostics.note(LogEvent.ONESHOT_SEND, LanStage.AUTHENTICATE, "auth_failed", error, task)
    }
    fun register(raw: Socket) = synchronized(pending) {
        !claimed.isCompleted && pending.size < 8 && pending.add(raw)
    }
    suspend fun handle(raw: Socket) {
        try {
            raw.guarded {
                val timeout = launch { delay(10_000); raw.closeQuietly() }
                val peer = try {
                    raw.soTimeout = 10_000
                    authenticate(raw, attempts) ?: run { authFailed(); return@guarded }
                } catch (e: CancellationException) { throw e }
                catch (e: Exception) { authFailed(e); return@guarded }
                finally { timeout.cancel() }
                if (shotNow() < expires && claimed.complete(raw)) {
                    listeners.forEach { it.closeQuietly() }
                    serve(peer)
                }
            }
        } finally {
            synchronized(pending) { pending.remove(raw) }
            raw.closeQuietly()
        }
    }

    var owner: Socket? = null
    try {
        for (listener in listeners) launch(Dispatchers.IO) {
            while (isActive && !claimed.isCompleted) {
                val raw = try { listener.accept() } catch (e: SocketException) {
                    if (isActive && !claimed.isCompleted && !listener.isClosed)
                        Diagnostics.note(LogEvent.ONESHOT_SEND, LanStage.LISTEN, "listener_failed", e, task)
                    break
                }
                if (register(raw)) launch { handle(raw) } else raw.closeQuietly()
            }
        }
        owner = withTimeoutOrNull(expires * 1000 - System.currentTimeMillis()) { claimed.await() }
            ?: throw ShotError(R.string.shot_expired)
    } finally {
        listeners.forEach { it.closeQuietly() }
        synchronized(pending) { pending.toList() }.filterNot { it === owner }.forEach { it.closeQuietly() }
    }
}

internal class OneShotSession(private val app: Context, private val lan: ShotLan, private val request: ShotRequest) {
    val stage = MutableStateFlow<ShotStage>(ShotStage.Message(R.string.connecting))
    private val history = HistoryBuffer(app)
    private val batch = UUID.randomUUID().toString()
    private var operation = if (request.offer != null) LanStage.LISTEN else LanStage.DIAL
    private var completed = 0
    private var bytes = 0L

    suspend fun run() = Bridge.withClientTransfer { runSession() }

    private suspend fun runSession() = withContext(Dispatchers.IO) {
        val task = Diagnostics.begin(if (request.offer != null) LogEvent.ONESHOT_SEND else LogEvent.ONESHOT_RECEIVE,
            stage = operation)
        val result = try {
            try {
                if (request.offer != null) listen(request.offer, task) else dial(task)
            } finally { history.flush() }
            task?.finish(count = completed, bytes = bytes, stage = operation, reason = "completed",
                published = if (request.offer == null) true else null)
            if (history.failed) R.string.shot_history_failed else R.string.shot_done
        } catch (e: Exception) {
            val label = when (e) {
                is ShotError -> e.label
                is SourceChanged -> R.string.source_changed
                else -> R.string.shot_failed
            }
            val reason = when (label) {
                R.string.shot_expired -> "expired"
                R.string.shot_declined, R.string.recipient_declined -> "declined"
                R.string.shot_attempts, R.string.shot_wrong_code, R.string.shot_rejected -> "auth_failed"
                R.string.source_changed -> "source_changed"
                else -> when {
                    !isActive || e is CancellationException -> "user_stop"
                    operation == LanStage.RECEIPT -> "receipt_failed"
                    operation == LanStage.LISTEN -> "listener_failed"
                    else -> "transfer_failed"
                }
            }
            task?.finish(e, cancelled = !isActive, count = completed, bytes = bytes,
                stage = if (reason == "auth_failed") LanStage.AUTHENTICATE else operation, reason = reason,
                published = if (request.offer == null && operation == LanStage.RECEIPT) true else null)
            if (e is CancellationException) throw e
            label
        }
        stage.value = ShotStage.Message(result, finished = true)
    }

    private suspend fun listen(offer: OneShotManifest, task: DiagnosticTask?) = coroutineScope {
        require(offer.files.size == request.documents.size)
        val cert = OneShotCert()
        val random = SecureRandom()
        val code = random.nextInt(1_000_000).toString().padStart(6, '0')
        val id = ByteArray(8).also(random::nextBytes).toHexString()
        val token = ByteArray(32).also(random::nextBytes)
        val listeners = mutableListOf<ServerSocket>()
        try {
            for (ip in lan.addresses) {
                try { listeners += ServerSocket(0, 8, ip) } catch (e: IOException) {
                    Diagnostics.note(LogEvent.ONESHOT_SEND, LanStage.LISTEN, "listener_failed", e, task)
                }
            }
            check(listeners.isNotEmpty())
            val qr = OneShotQR(listeners.map { it.localSocketAddress as InetSocketAddress }, cert.pin, token, shotNow() + 120)
            val ready = ShotStage.Ready(qr, id, code)
            stage.value = ready
            val discovery = launch { lan.advertise(app, ready) }
            try {
                serveOneShot(listeners, qr.expires, task = task, authenticate = { raw, attempts ->
                    if (!lan.accepts(raw.inetAddress)) return@serveOneShot null
                    val tls = cert.context.socketFactory.createSocket(raw, raw.inetAddress.hostAddress,
                        raw.port, true) as SSLSocket
                    tls.startOneShot()
                    val wire = OneShotWire(tls)
                    val key = tls.oneShotExporter()
                    val valid = if (tls.applicationProtocol == SHOT_QR) wire.checkQR(key, token)
                        else wire.checkCode(key, code, attempts)
                    if (valid) tls to wire else {
                        wire.status(0)
                        null
                    }
                }) { (tls, wire) ->
                    discovery.cancel()
                    operation = LanStage.AUTHENTICATE
                    stage.value = ShotStage.Message(R.string.shot_waiting)
                    tls.use {
                        wire.status(1)
                        send(tls, wire, offer)
                    }
                }
            } finally { discovery.cancel() }
        } finally { listeners.forEach { it.closeQuietly() } }
    }

    private suspend fun dial(task: DiagnosticTask?) = coroutineScope {
        val qr = request.qr
        if (qr != null && qr.expires <= shotNow()) throw ShotError(R.string.shot_expired)
        val endpoints = qr?.endpoints ?: request.endpoints
        val protocol = if (qr != null) SHOT_QR else SHOT_CODE
        val tlsContext = oneShotClient(qr?.pin)
        val targets = endpoints.filter { lan.accepts(it.address) && it.port in 1024..65535 }
        require(targets.size in 1..2)
        val winner = CompletableDeferred<Int>()
        val remaining = AtomicInteger(targets.size)
        val jobs = targets.mapIndexed { index, target ->
            launch {
                if (index > 0) delay(80)
                try {
                    Socket(Proxy.NO_PROXY).guardedDial(target) { raw ->
                        val tls = tlsContext.socketFactory.createSocket(raw, target.address.hostAddress, target.port, true) as SSLSocket
                        tls.use {
                            tls.startOneShot(protocol)
                            if (!winner.complete(index)) return@guardedDial
                            operation = LanStage.AUTHENTICATE
                            val wire = OneShotWire(tls)
                            wire.clientProof(tls.oneShotExporter(), qr?.token, request.code)
                            receive(tls, wire, task)
                        }
                    }
                } catch (e: CancellationException) { throw e }
                catch (e: Exception) {
                    if (winner.isCompleted && winner.await() == index) throw e
                    if (remaining.decrementAndGet() == 0) winner.completeExceptionally(e)
                }
            }
        }
        val chosen = winner.await()
        jobs.forEachIndexed { i, job -> if (i != chosen) job.cancel() }
    }

    private suspend fun Socket.guardedDial(target: InetSocketAddress, block: suspend (Socket) -> Unit) = guarded {
        bindLanSource(lan.state.pairSource(target.address)) { lan.state.wifiNetwork?.bindSocket(it) }
        connect(target, 4000)
        soTimeout = 10_000
        block(this@guardedDial)
    }

    private suspend fun approve(peer: String, offer: OneShotManifest?, wire: OneShotWire): android.net.Uri? {
        val seconds = if (offer == null) SHOT_CONFIRM_SECONDS else SHOT_OFFER_SECONDS
        val prompt = ShotStage.Prompt(peer, offer, shotNow() + seconds)
        stage.value = prompt
        val accepted = withTimeoutOrNull(seconds * 1000L) { prompt.answer.await() } == true
        if (!accepted) {
            wire.status(2)
            throw ShotError(R.string.shot_declined)
        }
        stage.value = ShotStage.Message(R.string.shot_waiting)
        val tree = if (offer == null) null else try {
            Destination.tree(app)?.also {
                SafInbox.probe(app.contentResolver, it, inboxMime(offer.files.first().name))
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) {
            runCatching { wire.status(2) }
            throw ShotError(R.string.check_destination).apply { initCause(e) }
        }
        currentCoroutineContext().ensureActive()
        wire.status(1)
        return tree
    }

    @androidx.annotation.VisibleForTesting
    internal suspend fun send(tls: SSLSocket, wire: OneShotWire, offer: OneShotManifest) {
        operation = LanStage.OFFER
        tls.soTimeout = SHOT_OFFER_SECONDS * 1000 + APPROVAL_GRACE_MS
        coroutineScope {
            val deadline = launch { delay(30_000); tls.closeQuietly() }
            try { wire.offer(offer) } finally { deadline.cancel() }
        }
        operation = LanStage.APPROVAL
        if (wire.input.readUnsignedByte() != 1) throw ShotError(R.string.recipient_declined)
        if (request.confirm) approve(tls.inetAddress.hostAddress.orEmpty(), null, wire) else wire.status(1)
        val job = currentCoroutineContext()
        transfer(tls, offer) { i, file, progress ->
            val doc = request.documents[i]
            val resolver = app.contentResolver
            val start = System.nanoTime()
            if (doc.checkedMetadata(resolver, SHOT_LIMIT) != file) throw SourceChanged()
            val actual = doc.openVerified(resolver, file) { job.ensureActive() }.use {
                wire.send(it, file.size, { operation = LanStage.RECEIPT }, progress)
            }
            history.add(TransferRecord("", actual, "", file.size, System.currentTimeMillis(), sent = true,
                elapsedMillis = (System.nanoTime() - start) / 1_000_000, route = HistoryValue.LAN.stored,
                batchId = batch, oneShot = true))
        }
    }

    @androidx.annotation.VisibleForTesting
    internal suspend fun receive(tls: SSLSocket, wire: OneShotWire, task: DiagnosticTask? = null) {
        operation = LanStage.OFFER
        tls.soTimeout = 30_000
        val offer = wire.manifest()
        val peer = if (offer.sender.isBlank()) "" else pairModel(offer.sender)
        operation = LanStage.APPROVAL
        val tree = approve(peer, offer, wire)
        tls.soTimeout = SHOT_CONFIRM_SECONDS * 1000 + APPROVAL_GRACE_MS
        if (wire.input.readUnsignedByte() != 1) throw ShotError(R.string.shot_declined)
        val session = InboxBatch()
        val job = currentCoroutineContext()
        transfer(tls, offer) { _, file, progress ->
            val name = try {
                Inbox.receiveOneShot(app, file, session, wire.input, progress, { job.ensureActive() }, tree) { uri, name, digest, elapsed ->
                    operation = LanStage.RECEIPT
                    completed++
                    bytes += file.size
                    history.add(TransferRecord(uri, name, peer, file.size, System.currentTimeMillis(),
                        digest = Base64.getEncoder().encodeToString(digest), elapsedMillis = elapsed,
                        route = HistoryValue.LAN.stored, batchId = batch, oneShot = true))
                }
            } catch (e: Exception) {
                runCatching { wire.status(0) }
                if (e is SafInboxError || e is SecurityException || e is DownloadSpace)
                    throw ShotError(receiveProblem(e)).apply { initCause(e) }
                throw e
            }
            operation = LanStage.RECEIPT
            try { wire.receipt(name) } catch (e: IOException) {
                Diagnostics.note(LogEvent.RECEIPT, LanStage.RECEIPT, "receipt_failed", e, task, published = true)
                throw e
            }
        }
    }

    private suspend fun transfer(tls: SSLSocket, offer: OneShotManifest,
                                 file: (Int, FileMetadata, (Long) -> Unit) -> Unit) = coroutineScope {
        tls.soTimeout = TRANSFER_STALL_MILLIS.toInt()
        val last = AtomicLong(System.nanoTime())
        val watchdog = launch {
            while (isActive) {
                delay(1000)
                if (System.nanoTime() - last.get() > TRANSFER_STALL_NANOS) {
                    tls.closeQuietly()
                    break
                }
            }
        }
        try {
            var base = 0L
            for ((i, meta) in offer.files.withIndex()) {
                var shown = 0L
                fun progress(bytes: Long) {
                    ensureActive()
                    val now = System.nanoTime()
                    last.set(now)
                    if (bytes == 0L || bytes == meta.size || now - shown >= 80_000_000L) {
                        stage.value = ShotStage.Progress(meta.name, i + 1, offer.files.size, base + bytes, offer.total)
                        shown = now
                    }
                }
                operation = LanStage.PAYLOAD
                progress(0)
                file(i, meta, ::progress)
                base += meta.size
                completed = i + 1
                bytes = base
            }
        } finally { watchdog.cancel() }
    }
}
