package com.flitkin.bridge

import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.graphics.Bitmap
import androidx.core.graphics.createBitmap
import org.robolectric.annotation.GraphicsMode
import android.net.Uri
import android.os.Bundle
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.Socket
import java.security.MessageDigest
import java.time.Duration
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.ConscryptMode
import javax.net.ssl.SSLSocket
import org.robolectric.shadows.ShadowContentResolver

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class FolderServerTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val authority = "com.android.externalstorage.documents"
    private val tree = DocumentsContract.buildTreeDocumentUri(authority, "primary:Shared")
    private val peer = Computer("pin1", "笔记本")
    private val phone = Computer("pin2", "手机", "192.168.1.2")

    @Test fun timersWakeAtNearestPolicyOrTransferDeadline() {
        fun delay(waiting: Boolean = false, temporary: Long? = null, grant: Long = 0) =
            folderCheckDelay(20_000, 1_000, 5_000, waiting, temporary, grant)
        assertEquals(30_000L, delay())
        assertEquals(45_000L, delay(waiting = true))
        assertEquals(2_000L, delay(true, 22_000, 9_000))
        assertEquals(500L, delay(false, 22_000, 1_500))
        assertEquals(1L, delay(grant = 999))
        assertEquals(1L, delay(temporary = 19_000))
        assertEquals(1L, folderCheckDelay(50_000, 0, 5_000, false, null, 0))
    }

    @Test fun folderLabelsNeedNoPeriodicRefreshWithoutExpiry() {
        val fixed = FolderGrant("root", tree, "Shared", false, 0)
        assertEquals(Long.MAX_VALUE, nextFolderUpdate(0, emptyList(), 1_000))
        assertEquals(Long.MAX_VALUE, nextFolderUpdate(0, listOf(fixed), 1_000))
        assertEquals(60_000L, nextFolderUpdate(120_000, listOf(fixed), 1_000))
        assertEquals(1L, nextFolderUpdate(60_001, emptyList(), 1_000))
        assertEquals(250L, nextFolderUpdate(90_000, listOf(fixed, fixed.copy(until = 1_250)), 1_000))
        assertEquals(1L, nextFolderUpdate(0, listOf(fixed.copy(until = 1_000)), 1_000))
    }

    private lateinit var power: PowerPolicy
    private var content = "%PDF-1.7\nhello".encodeToByteArray()
    private var fileName = "资料.pdf"
    private var changed = false
    private var listing: List<FolderItem>? = null
    private var scans = 0
    private var onScan: (() -> Unit)? = null
    private var opens = 0
    private var documentQueries = 0
    private var childChecks = 0
    private var rejectNextChild = false
    private var onChildCheck: (() -> Unit)? = null
    private var beforeRename: (() -> Unit)? = null
    private var lostRenameReply = false
    private var deletions = 0
    private var checkingRoot: CountDownLatch? = null
    private val created = mutableMapOf<String, File>()
    private val provider = object : ContentProvider() {
        override fun onCreate() = true
        override fun insert(uri: Uri, values: ContentValues?): Uri = error("no writes")
        override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?): Int = error("no writes")
        override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int = error("no writes")
        override fun getType(uri: Uri) = "application/pdf"
        override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                           args: Array<out String>?, order: String?): MatrixCursor {
            val cursor = MatrixCursor(checkNotNull(projection))
            if (projection.size == 1) {
                (created.keys + fileName).forEach { cursor.addRow(arrayOf(it)) }
                return cursor
            }
            fun add(id: String, name: String, dir: Boolean = false) =
                cursor.addRow(arrayOf<Any?>(id, name, if (dir) Document.MIME_TYPE_DIR else "application/pdf",
                    if (dir) null else content.size, if (changed) 77L else 42L, if (dir) Document.FLAG_DIR_SUPPORTS_CREATE else 0))
            when {
                uri.lastPathSegment == "children" -> {
                    add("primary:Shared/.private", ".private")
                    add("primary:Other/escape", "escape")
                    scans++
                    onScan?.invoke()
                    val rows = listing
                    if (rows == null) add("primary:Shared/$fileName", fileName)
                    else rows.forEach { row ->
                        cursor.addRow(arrayOf<Any?>("primary:Shared/" + row.name, row.name,
                            if (row.directory) Document.MIME_TYPE_DIR else "application/pdf",
                            if (row.directory) null else row.size, row.modified, 0))
                    }
                }
                DocumentsContract.getDocumentId(uri) == "primary:Shared/Child" ->
                    add("primary:Shared/Child", "Child", true)
                DocumentsContract.getDocumentId(uri) == "primary:Shared" -> {
                    checkingRoot?.countDown()
                    add("primary:Shared", "Shared", true)
                }
                DocumentsContract.getDocumentId(uri).substringAfterLast('/') in created -> {
                    val id = DocumentsContract.getDocumentId(uri)
                    add(id, id.substringAfterLast('/'))
                }
                else -> {
                    documentQueries++
                    add("primary:Shared/$fileName", fileName)
                }
            }
            return cursor
        }
        override fun call(method: String, arg: String?, extras: Bundle?) = Bundle().apply {
            if (method == "android:isChildDocument") {
                childChecks++
                onChildCheck?.invoke()
                putBoolean("result", !rejectNextChild)
                rejectNextChild = false
                return@apply
            }
            val request = checkNotNull(extras)
            val uri = checkNotNull(request.getParcelable("uri", Uri::class.java))
            val from = DocumentsContract.getDocumentId(uri).substringAfterLast("/")
            val name = request.getString(Document.COLUMN_DISPLAY_NAME).orEmpty()
            require(name != fileName && name !in created)
            when (method) {
                "android:createDocument" -> created[name] = File.createTempFile("saf", ".tmp", app.cacheDir)
                "android:renameDocument" -> {
                    beforeRename?.invoke()
                    created[name] = checkNotNull(created.remove(from))
                    if (lostRenameReply) error("Lost rename response")
                }
                "android:deleteDocument" -> {
                    deletions++
                    created.remove(from)?.delete()
                }
                else -> error(method)
            }
            putParcelable("uri", DocumentsContract.buildDocumentUriUsingTree(tree, "primary:Shared/$name"))
        }
        override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
            val item = created[DocumentsContract.getDocumentId(uri).substringAfterLast("/")]
            if (item != null) return ParcelFileDescriptor.open(item, ParcelFileDescriptor.parseMode(mode))
            assertEquals("r", mode)
            opens++
            val file = File(app.cacheDir, "source.pdf").apply { writeBytes(content) }
            return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
        }
    }

    @Before fun setup() {
        provider.attachInfo(app, ProviderInfo().also { it.authority = authority })
        ShadowContentResolver.registerProviderInternal(authority, provider)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.savePair(app, phone.pin, phone.name, false, InetAddress.getByName(phone.phoneAddress), ByteArray(32), true)
        Bridge.started(RunMode.RESIDENT)
        FolderShares.service(true)
        FolderShares.foreground(true)
        power = PowerPolicy(app, RunMode.RESIDENT)
    }

    @After fun finish() {
        FolderShares.service(false)
        FolderShares.foreground(false)
        Bridge.stopped()
        power.stop()
        Computers.remove(app, peer.pin)
        Computers.remove(app, phone.pin)
        val history = TransferHistory.get(app)
        history.remove(runBlocking { history.files().first() }.orEmpty().filter { it.devicePin == peer.pin || it.devicePin == phone.pin })
    }

    private fun request(pin: String, id: String = "", op: Int = 0, tail: Boolean = false,
                        name: String = fileName, thumbnails: List<String> = emptyList(),
                        query: SortedQuery? = null, offset: Int = 0): DataInputStream {
        val request = ByteArrayOutputStream()
        DataOutputStream(request).apply {
            writeByte(op)
            writeByte(id.length)
            writeBytes(id)
            writeInt(offset)
            if (query != null) query.write(this, offset)
            else if (op == THUMBNAILS) {
                writeByte(thumbnails.size)
                thumbnails.forEach { writeByte(it.length); writeBytes(it) }
            } else if (op == MAKE_DIR) {
                writeByte(name.encodeToByteArray().size)
                write(name.encodeToByteArray())
            } else if (op == PUT_FILE) {
                write(Manifest(null, 1, 0, listOf(FileMetadata(name, content.size.toLong()))).header())
                write(content)
                write(MessageDigest.getInstance("SHA-256").digest(content))
            } else if (op == STREAM_FILE) {
                writeLong(9)
                writeInt(5)
                writeLong(0)
                writeInt(4)
                writeLong(Long.MAX_VALUE)
                writeInt(1)
            } else if (op != 0) {
                writeByte(1)
                writeByte(1)
                sendReceipt(this, MessageDigest.getInstance("SHA-256").digest(content), fileName)
            }
        }
        val reply = ByteArrayOutputStream()
        (if (op == RESUME_GET) BatchSocket() else Socket()).use { socket ->
            Computers.sessions.attach(socket, pin) { true }
            try {
                serveFolder(app, socket, DataInputStream(request.toByteArray().inputStream()), DataOutputStream(reply), pin, power, tail)
            } finally { Computers.sessions.detach(socket) }
        }
        val result = DataInputStream(reply.toByteArray().inputStream())
        assertEquals(StandbyFrame(ACCEPT, TAIL_BROWSE), result.standbyFrame())
        return result
    }

    private fun list(pin: String, id: String = "", tail: Boolean = false): List<FolderItem> {
        val input = request(pin, id, tail = tail)
        assertEquals(2, input.read())
        return readFolderPage(input, HistoryValue.LAN.stored, roots = id.isEmpty()).items
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun thumbnailBatchUsesOnlyListedChildrenAndRechecksAccess() {
        fileName = "图片.png"
        content = ByteArrayOutputStream().use { out ->
            val image = createBitmap(720, 480)
            image.eraseColor(android.graphics.Color.RED)
            check(image.compress(Bitmap.CompressFormat.PNG, 100, out))
            out.toByteArray()
        }
        FolderShares.add(app, peer, tree, "照片", false, 0)
        val share = list(peer.pin).single()
        val item = list(peer.pin, share.id).single()
        assertTrue(item.hasThumbnail)
        fun batch(vararg ids: String) = request(peer.pin, share.id, THUMBNAILS, thumbnails = ids.toList())
        for (bad in listOf(arrayOf(item.id, "unknown"), arrayOf(item.id, item.id), arrayOf(share.id),
            arrayOf(item.id, "bad/id"), emptyArray<String>())) assertEquals(0, batch(*bad).read())
        assertEquals(0, request(phone.pin, share.id, THUMBNAILS, thumbnails = listOf(item.id)).read())
        assertEquals(0, request(peer.pin, share.id, THUMBNAILS, tail = true, thumbnails = listOf(item.id)).read())
        assertEquals(0, opens)
        repeat(2) {
            val input = batch(item.id)
            assertEquals(THUMBNAILS, input.read())
            ThumbnailBatch(listOf(item), false) { _, bytes ->
                val decoded = checkNotNull(decodeThumbnail(checkNotNull(bytes)))
                assertEquals(320, decoded.width)
                assertEquals(213, decoded.height)
            }.read(input) {}
            assertEquals(-1, input.read())
        }
        assertEquals(listOf("thumbnail", "thumbnail", "browse"),
            FolderShares.activity(app, peer.pin).filterNot { it.denied }.map { it.action })
        assertEquals(0, request(peer.pin, share.id, MEDIA).read())
        fun preview(status: MediaStatus) {
            val output = ByteArrayOutputStream()
            sendThumbnails(app.contentResolver, tree, listOf(SharedDocument(share.id,
                "primary:Shared/$fileName", item)), DataOutputStream(output), MEDIA, MediaVariant.PREVIEW) {}
            val input = DataInputStream(output.toByteArray().inputStream())
            assertEquals(MEDIA, input.read())
            MediaBatch(listOf(item), false, MediaVariant.PREVIEW) { _, header, jpeg ->
                assertEquals(status, header.status)
                if (status == MediaStatus.OK) {
                    assertEquals(720, header.sourceWidth)
                    assertEquals(480, header.sourceHeight)
                    assertNotNull(decodeThumbnail(checkNotNull(jpeg), MediaVariant.PREVIEW, 720, 480))
                } else assertNull(jpeg)
            }.read(input) {}
            assertEquals(-1, input.read())
        }
        preview(MediaStatus.OK)
        val reads = opens
        changed = true
        preview(MediaStatus.STALE)
        val stale = batch(item.id)
        assertEquals(THUMBNAILS, stale.read())
        assertEquals(1, stale.read())
        assertEquals(0, stale.readInt())
        assertEquals(reads, opens)
        FolderShares.foreground(false)
        assertEquals(0, batch(item.id).read())
        FolderShares.foreground(true)
        FolderShares.remove(app, peer.pin, share.id)
        assertEquals(0, batch(item.id).read())
        assertEquals(reads, opens)
    }

    @Test fun batterySaverSkipsExpensiveAutomaticPhotoDecoding() {
        val manager = shadowOf(app.getSystemService(android.os.PowerManager::class.java))
        manager.setIsPowerSaveMode(true)
        assertTrue(power.conserveFolders)
        FolderShares.add(app, peer, tree, "Images", false, 0)
        fileName = "large.jpg"
        content = ByteArray(3 shl 20)
        val root = list(peer.pin).single()
        val image = list(peer.pin, root.id).single()
        val input = request(peer.pin, root.id, THUMBNAILS, thumbnails = listOf(image.id))
        assertEquals(THUMBNAILS, input.read())
        assertEquals(1, input.read())
        assertEquals(0, input.readInt())
        assertEquals(0, opens)
    }

    @Test fun cancelledArtworkStopsBeforeTheNextProviderCallAndReleasesTheDecoder() {
        fileName = "sample.mp4"
        val item = FolderItem("video", fileName, content.size.toLong(), 42)
        val child = SharedDocument("root", "primary:Shared/$fileName", item)
        val signal = android.os.CancellationSignal()
        onChildCheck = signal::cancel
        assertThrows(android.os.OperationCanceledException::class.java) {
            sendThumbnails(app.contentResolver, tree, listOf(child), DataOutputStream(ByteArrayOutputStream()),
                MEDIA, MediaVariant.PREVIEW, signal = signal) {}
        }
        assertEquals(1, childChecks)
        assertEquals(0, opens)
        onChildCheck = null
        sendThumbnails(app.contentResolver, tree, listOf(child), DataOutputStream(ByteArrayOutputStream()),
            THUMBNAILS, MediaVariant.THUMB) {}
        assertEquals(3, childChecks)
    }

    @Test fun automaticVideoCoverDoesNotOpenTheSourceForFrameExtraction() {
        FolderShares.add(app, peer, tree, "Movies", false, 0)
        fileName = "sample.mp4"
        val root = list(peer.pin).single()
        val movie = list(peer.pin, root.id).single()
        val input = request(peer.pin, root.id, THUMBNAILS, thumbnails = listOf(movie.id))
        assertEquals(THUMBNAILS, input.read())
        assertEquals(1, input.read())
        assertEquals(0, input.readInt())
        assertEquals(0, opens)
    }

    @Test fun streamSharesOnlyEligibleNamesAndDoesNotOpenFiles() {
        FolderShares.add(app, peer, tree, "资料", false, 0)
        val grant = FolderShares.grants(app, peer.pin).single()
        val wire = ByteArrayOutputStream()
        val signal = android.os.CancellationSignal()
        val rows = mutableListOf<SearchName>()
        val sink = object : java.io.FilterOutputStream(wire) {
            override fun flush() {
                assertEquals(1, indexScanner.availablePermits())
                super.flush()
            }
        }
        sendTree(app.contentResolver, grant, "primary:Shared", signal, DataOutputStream(sink)) {}
        val input = DataInputStream(wire.toByteArray().inputStream())
        assertEquals(STREAM_TREE, input.read())
        readTree(input, STREAM_TREE, {}) { rows.addAll(it) }
        assertEquals(listOf(fileName), rows.map { it.name })
        assertEquals(-1, input.read())
        assertEquals(1, scans)
        val (child, offset) = findChild(app.contentResolver, grant, "primary:Shared", fileName, signal)
        assertEquals(0, offset)
        assertEquals(fileName, child.item.name)
        assertEquals(0, opens)
        val share = list(peer.pin).single()
        assertEquals(0, request(peer.pin, share.id, STREAM_TREE).read())
        assertEquals(2, scans)
    }

    @Test fun locatingResultWaitsForCancelledWalkAndRespectsCancellation() {
        FolderShares.add(app, peer, tree, "资料", false, 0)
        val grant = FolderShares.grants(app, peer.pin).single()
        fun lookup(signal: android.os.CancellationSignal) =
            findChild(app.contentResolver, grant, "primary:Shared", fileName, signal)
        fun waitForSlot() {
            val until = System.nanoTime() + TimeUnit.SECONDS.toNanos(2)
            while (!indexScanner.hasQueuedThreads() && System.nanoTime() < until) Thread.sleep(1)
            assertTrue(indexScanner.hasQueuedThreads())
        }
        assertTrue(indexScanner.tryAcquire())
        val found = CompletableFuture.supplyAsync { lookup(android.os.CancellationSignal()) }
        try {
            waitForSlot()
        } finally { indexScanner.release() }
        assertEquals(fileName, found.get(2, TimeUnit.SECONDS).first.item.name)
        assertTrue(indexScanner.tryAcquire())
        try {
            val signal = android.os.CancellationSignal()
            val waiting = CompletableFuture.supplyAsync { runCatching { lookup(signal) }.exceptionOrNull() }
            waitForSlot()
            signal.cancel()
            assertTrue(waiting.get(2, TimeUnit.SECONDS) is android.os.OperationCanceledException)
            assertThrows(ChildLookupBusy::class.java) { lookup(android.os.CancellationSignal()) }
            assertEquals(0, indexScanner.availablePermits())
        } finally { indexScanner.release() }
        assertEquals(1, scans)
    }

    @Test fun changedParentInvalidatesAnUnpublishedFirstPageOnlyForThatParent() {
        FolderShares.add(app, peer, tree, "资料", false, 0)
        val root = list(peer.pin).single()
        val query = SortedQuery(FolderOrder())
        fun load(): FolderPage {
            val reply = request(peer.pin, root.id, SORTED_LIST, query = query)
            assertEquals(SORTED_LIST, reply.read())
            return query.readPage(reply, "LAN", 0)
        }
        onScan = { FolderShares.changed("primary:Shared") }
        assertEquals(SORT_EXPIRED, assertThrows(DirectoryUnavailable::class.java) { load() }.status)
        onScan = { FolderShares.changed("primary:Other") }
        assertEquals(fileName, load().items.single().name)
    }

    @Test fun sequentialPagesAvoidRepeatedEnumerationAndDiscardChangedSnapshots() {
        FolderShares.add(app, peer, tree, "Docs", false, 0)
        val root = list(peer.pin).single()
        listing = List(600) { FolderItem("", "file$it", 1, 1) }
        fun page(start: Int): FolderPage {
            val reply = request(peer.pin, root.id, offset = start)
            assertEquals(2, reply.read())
            return readFolderPage(reply, "LAN", sorted = true)
        }
        for (offset in listOf(0, 128, 256, 384, 512)) {
            val result = page(offset)
            assertEquals(listing!!.drop(offset).take(128), result.items.map { it.copy(id = "") })
            assertEquals(offset < 512, result.more)
        }
        assertEquals(2, scans)
        shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofSeconds(16))
        page(128)
        assertEquals(3, scans)
        FolderShares.changed("primary:Shared")
        listing = emptyList()
        assertTrue(page(256).items.isEmpty())
        assertEquals(0, opens)
    }

    @Test fun indexedPagesKeepOneSnapshotAcrossAllOrders() {
        FolderShares.add(app, peer, tree, "资料", false, 0)
        val root = list(peer.pin).single()
        assertTrue(root.id.startsWith(SORT_PREFIX))
        fun fetch(query: SortedQuery, offset: Int): FolderPage {
            val reply = request(peer.pin, root.id, SORTED_LIST, query = query, offset = offset)
            assertEquals(SORTED_LIST, reply.read())
            return query.readPage(reply, HistoryValue.LAN.stored, offset)
        }
        val rows = List(257) { i ->
            FolderItem("", "照片$i", if (i % 5 == 0) -1 else i.toLong(), i + 1L)
        }
        listing = rows.reversed()
        var token = ""
        for (field in SortField.entries) for (desc in listOf(false, true)) for (first in listOf(false, true)) {
            val order = FolderOrder(field, desc, first)
            val sequence = if (desc) rows.reversed() else rows
            val directories = (if (field == SortField.SIZE) rows else sequence).filter { it.directory }
            val files = sequence.filterNot { it.directory }
            val expected = when {
                first -> directories + files
                field == SortField.SIZE -> files + directories
                else -> sequence
            }
            for (start in listOf(0, 128, 256, 0)) {
                val page = fetch(SortedQuery(order, token), start)
                if (token.isEmpty()) {
                    token = page.token
                    listing = emptyList()
                }
                assertEquals(257, page.total)
                assertEquals(start < 256, page.more)
                assertEquals(expected.drop(start).take(128), page.items.map { it.copy(id = "") })
                assertTrue(page.items.all { it.directory || it.id.startsWith(THUMBNAIL_PREFIX) })
            }
        }
        assertEquals(1, scans)
        assertEquals(0, opens)
        val query = SortedQuery(FolderOrder(), token)
        assertEquals(0, request(phone.pin, root.id, SORTED_LIST, query = query).read())
        shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMinutes(4))
        assertEquals(SORT_EXPIRED, assertThrows(DirectoryUnavailable::class.java) { fetch(query, 128) }.status)
        assertEquals(0, fetch(SortedQuery(FolderOrder()), 0).total)
        FolderShares.remove(app, peer.pin, root.id)
        assertEquals(0, request(peer.pin, root.id, SORTED_LIST, query = query).read())
    }

    @Test fun overLimitNeverPublishesPartialIndex() {
        FolderShares.add(app, peer, tree, "资料", false, 0)
        val root = list(peer.pin).single()
        listing = List(DIRECTORY_LIMIT + 1) { FolderItem("", "文件$it", 0, 0) }
        val reply = request(peer.pin, root.id, SORTED_LIST, query = SortedQuery(FolderOrder()))
        assertEquals(SORTED_LIST, reply.read())
        assertEquals(SORT_LIMIT, reply.read())
        assertEquals(-1, reply.read())
        assertEquals(128, list(peer.pin, root.id).size)
    }

    @Test fun bindRequestsToTheAuthenticatedPeerAndRoute() {
        FolderShares.add(app, peer, tree, "资料", false, 0)
        val share = list(peer.pin).single()
        Socket().use { channel ->
            Computers.sessions.attach(channel, phone.pin) { true }
            try {
                assertThrows(IOException::class.java) { FolderShares.roots(app, channel, peer.pin, false) }
                assertThrows(IOException::class.java) {
                    FolderShares.begin(app, channel, peer.pin, false, share.id, SendAttempt(channel))
                }
            } finally { Computers.sessions.detach(channel) }
        }
        Socket().use { channel ->
            Computers.sessions.attach(channel, peer.pin) { true }
            try {
                FolderShares.begin(app, channel, peer.pin, false, share.id, SendAttempt(channel), artwork = true)
                assertFalse(FolderShares.active.value)
                FolderShares.finish(channel)
                FolderShares.begin(app, channel, peer.pin, false, share.id, SendAttempt(channel))
                assertTrue(FolderShares.active.value)
                FolderShares.checkRead(app, channel, false)
                assertThrows(IllegalStateException::class.java) { FolderShares.checkRead(app, channel, true) }
                Computers.sessions.detach(channel)
                assertTrue(Computers.sessions.attach(channel, phone.pin) { true })
                assertThrows(IllegalStateException::class.java) { FolderShares.checkRead(app, channel, false) }
                Computers.sessions.detach(channel)
                assertTrue(Computers.sessions.attach(channel, peer.pin) { true })
                FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
                assertThrows(InterruptedIOException::class.java) { FolderShares.checkRead(app, channel, false) }
            } finally {
                FolderShares.finish(channel)
                Computers.sessions.detach(channel)
            }
        }
    }

    @Test fun streamIsSeekableAndBoundToTheOriginalGrant() {
        FolderShares.add(app, peer, tree, "视频", false, 0)
        val share = list(peer.pin).single()
        val item = list(peer.pin, share.id).single()
        assertEquals(0, request(phone.pin, item.id, STREAM_FILE).read())
        assertEquals(0, request(peer.pin, share.id, STREAM_FILE).read())
        val input = request(peer.pin, item.id, STREAM_FILE)
        assertEquals(STREAM_FILE, input.read())
        assertEquals(item.size, input.readLong())
        assertEquals(item.modified, input.readLong())
        assertEquals(5, input.readInt())
        assertEquals("hello", String(input.readNBytes(5)))
        assertEquals(4, input.readInt())
        assertEquals("%PDF", String(input.readNBytes(4)))
        assertEquals(-1, input.read())
        assertEquals("stream", FolderShares.activity(app, peer.pin).first().action)
        changed = true
        assertEquals(0, request(peer.pin, item.id, STREAM_FILE).read())
    }

    private fun desktopSession(): () -> Unit {
        val path = System.getenv("FLITKIN_PLAYBACK_FIXTURE")
        Assume.assumeNotNull(path)
        val root = File(path!!)
        val (tls, desktop) = tailTestTLS(root)
        val port = root.resolve("port").readText().toInt()
        Computers.configure(app, peer.pin, peer.name, TailRoute("100.64.0.8", receive = true), true)
        return {
            (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket).use { socket ->
                socket.verifyDesktop(pinOf(desktop.encoded))
                socket.openData(TAIL_STANDBY)
                val input = DataInputStream(socket.inputStream)
                val output = DataOutputStream(socket.outputStream)
                assertEquals(BROWSE_OFFER, nextOffer(input, output))
                Computers.sessions.attach(socket, peer.pin) { true }
                try {
                    serveFolder(app, socket, input, output, peer.pin, power, true)
                } finally {
                    Computers.sessions.detach(socket)
                }
            }
        }
    }

    @Test
    @ConscryptMode(ConscryptMode.Mode.OFF)
    fun desktopFolderAccess() {
        val serve = desktopSession()
        FolderShares.add(app, peer, tree, "Projects", true, 0, FolderAccess.ADD)
        fun grant() = FolderShares.grants(app, peer.pin).single()
        fun exercise(denied: Boolean) {
            repeat(3) { serve() }
            val events = FolderShares.activity(app, peer.pin).take(3)
            assertEquals(listOf(HistoryValue.UPLOAD, HistoryValue.DOWNLOAD, HistoryValue.BROWSE).map { it.stored },
                events.map { it.action })
            assertTrue(events.all { it.denied == denied })
        }
        repeat(2) { serve() }
        FolderShares.update(app, peer, grant(), frozen = true)
        exercise(true)
        FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
        exercise(true)
        FolderShares.setMode(app, peer.pin, FolderMode.RUNNING)
        exercise(true)
        FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
        FolderShares.update(app, peer, grant(), frozen = false)
        exercise(true)
        assertTrue(created.isEmpty())
        FolderShares.setMode(app, peer.pin, FolderMode.RUNNING)
        exercise(false)
        assertEquals("uploaded", created.getValue("check.txt").readText())
        FolderShares.remove(app, peer.pin, grant().id)
        exercise(true)
        assertEquals(setOf("check.txt"), created.keys)
    }

    @Test
    @ConscryptMode(ConscryptMode.Mode.OFF)
    @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun desktopPlayback() {
        val serve = desktopSession()
        FolderShares.add(app, peer, tree, "Media", true, 0)
        fileName = "sample.png"
        content = ByteArrayOutputStream().use { out ->
            val image = createBitmap(640, 480)
            image.eraseColor(android.graphics.Color.BLUE)
            check(image.compress(Bitmap.CompressFormat.PNG, 100, out))
            out.toByteArray()
        }
        repeat(5) { step ->
            if (step == 3) {
                fileName = "sample.mkv"
                content = ByteArray(3 * STREAM_BLOCK + 71) { (it % 251).toByte() }
            }
            serve()
        }
        assertEquals(HistoryValue.STREAM.stored, FolderShares.activity(app, peer.pin).first().action)
    }

    @Test fun streamRechecksDocumentBoundaryMetadataAndLiveGrantBetweenPipelinedRanges() {
        content = ByteArray(STREAM_BLOCK + 17) { (it % 251).toByte() }
        for (revoke in listOf(false, true)) {
            changed = false
            FolderShares.add(app, peer, tree, "视频", false, 0)
            val root = list(peer.pin).single()
            val item = list(peer.pin, root.id).single()
            val request = ByteArrayOutputStream()
            DataOutputStream(request).apply {
                FolderCall(peer, file = item, stream = StreamBuffer(item)).sendRequest(this)
                for (size in listOf(16 * 1024, STREAM_BLOCK, 16 * 1024)) {
                    writeLong(17)
                    writeInt(size)
                }
            }
            val writes = mutableListOf<Int>()
            val reply = object : ByteArrayOutputStream() {
                override fun write(b: ByteArray, off: Int, len: Int) {
                    super.write(b, off, len)
                    writes.add(len)
                    if (len == 4 + STREAM_BLOCK) {
                        if (revoke) FolderShares.remove(app, peer.pin, root.id) else changed = true
                    }
                }
            }
            documentQueries = 0
            childChecks = 0
            Socket().use { socket ->
                check(Computers.sessions.attach(socket, peer.pin) { true })
                try {
                    serveFolder(app, socket, DataInputStream(request.toByteArray().inputStream()),
                        DataOutputStream(reply), peer.pin, power, false)
                } finally { Computers.sessions.detach(socket) }
            }
            assertEquals(listOf(4, 17, 4 + 16 * 1024, 4 + STREAM_BLOCK), writes)
            assertEquals(if (revoke) 4 else 5, documentQueries)
            assertEquals(documentQueries, childChecks)
            val input = DataInputStream(reply.toByteArray().inputStream())
            assertEquals(StandbyFrame(ACCEPT, TAIL_BROWSE), input.standbyFrame())
            assertEquals(STREAM_FILE, input.read())
            assertEquals(item.size, input.readLong())
            assertEquals(item.modified, input.readLong())
            for (n in listOf(16 * 1024, STREAM_BLOCK)) {
                assertEquals(n, input.readInt())
                assertArrayEquals(content.copyOfRange(17, 17 + n), input.readNBytes(n))
            }
            assertEquals(-1, input.read())
            assertFalse(FolderShares.active.value)
            if (!revoke) FolderShares.remove(app, peer.pin, root.id)
        }
    }

    @Test fun benchmarkSharedReader() {
        Assume.assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        content = ByteArray(4 * STREAM_BLOCK) { (it % 251).toByte() }
        FolderShares.add(app, peer, tree, "视频", false, 0)
        val item = list(peer.pin, list(peer.pin).single().id).single()
        val resolver = app.contentResolver
        Socket().use { socket ->
            check(Computers.sessions.attach(socket, peer.pin) { true })
            try {
                val attempt = SendAttempt(socket)
                val doc = checkNotNull(FolderShares.begin(app, socket, peer.pin, false, item.id, attempt).second)
                val uri = doc.verify(resolver, tree)
                val fd = checkNotNull(resolver.openFileDescriptor(uri, "r", android.os.CancellationSignal()))
                ParcelFileDescriptor.AutoCloseInputStream(fd).use { file ->
                    attempt.attach(file)
                    val channel = file.channel
                    val buffer = java.nio.ByteBuffer.allocate(4 + STREAM_BLOCK)
                    for (size in listOf(16 * 1024, 64 * 1024, STREAM_BLOCK)) {
                        val times = Array(4) { LongArray(300) }
                        val initial = documentQueries
                        repeat(350) { i ->
                            val start = i * 3599L % (content.size - size)
                            buffer.clear().limit(4 + size)
                            buffer.putInt(size)
                            val a = System.nanoTime()
                            while (buffer.hasRemaining()) check(channel.read(buffer, start + buffer.position() - 4) > 0)
                            val b = System.nanoTime()
                            check(channel.size() == item.size)
                            val c = System.nanoTime()
                            doc.verify(resolver, tree)
                            val d = System.nanoTime()
                            FolderShares.checkRead(app, socket, false)
                            val e = System.nanoTime()
                            check(buffer.get(4) == content[start.toInt()])
                            if (i >= 50) {
                                times[0][i - 50] = b - a
                                times[1][i - 50] = c - b
                                times[2][i - 50] = d - c
                                times[3][i - 50] = e - d
                            }
                        }
                        assertEquals(350, documentQueries - initial)
                        println("provider size=$size n=300 read/size/verify/grant p50,p95_us " +
                            times.joinToString(" ") { it.sort(); "${it[149] / 1e3},${it[284] / 1e3}" })
                    }
                }
            } finally {
                FolderShares.finish(socket)
                Computers.sessions.detach(socket)
            }
        }
    }

    @Test fun downloadBatchContinuesAfterHistoryFailure() {
        FolderShares.add(app, peer, tree, "Files", false, 0)
        val item = list(peer.pin, list(peer.pin).single().id).single()
        val request = ByteArrayOutputStream()
        DataOutputStream(request).use { out ->
            repeat(2) { i ->
                out.writeByte(1 or if (i == 0) 128 else 0)
                out.writeByte(item.id.length)
                out.writeBytes(item.id)
                out.writeInt(0)
                out.writeByte(1)
                out.writeByte(1)
                sendReceipt(out, MessageDigest.getInstance("SHA-256").digest(content), if (i == 0) "missing.pdf" else fileName)
            }
        }
        val db = TransferHistory.get(app).writableDatabase
        db.execSQL("CREATE TRIGGER fail_history BEFORE INSERT ON received " +
            "WHEN NEW.name = 'missing.pdf' BEGIN SELECT RAISE(ABORT, 'full'); END")
        val reply = try {
            batchReply(request)
        } finally { db.execSQL("DROP TRIGGER fail_history") }
        val output = DataOutputStream(ByteArrayOutputStream())
        repeat(2) {
            assertEquals(1, reply.read())
            val meta = readMetadata(reply, output)
            assertEquals(fileName, meta.name)
            val data = ByteArrayOutputStream()
            readPayload(reply, output, meta.size, data) {}
            assertArrayEquals(content, data.toByteArray())
        }
        assertEquals(-1, reply.read())
        assertEquals(2, opens)
        val rows = runBlocking { TransferHistory.get(app).files().first() }.orEmpty()
        assertEquals(fileName, rows.single { it.devicePin == peer.pin }.name)
        shadowOf(android.os.Looper.getMainLooper()).idle()
        assertEquals(tr(R.string.shot_history_failed), org.robolectric.shadows.ShadowToast.getTextOfLatestToast())
    }

    @Test fun slowRenameOrdersFreezeWithoutBlockingOtherPeers() {
        FolderShares.add(app, peer, tree, "Files", false, 0, FolderAccess.ADD)
        val grant = FolderShares.grants(app, peer.pin).single()
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        beforeRename = {
            entered.countDown()
            check(release.await(10, TimeUnit.SECONDS))
        }
        val pool = java.util.concurrent.Executors.newFixedThreadPool(3)
        try {
            val upload = pool.submit { request(peer.pin, grant.id, PUT_FILE, name = "ok.pdf") }
            assertTrue(entered.await(5, TimeUnit.SECONDS))
            val freezing = CountDownLatch(1)
            val frozen = pool.submit {
                freezing.countDown()
                FolderShares.update(app, peer, grant, frozen = true)
            }
            assertTrue(freezing.await(5, TimeUnit.SECONDS))
            assertThrows(java.util.concurrent.TimeoutException::class.java) { frozen.get(200, TimeUnit.MILLISECONDS) }
            pool.submit { assertTrue(list(phone.pin).isEmpty()) }.get(3, TimeUnit.SECONDS)
            assertFalse(frozen.isDone)
            release.countDown()
            upload.get(5, TimeUnit.SECONDS)
            frozen.get(5, TimeUnit.SECONDS)
            assertArrayEquals(content, created.getValue("ok.pdf").readBytes())
            assertEquals(0, request(peer.pin, grant.id, PUT_FILE).read())
        } finally {
            release.countDown()
            pool.shutdown()
            assertTrue(pool.awaitTermination(10, TimeUnit.SECONDS))
        }
    }

    @Test fun failedInitialCheckCleansOnlyTheVerifiedTemporaryDocument() {
        FolderShares.add(app, peer, tree, "Files", false, 0, FolderAccess.ADD)
        val grant = FolderShares.grants(app, peer.pin).single()
        rejectNextChild = true
        request(peer.pin, grant.id, PUT_FILE)
        assertTrue(childChecks >= 2)
        assertEquals(1, deletions)
        assertTrue(created.isEmpty())
    }

    @Test fun lostRenameResponseDoesNotDeleteThePublishedDocument() {
        FolderShares.add(app, peer, tree, "Files", false, 0, FolderAccess.ADD)
        val grant = FolderShares.grants(app, peer.pin).single()
        lostRenameReply = true
        request(peer.pin, grant.id, PUT_FILE, name = "saved.pdf")
        assertArrayEquals(content, created.getValue("saved.pdf").readBytes())
        assertEquals(0, deletions)
    }

    @Test fun queuedFolderWriteRechecksAfterPauseAndResume() {
        FolderShares.add(app, peer, tree, "Files", false, 0, FolderAccess.ADD)
        val grant = FolderShares.grants(app, peer.pin).single()
        val checked = CountDownLatch(1)
        checkingRoot = checked
        val upload = Computers.sessions.withPeerCommit(peer.pin) {
            val waiting = CompletableFuture.runAsync { request(peer.pin, grant.id, PUT_FILE, name = "late.pdf") }
            assertTrue(checked.await(5, TimeUnit.SECONDS))
            assertThrows(java.util.concurrent.TimeoutException::class.java) { waiting.get(200, TimeUnit.MILLISECONDS) }
            FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
            FolderShares.setMode(app, peer.pin, FolderMode.RUNNING)
            waiting
        }
        upload.get(5, TimeUnit.SECONDS)
        assertTrue(created.isEmpty())
        assertEquals(0, deletions)
    }

    @Test fun twoUploadsShareOneSocketButHaveSeparateReceipts() {
        FolderShares.add(app, peer, tree, "文件", false, 0, FolderAccess.ADD)
        val grant = list(peer.pin).single()
        val request = ByteArrayOutputStream()
        val digest = MessageDigest.getInstance("SHA-256").digest(content)
        DataOutputStream(request).use {
            repeat(2) { i ->
                it.writeByte(PUT_FILE or if (i == 0) 128 else 0)
                it.writeByte(grant.id.length)
                it.writeBytes(grant.id)
                it.writeInt(0)
                it.write(Manifest(null, 1, 0, listOf(FileMetadata(fileName, content.size.toLong()))).header())
                it.token(java.util.UUID.randomUUID())
                it.write(content)
                it.write(digest)
            }
        }
        val reply = batchReply(request)
        for (i in 1..2) {
            assertEquals(PUT_FILE, reply.read())
            assertEquals(1, reply.read())
            assertEquals(0L, reply.readLong())
            assertEquals(1, reply.read())
            assertArrayEquals(digest, reply.readNBytes(32))
            val name = reply.readNBytes(reply.readUnsignedShort()).decodeToString()
            assertEquals("资料 ($i).pdf", name)
            assertArrayEquals(content, created.getValue(name).readBytes())
        }
        assertEquals(-1, reply.read())
    }

    private fun batchReply(request: ByteArrayOutputStream): DataInputStream {
        val sink = ByteArrayOutputStream()
        BatchSocket().use { socket ->
            Computers.sessions.attach(socket, peer.pin) { true }
            try {
                serveFolder(app, socket, DataInputStream(request.toByteArray().inputStream()),
                    DataOutputStream(sink), peer.pin, power, false)
            } finally { Computers.sessions.detach(socket) }
        }
        val reply = DataInputStream(sink.toByteArray().inputStream())
        assertEquals(StandbyFrame(ACCEPT, TAIL_BROWSE), reply.standbyFrame())
        return reply
    }

    @Test fun authorizedTreeAndWireTransfer() {
        assertFalse(safeTree(DocumentsContract.buildTreeDocumentUri(authority, "primary:")))
        assertFalse(safeTree(DocumentsContract.buildTreeDocumentUri(authority, "primary:Shared/../Private")))
        assertFalse(safeTree(DocumentsContract.buildTreeDocumentUri("untrusted", "primary:Folder")))
        for (path in listOf("android", "ANDROID/DaTa/private", "android/OBB", "Shared:Other", "Shared//File")) {
            assertFalse(safeTree(DocumentsContract.buildTreeDocumentUri(authority, "primary:" + path)))
        }
        assertTrue(safeTree(DocumentsContract.buildTreeDocumentUri(authority, "primary:Android/media/photos")))
        FolderShares.add(app, peer, tree, "只读", false, 0)
        val share = list(peer.pin).single()
        assertEquals("只读", share.name)
        assertTrue(list(phone.pin).isEmpty())
        val item = list(peer.pin, share.id).single()
        assertEquals(fileName, item.name)
        assertEquals(0, request(phone.pin, item.id, 1).read())
        for (op in 1..2) {
            val input = request(peer.pin, item.id, op)
            assertEquals(1, input.read())
            val output = DataOutputStream(ByteArrayOutputStream())
            val meta = readMetadata(input, output)
            assertEquals(fileName, meta.name)
            val data = ByteArrayOutputStream()
            readPayload(input, output, meta.size, data) {}
            assertArrayEquals(content, data.toByteArray())
        }
        val history = TransferHistory.get(app)
        val sent = runBlocking { history.files().first() }.orEmpty().filter { it.devicePin == peer.pin }
        history.remove(sent)
        assertEquals(fileName, sent.single().name)
        assertTrue(sent.single().sent)
        assertEquals(listOf("preview", "download", "browse"), FolderShares.activity(app, peer.pin).map { it.action })
        assertTrue(FolderShares.activity(app, peer.pin, true).isEmpty())
        changed = true
        assertEquals(0, request(peer.pin, item.id, 1).read())
        FolderShares.remove(app, peer.pin, share.id)
        assertTrue(list(peer.pin).isEmpty())
        assertEquals(0, request(peer.pin, share.id).read())
    }

    @Test fun aRejectedUploadIsRecordedAlongsideAllowedBrowsing() {
        FolderShares.add(app, peer, tree, "Photos", false, 0, FolderAccess.READ)
        val id = list(peer.pin).single().id
        repeat(2) { list(peer.pin, id) }
        assertEquals(0, request(peer.pin, id, PUT_FILE).read())
        val log = FolderShares.activity(app, peer.pin)
        assertEquals(listOf(HistoryValue.UPLOAD, HistoryValue.BROWSE, HistoryValue.BROWSE).map { it.stored },
            log.take(3).map { it.action })
        assertTrue(log.all { it.name == "Photos" })
        assertTrue(log.first().denied)
        assertTrue(log.drop(1).none { it.denied })
    }

    @Test fun folderAndDevicePausesRemainIndependentForReadsWritesAndRevocation() {
        FolderShares.add(app, peer, tree, "Projects", false, 0, FolderAccess.ADD)
        fun grant() = FolderShares.grants(app, peer.pin).single()
        val id = grant().id
        val child = list(peer.pin, id).single().id
        fun denied() {
            assertTrue(list(peer.pin).isEmpty())
            assertEquals(0, request(peer.pin, id).read())
            assertEquals(0, request(peer.pin, child, 1).read())
            assertEquals(0, request(peer.pin, id, PUT_FILE).read())
        }
        FolderShares.update(app, peer, grant(), frozen = true)
        denied()
        FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
        denied()
        FolderShares.setMode(app, peer.pin, FolderMode.RUNNING)
        denied()
        FolderShares.update(app, peer, grant(), frozen = false)
        assertEquals(fileName, list(peer.pin, id).single().name)
        FolderShares.setMode(app, peer.pin, FolderMode.PAUSED)
        denied()
        FolderShares.setMode(app, peer.pin, FolderMode.RUNNING)
        val fresh = list(peer.pin, id).single()
        assertEquals(1, request(peer.pin, fresh.id, 1).read())
        assertEquals(PUT_FILE, request(peer.pin, id, PUT_FILE).read())
        FolderShares.remove(app, peer.pin, id)
        denied()
        assertEquals(0, request(peer.pin, fresh.id, 1).read())
    }

    @Test fun foregroundTemporaryWindowAndDowngrade() {
        FolderShares.add(app, phone, tree, "照片", false, 0)
        FolderShares.foreground(false)
        assertTrue(list(phone.pin).isEmpty())
        FolderShares.setMode(app, phone.pin, FolderMode.RUNNING)
        assertEquals(1, list(phone.pin).size)
        FolderShares.service(false)
        assertTrue(list(phone.pin).isEmpty())
        FolderShares.service(true)
        FolderShares.setMode(app, phone.pin, FolderMode.PAUSED, true)
        assertEquals(1, list(phone.pin).size)
        shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMinutes(11))
        assertTrue(list(phone.pin).isEmpty())
        Computers.configure(app, phone.pin, phone.name, null, false)
        assertTrue(FolderShares.grants(app, phone.pin).isEmpty())
        assertFalse(permitted(phone.copy(expires = Long.MAX_VALUE), false, FOLDER_CHANNEL, 0))
    }

    @Test fun releaseOnlyAfterLastShareUnlessInboxUsesTree() {
        fun held() = app.contentResolver.persistedUriPermissions.any { it.uri == tree && it.isReadPermission }
        FolderShares.add(app, peer, tree, "只读", false, 0)
        FolderShares.add(app, phone, tree, "照片", false, 0)
        assertTrue(held())
        Computers.remove(app, phone.pin)
        assertTrue(held())
        FolderShares.remove(app, peer.pin, list(peer.pin).single().id)
        assertFalse(held())
        app.contentResolver.takePersistableUriPermission(tree,
            Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
        FolderShares.add(app, peer, tree, "只读", false, 0)
        Computers.remove(app, peer.pin)
        assertTrue(held())
    }

    @Test fun legacyGrantAndSeparateDepositStorage() {
        val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
        val key = "folders.${peer.pin}"
        val legacy = """[{"id":"123","tree":"$tree","name":"旧目录","tail":false,"until":0}]"""
        prefs.edit().putString(key, legacy).commit()
        assertEquals(FolderAccess.READ, list(peer.pin).single().access)
        assertEquals(0, request(peer.pin, "123", PUT_FILE).read())
        FolderShares.remove(app, peer.pin, "123")
        FolderShares.add(app, peer, tree, "投递", false, 0, FolderAccess.DROP)
        assertEquals("[]", prefs.getString(key, ""))
        assertEquals(FolderAccess.DROP, list(peer.pin).single().access)
        FolderShares.add(app, phone, tree, "只读", false, 0)
        FolderShares.remove(app, peer.pin, list(peer.pin).single().id)
        assertEquals(FolderAccess.READ, list(phone.pin).single().access)
        val held = app.contentResolver.persistedUriPermissions.single { it.uri == tree }
        assertTrue(held.isReadPermission)
        assertFalse(held.isWritePermission)
    }

    @Test fun onlyExplicitWriteGrantsMayPublish() {
        fun share(access: FolderAccess): String {
            FolderShares.add(app, peer, tree, "目标", false, 0, access)
            val root = list(peer.pin).single()
            assertEquals(access, root.access)
            return root.id
        }
        fun upload(id: String): String {
            val input = request(peer.pin, id, PUT_FILE)
            assertEquals(PUT_FILE, input.read())
            assertEquals(1, input.read())
            assertEquals(0L, input.readLong())
            assertEquals(1, input.read())
            assertArrayEquals(MessageDigest.getInstance("SHA-256").digest(content), ByteArray(32).also(input::readFully))
            val actual = ByteArray(input.readUnsignedShort()).also(input::readFully).decodeToString()
            assertArrayEquals(content, created.getValue(actual).readBytes())
            return actual
        }
        val read = share(FolderAccess.READ)
        assertEquals(0, request(peer.pin, read, PUT_FILE).read())
        assertEquals(0, request(peer.pin, read, MAKE_DIR).read())
        FolderShares.remove(app, peer.pin, read)
        val add = share(FolderAccess.ADD)
        assertEquals(0, request(peer.pin, add, MAKE_DIR, name = "../bad").read())
        assertEquals(MAKE_DIR, request(peer.pin, add, MAKE_DIR, name = "子目录").read())
        assertEquals("资料 (1).pdf", upload(add))
        assertEquals(0, request(phone.pin, add, PUT_FILE).read())
        FolderShares.remove(app, peer.pin, add)
        assertFalse(app.contentResolver.persistedUriPermissions.any { it.uri == tree })
        val drop = share(FolderAccess.DROP)
        for (op in listOf(0, 1, 2, MAKE_DIR, RESUME_GET, STREAM_FILE, THUMBNAILS)) assertEquals(0, request(peer.pin, drop, op).read())
        assertEquals(0, request(peer.pin, drop, SORTED_LIST, query = SortedQuery(FolderOrder())).read())
        assertNotEquals(fileName, upload(drop))
        assertTrue(created.keys.none { pendingShare.matches(it) })
        val log = FolderShares.activity(app, peer.pin)
        assertEquals(10, log.count { it.denied })
        assertEquals(listOf("upload", "upload", "create_folder"), log.filterNot { it.denied }.map { it.action })
    }

    @Test fun shareConflictsAreDistinctAndLostPermissionsDoNotExtendAccess() {
        FolderShares.add(app, peer, tree, "Reports", false, 10)
        val child = DocumentsContract.buildTreeDocumentUri(authority, "primary:Shared/Child")
        fun checkError(expected: Int, attempt: () -> Unit) {
            val failure = assertThrows(FolderError::class.java) { attempt() }
            assertEquals(tr(expected), failure.detail.render())
        }
        checkError(R.string.share_duplicate_name) { FolderShares.add(app, peer, child, "Reports", false, 10) }
        checkError(R.string.share_overlap) { FolderShares.add(app, peer, child, "Drop", false, 10, FolderAccess.DROP) }
        checkError(R.string.enable_remote_first) { FolderShares.add(app, peer, child, "Remote", true, 10) }
        fun current() = FolderShares.grants(app, peer.pin).single()
        val first = current()
        val start = System.currentTimeMillis()
        FolderShares.update(app, peer, first, minutes = 60)
        val extended = current()
        assertEquals(first.copy(until = extended.until), extended)
        assertTrue(extended.until in start + 3600000L..System.currentTimeMillis() + 3600000L)
        assertThrows(IllegalStateException::class.java) { FolderShares.update(app, peer, first, minutes = 0) }
        app.contentResolver.releasePersistableUriPermission(tree, Intent.FLAG_GRANT_READ_URI_PERMISSION)
        checkError(R.string.share_permission_lost) { FolderShares.update(app, peer, extended, minutes = 0) }
        assertEquals(extended, current())
        FolderShares.update(app, peer, extended, frozen = true)
        assertTrue(current().frozen)
    }

    @Test fun editAndFreezePreserveIdentityAndRecheckAccess() {
        Computers.configure(app, peer.pin, peer.name, TailRoute("100.64.0.8", receive = true), true)
        FolderShares.add(app, peer, tree, "资料", false, 10)
        fun current() = FolderShares.grants(app, peer.pin).single()
        val original = current()
        val child = list(peer.pin, original.id).single()
        assertThrows(IllegalArgumentException::class.java) {
            FolderShares.update(app, peer, original, FolderAccess.ADD, selected = Uri.EMPTY)
        }
        assertThrows(IllegalStateException::class.java) {
            FolderShares.update(app, peer, original, FolderAccess.ADD)
        }
        assertEquals(original, current())
        FolderShares.update(app, peer, original, FolderAccess.ADD, tail = true, selected = tree)
        val added = original.copy(access = FolderAccess.ADD, tail = true)
        assertEquals(added, current())
        assertTrue(FolderShares.hasWritePermission(app, tree))
        assertEquals(FolderAccess.ADD, list(peer.pin, tail = true).single().access)
        assertEquals(0, request(peer.pin, child.id, 1).read())
        val socket = Socket()
        val signal = android.os.CancellationSignal()
        val aborted = CountDownLatch(1)
        signal.setOnCancelListener { aborted.countDown() }
        val attempt = SendAttempt(socket, signal::cancel)
        Computers.sessions.attach(socket, peer.pin) { true }
        try {
            FolderShares.begin(app, socket, peer.pin, true, added.id, attempt)
            FolderShares.update(app, peer, added, frozen = true)
            assertThrows(InterruptedIOException::class.java) { attempt.checkRunning() }
            assertTrue("freeze must cancel SAF even before attach()", aborted.await(2, TimeUnit.SECONDS))
        } finally {
            FolderShares.finish(socket)
            Computers.sessions.detach(socket)
        }
        assertThrows(IllegalStateException::class.java) { FolderShares.update(app, peer, added, tail = false) }
        FolderShares.setMode(app, peer.pin, FolderMode.PAUSED, true)
        assertTrue(list(peer.pin).isEmpty())
        assertTrue(list(peer.pin, tail = true).isEmpty())
        assertEquals(0, request(peer.pin, added.id, PUT_FILE).read())
        FolderShares.update(app, peer, current(), FolderAccess.DROP, tail = false)
        assertEquals(original.copy(access = FolderAccess.DROP, frozen = true), current())
        assertTrue(list(peer.pin).isEmpty())
        FolderShares.update(app, peer, current(), frozen = false)
        assertEquals(FolderAccess.DROP, list(peer.pin).single().access)
        assertTrue(list(peer.pin, tail = true).isEmpty())
        assertEquals(0, request(peer.pin, original.id).read())
        FolderShares.update(app, peer, current(), FolderAccess.READ)
        assertEquals(original, current())
        assertFalse(FolderShares.hasWritePermission(app, tree))
        assertEquals(0, request(peer.pin, original.id, PUT_FILE).read())
        FolderShares.update(app, peer, current(), frozen = true)
        FolderShares.remove(app, peer.pin, original.id)
        assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
        assertThrows(IllegalStateException::class.java) { FolderShares.update(app, peer, original, tail = true) }
    }

    @Test fun tailScopeAndRevocation() {
        val route = TailRoute("100.64.0.8", receive = true)
        Computers.configure(app, peer.pin, peer.name, route, true)
        FolderShares.add(app, peer, tree, "本地", false, 10)
        val grant = list(peer.pin).single()
        assertTrue(list(peer.pin, tail = true).isEmpty())
        FolderShares.remove(app, peer.pin, grant.id)
        FolderShares.add(app, peer, tree, "远程", true, 10)
        val allowed = list(peer.pin, tail = true).single()
        val socket = Socket()
        val attempt = SendAttempt(socket)
        Computers.sessions.attach(socket, peer.pin) { true }
        try {
            FolderShares.begin(app, socket, peer.pin, true, allowed.id, attempt)
            FolderShares.remove(app, peer.pin, allowed.id)
            assertThrows(InterruptedIOException::class.java) { attempt.checkRunning() }
        } finally {
            FolderShares.finish(socket)
            Computers.sessions.detach(socket)
        }
    }
}
