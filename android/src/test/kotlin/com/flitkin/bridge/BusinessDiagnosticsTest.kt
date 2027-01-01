package com.flitkin.bridge

import android.app.Application
import android.content.Intent
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.PowerManager
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flowOf
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetwork

internal fun businessEvents(vararg events: LogEvent): List<JSONObject> {
    val out = ByteArrayOutputStream()
    Diagnostics.exportTo(out)
    val text = out.toString("UTF-8")
    assertFalse(text.contains("private-fixture"))
    return text.lineSequence().filter(String::isNotEmpty).map(::JSONObject)
        .filter { row -> events.isEmpty() || events.any { row.getString("Event") == it.key } }.toList()
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class BusinessDiagnosticsTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("private-fixture-pin", "private-fixture-name")

    @Test fun cancelledPairDoesNotReportSuccess() {
        val pairing = Pairing(ManualJoin.parse("192.168.1.9", "3000", "123456"))
        pairing.cancel()
        pairing.connect(app) { _, _, _ -> fail() }
        val events = businessEvents(LogEvent.PAIR)
        assertEquals(listOf("begin", "cancelled"), events.map { it.getString("Status") })
        assertEquals(1, events.map { it.getInt("Task") }.distinct().size)
    }

    @Test fun approvalDisconnectAndUnexpectedDataAreNotUserRefusals() {
        val relay = Robolectric.buildService(Relay::class.java).get()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val sender = peer.copy(expires = System.currentTimeMillis() + 60_000)
        val manifest = Manifest(null, 1, 0, listOf(FileMetadata("private-fixture.txt", 3))).header()
        try {
            val broken = object : ByteArrayInputStream(manifest) {
                override fun read(): Int = if (available() == 0) throw IOException("private-fixture") else super.read()
            }
            for (input in listOf(manifest.inputStream(), (manifest + 1.toByte()).inputStream(), broken)) {
                val socket = BatchSocket(0)
                val reply = ByteArrayOutputStream()
                check(Computers.sessions.attach(socket, sender.pin) { true })
                try {
                    assertFalse(relay.receiveFile(socket, DataInputStream(input),
                        DataOutputStream(reply), sender, power, "LAN", {}))
                    assertArrayEquals(byteArrayOf(20, 0, 1, 1, DECLINED.toByte()), reply.toByteArray())
                } finally { Computers.sessions.detach(socket); socket.close() }
            }
            val failed = businessEvents(LogEvent.RECEIVE).filter { it.getString("Status") == "failed" }
            assertEquals(listOf("approval_disconnected", "approval_protocol", "approval_disconnected"),
                failed.map { it.getString("Reason") })
            assertTrue(failed.all { it.getString("Stage") == "approval" })
            assertEquals("EOFException", failed.first().getJSONArray("Cause").getString(0))
            assertEquals("IOException", failed.last().getJSONArray("Cause").getString(0))
        } finally { power.stop() }
    }

    @Test fun mdnsCallbacksKeepCodesButNotServiceNames() {
        val nsd = app.getSystemService(NsdManager::class.java)
        val service = NsdServiceInfo().apply { serviceName = "private-fixture" }
        Discovery.Announcement(nsd).apply {
            onRegistrationFailed(service, 3)
            onUnregistrationFailed(service, 4)
        }
        LanBrowser(nsd, ShadowNetwork.newInstance(19), app.mainExecutor) {}.apply {
            onStartDiscoveryFailed("private-fixture", 0)
            onStopDiscoveryFailed("private-fixture", 5)
        }
        val rows = businessEvents(LogEvent.DISCOVERY).filter { it.optString("Reason") == "mdns_failed" }
        assertEquals(listOf(3, 4, 0, 5), rows.map { it.getInt("SystemCode") })
        assertEquals(listOf("mdns_register", "mdns_unregister", "mdns_browse", "mdns_browse"), rows.map { it.getString("Stage") })
    }

    @Test fun clipboardDialFailureIsVisibleButCancellationIsNot() = runBlocking {
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        val scope = CoroutineScope(Job() + Dispatchers.Unconfined)
        try {
            ClipSync(app).use { clips ->
                clips.start()
                val peers = listOf(peer.copy(clipSync = 5), peer.copy(pin = "other", clipSync = 5))
                clips.outbound(scope, flowOf(peers)) {
                    if (it.pin == peer.pin) throw IOException("private-fixture")
                    throw CancellationException()
                }
                val rows = businessEvents(LogEvent.CLIP_CHANNEL).filter { it.optString("Stage") == "dial" }
                assertEquals("channel_failed", rows.single().getString("Reason"))
                assertEquals("IOException", rows.single().getJSONArray("Cause").getString(0))
            }
        } finally { scope.cancel() }
    }

    @Test fun clipboardWriterFailureDoesNotLeakFramesOrIdentifiers() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, peer.pin, peer.name, null, true, clipSync = 5)
        val closed = CountDownLatch(1)
        val socket = object : BatchSocket() {
            override fun getInputStream() = object : InputStream() {
                override fun read(): Int = error("expected buffered read")
                override fun read(data: ByteArray, offset: Int, count: Int): Int {
                    check(closed.await(5, TimeUnit.SECONDS))
                    return -1
                }
            }
            override fun getOutputStream() = object : OutputStream() {
                private var remaining = 2
                override fun write(b: Int) {
                    if (--remaining < 0) throw IOException("private-fixture")
                }
            }
            override fun close() { super.close(); closed.countDown() }
        }
        check(Computers.sessions.attach(socket, peer.pin) { true })
        try {
            ClipSync(app).use {
                it.start()
                it.serve(socket, peer.pin, inbound = true)
            }
            val row = businessEvents(LogEvent.CLIP_CHANNEL).single { it.optString("Stage") == "write" }
            assertEquals("channel_failed", row.getString("Reason"))
            assertFalse(row.has("Count") || row.has("Bytes"))
        } finally {
            Computers.sessions.detach(socket)
            socket.close()
            Computers.remove(app, peer.pin)
        }
    }

    @Test fun noListenerMeansNotReadyAndStopHasAReason() {
        val service = Robolectric.buildService(Relay::class.java).create()
        app.startup.edit().putBoolean("enabled", true).commit()
        try {
            service.get().onStartCommand(Intent(), 0, 1)
            assertEquals(Phase.WAITING, Bridge.state.value.phase)
            Bridge.stop(app)
        } finally { service.destroy() }
        assertTrue(businessEvents(LogEvent.SERVICE_READY).isEmpty())
        assertEquals("user_stop", businessEvents(LogEvent.SERVICE_STOP).last().getString("Reason"))
    }

    @Test fun offlineSkipAndWatchdogHaveDifferentTerminalOutcomes() {
        val release = CountDownLatch(1)
        val sender = TailSender { _, _ -> release.await(5, TimeUnit.SECONDS) }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            val files = listOf(SendSource.Text("private-fixture-text"))
            assertTrue(Outbox.start(SendBatch(peer, files)))
            val remote = peer.copy(route = TailRoute("100.64.0.8", RouteMode.TAIL))
            val skipped = SendBatch(remote, files)
            assertTrue(Outbox.start(skipped))
            Outbox.skip(skipped.id, remote.pin)
            assertTrue(Outbox.start(SendBatch(remote, files)))
            Outbox.checkStalled(0)
            Outbox.checkStalled(TRANSFER_STALL_MILLIS)
            val rows = businessEvents(LogEvent.SEND, LogEvent.SEND_TIMEOUT)
            val terminal = rows.filter { it.getString("Event") == LogEvent.SEND.key && it.getString("Status") != "begin" }
            assertEquals(listOf("peer_offline", "skipped", "send_timeout"), terminal.map { it.getString("Reason") })
            assertEquals(listOf("failed", "cancelled", "failed"), terminal.map { it.getString("Status") })
            assertEquals(TRANSFER_STALL_MILLIS, terminal.last().getLong("TimeoutMS"))
            assertEquals(terminal.last().getInt("Task"), rows.single { it.getString("Event") == LogEvent.SEND_TIMEOUT.key }.getInt("Task"))
        } finally {
            release.countDown()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
        }
    }

    @Test fun bothUploadPathsKeepRecoveryOnTheOriginalTask() = runBlocking {
        val route = TailRoute("100.64.0.7", RouteMode.TAIL)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, peer.pin, peer.name, route, true)
        val target = Computers.all.value.single { it.pin == peer.pin }
        val source = SendSource.Text("private-fixture-data")
        val receipt = ByteArrayOutputStream().also {
            sendReceipt(DataOutputStream(it), MessageDigest.getInstance("SHA-256").digest(source.open().readBytes()), "private-fixture.txt")
        }.toByteArray()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val sender = object : TailSender {
            var sends = 0
            var browses = 0
            fun reply(data: ByteArray, exchange: (BatchSocket) -> Unit) {
                val socket = object : BatchSocket() {
                    override fun getInputStream() = data.inputStream()
                    override fun getOutputStream() = ByteArrayOutputStream()
                }
                check(Computers.sessions.attach(socket, peer.pin) { true })
                try { exchange(socket) } finally { Computers.sessions.detach(socket); socket.close() }
            }
            override fun send(peer: Computer, plain: Socket) {
                reply(if (++sends == 1) byteArrayOf(1) else receipt) {
                    Outbox.remoteConnected(app, this, plain, it, peer.pin, power)
                }
            }
            override fun browse(call: FolderCall, plain: Socket) {
                reply(byteArrayOf(PUT_FILE.toByte()) + if (++browses == 1) byteArrayOf(1) + ByteArray(8) else receipt) {
                    call.exchange(it, "Tailscale", DataInputStream(it.inputStream), DataOutputStream(it.outputStream)) { false }
                }
            }
        }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            assertTrue(Outbox.start(SendBatch(target, listOf(source))))
            val state = withTimeout(5000) { Outbox.state.first { it?.outcome != null } }
            assertFalse(checkNotNull(state).failed)
            val call = FolderCall(target, "folder", upload = FolderUpload(app, source, source.metadata))
            withTimeout(5000) { FolderCall.transfer(listOf(call)) { _, _ -> } }
            assertEquals(2, sender.sends)
            assertEquals(2, sender.browses)
            for (event in listOf(LogEvent.SEND, LogEvent.UPLOAD)) {
                val rows = businessEvents(event, LogEvent.RECEIPT)
                val start = rows.single { it.getString("Event") == event.key && it.getString("Status") == "begin" }
                val task = rows.filter { it.optInt("Task") == start.getInt("Task") }
                assertEquals(listOf("receipt_missing", "receipt_recovered"), task.filter {
                    it.getString("Event") == LogEvent.RECEIPT.key
                }.map { it.getString("Reason") })
                assertEquals("ok", task.last().getString("Status"))
                assertEquals(32L, task.last().getLong("SizeBucket"))
                assertTrue(task.all { it.getInt("PeerRef") == start.getInt("PeerRef") })
            }
        } finally {
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
            Computers.remove(app, peer.pin)
            power.stop()
        }
    }

    @Test fun expiredOneShotHasCorrelatedTerminalEvenWithoutNetworkIO() = runBlocking {
        Bridge.started(RunMode.RESIDENT)
        try {
            val lan = ShotLan(BridgeState(ip4 = "192.168.2.9"), 24)
            val qr = OneShotQR(emptyList(), "private-fixture", ByteArray(32), shotNow() - 1)
            val session = OneShotSession(app, lan, ShotRequest(qr = qr))
            session.run()
            assertEquals(R.string.shot_expired, (session.stage.value as ShotStage.Message).label)
            val rows = businessEvents(LogEvent.ONESHOT_RECEIVE)
            val failure = rows.single { it.optString("Reason") == "expired" }
            assertEquals("expired", failure.getString("Status"))
            assertTrue(rows.any { it.optInt("Task") == failure.getInt("Task") && it.getString("Status") == "begin" })
        } finally { Bridge.stopped() }
    }

    @Test fun failedHandshakesAreBoundedAndDoNotPreventAValidClaim() = runBlocking {
        val ip = InetAddress.getLoopbackAddress()
        ServerSocket(0, 8, ip).use { server ->
            val job = async(Dispatchers.IO) {
                serveOneShot(listOf(server), shotNow() + 30, authenticate = { raw, _ ->
                    when (raw.getInputStream().read()) {
                        1 -> raw
                        2 -> null
                        else -> throw IOException("private-fixture")
                    }
                }) { }
            }
            repeat(9) { index ->
                Socket(ip, server.localPort).use {
                    it.soTimeout = 3000
                    it.getOutputStream().write(if (index == 8) 1 else index % 2 * 2)
                    assertEquals(-1, it.getInputStream().read())
                }
            }
            job.await()
            val rows = businessEvents(LogEvent.ONESHOT_SEND).filter { it.optString("Reason") == "auth_failed" }
            assertTrue(rows.size in 1..3)
            assertTrue(rows.all { it.getString("Stage") == "authenticate" })
        }
    }
}
