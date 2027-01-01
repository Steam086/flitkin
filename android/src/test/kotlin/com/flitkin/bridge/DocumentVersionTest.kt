package com.flitkin.bridge

import android.content.Context
import android.net.Uri
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.security.MessageDigest
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowStatFs

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DocumentVersionTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    @get:Rule val isolated: org.junit.rules.TestRule = IsolatedTrayStore(app)
    private val resolver = app.contentResolver
    private val uri = Uri.parse("content://picker.test/quote.txt")
    private val source = SendSource.Document(uri, persistable = true)
    private val a = Computer("ac".repeat(32), "Studio Mac")
    private val b = Computer("bd".repeat(32), "Office PC")
    private val peers = listOf(a, b)
    private val power = PowerPolicy(app, RunMode.RESIDENT)
    private val sender = TailSender { _, _ -> error("unexpected remote send") }
    private lateinit var meta: FileMetadata
    private lateinit var original: ByteArray
    private lateinit var edited: ByteArray
    @Volatile private lateinit var current: ByteArray

    @Before fun prepare() {
        registerPickerFiles(app, uri)
        meta = checkNotNull(source.metadata(resolver))
        original = "price=100".padEnd(meta.size.toInt()).encodeToByteArray()
        edited = "price=200".padEnd(meta.size.toInt()).encodeToByteArray()
        current = original
        shadowOf(resolver).registerInputStreamSupplier(uri) { current.inputStream() }
        for (peer in peers) Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
    }

    @After fun stop() {
        Outbox.cancel()
        Outbox.dismiss()
        Outbox.detach(sender)
        power.stop()
        Bridge.stopped()
        for (peer in peers) Computers.remove(app, peer.pin)
        val history = TransferHistory.get(app)
        val rows = runBlocking { history.files().first().orEmpty() }.filter { it.devicePin == a.pin || it.devicePin == b.pin }
        if (rows.isNotEmpty()) history.remove(rows)
    }

    private fun receiver(peer: Computer, bytes: ByteArray?, onReceipt: () -> Unit = {}): CompletableFuture<ByteArray> {
        val listening = CountDownLatch(1)
        val offered = CountDownLatch(1)
        val socket = object : BatchSocket() {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) { offered.countDown() }
            }
        }
        val reply = ByteArrayOutputStream().apply {
            standby(ACCEPT, TAIL_UPLOAD)
            write(if (bytes == null) DECLINED else 1)
            if (bytes != null) sendReceipt(DataOutputStream(this), MessageDigest.getInstance("SHA-256").digest(bytes), meta.name)
        }
        val input = object : ByteArrayInputStream(reply.toByteArray()) {
            override fun read(): Int {
                listening.countDown()
                if (!offered.await(5, TimeUnit.SECONDS)) return -1
                if (pos == 5) onReceipt()
                return super.read()
            }
        }
        val worker = CompletableFuture.supplyAsync {
            check(Computers.sessions.attach(socket, peer.pin) { true })
            val wire = ByteArrayOutputStream()
            try {
                Outbox.listen(app, socket, peer.pin, DataInputStream(input), DataOutputStream(wire), power, false, true)
                wire.toByteArray()
            } finally {
                Computers.sessions.detach(socket)
                socket.close()
            }
        }
        assertTrue(listening.await(5, TimeUnit.SECONDS))
        return worker
    }

    @Test fun closingPartialResultsDoesNotLoseTheOriginalVersionOrReplaySuccesses() = runBlocking {
        val first = receiver(a, original)
        val batch = SendBatch(a, listOf(source), reviewed = listOf(source.review(resolver)))
        assertTrue(Outbox.start(batch, peers))
        first.get(10, TimeUnit.SECONDS)
        val partial = checkNotNull(Outbox.state.value)
        assertTrue(partial.canRetry)
        assertEquals(tr(R.string.partial_delivery, 1, 2), partial.result)
        Outbox.hideFinished()
        assertTrue(Outbox.state.value!!.hiddenOnHome)
        Outbox.dismiss()
        assertNull(Outbox.state.value)
        val history = TransferHistory.get(app)
        val pending = withTimeout(3000) {
            history.incomplete().first { rows -> rows.orEmpty().any { it.queueId == batch.id } }!!.single { it.queueId == batch.id }
        }
        assertEquals(b.pin, pending.pin)
        assertEquals(meta.name, pending.name)
        assertTrue(app.readableRetry(pending))
        assertFalse(Outbox.retry(batch.id, a.pin))
        val second = receiver(b, original)
        assertTrue(Outbox.retry(batch.id, b.pin))
        second.get(10, TimeUnit.SECONDS)
        assertFalse(checkNotNull(Outbox.state.value).failed)
        assertEquals(listOf(b.pin, a.pin), TransferHistory.get(app).files().first()!!
            .filter { it.devicePin in listOf(a.pin, b.pin) }.map { it.devicePin })
        assertFalse(Outbox.retry(batch.id, b.pin))
        withTimeout(3000) { history.incomplete().first { rows -> rows!!.none { it.queueId == batch.id } } }
        assertFalse(app.readableRetry(pending))
        Unit
    }

    @Test fun removingOneRecipientLeavesTheOtherDraftRetryableAfterNewSends() = runBlocking {
        val batch = SendBatch(a, listOf(source), reviewed = listOf(source.review(resolver)))
        assertTrue(Outbox.start(batch, peers))
        Outbox.dismiss()
        fun drafts() = Outbox.pendingFiles.value.filter { it.row.queueId == batch.id }
        val first = drafts().single { it.row.pin == a.pin }
        val second = drafts().single { it.row.pin == b.pin }
        Outbox.removePending(first.row)
        assertEquals(listOf(second), drafts())
        assertFalse(Outbox.retry(batch.id, a.pin))
        val later = List(9) {
            val other = SendBatch(a, listOf(source), reviewed = listOf(meta))
            assertTrue(Outbox.start(other))
            Outbox.pendingFiles.value.single { it.row.queueId == other.id }
        }
        assertTrue(app.readableRetry(second.row))
        val worker = receiver(b, original)
        assertTrue(Outbox.retry(batch.id, b.pin))
        worker.get(10, TimeUnit.SECONDS)
        assertFalse(checkNotNull(Outbox.state.value).failed)
        assertTrue(drafts().isEmpty())
        assertTrue(Outbox.pendingFiles.value.containsAll(later))
        later.forEach { Outbox.removePending(it.row) }
        val history = TransferHistory.get(app)
        withTimeout(3000) { history.incomplete().first { rows -> rows!!.none { it.queueId == batch.id } } }
        Unit
    }

    @Test fun newSendDoesNotRebindTheOldDocumentOrReuseLostAccess() = runBlocking {
        val batch = SendBatch(a, listOf(source), reviewed = listOf(source.review(resolver)))
        assertTrue(Outbox.start(batch))
        val history = TransferHistory.get(app)
        val pending = withTimeout(3000) {
            history.incomplete().first { rows -> rows.orEmpty().any { it.queueId == batch.id } }!!.single { it.queueId == batch.id }
        }
        assertTrue(Outbox.start(SendBatch(b, listOf(SendSource.Text("private text")))))
        assertTrue(app.readableRetry(pending))
        shadowOf(resolver).registerInputStreamSupplier(uri) { throw SecurityException("revoked") }
        assertFalse(app.readableRetry(pending))
        shadowOf(resolver).registerInputStreamSupplier(uri) { edited.inputStream() }
        val worker = receiver(a, edited)
        assertTrue(Outbox.retry(batch.id, a.pin))
        val bytes = worker.get(10, TimeUnit.SECONDS)
        assertTrue(bytes.size < edited.size)
        assertEquals(tr(R.string.source_changed), Outbox.state.value?.result)
        assertFalse(app.readableRetry(pending))
        val failures = withTimeout(3000) {
            history.incomplete().first { rows -> rows.orEmpty().any { it.queueId == batch.id && it.attempt != batch.id } }
        }.orEmpty()
        assertTrue(failures.none { it.toString().contains("private text") })
        val changed = failures.single { it.queueId == batch.id }
        assertFalse(app.readableRetry(changed))
        assertTrue(Outbox.pendingFiles.value.none { it.row.queueId == batch.id })
        Outbox.forgetFailure(changed)
        withTimeout(3000) { history.incomplete().first { rows -> rows!!.none { it.queueId == batch.id } } }
        Unit
    }

    @Test fun equalLengthEditCannotReachTheNextRecipientEvenWithAValidReceipt() = runBlocking {
        val first = receiver(a, original) { current = edited }
        val second = receiver(b, edited)
        assertTrue(Outbox.start(SendBatch(a, listOf(source), reviewed = listOf(meta)), peers))
        val sent = first.get(10, TimeUnit.SECONDS)
        val other = second.get(10, TimeUnit.SECONDS)
        val result = checkNotNull(Outbox.state.value)
        assertEquals(listOf(1, 0), result.deliveries.map { it.confirmed })
        assertTrue(result.failed && !result.canRetry && !result.holdsAccess)
        assertEquals(tr(R.string.source_changed), result.deliveries.last().message)
        assertTrue(result.result!!.contains(tr(R.string.source_changed)))
        val header = 13 + meta.name.length + 16
        assertArrayEquals(original, sent.copyOfRange(header, header + original.size))
        assertTrue("changed data leaked to the second recipient", other.size <= header)
        val pins = TransferHistory.get(app).files().first()!!.map { it.devicePin }
        assertEquals(listOf(a.pin), pins.filter { it == a.pin || it == b.pin })
    }

    @Test fun editAfterReviewStopsBeforeFirstDeliveryAndCancelsRemainingDevices() {
        val preview = source.review(resolver)
        current = edited
        val first = receiver(a, edited)
        assertTrue(Outbox.start(SendBatch(a, listOf(source), reviewed = listOf(preview)), peers))
        first.get(10, TimeUnit.SECONDS)
        val result = checkNotNull(Outbox.state.value)
        assertEquals(listOf(0, 0), result.deliveries.map { it.confirmed })
        assertEquals(tr(R.string.source_changed), result.deliveries.first().message)
        assertEquals(tr(R.string.cancelled), result.deliveries.last().message)
        assertFalse(Outbox.retry(result.batchId, a.pin))
        val reselected = SendSource.Document(uri)
        assertArrayEquals(edited, reselected.openVerified(resolver, reselected.review(resolver)).use { it.readBytes() })
    }

    @Test fun revokedReadAccessDoesNotFallThroughToAnotherRecipient() {
        source.review(resolver)
        shadowOf(resolver).registerInputStreamSupplier(uri) { throw SecurityException("revoked") }
        val first = receiver(a, original)
        assertTrue(Outbox.start(SendBatch(a, listOf(source), reviewed = listOf(meta)), peers))
        first.get(10, TimeUnit.SECONDS)
        val result = checkNotNull(Outbox.state.value)
        assertEquals(tr(R.string.cancelled), result.deliveries.last().message)
        assertTrue(result.failed && !result.canRetry)
    }

    @Test fun providerFailureDuringReadStopsTheQueueAndClosesTheStream() {
        val preview = source.review(resolver)
        var closed = false
        shadowOf(resolver).registerInputStreamSupplier(uri) {
            object : InputStream() {
                override fun read(): Int = throw IllegalStateException("provider stopped")
                override fun close() { closed = true }
            }
        }
        val first = receiver(a, original)
        assertTrue(Outbox.start(SendBatch(a, listOf(source), reviewed = listOf(preview)), peers))
        first.get(10, TimeUnit.SECONDS)
        val result = checkNotNull(Outbox.state.value)
        assertTrue(closed)
        assertEquals(tr(R.string.source_changed), result.deliveries.first().message)
        assertEquals(tr(R.string.cancelled), result.deliveries.last().message)
        assertFalse(result.holdsAccess)
    }

    @Test fun unchangedVersionReachesBothRecipients() {
        val preview = source.review(resolver)
        val first = receiver(a, original)
        val second = receiver(b, original)
        assertTrue(Outbox.start(SendBatch(a, listOf(source), reviewed = listOf(preview)), peers))
        for (worker in listOf(first, second)) {
            val input = DataInputStream(worker.get(10, TimeUnit.SECONDS).inputStream())
            val offer = readManifest(input, DataOutputStream(ByteArrayOutputStream()), firstKind = input.offerKind())
            assertEquals(listOf(meta), offer.files)
            input.token()
            assertArrayEquals(original, input.readNBytes(original.size))
            assertArrayEquals(MessageDigest.getInstance("SHA-256").digest(original), input.readNBytes(32))
            assertEquals(-1, input.read())
        }
        val result = checkNotNull(Outbox.state.value)
        assertEquals(listOf(1, 1), result.deliveries.map { it.confirmed })
        assertFalse(result.failed)
    }

    @Test fun sharedUploadRejectsSameSizeEditsBeforeWritingTheFirstBlock() {
        val upload = FolderUpload(app, source, source.review(resolver))
        current = edited
        val sent = ByteArrayOutputStream()
        val input = DataInputStream((byteArrayOf(1) + ByteArray(8)).inputStream())
        BatchSocket().use { socket ->
            check(Computers.sessions.attach(socket, a.pin) { true })
            try {
                assertThrows(SourceChanged::class.java) {
                    upload.send(socket, input, DataOutputStream(sent), a, "LAN", null) {}
                }
                assertEquals(13 + meta.name.encodeToByteArray().size + 16, sent.size())
            } finally { Computers.sessions.detach(socket) }
        }
    }

    @Test fun oneShotRechecksTheOfferBeforeSendingBytes() {
        val offer = OneShotManifest("Tablet", listOf(source.review(resolver)))
        val session = OneShotSession(app, ShotLan(BridgeState(ip4 = "192.168.2.9"), 24), ShotRequest(listOf(source), offer))
        current = edited
        val sent = ByteArrayOutputStream()
        val wire = OneShotWire(DataInputStream(byteArrayOf(1).inputStream()), DataOutputStream(sent))
        assertThrows(SourceChanged::class.java) {
            runBlocking { BatchSocket().use { session.send(it, wire, offer) } }
        }
        val input = DataInputStream(sent.toByteArray().inputStream())
        assertEquals(offer, OneShotWire(input, DataOutputStream(ByteArrayOutputStream())).manifest())
        assertEquals(1, input.read())
        assertEquals(-1, input.read())
    }

    @Test fun retryOfATailKeepsOriginalVersionsBySourceNotIndexOrName() {
        val other = SendSource.Document(uri)
        val first = SendBatch(a, listOf(other, source), reviewed = listOf(other.review(resolver), source.review(resolver)))
        val queue = SendQueue(first, peers)
        assertTrue(first.advance(false, false))
        val next = checkNotNull(queue.finish(first, msg(R.string.delivery_unconfirmed), true, false))
        assertTrue(next.advance(false, false))
        assertNull(queue.finish(next, msg(R.string.received_named, meta.name), false, false))
        current = edited
        val retry = queue.retry(a)
        assertEquals(1, retry.total)
        assertSame(source, retry.file)
        assertThrows(SourceChanged::class.java) { retry.file.openVerified(resolver, meta).use { it.read() } }
        assertNull(queue.finish(retry, msg(R.string.source_changed), failed = true, stopAll = true))
        assertEquals(listOf(1, 2), queue.deliveries.map { it.confirmed })
        assertEquals(tr(R.string.confirmed_count, 1, 2, tr(R.string.source_changed)), queue.deliveries.first().message)
    }

    @Test fun traySendKeepsTheReviewedCopyAndNeverDeletesTheOriginal() = runBlocking {
        val tray = TrayStore.get(app)
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        tray.add(listOf(SendSource.Document(uri)), { error("unexpected large copy") }) { _, _ -> }
        val item = tray.items().first()!!.single()
        val copy = checkNotNull(tray.localCopy(item.id)).second
        val selection = tray.sources(listOf(item))
        assertEquals(meta, selection.single().review(resolver))
        copy.writeBytes(edited)
        val first = receiver(a, edited)
        assertTrue(tray.send(peers, selection))
        first.get(10, TimeUnit.SECONDS)
        val result = checkNotNull(Outbox.state.value)
        assertEquals(listOf(0, 0), result.deliveries.map { it.confirmed })
        assertFalse(result.canRetry)
        assertEquals(item, tray.items().first()!!.single())
        assertTrue(copy.exists())
        tray.remove(setOf(item.id))
        assertFalse(copy.exists())
        assertArrayEquals(original, source.open(resolver)!!.use { it.readBytes() })
    }

    @Test fun retryDoesNotRebindOrRetireAnEditedTrayReference() = runBlocking {
        val tray = TrayStore.get(app)
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 100, 0, 0)
        tray.add(listOf(source), { error("a reference needs no storage") }) { _, _ -> }
        val item = tray.items().first()!!.single()
        assertEquals(uri.toString(), item.uri)
        val accepted = receiver(a, original)
        val declined = receiver(b, null)
        val selection = tray.sources(listOf(item))
        assertEquals(meta, selection.single().review(resolver))
        assertTrue(tray.send(peers, selection))
        accepted.get(10, TimeUnit.SECONDS)
        declined.get(10, TimeUnit.SECONDS)
        val partial = checkNotNull(Outbox.state.value)
        assertTrue(partial.canRetry)
        current = edited
        val retry = receiver(b, edited)
        assertTrue(Outbox.retry(partial.batchId, b.pin))
        retry.get(10, TimeUnit.SECONDS)
        val result = checkNotNull(Outbox.state.value)
        assertEquals(listOf(1, 0), result.deliveries.map { it.confirmed })
        assertFalse(result.canRetry)
        assertEquals(item, tray.items().first()!!.single())
        assertArrayEquals(edited, source.open(resolver)!!.use { it.readBytes() })
        tray.remove(setOf(item.id))
    }
}
