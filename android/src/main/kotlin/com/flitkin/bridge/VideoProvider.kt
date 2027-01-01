package com.flitkin.bridge

import android.app.Application
import android.content.ClipData
import android.content.ContentProvider
import android.content.ContentResolver
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.content.res.AssetFileDescriptor
import android.database.MatrixCursor
import android.media.MediaDataSource
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.SystemClock.elapsedRealtime
import android.os.Trace
import android.os.storage.StorageManager
import android.provider.OpenableColumns
import android.system.ErrnoException
import android.system.OsConstants
import java.io.Closeable
import java.io.FileNotFoundException
import java.io.IOException
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.first

internal const val videoAuthority = "${BuildConfig.APPLICATION_ID}.video"

internal val FolderItem.videoType: String?
    get() = if (size > 0) videoMime(name) else null

internal val FolderItem.playableVideo: Boolean
    get() = videoType != null && externalType != null

internal fun videoMime(name: String): String? =
    when (name.substringAfterLast('.', "").lowercase()) {
        "mkv" -> "video/x-matroska"
        "mp4", "m4v" -> "video/mp4"
        "webm" -> "video/webm"
        "mov" -> "video/quicktime"
        "avi" -> "video/x-msvideo"
        "ts", "m2ts", "mts" -> "video/mp2t"
        "flv" -> "video/x-flv"
        "wmv" -> "video/x-ms-wmv"
        "mpg", "mpeg", "vob" -> "video/mpeg"
        "rm", "rmvb" -> "video/vnd.rn-realvideo"
        else -> fileMime(name).takeIf { it.startsWith("video/") }
    }

internal val FolderItem.externalType: String?
    get() {
        if (size !in 1L..(64L shl 30)) return null
        when (name.substringAfterLast('.', "").lowercase()) {
            "apk", "apks", "apkm", "xapk", "aab" -> return null
        }
        return videoType ?: fileMime(name).takeUnless { it == "application/vnd.android.package-archive" }
    }

internal data class PlaybackFailure(val peer: Computer, val item: FolderItem, val message: UiMessage)

internal inline fun <T> traceStream(name: String, enabled: Boolean = true, block: () -> T): T {
    if (!enabled || !BuildConfig.DEBUG || !Trace.isEnabled()) return block()
    Trace.beginSection(name)
    try { return block() } finally { Trace.endSection() }
}

private const val STREAM_IDLE_MS = 5 * 60_000L
private const val VIDEO_GRANT_IDLE_MS = 30 * 60_000L

private class VideoLane(private val index: Int) {
    private var handler: Handler? = null
    private var users = 0

    @Synchronized fun acquire(): Handler {
        val result = handler ?: Handler(HandlerThread("flitkin-video-$index").apply { start() }.looper)
        handler = result
        users++
        return result
    }

    @Synchronized fun release() {
        if (--users == 0) {
            handler?.looper?.quitSafely()
            handler = null
        }
    }
}

private val videoLanes = Array(8, ::VideoLane)
internal abstract class VideoDescriptor(val handler: Handler) : ProxyFileDescriptorCallback()

