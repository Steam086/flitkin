package com.flitkin.bridge

import android.content.Context
import android.os.Looper
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLProtocolException
import kotlin.concurrent.thread
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class ClipboardRouteTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val pin = "b3".repeat(32)
    private val text = "route test"
    private val route = TailRoute("100.64.0.8")
    private val started = CountDownLatch(1)
    private val release = CountDownLatch(1)
    private lateinit var worker: Thread
    private var attempts = 0
    private var failure: Exception = SSLProtocolException("test")
    private var remoteInput: InputStream? = null
    private val sender = TailSender { _, plain -> sendRemote(plain) }

    private fun sendRemote(plain: java.net.Socket) {
        attempts++
        worker = Thread.currentThread()
        started.countDown()
        release.await(5, TimeUnit.SECONDS)
        val input = remoteInput ?: throw failure
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val socket = object : BatchSocket() {
            override fun getInputStream() = input
            override fun getOutputStream() = ByteArrayOutputStream()
        }
        Computers.sessions.attach(socket, pin) { true }
        try {
            ControlFrame(OPEN, TAIL_UPLOAD, CAP_BATCH or CAP_TYPED_OFFER, CAP_BATCH or CAP_TYPED_OFFER).reply(input)
            Outbox.remoteConnected(app, sender, plain, socket, pin, power)
        } finally {
            Computers.sessions.detach(socket)
            socket.close()
            power.stop()
        }
    }

    @Before fun setup() {
        Computers.savePair(app, pin, "Laptop", false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
    }

    @After fun reset() {
        Outbox.cancel()
        release.countDown()
        if (::worker.isInitialized) worker.join(5000)
        Outbox.dismiss()
        Outbox.detach(sender)
        Bridge.stopped()
        Computers.remove(app, pin)
    }

    private fun start(mode: RouteMode = RouteMode.AUTO) {
        Computers.configure(app, pin, "Laptop", route.copy(mode = mode), true)
        val peer = Computers.all.value.single { it.pin == pin }
        assertTrue(Outbox.start(SendBatch(peer, listOf(SendSource.Text(text)), clipboard = true)))
        assertTrue(started.await(5, TimeUnit.SECONDS))
    }

    private fun failRemote() {
        release.countDown()
        worker.join(5000)
        assertFalse(worker.isAlive)
    }

    @Test fun unknownTlsFailureDoesNotBlamePairingOrPolicy() {
        start(RouteMode.TAIL)
        failRemote()
        val result = checkNotNull(Outbox.state.value?.result)
        assertFalse(result.contains("配对"))
        assertFalse(result.contains("仅局域网"))
    }

    @Test fun connectionFailureSuggestsCheckingAvailability() {
        failure = java.net.ConnectException()
        start(RouteMode.TAIL)
        failRemote()
        assertEquals("暂时无法连接，请检查设备是否在线", Outbox.state.value?.result)
    }

    @Test fun timeoutAndIdentityFailureAreDifferent() {
        failure = java.net.SocketTimeoutException()
        start(RouteMode.TAIL)
        failRemote()
        assertEquals("连接超时，请检查设备是否在线并重试", Outbox.state.value?.result)
    }

    @Test fun onlyACertificateFailureSuggestsVerifyingTheIdentity() {
        failure = javax.net.ssl.SSLHandshakeException("test").apply {
            initCause(java.security.cert.CertificateException())
        }
        start(RouteMode.TAIL)
        failRemote()
        assertEquals(tr(R.string.identity_not_verified), Outbox.state.value?.result)
    }

    @Test fun lanReadyDuringFailedHandshakeDeliversOnce() {
        start()
        deliver { failRemote() }
        val rows = businessEvents(LogEvent.CLIPBOARD, LogEvent.SEND_CHANNEL)
        assertEquals(3, rows.size)
        assertEquals(1, rows.map { it.getInt("Task") }.distinct().size)
        assertEquals("channel_failed", rows[1].getString("Reason"))
        assertEquals("ok", rows.last().getString("Status"))
        assertTrue(rows.none { it.has("Bytes") || it.has("Count") || it.toString().contains(text) })
    }

    @Test fun tlsAlertWhileReadingFirstReplyStillAllowsLan() {
        remoteInput = object : InputStream() {
            override fun read(): Int = throw SSLProtocolException("test")
        }
        start()
        deliver { failRemote() }
    }

    @Test fun deniedClipboardIsFinal() {
        remoteInput = (ControlFrame(READY, caps = CAP_BATCH or CAP_TYPED_OFFER).encode() + 2.toByte()).inputStream()
        start()
        failRemote()
        assertEquals(tr(R.string.clipboard_denied), Outbox.state.value?.result)
    }

    @Test fun lostReceiptNeverReplaysOverLan() {
        remoteInput = (ControlFrame(READY, caps = CAP_BATCH or CAP_TYPED_OFFER).encode() + 1.toByte()).inputStream()
        start()
        failRemote()
        assertSame(ClipboardUnconfirmed, Outbox.state.value?.outcome)
    }

    @Test fun tailOnlyFailsImmediatelyWithoutWaitingForLan() {
        start(RouteMode.TAIL)
        failRemote()
        assertEquals(tr(R.string.tail_secure_failed), Outbox.state.value?.result)
    }

    @Test fun cancellationDuringLanWaitIsFinal() {
        start()
        failRemote()
        assertNotNull(Outbox.state.value?.activeBatchId)
        Outbox.cancel()
        shadowOf(Looper.getMainLooper()).idleFor(3, TimeUnit.SECONDS)
        assertEquals(tr(R.string.send_stopped), Outbox.state.value?.result)
    }

    @Test fun lanArrivingJustAfterLocalVpnFailureStillDelivers() {
        failure = TailConnectionFailure(R.string.check_vpn)
        start()
        failRemote()
        assertNotNull(Outbox.state.value?.activeBatchId)
        deliver {}
    }

    @Test fun vpnFailureShowsConnectionProgressThenExplainsBothRoutes() {
        failure = TailConnectionFailure(R.string.check_vpn)
        start()
        failRemote()
        val waiting = checkNotNull(Outbox.state.value)
        assertEquals(tr(R.string.connecting), waiting.progressText(formatSpeed = ::formatSpeed))
        shadowOf(Looper.getMainLooper()).idleFor(2, TimeUnit.SECONDS)
        assertEquals(tr(R.string.lan_not_ready, tr(R.string.check_vpn)), Outbox.state.value?.result)
    }

    @Test fun brokenLanFallbackDoesNotLoopBackToTailscale() {
        start()
        deliver(lanReady = false) { failRemote() }
    }

    @Test fun tlsFailureExplainsHowToCheckBothRoutes() {
        start()
        failRemote()
        shadowOf(Looper.getMainLooper()).idleFor(3, TimeUnit.SECONDS)
        val state = checkNotNull(Outbox.state.value)
        assertTrue(state.failed)
        assertEquals(tr(R.string.lan_not_ready, tr(R.string.tail_secure_failed)), state.result)
    }

    @Test fun localFailuresHaveDistinctExportableCodes() {
        val reasons = listOf(R.string.no_network, R.string.check_vpn, R.string.tail_mobile_blocked, R.string.no_tail_address)
        val codes = reasons.map { LogFault.from(TailConnectionFailure(it)).causes.single() }
        assertEquals(reasons.size, codes.toSet().size)
        assertTrue(codes.all(LogFault::validCause))
        assertTrue(LogFault.validCause("TailUnavailable"))
    }

    private fun deliver(lanReady: Boolean = true, whenReady: () -> Unit) {
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val ready = CountDownLatch(1)
        val offered = CountDownLatch(1)
        val socket = object : BatchSocket() {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) { offered.countDown() }
            }
        }
        val bytes = text.encodeToByteArray()
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
        val input = object : ByteArrayInputStream(byteArrayOf(20, 0, 1, 1, 1, 1) + digest) {
            override fun read(): Int {
                ready.countDown()
                if (!offered.await(5, TimeUnit.SECONDS)) return -1
                return if (lanReady) super.read() else -1
            }
        }
        val wire = ByteArrayOutputStream()
        Computers.sessions.attach(socket, pin) { true }
        val lan = thread {
            Outbox.listen(app, socket, pin, DataInputStream(input), DataOutputStream(wire), power, false, true)
        }
        try {
            assertTrue(ready.await(5, TimeUnit.SECONDS))
            whenReady()
            assertTrue(offered.await(2, TimeUnit.SECONDS))
            lan.join(5000)
            assertFalse(lan.isAlive)
            shadowOf(Looper.getMainLooper()).idleFor(3, TimeUnit.SECONDS)
            val state = checkNotNull(Outbox.state.value)
            assertEquals(HistoryValue.LAN.stored, state.route)
            assertEquals(1, attempts)
            if (!lanReady) {
                assertEquals(tr(R.string.check_peer_connection), state.result)
                assertArrayEquals(ByteArray(0), wire.toByteArray())
                return
            }
            assertEquals(tr(R.string.clipboard_updated), state.result)
            val data = DataInputStream(wire.toByteArray().inputStream())
            assertEquals(OFFER_TEXT, data.offerKind())
            assertEquals(bytes.size, data.readInt())
            assertArrayEquals(bytes + digest, data.readBytes())
        } finally {
            offered.countDown()
            lan.join(5000)
            Computers.sessions.detach(socket)
            socket.close()
            power.stop()
        }
    }
}
