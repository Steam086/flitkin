package com.flitkin.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowStatFs

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class TrayDeliveryTest {
    @get:org.junit.Rule val isolation: org.junit.rules.TestRule = IsolatedTrayStore(ApplicationProvider.getApplicationContext())

    private fun receiver(app: Context, power: PowerPolicy, peer: Computer, accept: Boolean,
                         waiting: CountDownLatch? = null, release: CountDownLatch? = null,
                         declineSecond: Boolean = false): Thread {
        val listening = CountDownLatch(1)
        val offered = CountDownLatch(1)
        val socket = object : BatchSocket(if (declineSecond) CAP_BATCH else 0) {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) { offered.countDown() }
            }
        }
        val reply = ByteArrayOutputStream().apply {
            standby(ACCEPT, TAIL_UPLOAD)
            write(if (accept) 1 else DECLINED)
            if (accept) sendReceipt(DataOutputStream(this),
                MessageDigest.getInstance("SHA-256").digest("hello".encodeToByteArray()), "hello.txt")
            if (declineSecond) write(DECLINED)
        }
        val input = object : ByteArrayInputStream(reply.toByteArray()) {
            override fun read(): Int {
                listening.countDown()
                if (!offered.await(5, TimeUnit.SECONDS)) return -1
                if (pos == 4 && waiting != null) {
                    waiting.countDown()
                    checkNotNull(release).await(5, TimeUnit.SECONDS)
                    return -1
                }
                return super.read()
            }
        }
        val worker = thread {
            Computers.sessions.attach(socket, peer.pin) { true }
            try {
                Outbox.listen(app, socket, peer.pin, DataInputStream(input), DataOutputStream(ByteArrayOutputStream()),
                    power, mobile = false, quiet = true)
            } finally {
                Computers.sessions.detach(socket)
                socket.close()
            }
        }
        assertTrue(listening.await(5, TimeUnit.SECONDS))
        return worker
    }

    @Test fun sendingOneOfThreeOnlyRetiresThatItemAfterConfirmation() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val sender = TailSender { _, _ -> error("unexpected remote connection") }
        val tray = TrayStore.get(app)
        val peer = Computer("laptop", "Work laptop")
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            tray.add(listOf("keep", "hello", "also keep").map { SendSource.Text(it) }, {}, { _, _ -> })
            val original = tray.items().first()!!
            val chosen = tray.sources(listOf(original[1]))
            val waiting = CountDownLatch(1)
            val release = CountDownLatch(1)
            val interrupted = receiver(app, power, peer, true, waiting, release)
            try {
                assertTrue(tray.send(listOf(peer), chosen))
                assertTrue(waiting.await(5, TimeUnit.SECONDS))
                assertFalse(tray.send(listOf(peer), chosen))
                assertEquals(SendStage.APPROVAL, Outbox.state.value?.stage)
                assertEquals(original[1].id, Outbox.state.value?.trayId)
                assertEquals(original, tray.items().first())
                Outbox.cancel()
            } finally {
                release.countDown()
                interrupted.join(5000)
            }
            assertEquals(original, tray.items().first())
            val rejected = receiver(app, power, peer, false)
            assertTrue(tray.send(listOf(peer), chosen))
            rejected.join(5000)
            assertTrue(Outbox.state.value!!.failed)
            assertEquals(original, tray.items().first())
            val attempt = Outbox.state.value!!.batchId
            val accepted = receiver(app, power, peer, true)
            assertTrue(tray.send(listOf(peer), chosen))
            accepted.join(5000)
            assertFalse(Outbox.state.value!!.failed)
            assertEquals(listOf(original[0], original[2]), tray.items().first())
            assertFalse(tray.send(listOf(peer), chosen))
            assertFalse(Outbox.retry(attempt, peer.pin))
            assertEquals(1, TransferHistory.get(app).files().first()!!.count { it.devicePin == peer.pin })
        } finally {
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
            power.stop()
            Computers.remove(app, peer.pin)
            tray.remove(tray.items().first().orEmpty().mapTo(mutableSetOf()) { it.id })
            val history = TransferHistory.get(app)
            history.remove(history.files().first().orEmpty().filter { it.devicePin == peer.pin })
        }
    }

    @Test fun theActiveTrayItemAdvancesWithTheFileOnAReusedConnection() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val sender = TailSender { _, _ -> error("unexpected remote connection") }
        val tray = TrayStore.get(app)
        val peer = Computer("desk", "Desk")
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            tray.add(listOf(SendSource.Text("hello"), SendSource.Text("later")), {}, { _, _ -> })
            val items = checkNotNull(tray.items().first())
            val worker = receiver(app, power, peer, true, declineSecond = true)
            assertTrue(tray.send(listOf(peer), tray.sources(items)))
            worker.join(5000)
            assertFalse(worker.isAlive)
            val state = checkNotNull(Outbox.state.value)
            assertEquals(2, state.number)
            assertEquals(listOf(items.last()), tray.items().first())
            assertEquals(items.last().id, state.trayId)
        } finally {
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
            power.stop()
            Computers.remove(app, peer.pin)
            val history = TransferHistory.get(app)
            history.remove(history.files().first().orEmpty().filter { it.devicePin == peer.pin })
        }
    }

    @Test fun declineDoesNotBlockSecondReceiverOrDeleteTrayUntilRetrySucceeds() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val sender = TailSender { _, _ -> error("unexpected remote connection") }
        val tray = TrayStore.get(app)
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        val history = TransferHistory.get(app)
        val existing = history.files().first()!!.mapTo(mutableSetOf()) { it.id }
        val a = Computer("a", "A")
        val b = Computer("b", "B")
        for (peer in listOf(a, b)) {
            Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
        try {
            tray.add(listOf(SendSource.Text("hello")), {}, { _, _ -> })
            val items = tray.items().first()!!
            val ids = items.map { it.id }.toSet()
            val rejected = receiver(app, power, a, false)
            val accepted = receiver(app, power, b, true)
            assertTrue(tray.send(listOf(a, b), tray.sources(items)))
            rejected.join(5000)
            accepted.join(5000)
            val result = checkNotNull(Outbox.state.value)
            assertTrue(result.canRetry)
            assertTrue(result.holdsAccess)
            assertEquals(listOf(0, 1), result.deliveries.map { it.confirmed })
            assertEquals(ids, tray.items().first()!!.map { it.id }.toSet())
            assertFalse(Outbox.retry(result.batchId, b.pin))
            val retry = receiver(app, power, a, true)
            assertTrue(Outbox.retry(result.batchId, a.pin))
            retry.join(5000)
            val final = checkNotNull(Outbox.state.value)
            assertEquals(result.queueId, final.queueId)
            assertNotEquals(result.batchId, final.batchId)
            assertFalse(final.holdsAccess)
            assertEquals(listOf(1, 1), final.deliveries.map { it.confirmed })
            assertTrue(tray.items().first()!!.isEmpty())
            val delivered = history.files().first()!!.filterNot { it.id in existing }
            assertEquals(listOf(a.pin, b.pin), delivered.map { it.devicePin })
            history.remove(delivered)
        } finally {
            power.stop()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
            Computers.remove(app, a.pin)
            Computers.remove(app, b.pin)
        }
    }
}
