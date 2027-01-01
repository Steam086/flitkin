package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.*
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class ReceiveGateTest {
    private val trusted = Computer("pin", "test")
    private val friend = trusted.copy(expires = System.currentTimeMillis() + 86_400_000)
    private val sessions = Sessions()
    private val socket = Closeable {}.also { sessions.attach(it, friend.pin) { true } }
    @Volatile private var now = 0L
    private val gate = ReceiveGate(sessions) { now }
    private val files = listOf(FileMetadata("one", 3), FileMetadata("二.txt", 0))
    private val first = Manifest(UUID.randomUUID(), 2, 0, files)
    private val second = first.copy(index = 1)

    private fun parse(bytes: ByteArray): Manifest {
        val reply = ByteArrayOutputStream()
        val parsed = readManifest(DataInputStream(bytes.inputStream()), DataOutputStream(reply))
        assertArrayEquals(byteArrayOf(1), reply.toByteArray())
        return parsed
    }

    private fun approve(m: Manifest, peer: Computer = friend, notify: (ReceiveRequest) -> Unit = { fail() }) =
        gate.approve(socket, peer, parse(m.header()), notify) {}

    @Test fun personalDevicesAndNewPermissions() {
        assertTrue(trusted.permanent)
        assertEquals(first, approve(first, trusted))
        assertTrue(permitted(friend, false, 2, 0))
        assertFalse(permitted(friend, false, 9, 0))
        val expired = friend.copy(expires = 1)
        assertFalse(permitted(expired, false, 2, 0))
        assertThrows(OfferDeclined::class.java) { approve(first, expired) }
    }

    @Test fun oneDecisionCoversOnlyListedFilesInOrder() {
        val approved = approve(first) {
            assertSame(it, gate.request.value)
            assertEquals(files, it.files)
            assertEquals(3L, it.size)
            it.answer.offer(true)
        }
        assertNull(gate.request.value)
        assertThrows(OfferDeclined::class.java) { approve(second) }
        gate.saved(friend, approved)
        for (bad in listOf(second.copy(id = UUID.randomUUID()), second.copy(count = 3, files = files + files.last()),
            second.copy(files = listOf(files.first(), FileMetadata("other.txt", 0))),
            second.copy(files = listOf(files.first(), FileMetadata("二.txt", 1))))) {
            assertThrows(OfferDeclined::class.java) { approve(bad) }
        }
        assertThrows(OfferDeclined::class.java) { approve(second, friend.copy(pin = "wrong")) }
        assertEquals(second, approve(second))
        assertThrows(OfferDeclined::class.java) { approve(second) }
        gate.saved(friend, approved)
        gate.clear(friend.pin)
        assertThrows(OfferDeclined::class.java) { approve(second) }
    }

    @Test fun laterTrafficReleasesExpiredManifestsButKeepsActivePeers() {
        val pending = Continuations()
        pending.advance("expired", first, 0)
        pending.advance("active", first, 30_000)
        pending.advance("other", first, 60_000)
        val request = parse(second.header())
        assertThrows(OfferDeclined::class.java) { pending.claim("expired", request, 59_999) }
        assertEquals(second, pending.claim("active", request, 60_000))
        assertEquals(second, pending.claim("other", request, 60_000))
    }

    @Test fun declineAndTimeoutNeverStartPayload() {
        for (code in listOf(DECLINED, TIMED_OUT)) {
            val denied = assertThrows(OfferDeclined::class.java) {
                approve(first) {
                    if (code == DECLINED) it.answer.offer(false) else now = it.until
                }
            }
            assertEquals(code, denied.code)
            assertNull(gate.request.value)
            val wire = ByteArrayOutputStream()
            val source = byteArrayOf(1, 2, 3).inputStream()
            val result = assertThrows(OfferDeclined::class.java) {
                sendDocument(DataInputStream(byteArrayOf(code.toByte()).inputStream()), DataOutputStream(wire),
                    source, "one", 3, manifest = first) { fail() }
            }
            assertEquals(code, result.code)
            assertEquals(3, source.available())
            assertArrayEquals(first.header(), wire.toByteArray())
        }
    }

    private fun onWire(offer: Manifest = first, decide: (ReceiveRequest, Socket) -> Unit): Result<Manifest> {
        val loopback = InetAddress.getLoopbackAddress()
        ServerSocket(0, 1, loopback).use { server ->
            Socket(loopback, server.localPort).use { sender ->
                server.accept().use { receiver ->
                    receiver.soTimeout = 45_000
                    assertTrue(sessions.attach(receiver, friend.pin) { true })
                    val reading = CountDownLatch(1)
                    val input = DataInputStream(object : FilterInputStream(receiver.inputStream) {
                        override fun read(): Int {
                            reading.countDown()
                            return super.read()
                        }
                    })
                    var dismissed = 0
                    val task = FutureTask {
                        runCatching { gate.approve(receiver, friend, offer, {}, input) { dismissed++ } }
                    }
                    thread(isDaemon = true) { task.run() }
                    try {
                        assertTrue(reading.await(2, TimeUnit.SECONDS))
                        assertTrue(receiver.soTimeout in 1..200)
                        decide(checkNotNull(gate.request.value), sender)
                        val result = task.get(2, TimeUnit.SECONDS)
                        assertNull(gate.request.value)
                        assertEquals(1, dismissed)
                        assertEquals(45_000, receiver.soTimeout)
                        if (result.isSuccess) {
                            val payload = byteArrayOf(0, 1, 2)
                            sender.outputStream.write(payload)
                            sender.shutdownOutput()
                            assertArrayEquals(payload, input.readBytes())
                        }
                        return result
                    } finally {
                        sessions.detach(receiver)
                    }
                }
            }
        }
    }

    @Test fun disconnectReleasesPromptAndLateApprovalCannotDecideNextOffer() {
        lateinit var old: ReceiveRequest
        val cancelled = onWire { req, sender -> old = req; sender.close() }
        assertEquals(DECLINED, (cancelled.exceptionOrNull() as OfferDeclined).code)
        val single = Manifest(null, 1, 0, files.take(1))
        val refused = onWire(single) { req, _ ->
            old.answer.offer(true)
            assertSame(req, gate.request.value)
            req.answer.offer(false)
        }
        assertEquals(DECLINED, (refused.exceptionOrNull() as OfferDeclined).code)
        assertEquals(first, onWire { req, _ -> req.answer.offer(true) }.getOrThrow())
    }

    @Test fun approvalReadHonorsDeadlineAndRejectsPrematurePayload() {
        val expired = onWire { req, _ -> now = req.until; req.answer.offer(true) }
        assertEquals(TIMED_OUT, (expired.exceptionOrNull() as OfferDeclined).code)
        val premature = onWire { _, sender -> sender.outputStream.write(1) }
        assertEquals(DECLINED, (premature.exceptionOrNull() as OfferDeclined).code)
    }

    @Test fun revokeWhileWaitingAndRejectInvalidManifest() {
        assertThrows(IOException::class.java) {
            approve(first) {
                sessions.revoke(friend.pin)
                it.answer.offer(true)
            }
        }
        assertNull(gate.request.value)
        assertThrows(IOException::class.java) { parse(first.header().copyOf(26)) }
        assertThrows(IOException::class.java) { parse(first.header().apply { this[2] = 1 }) }
        assertThrows(IOException::class.java) { parse(first.header().apply { this[9] = 2 }) }
    }
}
