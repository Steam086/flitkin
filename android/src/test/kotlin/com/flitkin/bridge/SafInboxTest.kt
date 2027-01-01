package com.flitkin.bridge

import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.net.Uri
import android.os.Bundle
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.ServerSocket
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.filterIsInstance
import kotlinx.coroutines.flow.first
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.ConscryptMode
import org.robolectric.shadows.ShadowContentResolver

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class SafInboxTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val resolver = app.contentResolver
    private val settings = app.getSharedPreferences("inbox", Context.MODE_PRIVATE)
    private val tree = DocumentsContract.buildTreeDocumentUri("saf-inbox.test", "root")
    private val old = DocumentsContract.buildTreeDocumentUri("former-inbox.test", "former")
    private val read = Intent.FLAG_GRANT_READ_URI_PERMISSION
    private val write = Intent.FLAG_GRANT_WRITE_URI_PERMISSION
    private val body = "sample".encodeToByteArray()
    private val meta = FileMetadata("memo.txt", body.size.toLong())
    private val payload = body + MessageDigest.getInstance("SHA-256").digest(body)
    private val reply = ByteArrayOutputStream()
    private lateinit var input: DataInputStream
    private val saved = mutableListOf<Pair<Uri, String>>()

    private class Item(var name: String, val file: File)
    private val items = mutableMapOf<Uri, Item>()
    private var serial = 0
    private fun nextUri() = DocumentsContract.buildDocumentUriUsingTree(tree, "item-${++serial}")
    private val original = nextUri()
    private val deleted = mutableListOf<Uri>()
    private val writes = mutableListOf<Uri>()
    private var sameId = false
    private var ignoreDelete = false
    private var denyWrite = false
    private var failPublishedQuery = false
    private var failPublishedListing = false
    private var denyRetiredIds = false
    private var onCreate: () -> Uri? = { null }
    private var onRename: (Uri, String) -> Uri? = { _, _ -> null }
    private val renames = mutableListOf<String>()
    private val provider = object : ContentProvider() {
        override fun onCreate() = true
        override fun getType(uri: Uri) = "text/plain"
        override fun insert(uri: Uri, values: ContentValues?): Uri = error("not MediaStore")
        override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?): Int = error("not MediaStore")
        override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int = error("not MediaStore")
        override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                           args: Array<out String>?, order: String?) = MatrixCursor(checkNotNull(projection)).apply {
            assertFalse(Thread.holdsLock(Computers.sessions))
            when {
                uri == tree.treeDocument() -> addRow(arrayOf<Any>("Test inbox", Document.FLAG_DIR_SUPPORTS_CREATE))
                uri.lastPathSegment == "children" && failPublishedListing && renames.size == 2 ->
                    throw SecurityException("Cannot verify publication")
                uri.lastPathSegment == "children" -> items.forEach { (doc, item) ->
                    if (projection.size == 1) addRow(arrayOf(item.name))
                    else addRow(arrayOf(item.name, DocumentsContract.getDocumentId(doc)))
                }
                failPublishedQuery && uri != original && items[uri]?.name?.let { !pendingShare.matches(it) } == true ->
                    throw IllegalArgumentException("Document query unavailable")
                uri in deleted && uri !in items -> throw IllegalArgumentException("Deleted document")
                denyRetiredIds && uri !in items -> throw SecurityException("Retired document ID")
                else -> items[uri]?.let { addRow(arrayOf(it.name)) }
            }
        }

        override fun call(method: String, arg: String?, extras: Bundle?): Bundle {
            assertFalse(Thread.holdsLock(Computers.sessions))
            val request = checkNotNull(extras)
            val from = checkNotNull(request.getParcelable("uri", Uri::class.java))
            val name = request.getString(Document.COLUMN_DISPLAY_NAME).orEmpty()
            val actual = if (pendingShare.matches(name)) "$name.txt" else name
            val result = when (method) {
                "android:createDocument" -> {
                    assertEquals(tree.treeDocument(), from)
                    assertTrue(pendingShare.matches(name))
                    this@SafInboxTest.onCreate() ?: nextUri().also {
                        items[it] = Item(actual, File.createTempFile("inbox", null, app.cacheDir))
                    }
                }
                "android:renameDocument" -> {
                    assertNotEquals(original, from)
                    renames += name
                    onRename(from, name) ?: run {
                        assertFalse("must not replace $actual", items.values.any { it.name.equals(actual, ignoreCase = true) })
                        val item = checkNotNull(items.remove(from))
                        item.name = actual
                        (if (sameId) from else nextUri()).also { items[it] = item }
                    }
                }
                "android:deleteDocument" -> {
                    assertNotEquals(original, from)
                    deleted += from
                    if (!ignoreDelete) checkNotNull(items.remove(from)).file.delete()
                    return Bundle()
                }
                else -> error(method)
            }
            return Bundle().apply { putParcelable("uri", result) }
        }

        override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
            assertNotEquals(original, uri)
            if (mode.contains('w')) {
                if (denyWrite) throw SecurityException("write denied")
                writes += uri
            }
            return ParcelFileDescriptor.open(checkNotNull(items[uri]).file, ParcelFileDescriptor.parseMode(mode))
        }
    }

    @Before fun start() {
        provider.attachInfo(app, ProviderInfo().apply { authority = tree.authority })
        ShadowContentResolver.registerProviderInternal(tree.authority, provider)
        items[original] = Item(meta.name, File.createTempFile("original", null, app.cacheDir).apply { writeText("old") })
        settings.edit().putString("tree", tree.toString()).commit()
    }

    @After fun clean() {
        assertEquals("old", items.getValue(original).file.readText())
        items.values.forEach { it.file.delete() }
        settings.edit().clear().commit()
    }

    private fun oldSelection() {
        settings.edit().putString("tree", old.toString()).putString("label", "Previous").commit()
        resolver.takePersistableUriPermission(old, read or write)
    }

    @Test fun temporaryNamesStayReserved() {
        assertTrue(pendingShare.matches("FlitKin-${"1".repeat(32)}.part"))
        val partial = "FlitKin-11111111-2222-3333-4444-555555555555.part.txt"
        assertTrue(pendingShare.matches(partial))
        MatrixCursor(folderColumns).use { cursor ->
            for (name in listOf(partial, "FlitKin-notes.part")) {
                cursor.addRow(arrayOf<Any>("root/$name", name, "text/plain", 12, 0, 0))
            }
            assertTrue(cursor.moveToFirst())
            assertNull(cursor.entry("root", "partial"))
            assertTrue(cursor.moveToNext())
            assertEquals("FlitKin-notes.part", cursor.entry("root", "normal")?.name)
        }
    }

    @Test fun selectionRejectsRefusalAndSilentNoOpBeforeTakingPermission() {
        oldSelection()
        onRename = { _, _ -> throw SecurityException("create only") }
        assertThrows(Exception::class.java) { Destination.select(app, tree) }
        onRename = { from, _ -> from }
        assertThrows(IOException::class.java) { Destination.select(app, tree) }
        assertEquals(old, Destination.tree(app))
        assertEquals("Previous", Destination.selection(app).label)
        assertEquals(old, resolver.persistedUriPermissions.single().uri)
        assertEquals(2, deleted.size)
        assertEquals(setOf(original), items.keys)
    }

    @Test fun selectionRequiresDeletionAndPreservesPriorGrants() {
        oldSelection()
        resolver.takePersistableUriPermission(tree, read)
        ignoreDelete = true
        assertThrows(IOException::class.java) { Destination.select(app, tree) }
        assertEquals(old, Destination.tree(app))
        val existing = resolver.persistedUriPermissions.single { it.uri == tree }
        assertTrue(existing.isReadPermission)
        assertFalse(existing.isWritePermission)
        assertEquals(items.keys.minus(original), deleted.toSet())
    }

    @Test fun failedSettingsCommitRestoresThePreviousSelectionAndOnlyReleasesNewGrants() {
        oldSelection()
        resolver.takePersistableUriPermission(tree, read)
        val broken = object : SharedPreferences by settings {
            override fun edit(): SharedPreferences.Editor {
                val delegate = settings.edit()
                return object : SharedPreferences.Editor by delegate {
                    override fun putString(key: String, value: String?) = apply { delegate.putString(key, value) }
                    override fun commit(): Boolean { delegate.commit(); return false }
                }
            }
        }
        val context = object : ContextWrapper(app) {
            override fun getSharedPreferences(name: String, mode: Int) =
                if (name == "inbox") broken else super.getSharedPreferences(name, mode)
        }
        assertThrows(IllegalStateException::class.java) { Destination.select(context, tree) }
        assertEquals(old, Destination.tree(app))
        assertEquals("Previous", Destination.selection(app).label)
        val grant = resolver.persistedUriPermissions.single { it.uri == tree }
        assertTrue(grant.isReadPermission)
        assertFalse(grant.isWritePermission)
        assertEquals(setOf(original), items.keys)
    }

    @Test fun selectionProbesWithNewUriAndKeepsHistoryAccess() {
        oldSelection()
        Destination.select(app, tree)
        assertEquals(tree, Destination.tree(app))
        assertEquals("Test inbox", Destination.selection(app).label)
        assertEquals(1, renames.size)
        assertEquals(1, deleted.size)
        assertEquals(setOf(original), items.keys)
        assertEquals(setOf(old, tree), resolver.persistedUriPermissions.filter {
            it.isReadPermission && it.isWritePermission
        }.map { it.uri }.toSet())
    }

    private fun receive(publish: (() -> Unit) -> Unit = { it() }) {
        val socket = Closeable {}
        val peer = Computer("peer", "Laptop")
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val request = Manifest(null, 1, 0, listOf(meta)).header() + payload
        input = DataInputStream(request.inputStream())
        check(Computers.sessions.attach(socket, peer.pin) { true })
        try {
            Inbox.receive(app, socket, peer, input, DataOutputStream(reply), power,
                onSaved = { uri, name, _, _, _, _ -> saved += Uri.parse(uri) to name }, publish = publish)
        } finally {
            Computers.sessions.detach(socket)
            power.stop()
        }
    }

    @Test fun changedPermissionFailsBeforeBodyReadyAndDeletesOnlyOurStage() {
        Destination.select(app, tree)
        writes.clear()
        onRename = { _, _ -> throw SecurityException("permission revoked") }
        assertThrows(Exception::class.java) { receive() }
        assertArrayEquals(byteArrayOf(20, 0, 1, 1), reply.toByteArray())
        assertEquals(payload.size, input.available())
        assertTrue(writes.isEmpty() && saved.isEmpty())
        assertEquals(setOf(original), items.keys)
    }

    @Test fun queuedDownloadResumesAfterStopThenNetworkLossAndPublishesOnlyOnce() = runBlocking {
        val peer = Computer("download-peer", "Workstation")
        val item = FolderItem("file", "project.bin", RESUME_MIN, 42)
        val bytes = ByteArray(item.size.toInt()) { (it % 199).toByte() }
        val digest = MessageDigest.getInstance("SHA-256")
        val meta = FileMetadata(item.name, item.size)
        val header = Manifest(null, 1, 0, listOf(meta)).header()
        val source = DownloadSource(peer.pin, "root", "Projects")
        val key = checkNotNull(source.key(item))
        val history = TransferHistory.get(app)
        val relay = Robolectric.buildService(Relay::class.java).get()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        suspend fun download(from: Int, until: Int, stop: Boolean = false): DownloadState {
            val selection = DownloadSelection(FolderWindow(FolderPage("LAN", listOf(item))), mapOf(0 to item))
            val request = FolderDownload(peer, "directory", FolderOrder(), selection, true, false, source)
            val offered = CountDownLatch(1)
            val stalled = CountDownLatch(1)
            val closed = CountDownLatch(1)
            val socket = object : BatchSocket() {
                override fun getOutputStream() = object : OutputStream() {
                    override fun write(b: Int) = error("Expected a complete frame")
                    override fun write(b: ByteArray) {
                        assertArrayEquals(byteArrayOf(19, 0, 1, 3), b)
                        offered.countDown()
                    }
                }
                override fun close() {
                    closed.countDown()
                    super.close()
                }
            }
            val response = object : ByteArrayInputStream(byteArrayOf(20, 0, 1, 3, 1)) {
                override fun read(): Int {
                    check(offered.await(5, TimeUnit.SECONDS))
                    return super.read()
                }
            }
            val wire = ByteArrayOutputStream().apply {
                write(header)
                if (from > 0) write(digest.digest(bytes.copyOf(from)))
                write(bytes, from, until - from)
                if (until == bytes.size) write(digest.digest(bytes))
            }
            val payload = object : ByteArrayInputStream(wire.toByteArray()) {
                override fun read(b: ByteArray, off: Int, len: Int): Int {
                    if (stop && pos == count) {
                        stalled.countDown()
                        check(closed.await(5, TimeUnit.SECONDS))
                    }
                    return super.read(b, off, len)
                }
            }
            val reply = ByteArrayOutputStream()
            val server = async(Dispatchers.IO) {
                socket.use {
                    check(Computers.sessions.attach(socket, peer.pin) { true })
                    try {
                        Outbox.listen(app, socket, peer.pin, DataInputStream(response),
                            DataOutputStream(ByteArrayOutputStream()), power, mobile = false, quiet = true) { call ->
                            relay.receiveFile(socket, DataInputStream(payload), DataOutputStream(reply), peer, power, "LAN", {}, call)
                        }
                    } finally { Computers.sessions.detach(socket) }
                }
            }
            assertTrue(FolderDownloads.submit(app, request))
            if (stop) {
                assertTrue(stalled.await(5, TimeUnit.SECONDS))
                FolderDownloads.stop(request.id)
            }
            server.await()
            val state = withTimeout(5000) {
                FolderDownloads.tasks.first { rows -> rows.any { it.id == request.id && it.finished } }
                    .single { it.id == request.id }
            }
            DataInputStream(reply.toByteArray().inputStream()).use {
                assertEquals(1, it.read())
                assertEquals(1, it.read())
                assertEquals(from.toLong(), it.readLong())
            }
            assertEquals(until.toLong(), state.done)
            return state
        }
        try {
            val stopped = download(0, 262144, stop = true)
            assertTrue(stopped.status, stopped.status.contains(qty(R.plurals.stopped_saved, 0)))
            assertTrue(stopped.status.contains(tr(R.string.resume_retained, formatSize(262144))))
            val lost = download(262144, 1048576)
            assertTrue(lost.status, lost.status.contains(tr(R.string.interrupted_verify)))
            assertTrue(lost.status.contains(tr(R.string.resume_retained, formatSize(1048576))))
            assertTrue(history.downloads(setOf(key)).first()!!.isEmpty())
            assertEquals(setOf(original), items.keys)
            val done = download(1048576, bytes.size)
            assertEquals(1, done.saved)
            assertEquals(0L, FolderParts.retainedBytes(app, peer.pin, "42", meta))
            val receipt = history.downloads(setOf(key)).first()!!.single()
            assertEquals(done.latest?.uri, receipt.uri)
            assertArrayEquals(bytes, items.getValue(Uri.parse(receipt.uri)).file.readBytes())
            assertEquals(2, items.size)
        } finally {
            FolderDownloads.tasks.value.forEach { FolderDownloads.stop(it.id); FolderDownloads.dismiss(it.id) }
            Bridge.stopped()
            power.stop()
            Computers.remove(app, peer.pin)
            history.remove(history.downloads(setOf(key)).first().orEmpty())
        }
    }

    @Test fun lostReceiptReportsPublicationWithoutRollingBackTheFile() {
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val peer = Computer("peer", "Laptop")
        val pull = FolderCall(peer, file = FolderItem("item", meta.name, meta.size, 42))
        val relay = Robolectric.buildService(Relay::class.java).get()
        val request = Manifest(null, 1, 0, listOf(meta)).header() + payload
        val output = object : OutputStream() {
            override fun write(b: Int) {
                if (reply.size() == 2) throw IOException("private-fixture")
                reply.write(b)
            }
        }
        BatchSocket().use { socket ->
            check(Computers.sessions.attach(socket, peer.pin) { true })
            try {
                assertTrue(relay.receiveFile(socket, DataInputStream(request.inputStream()), DataOutputStream(output),
                    peer, power, "LAN", {}, pull))
                assertEquals(2, items.size)
                val result = businessEvents(LogEvent.RECEIVE).last()
                assertTrue(result.getBoolean("Published"))
                assertEquals("receipt_failed", result.getString("Reason"))
                assertEquals("receipt", result.getString("Stage"))
                assertEquals(1, result.getInt("Count"))
            } finally { Computers.sessions.detach(socket); power.stop() }
        }
    }

    @Test fun permissionFailureReachesTheFolderCallerEvenIfRefusalFails() {
        onRename = { _, _ -> throw SecurityException("permission revoked") }
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val peer = Computer("peer", "Laptop")
        val pull = FolderCall(peer, file = FolderItem("item", meta.name, meta.size, 42))
        val relay = Robolectric.buildService(Relay::class.java).get()
        val request = Manifest(null, 1, 0, listOf(meta)).header() + payload
        input = DataInputStream(request.inputStream())
        val failure = object : OutputStream() {
            override fun write(b: Int) {
                if (b == 0) throw IOException("disconnected")
                reply.write(b)
            }
        }
        BatchSocket().use { socket ->
            check(Computers.sessions.attach(socket, peer.pin) { true })
            try {
                val error = assertThrows(SecurityException::class.java) {
                    relay.receiveFile(socket, input, DataOutputStream(failure), peer, power, "LAN", {}, pull)
                }
                assertEquals(R.string.check_destination, receiveProblem(error))
                assertEquals("disconnected", error.suppressed.single().message)
                assertEquals(payload.size, input.available())
                assertEquals(setOf(original), items.keys)
            } finally {
                Computers.sessions.detach(socket)
                power.stop()
            }
        }
    }

    @Test fun unrelatedCreateOrRenameResultIsNeverOpenedRenamedOrDeleted() {
        onCreate = { original }
        assertThrows(IOException::class.java) { receive() }
        assertTrue(renames.isEmpty() && deleted.isEmpty())
        onCreate = { null }
        onRename = { _, _ -> original }
        assertThrows(IOException::class.java) { receive() }
        assertEquals(payload.size, input.available())
        assertTrue(writes.isEmpty() && saved.isEmpty())
        assertEquals(1, deleted.size)
        assertEquals(setOf(original), items.keys)
    }

    @Test fun finalQueryFailureRecoversByDocumentIdWithoutRepeatingPublish() {
        failPublishedQuery = true
        receive()
        val (uri, display) = saved.single()
        assertEquals("memo (1).txt", display)
        assertArrayEquals(body, items.getValue(uri).file.readBytes())
        assertEquals(2, renames.size)
        assertTrue(deleted.isEmpty())
        assertEquals(1, reply.toByteArray()[5].toInt())
    }

    @Test fun retiredUriMayBeDeniedEvenThoughParentAndNewDocumentAreAccessible() {
        denyRetiredIds = true
        receive()
        assertEquals("memo (1).txt", saved.single().second)
        assertTrue(deleted.isEmpty())
    }

    @Test fun unverifiedFinalRenameNeverDeletesOrAcknowledgesThePossiblyPublishedFile() {
        failPublishedQuery = true
        failPublishedListing = true
        val error = assertThrows(SafInboxError::class.java) { receive() }
        assertEquals(R.string.inbox_publish_unknown, receiveProblem(error))
        assertTrue(deleted.isEmpty() && saved.isEmpty())
        assertArrayEquals(body, items.values.single { it.name == "memo (1).txt" }.file.readBytes())
        assertArrayEquals(byteArrayOf(20, 0, 1, 1, 1), reply.toByteArray())
    }

    @Test fun finalNoOpIsNotPublishedAndUsesTheMovedStageForCleanup() {
        onRename = { from, name -> if (pendingShare.matches(name)) null else from }
        val failure = assertThrows(SafInboxError::class.java) { receive() }
        assertEquals(R.string.inbox_publish_unknown, receiveProblem(failure))
        assertArrayEquals(byteArrayOf(20, 0, 1, 1, 1), reply.toByteArray())
        assertEquals("memo (1).txt", renames.last())
        assertTrue(saved.isEmpty())
        assertEquals(writes.single(), deleted.single())
        assertEquals(setOf(original), items.keys)
    }

    @Test fun finalRenameMustNotPointAtAnExistingDocumentInstead() {
        onRename = { _, name -> if (pendingShare.matches(name)) null else original }
        assertThrows(SafInboxError::class.java) { receive() }
        assertTrue(saved.isEmpty())
        assertEquals(writes.single(), deleted.single())
        assertEquals(setOf(original), items.keys)
    }

    @Test fun concurrentSameNameWinnerIsNotOurPublishedDocument() {
        val winner = nextUri()
        onRename = { _, name ->
            if (pendingShare.matches(name)) null else {
                items[winner] = Item(name, File.createTempFile("winner", null, app.cacheDir).apply { writeText("keep") })
                winner
            }
        }
        assertThrows(SafInboxError::class.java) { receive() }
        assertArrayEquals(byteArrayOf(20, 0, 1, 1, 1), reply.toByteArray())
        assertTrue(saved.isEmpty())
        assertEquals(writes.single(), deleted.single())
        assertEquals("keep", items.getValue(winner).file.readText())
        assertEquals(setOf(original, winner), items.keys)
    }

    @Test fun providerCanGenerateItsOwnCollisionSuffixAndNewUri() {
        onRename = { from, name ->
            if (pendingShare.matches(name)) null else nextUri().also {
                items[it] = checkNotNull(items.remove(from)).apply { this.name = "memo (2).txt" }
            }
        }
        receive()
        val (uri, display) = saved.single()
        assertEquals("memo (2).txt", display)
        assertArrayEquals(body, items.getValue(uri).file.readBytes())
        assertTrue(deleted.isEmpty())
    }

    @Test fun cancellationBeforeCommitOnlyDeletesTheStagedDocument() {
        assertThrows(InterruptedIOException::class.java) { receive { throw InterruptedIOException() } }
        assertEquals(1, renames.size)
        assertEquals(writes.single(), deleted.single())
        assertTrue(saved.isEmpty())
        assertEquals(setOf(original), items.keys)
    }

    @Test fun ordinaryReceiveUsesActualNewUrisAndPreservesCollidingFile() {
        receive()
        val (uri, display) = saved.single()
        assertNotEquals(writes.single(), uri)
        assertEquals("memo (1).txt", display)
        assertArrayEquals(body, items.getValue(uri).file.readBytes())
        assertTrue(deleted.isEmpty())
        assertEquals(2, renames.size)
        assertArrayEquals(byteArrayOf(20, 0, 1, 1, 1, 1) + payload.takeLast(32).toByteArray() +
            byteArrayOf(0, display.length.toByte()) + display.encodeToByteArray(), reply.toByteArray())
    }

    private fun oneShot(allow: Boolean = true, failReceipt: Boolean = false, ready: () -> Unit = {}) = runBlocking(Dispatchers.IO) {
        val session = OneShotSession(app, ShotLan(BridgeState(ip4 = "192.168.2.9"), 24), ShotRequest())
        val data = ByteArrayOutputStream()
        OneShotWire(DataInputStream(byteArrayOf().inputStream()), DataOutputStream(data))
            .offer(OneShotManifest("Phone", listOf(meta)))
        input = DataInputStream((data.toByteArray() + byteArrayOf(1) + payload).inputStream())
        val output = object : FilterOutputStream(reply) {
            override fun write(b: Int) {
                if (failReceipt && reply.size() == 1) throw IOException("private-fixture")
                super.write(b)
                if (reply.size() == 1 && b == 1) ready()
            }
        }
        val answer = launch {
            session.stage.filterIsInstance<ShotStage.Prompt>().first().answer.complete(allow)
        }
        try {
            BatchSocket().use { session.receive(it, OneShotWire(input, DataOutputStream(output))) }
        } finally { answer.cancel() }
    }

    private fun pickup(confirm: Boolean) = runBlocking(Dispatchers.IO) {
        val uri = Uri.parse("content://picker.test/trip.png")
        registerPickerFiles(app, uri)
        val source = SendSource.Document(uri)
        val expected = checkNotNull(source.open(resolver)).use { it.readBytes() }
        val offer = OneShotManifest("Sender", listOf(source.review(resolver)))
        val lan = ShotLan(BridgeState(ip4 = "192.168.2.9"), 24)
        val sender = OneShotSession(app, lan, ShotRequest(listOf(source), offer, confirm))
        val receiver = OneShotSession(app, lan, ShotRequest())
        val cert = OneShotCert()
        ServerSocket(0, 1, InetAddress.getLoopbackAddress()).use { listener ->
            listener.soTimeout = 5000
            val sending = async {
                listener.accept().use { raw ->
                    raw.soTimeout = 5000
                    val tls = cert.context.socketFactory.createSocket(raw, raw.inetAddress.hostAddress, raw.port, true) as SSLSocket
                    tls.startOneShot()
                    sender.send(tls, OneShotWire(tls), offer)
                }
            }
            val client = oneShotClient(cert.pin).socketFactory.createSocket(listener.inetAddress, listener.localPort) as SSLSocket
            client.use { tls ->
                tls.soTimeout = 5000
                tls.startOneShot(SHOT_QR)
                val receiving = async { receiver.receive(tls, OneShotWire(tls)) }
                withTimeout(8000) {
                    val incoming = receiver.stage.filterIsInstance<ShotStage.Prompt>().first()
                    assertEquals(offer, incoming.offer)
                    assertFalse(sender.stage.value is ShotStage.Prompt)
                    assertTrue(writes.isEmpty())
                    incoming.answer.complete(true)
                    if (confirm) {
                        val outgoing = sender.stage.filterIsInstance<ShotStage.Prompt>().first()
                        assertNull(outgoing.offer)
                        assertEquals(setOf(original), items.keys)
                        outgoing.answer.complete(true)
                    }
                    receiving.await()
                    sending.await()
                }
            }
        }
        for (session in listOf(sender, receiver)) {
            val sent = session.stage.value as ShotStage.Progress
            assertEquals(expected.size.toLong(), sent.done)
            assertEquals(sent.total, sent.done)
        }
        val saved = items.filterKeys { it != original }.values.single()
        assertEquals("trip.png", saved.name)
        assertArrayEquals(expected, saved.file.readBytes())
    }

    @ConscryptMode(ConscryptMode.Mode.OFF)
    @Test fun pickupWithSenderConfirmationWaitsForBothDecisions() = pickup(true)
    @ConscryptMode(ConscryptMode.Mode.OFF)
    @Test fun pickupWithoutSenderConfirmationStillRequiresTheReceiver() = pickup(false)

    @Test fun oneShotReceiptLossReportsPublishedFileWithoutRepeatingThePayload() {
        assertThrows(IOException::class.java) { oneShot(failReceipt = true) }
        assertEquals(2, items.size)
        assertEquals(0, input.available())
        val result = businessEvents(LogEvent.RECEIPT).single { it.optString("Reason") == "receipt_failed" }
        assertTrue(result.getBoolean("Published"))
        assertEquals("receipt", result.getString("Stage"))
    }

    @Test fun oneShotDeclineDoesNotTouchProvider() {
        onCreate = { error("no consent") }
        assertThrows(ShotError::class.java) { oneShot(allow = false) }
        assertArrayEquals(byteArrayOf(2), reply.toByteArray())
        assertTrue(renames.isEmpty())
    }

    @Test fun oneShotRejectsBrokenProviderBeforeAllowOrPayload() {
        onRename = { from, _ -> from }
        val error = assertThrows(ShotError::class.java) { oneShot() }
        assertEquals(R.string.check_destination, error.label)
        assertArrayEquals(byteArrayOf(2), reply.toByteArray())
        assertEquals(1 + payload.size, input.available())
        assertEquals(setOf(original), items.keys)
        assertTrue(writes.isEmpty())
    }

    @Test fun oneShotRequiresWritableDocumentBeforeAllow() {
        denyWrite = true
        val error = assertThrows(ShotError::class.java) { oneShot() }
        assertEquals(R.string.check_destination, error.label)
        assertArrayEquals(byteArrayOf(2), reply.toByteArray())
        assertEquals(1 + payload.size, input.available())
        assertEquals(setOf(original), items.keys)
    }

    @Test fun oneShotRechecksPermissionAfterSenderConfirmation() {
        val error = assertThrows(ShotError::class.java) {
            oneShot { onCreate = { throw SecurityException("grant revoked") } }
        }
        assertEquals(R.string.check_destination, error.label)
        assertArrayEquals(byteArrayOf(1, 0), reply.toByteArray())
        assertEquals(payload.size, input.available())
        assertEquals(setOf(original), items.keys)
    }

    @Test fun oneShotPinsTheProbedTreeAndAcceptsRealSameUriRenames() {
        sameId = true
        oneShot {
            assertEquals(writes.single(), deleted.single())
            assertEquals(setOf(original), items.keys)
            writes.clear()
            Destination.select(app, null)
        }
        val doc = items.getValue(writes.single())
        assertEquals("memo (1).txt", doc.name)
        assertArrayEquals(body, doc.file.readBytes())
        assertArrayEquals(byteArrayOf(1, 1, 0, doc.name.length.toByte()) + doc.name.encodeToByteArray(), reply.toByteArray())
    }
}