internal class VideoQueue(private val app: Application, val peer: Computer, item: FolderItem,
                          val inlineChoice: AppChoice?, selectedAtNanos: Long?) : Closeable {
    private val root = Uri.Builder().scheme("content").authority(videoAuthority).appendPath(folderId()).build()
    private fun entry(file: FolderItem) = VideoSession(this, file,
        root.buildUpon().appendPath(folderId()).appendPath(file.name).build())
    private val initial = entry(item)
    @Volatile private var entries = mapOf(initial.uri to initial)
    @Volatile var selected = initial
        private set

    fun find(uri: Uri) = entries[uri]?.takeIf { valid() }

    fun neighborsFor(peer: Computer, item: FolderItem): List<FolderItem> =
        if (this.peer == peer && selected.item == item && valid()) entries.values.map { it.item }
        else emptyList()

    fun addPlaylist(view: Intent, neighbors: List<FolderItem>) {
        val files = videoPlaylist(initial.item, neighbors)
        if (files.size < 2) return
        val list = files.map { if (it == initial.item) initial else entry(it) }
        entries = list.associateBy { it.uri }
        view.setVideoPlaylist(list)
    }

    val ended = CompletableDeferred<Unit>()
    private val scope = CoroutineScope(Dispatchers.IO + SupervisorJob())
    val video = initial.video
    private var stream: StreamBuffer? = null
    private var streamTask = if (inlineChoice == null) null else
        Diagnostics.begin(LogEvent.STREAM, stage = LanStage.SELECT, peer = peer.pin, startNanos = selectedAtNanos)
    private var delivered = false
    private var worker: Job? = null
    private var warmUntil = Long.MAX_VALUE
    private val earlierExpiry = Channel<Unit>(Channel.CONFLATED)
    @Volatile private var closed = false
    @Volatile private var expires = elapsedRealtime() + 60_000
    private var started = false
    private val descriptors = BooleanArray(videoLanes.size)
    private var readers = 0
    private var reopening = false

    fun intent() = Intent(Intent.ACTION_VIEW).apply {
        setDataAndType(initial.uri, initial.mime)
        clipData = ClipData.newRawUri(initial.item.name, initial.uri)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }

    fun valid() = !closed && peer.permanent && elapsedRealtime() < expires && Bridge.state.value.enabled &&
        Computers.all.value.any { it.pin == peer.pin && it.permanent && it.route == peer.route && it.mobile == peer.mobile }

    @Synchronized fun checkpoint(stage: LanStage) {
        val stats = if (stage == LanStage.PREPARED || stage == LanStage.FIRST_FRAME) stream?.transferStats() else null
        streamTask?.checkpoint(stage, stats?.first ?: 0, stats?.second ?: 0L)
    }

    @Synchronized fun markStarted() { stream?.markStarted() }

    fun register() {
        check(Computers.sessions.attach(this, peer.pin, allowed = ::valid))
        if (inlineChoice != null) synchronized(this) {
            check(video && valid())
            Computers.sessions.requireActive(this)
            startReading(initial.item, prime = true)
        }
        scope.launch {
            Computers.all.first { !valid() }
            close()
        }
        scope.launch {
            while (isActive) {
                val left = checkDeadlines()
                if (left <= 0) break
                withTimeoutOrNull(left) { earlierExpiry.receive() }
            }
        }
    }

    @Synchronized private fun checkDeadlines(): Long {
        val now = elapsedRealtime()
        if (!valid()) {
            close()
            return 0
        }
        if (now >= warmUntil) coolDown()
        return minOf(expires, warmUntil) - now
    }

    private fun shortenTo(deadline: Long) {
        if (deadline < expires) {
            expires = deadline
            earlierExpiry.trySend(Unit)
        }
    }

    @Synchronized fun returnedToApp() {
        if (checkDeadlines() > 0 && !started && inlineChoice == null) shortenTo(elapsedRealtime() + 2_000)
    }

    @Synchronized fun yieldIfReleased() {
        if (!reopening) return
        if (video) coolDown() else close()
    }

    @Synchronized fun trimMemory() {
        if (!video) return
        if (reopening) coolDown() else stream?.trimCache()
    }

    private fun coolDown() {
        if (stream == null) return
        discardStream()
        warmUntil = Long.MAX_VALUE
        readers = 0
        reopening = true
        VideoPlayback.reading(selected, false, warm = false)
    }

    private fun discardStream(failure: Exception? = null) {
        streamTask?.finish(failure, stage = LanStage.READ, reason = if (failure == null) "completed" else "read_failed")
        streamTask = null
        val old = stream ?: return
        stream = null
        worker?.cancel()
        worker = null
        val connection = old.detach() ?: return
        CoroutineScope(Dispatchers.IO).launch { connection.closeQuietly() }
    }

    private fun startReading(item: FolderItem, prime: Boolean = false): StreamBuffer {
        started = true
        val task = streamTask ?: Diagnostics.begin(LogEvent.STREAM, stage = LanStage.READ, peer = peer.pin)
        val stream = StreamBuffer(item, if (Runtime.getRuntime().maxMemory() < (192L shl 20)) 32 else 80,
            trace = BuildConfig.DEBUG, startup = if (prime) task else null)
        if (prime) stream.prime(SMALL_FRAME)
        this.stream = stream
        streamTask = task
        earlierExpiry.trySend(Unit)
        worker = scope.launch {
            launch { stream.watchStalls() }
            var failures = 0
            var replacedStandby = false
            while (isActive && valid()) {
                stream.awaitDemand()
                if (!valid()) break
                val start = elapsedRealtime()
                val call = FolderCall(peer, file = item, stream = stream)
                try {
                    call.run()
                    break
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    // A replacement may become ready while the daemon retires the idle socket.
                    if (prime && !replacedStandby && !stream.connectedOnce && call.awaitingLanOffer &&
                        e is IOException && peer.pin in Outbox.ready.value) {
                        replacedStandby = true
                        Diagnostics.note(LogEvent.STREAM, LanStage.OFFER, "retry", e, task)
                        continue
                    }
                    if (elapsedRealtime() - start > 30_000) failures = 0
                    if (!stream.connectedOnce || e is FolderError || e !is IOException || ++failures > 2) {
                        finish(e, stream)
                        return@launch
                    }
                    val backoff = if (failures > 1) 350 * failures else 0
                    synchronized(this@VideoQueue) {
                        if (isActive && this@VideoQueue.stream === stream)
                            Diagnostics.note(LogEvent.STREAM, LanStage.READ, "retry", e, task, timeoutMs = backoff)
                    }
                    if (backoff > 0) delay(backoff.toLong())
                }
            }
            finish(null, stream)
        }
        return stream
    }

    @Synchronized fun acquire(entry: VideoSession): VideoDescriptor {
        val slot = descriptors.indexOf(false)
        if (!valid() || slot < 0) throw FileNotFoundException()
        val handler = videoLanes[slot].acquire()
        descriptors[slot] = true
        val reader = Reader(entry, slot)
        return object : VideoDescriptor(handler) {
            override fun onGetSize() = try { reader.size } catch (_: IOException) {
                throw ErrnoException("size", OsConstants.EBADF)
            }

            override fun onRead(offset: Long, size: Int, data: ByteArray) = try {
                reader.readAt(offset, data, 0, size).coerceAtLeast(0)
            } catch (_: IOException) {
                throw ErrnoException("read", OsConstants.EIO)
            }

            override fun onRelease() = reader.close()
        }
    }

    @Synchronized fun openDataSource(entry: VideoSession): MediaDataSource {
        if (!valid()) throw FileNotFoundException()
        return Reader(entry)
    }

    private inner class Reader(private val entry: VideoSession, private val slot: Int? = null) : MediaDataSource() {
        private val item = entry.item
        @Volatile private var released = false
        // A late close belongs to the original buffer, even after reconnect.
        private var reading: StreamBuffer? = null

        override fun getSize(): Long {
            if (released || !valid()) throw IOException()
            return item.size
        }

        override fun readAt(position: Long, data: ByteArray, offset: Int, size: Int): Int = traceStream("FlitKin.onRead") {
            var source: StreamBuffer? = null
            try {
                Computers.sessions.requireActive(this@VideoQueue)
                val buffer = synchronized(this@VideoQueue) {
                    check(!released && valid())
                    require(position >= 0 && offset >= 0 && size >= 0 && size <= data.size - offset)
                    if (size == 0) return@traceStream 0
                    if (position >= item.size) return@traceStream -1
                    if (selected !== entry) {
                        check(reading == null)
                        discardStream()
                        readers = 0
                        selected = entry
                        VideoPlayback.switching(this@VideoQueue)
                    }
                    val now = elapsedRealtime()
                    if (now >= warmUntil) coolDown()
                    if (video) warmUntil = now + STREAM_IDLE_MS
                    expires = now + if (video) VIDEO_GRANT_IDLE_MS else STREAM_IDLE_MS
                    reopening = false
                    val current = stream ?: startReading(item)
                    if (reading !== current) {
                        reading = current
                        readers++
                    }
                    current
                }
                source = buffer
                val n = traceStream("FlitKin.buffer.read") { buffer.read(position, size, data, offset) }
                Computers.sessions.requireActive(this@VideoQueue)
                synchronized(this@VideoQueue) {
                    check(!released && valid() && stream === buffer)
                    if (n > 0 && VideoPlayback.active.value !== entry) {
                        if (!delivered) {
                            delivered = true
                            buffer.startup?.checkpoint(LanStage.FIRST_READ)
                        }
                        VideoPlayback.reading(entry, true)
                    }
                }
                n
            } catch (e: Exception) {
                if (!released && source != null) finish(e, source)
                throw if (e is IOException) e else IOException(e)
            }
        }

        override fun close() {
            synchronized(this@VideoQueue) {
                if (released) return
                released = true
                if (slot != null) {
                    descriptors[slot] = false
                    videoLanes[slot].release()
                }
                val buffer = reading ?: return
                reading = null
                if (buffer === stream && --readers == 0) {
                    reopening = true
                    buffer.stopPrefetch()
                    VideoPlayback.reading(entry, false)
                    if (!video) shortenTo(elapsedRealtime() + 8_000)
                }
            }
        }
    }

    override fun close() = finish(null)

    private fun finish(error: Exception?, source: StreamBuffer? = null) {
        synchronized(this) {
            if (closed || (source != null && stream !== source)) return
            closed = true
            discardStream(error)
        }
        VideoPlayback.finished(this, error?.let { (it as? FolderError)?.detail ?: msg(R.string.video_read_failed) })
        ended.complete(Unit)
        Computers.sessions.detach(this)
        scope.cancel()
        CoroutineScope(Dispatchers.IO).launch {
            runCatching { app.revokeUriPermission(root, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
        }
    }
}

internal object VideoPlayback {
    @Volatile private var current: VideoQueue? = null
    private val streaming = MutableStateFlow<VideoSession?>(null)
    private val retained = MutableStateFlow<VideoSession?>(null)
    private val reserved = MutableStateFlow(false)
    private val errors = MutableSharedFlow<PlaybackFailure>(extraBufferCapacity = 1)
    val active = streaming.asStateFlow()
    val standby = retained.asStateFlow()
    val opening = reserved.asStateFlow()
    val failures = errors.asSharedFlow()

    fun play(context: Context, peer: Computer, item: FolderItem,
             choice: AppChoice? = null, neighbors: List<FolderItem> = emptyList(), selectedAtNanos: Long? = null): VideoSession? {
        val inline = choice?.takeIf { it.builtIn }
        val session = VideoQueue(context.applicationContext as Application, peer, item, inline, selectedAtNanos)
        val previous = synchronized(this) {
            val old = current
            current = session
            streaming.value = null
            retained.value = null
            reserved.value = true
            old
        }
        val files = neighbors.ifEmpty { previous?.neighborsFor(peer, item).orEmpty() }
        previous?.close()
        try {
            session.register()
            if (inline != null) return session.selected
            val view = session.intent()
            if (session.video && files.size > 1) context.openInApp(view, choice) { session.addPlaylist(it, files) }
            else context.openInApp(view, choice)
            return null
        } catch (e: Exception) {
            session.close()
            throw e
        }
    }

    fun stop() { current?.close() }
    fun returnedToApp() { current?.returnedToApp() }
    fun yieldIfReleased(pin: String) { current?.takeIf { it.peer.pin == pin }?.yieldIfReleased() }
    fun trimMemory() { current?.trimMemory() }

    @Synchronized fun switching(queue: VideoQueue) {
        if (current !== queue) return
        streaming.value = null
        retained.value = null
        reserved.value = true
    }

    @Synchronized fun reading(session: VideoSession, reading: Boolean, warm: Boolean = true) {
        if (current !== session.queue || session.queue.selected !== session) return
        streaming.value = session.takeIf { reading }
        retained.value = session.takeIf { !reading && it.video }
        reserved.value = warm
    }

    @Synchronized fun finished(session: VideoQueue, error: UiMessage?) {
        if (current !== session) return
        current = null
        streaming.value = null
        retained.value = null
        reserved.value = false
        if (error != null) errors.tryEmit(PlaybackFailure(session.peer, session.selected.item, error))
    }

    fun find(uri: Uri) = current?.find(uri)
}

class VideoProvider : ContentProvider() {
    override fun onCreate() = true
    override fun getType(uri: Uri) = VideoPlayback.find(uri)?.mime

    override fun openTypedAssetFile(uri: Uri, mimeTypeFilter: String, opts: Bundle?): AssetFileDescriptor? {
        if (opts?.containsKey(ContentResolver.EXTRA_SIZE) == true) throw FileNotFoundException()
        return super.openTypedAssetFile(uri, mimeTypeFilter, opts)
    }

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        if (mode != "r") throw SecurityException("Read only")
        val session = VideoPlayback.find(uri) ?: throw FileNotFoundException()
        val callback = session.acquire()
        try {
            return requireContext().getSystemService(StorageManager::class.java)
                .openProxyFileDescriptor(ParcelFileDescriptor.MODE_READ_ONLY, callback, callback.handler)
        } catch (e: Exception) {
            callback.onRelease()
            Diagnostics.note(LogEvent.STREAM, LanStage.HELPER, "read_failed", e)
            throw FileNotFoundException(tr(R.string.cannot_stream)).apply { initCause(e) }
        }
    }

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                       selectionArgs: Array<out String>?, sortOrder: String?): MatrixCursor? {
        val session = VideoPlayback.find(uri) ?: return null
        val fields = mapOf(OpenableColumns.DISPLAY_NAME to session.item.name,
            OpenableColumns.SIZE to session.item.size, "mime_type" to session.mime)
        val columns = projection?.filter { it in fields } ?: fields.keys.toList()
        return MatrixCursor(columns.toTypedArray(), 1).apply { addRow(columns.map { fields[it] }) }
    }

    override fun insert(uri: Uri, values: ContentValues?): Uri = throw UnsupportedOperationException()
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException()
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException()
}
