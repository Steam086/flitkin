package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import javax.net.ssl.*
import kotlin.concurrent.thread
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

internal open class BatchSocket(caps: Long = CAP_BATCH) : SSLSocket() {
    init {
        val selected = caps or requiredCaps(TAIL_STANDBY)
        acceptOpen(ControlFrame(OPEN, TAIL_STANDBY, selected), selected, ByteArrayOutputStream())
    }
    override fun getApplicationProtocol() = PHONE_DATA
    override fun getEnabledCipherSuites() = emptyArray<String>()
    override fun getSupportedCipherSuites() = emptyArray<String>()
    override fun getEnabledProtocols() = emptyArray<String>()
    override fun getSupportedProtocols() = emptyArray<String>()
    override fun setEnabledCipherSuites(s: Array<out String>?) = Unit
    override fun setEnabledProtocols(s: Array<out String>?) = Unit
    override fun getSession(): SSLSession = error("Not negotiating here")
    override fun addHandshakeCompletedListener(l: HandshakeCompletedListener?) = Unit
    override fun removeHandshakeCompletedListener(l: HandshakeCompletedListener?) = Unit
    override fun startHandshake() = Unit
    override fun setUseClientMode(mode: Boolean) = Unit
    override fun getUseClientMode() = false
    override fun setNeedClientAuth(need: Boolean) = Unit
    override fun getNeedClientAuth() = true
    override fun setWantClientAuth(want: Boolean) = Unit
    override fun getWantClientAuth() = true
    override fun setEnableSessionCreation(flag: Boolean) = Unit
    override fun getEnableSessionCreation() = false
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class BatchTransportTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()

    @Test fun sameSocketAdvancesOnlyOnAValidReceipt() = runBlocking {
        val pin = "7a".repeat(32)
        val peer = Computer(pin, "Laptop")
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val sender = TailSender { _, _ -> error("unexpected remote connection") }
        val files = listOf("alpha", "beta", "gamma").map { SendSource.Text(it) }
        val started = CountDownLatch(1)
        val offered = CountDownLatch(1)
        val socket = object : BatchSocket() {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) { offered.countDown() }
            }
        }
        val replies = ByteArrayOutputStream().apply {
            standby(ACCEPT, TAIL_UPLOAD)
            for ((i, file) in files.take(2).withIndex()) {
                write(1)
                sendReceipt(DataOutputStream(this), MessageDigest.getInstance("SHA-256").digest(file.open().readBytes()), "$i.txt")
            }
            write(DECLINED)
        }
        val input = object : ByteArrayInputStream(replies.toByteArray()) {
            override fun read(): Int {
                started.countDown()
                if (!offered.await(5, TimeUnit.SECONDS)) return -1
                return super.read()
            }
        }
        val wire = ByteArrayOutputStream()
        Computers.savePair(app, pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            Computers.sessions.attach(socket, pin) { true }
            val worker = thread {
                Outbox.listen(app, socket, pin, DataInputStream(input), DataOutputStream(wire), power, false, true)
            }
            assertTrue(started.await(5, TimeUnit.SECONDS))
            assertTrue(Outbox.start(SendBatch(peer, files)))
            worker.join(5000)
            assertFalse(worker.isAlive)
            val result = checkNotNull(Outbox.state.value)
            assertTrue(result.failed)
            assertEquals(3, result.number)
            assertTrue(result.result.orEmpty().contains("2/3"))
            val data = DataInputStream(wire.toByteArray().inputStream())
            val tokens = mutableSetOf<UUID>()
            files.forEachIndexed { i, file ->
                val m = readManifest(data, DataOutputStream(ByteArrayOutputStream()), firstKind = data.offerKind())
                assertEquals(i, m.index)
                assertTrue(tokens.add(data.token()))
                if (i != 2) {
                    val bytes = file.open().readBytes()
                    assertArrayEquals(bytes, data.readNBytes(bytes.size))
                    assertArrayEquals(MessageDigest.getInstance("SHA-256").digest(bytes), data.readNBytes(32))
                }
            }
            assertEquals(-1, data.read())
            val history = TransferHistory.get(app)
            val rows = history.files().first().orEmpty().filter { it.devicePin == pin }
            assertEquals(listOf("1.txt", "0.txt"), rows.map { it.name })
            history.remove(rows)
        } finally {
            offered.countDown()
            Computers.sessions.detach(socket)
            socket.close()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Computers.remove(app, pin)
            power.stop()
            Bridge.stopped()
        }
    }

    @Test fun directPendingSavesOnlyInterruptedDataAndChecksEachBlock() {
        val pin = UUID.randomUUID().toString()
        val data = ByteArray(RESUME_MIN.toInt() + 111) { (it % 241).toByte() }
        val meta = FileMetadata("video", data.size.toLong())
        val full = MessageDigest.getInstance("SHA-256").digest(data)
        val socket = BatchSocket()
        fun receive(offset: Int, wire: ByteArray, expected: ByteArray?) {
            val reply = ByteArrayOutputStream()
            val dest = ByteArrayOutputStream()
            val pending = FolderParts.Pending(dest) { dest.toByteArray().inputStream() }
            try {
                FolderParts.receive(app, socket, DataInputStream(wire.inputStream()), DataOutputStream(reply),
                    pin, false, "Downloads", meta, {}, pending, true) { part, digest ->
                    part.copyVerified(dest, digest) {}
                }
                assertNotNull(expected)
                assertArrayEquals(expected, dest.toByteArray())
            } finally {
                val ack = DataInputStream(reply.toByteArray().inputStream())
                assertEquals(1, ack.read())
                assertEquals(offset.toLong(), ack.readLong())
                if (offset > 0) assertEquals(if (expected == null) 0 else 1, ack.read())
            }
        }
        fun proof(n: Int) = readPrefix(data.inputStream(), ByteArray(8697), MessageDigest.getInstance("SHA-256"), n.toLong(), true) {}
        val cut = CHECKPOINT + 54321
        assertThrows(EOFException::class.java) { receive(0, data.copyOf(cut), null) }
        assertThrows(IOException::class.java) { receive(cut, proof(cut).apply { this[33]++ }, null) }
        receive(CHECKPOINT, proof(CHECKPOINT) + data.copyOfRange(CHECKPOINT, data.size) + full, data)
        assertThrows(EOFException::class.java) { receive(0, data, null) }
        receive(data.size, proof(data.size) + full, data)
        receive(0, data + full, data)
        socket.close()
    }

    @Test fun readAheadKeepsOrderAndPropagatesReadFailures() {
        val data = ByteArray(RESUME_MIN.toInt() + 13) { (it % 199).toByte() }
        val out = ByteArrayOutputStream()
        readBlocks(data.inputStream(), data.size.toLong(), null) { b, n -> out.write(b, 0, n) }
        assertArrayEquals(data, out.toByteArray())
        assertThrows(EOFException::class.java) {
            readBlocks(data.inputStream(), data.size + 1L, null) { _, _ -> }
        }
        assertThrows(IOException::class.java) {
            readBlocks(data.inputStream(), data.size.toLong(), null) { _, _ -> throw IOException("cancel") }
        }
    }
}
