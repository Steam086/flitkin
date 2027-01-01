package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class FolderCallTest {
    private val peer = Computer("desktop", "电脑")

    @Test fun cancellingVisibleBatchReleasesReverseChannelBeforeNextPage() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val loopback = InetAddress.getLoopbackAddress()
        Computers.savePair(app, peer.pin, peer.name, false, loopback, null, true)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        Bridge.started(RunMode.RESIDENT)
        suspend fun channel(test: suspend (DataInputStream, DataOutputStream) -> Unit) = coroutineScope {
            ServerSocket(0, 1, loopback).use { server ->
                Socket(loopback, server.localPort).use { phone ->
                    server.accept().use { desktop ->
                        desktop.soTimeout = 3000
                        val relay = launch(Dispatchers.IO) {
                            check(Computers.sessions.attach(phone, peer.pin) { true })
                            try {
                                Outbox.listen(app, phone, peer.pin, DataInputStream(phone.inputStream),
                                    DataOutputStream(phone.outputStream), power, mobile = false, quiet = true)
                            } finally { Computers.sessions.detach(phone) }
                        }
                        val input = DataInputStream(desktop.inputStream)
                        withTimeout(3000) { Outbox.ready.first { peer.pin in it } }
                        test(input, DataOutputStream(desktop.outputStream))
                        withTimeout(3000) { relay.join() }
                        assertFalse(peer.pin in Outbox.ready.value)
                    }
                }
            }
        }
        try {
            val files = listOf("A", "B").map { FolderItem("FKT1$it", "$it.jpg", 2000, 1) }
            val received = CompletableDeferred<FolderItem>()
            val batch = ThumbnailBatch(files, false) { file, _ -> received.complete(file) }
            channel { input, output ->
                val task = launch(Dispatchers.IO) { FolderCall(peer, "dir", thumbnails = batch).run() }
                assertEquals(StandbyFrame(OFFER, TAIL_BROWSE), input.standbyFrame())
                output.standby(ACCEPT, TAIL_BROWSE)
                assertEquals(THUMBNAILS, input.read())
                assertEquals("dir", ByteArray(input.readUnsignedByte()).also(input::readFully).decodeToString())
                assertEquals(0, input.readInt())
                assertEquals(files.map { it.id }, readThumbnailIds(input))
                output.write(byteArrayOf(THUMBNAILS.toByte(), 2, 0, 0, 0, 0))
                assertEquals(files.first(), withTimeout(3000) { received.await() })
                withTimeout(3000) { task.cancelAndJoin() }
                assertEquals(-1, input.read())
            }
            channel { input, output ->
                val interrupted = async(Dispatchers.IO) {
                    runCatching { FolderCall(peer, "dir", thumbnails = batch).run() }.exceptionOrNull()
                }
                assertEquals(StandbyFrame(OFFER, TAIL_BROWSE), input.standbyFrame())
                output.standby(ACCEPT, TAIL_BROWSE)
                assertEquals(THUMBNAILS, input.read())
                input.skipBytes(input.readUnsignedByte() + 4)
                assertEquals(files.map { it.id }, readThumbnailIds(input))
                output.close()
                assertTrue(withTimeout(3000) { interrupted.await() } is EOFException)
            }
            channel { input, output ->
                val page = async(Dispatchers.IO) { FolderCall(peer).run() }
                assertEquals(StandbyFrame(OFFER, TAIL_BROWSE), input.standbyFrame())
                output.standby(ACCEPT, TAIL_BROWSE)
                assertArrayEquals(ByteArray(6), ByteArray(6).also(input::readFully))
                output.write(byteArrayOf(2, 0, 0))
                assertEquals(FolderPage(HistoryValue.LAN.stored), withTimeout(3000) { page.await() })
            }
        } finally {
            power.stop()
            Bridge.stopped()
            Computers.remove(app, peer.pin)
        }
    }

    @Test fun stoppedPowerPolicyCompletesTheCurrentUpload() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val source = SendSource.Text("test")
        val call = FolderCall(peer, "dir", upload = FolderUpload(app, source, FileMetadata("file.txt", 4)))
        BatchSocket().use { socket ->
            check(Computers.sessions.attach(socket, peer.pin) { true })
            try {
                val input = object : ByteArrayInputStream(byteArrayOf(PUT_FILE.toByte())) {
                    override fun read(): Int {
                        power.stop()
                        return super.read()
                    }
                }
                call.exchange(socket, "LAN", DataInputStream(input), DataOutputStream(ByteArrayOutputStream()), power) {
                    error("unexpected download")
                }
                assertThrows(IllegalStateException::class.java) { call.requireActive() }
            } finally {
                Computers.sessions.detach(socket)
                power.stop()
            }
        }
    }

    @Test fun boundedPageAndMetadata() {
        fun page(name: String, size: Long): ByteArray {
            val stream = ByteArrayOutputStream()
            DataOutputStream(stream).apply {
                writeByte(1)
                writeByte(0)
                writeByte(1)
                writeByte(65)
                writeByte(name.encodeToByteArray().size)
                write(name.encodeToByteArray())
                writeLong(size)
                writeLong(0)
            }
            return stream.toByteArray()
        }
        fun parse(bytes: ByteArray) = readFolderPage(DataInputStream(bytes.inputStream()), HistoryValue.LAN.stored)
        fun root(code: Int) = readFolderPage(DataInputStream((page("Root", -1) + code.toByte()).inputStream()),
            HistoryValue.LAN.stored, roots = true, resume = true).items
        assertTrue(root(99).isEmpty())
        assertEquals(FolderAccess.DROP, root(3).single().access)
        assertTrue(root(1).single().resume)
        val file = parse(page("结果.txt", 0)).items.single()
        val call = FolderCall(peer, file = file)
        call.validate(Manifest(null, 1, 0, listOf(FileMetadata("结果.txt", 0))))
        assertThrows(IllegalStateException::class.java) {
            call.validate(Manifest(null, 1, 0, listOf(FileMetadata("不同.txt", 0))))
        }
        assertThrows(IOException::class.java) { parse(page("../escape", 1)) }
        assertThrows(IllegalArgumentException::class.java) { parse(page("file", -2)) }
        assertThrows(IllegalArgumentException::class.java) { parse(byteArrayOf(-1, 1)) }
    }

    @Test fun browseReservesReverseChannelAndIgnoresCrossingHeartbeat() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        Bridge.started(RunMode.RESIDENT)
        val offered = CountDownLatch(1)
        val socket = object : Socket() {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) = error("Expected a complete frame")
                override fun write(b: ByteArray) {
                    assertArrayEquals(byteArrayOf(19, 0, 1, 3), b)
                    offered.countDown()
                }
            }
        }
        val input = object : ByteArrayInputStream(byteArrayOf(17, 0, 0, 20, 0, 1, 3, 2, 0, 0)) {
            override fun read(): Int {
                check(offered.await(5, TimeUnit.SECONDS))
                return super.read()
            }
        }
        val bytes = ByteArrayOutputStream()
        val worker = thread {
            Computers.sessions.attach(socket, peer.pin) { true }
            try {
                Outbox.listen(app, socket, peer.pin, DataInputStream(input), DataOutputStream(bytes), power,
                    mobile = false, quiet = false)
            } finally {
                Computers.sessions.detach(socket)
                socket.close()
            }
        }
        try {
            assertEquals(FolderPage(HistoryValue.LAN.stored), FolderCall(peer).run())
            worker.join(5000)
            assertFalse(worker.isAlive)
            assertFalse(peer.pin in Outbox.ready.value)
            assertArrayEquals(ByteArray(6), bytes.toByteArray())
        } finally {
            power.stop()
            Bridge.stopped()
            Computers.remove(app, peer.pin)
        }
    }
}
