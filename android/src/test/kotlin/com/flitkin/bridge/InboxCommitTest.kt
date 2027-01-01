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
import java.net.Socket
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit.*
import java.util.concurrent.TimeoutException
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowContentResolver

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class InboxCommitTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val a = Computer("peer-a", "Studio")
    private val b = Computer("peer-b", "Office")
    private val address = InetAddress.getLoopbackAddress()
    private val sessions = Computers.sessions
    private val pool = Executors.newCachedThreadPool()
    private val entered = CountDownLatch(1)
    private val release = CountDownLatch(1)
    private val renamed = CountDownLatch(1)
    private val authority = "inbox.test"
    private val tree = DocumentsContract.buildTreeDocumentUri(authority, "root")

    @Before fun pair() {
        for (peer in listOf(a, b)) Computers.savePair(app, peer.pin, peer.name, false, address, null, true)
    }

    @After fun cleanUp() {
        release.countDown()
        pool.shutdown()
        assertTrue(pool.awaitTermination(10, SECONDS))
        for (peer in listOf(a, b)) if (Computers.all.value.any { it.pin == peer.pin }) Computers.remove(app, peer.pin)
    }

    private val provider = object : ContentProvider() {
        private val moved = java.util.concurrent.ConcurrentHashMap.newKeySet<Uri>()
        override fun onCreate() = true
        override fun getType(uri: Uri) = "text/plain"
        override fun insert(uri: Uri, values: ContentValues?): Uri = error("Unexpected insert")
        override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?): Int = error("Unexpected update")
        override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int = error("Unexpected delete")
        override fun call(method: String, arg: String?, extras: Bundle?): Bundle {
            val name = checkNotNull(extras?.getString(Document.COLUMN_DISPLAY_NAME))
            if (method == "android:renameDocument" && name == "slow.txt") {
                entered.countDown()
                check(release.await(15, SECONDS))
                renamed.countDown()
            }
            if (method == "android:renameDocument") moved.add(checkNotNull(extras.getParcelable("uri", Uri::class.java)))
            return Bundle().apply { putParcelable("uri", DocumentsContract.buildDocumentUriUsingTree(tree, "root/$name")) }
        }
        override fun openFile(uri: Uri, mode: String) = ParcelFileDescriptor.open(
            File(app.cacheDir, DocumentsContract.getDocumentId(uri).substringAfterLast('/')), ParcelFileDescriptor.parseMode(mode))
        override fun query(uri: Uri, projection: Array<out String>?, selection: String?, args: Array<out String>?, order: String?) =
            MatrixCursor(checkNotNull(projection)).apply {
                if (uri.lastPathSegment != "children" && uri !in moved)
                    addRow(arrayOf(DocumentsContract.getDocumentId(uri).substringAfterLast('/')))
            }
    }

    @Test fun blockedRenameOrdersRemovalWithoutHoldingUpAnotherDevice() {
        provider.attachInfo(app, ProviderInfo().also { it.authority = authority })
        ShadowContentResolver.registerProviderInternal(authority, provider)
        app.getSharedPreferences("inbox", Context.MODE_PRIVATE).edit().putString("tree", tree.toString()).commit()
        val relay = Robolectric.buildService(Relay::class.java).get()
        val power = PowerPolicy(app, RunMode.RESIDENT)
        fun receive(peer: Computer, name: String) = pool.submit<Boolean> {
            val body = "sample".encodeToByteArray()
            val header = Manifest(null, 1, 0, listOf(FileMetadata(name, body.size.toLong()))).header()
            val wire = header + body + MessageDigest.getInstance("SHA-256").digest(body)
            val socket = BatchSocket(0)
            socket.use {
                check(sessions.attach(socket, peer.pin) { Computers.allowed(peer.pin, 2, 0) })
                try {
                    relay.receiveFile(socket, DataInputStream(wire.inputStream()), DataOutputStream(ByteArrayOutputStream()),
                        peer, power, "LAN", {})
                } finally { sessions.detach(socket) }
            }
        }
        try {
            val slow = receive(a, "slow.txt")
            assertTrue(entered.await(5, SECONDS))
            val removing = CountDownLatch(1)
            val removed = pool.submit {
                removing.countDown()
                Computers.remove(app, a.pin)
                assertEquals("removal returned before publication", 0L, renamed.count)
            }
            assertTrue(removing.await(5, SECONDS))
            assertThrows(TimeoutException::class.java) { removed.get(200, MILLISECONDS) }
            assertTrue(Computers.allowed(a.pin, 2, 0))
            assertTrue(receive(b, "fast.txt").get(5, SECONDS))
            pool.submit { Computers.remove(app, b.pin) }.get(5, SECONDS)
            assertFalse(removed.isDone)
            release.countDown()
            assertTrue(slow.get(5, SECONDS))
            removed.get(5, SECONDS)
            assertFalse(Computers.allowed(a.pin, 2, 0))
        } finally {
            release.countDown()
            power.stop()
            Destination.select(app, null)
        }
    }

    @Test fun reattachingTheSameSocketCannotReviveAQueuedPublication() {
        Socket().use { socket ->
            assertTrue(sessions.attach(socket, a.pin) { true })
            val pending = sessions.withPeerCommit(a.pin) {
                val queued = pool.submit {
                    entered.countDown()
                    assertThrows(IOException::class.java) { sessions.publish(socket, a.pin) { fail() } }
                }
                assertTrue(entered.await(5, SECONDS))
                assertThrows(TimeoutException::class.java) { queued.get(200, MILLISECONDS) }
                sessions.detach(socket)
                assertTrue(sessions.attach(socket, a.pin) { true })
                queued
            }
            pending.get(5, SECONDS)
            sessions.publish(socket, a.pin) {}
        }
    }

    @Test fun queuedOldSocketCannotPublishAfterRePairOrDowngrade() {
        Socket().use { old ->
            assertTrue(sessions.attach(old, a.pin) { true })
            val pending = sessions.withPeerCommit(a.pin) {
                val queued = pool.submit {
                    entered.countDown()
                    assertThrows(IOException::class.java) { sessions.publish(old, a.pin) { fail() } }
                }
                assertTrue(entered.await(5, SECONDS))
                assertThrows(TimeoutException::class.java) { queued.get(200, MILLISECONDS) }
                Computers.savePair(app, a.pin, a.name, true, address, null, true)
                queued
            }
            pending.get(5, SECONDS)
        }
        Socket().use { fresh ->
            assertTrue(sessions.attach(fresh, a.pin) { true })
            sessions.publish(fresh, a.pin) {}
            assertThrows(IOException::class.java) { sessions.publish(fresh, b.pin) { fail() } }
            Computers.configure(app, a.pin, a.name, null, false)
            assertThrows(IOException::class.java) { sessions.publish(fresh, a.pin) { fail() } }
        }
    }

    @Test fun foregroundSwitchDoesNotWaitForSessionLockOrResurrectOldReads() {
        Bridge.started(RunMode.RESIDENT)
        FolderShares.service(true)
        FolderShares.foreground(true)
        val closing = CountDownLatch(1)
        val old = object : Socket() {
            override fun close() {
                closing.countDown()
                check(release.await(10, SECONDS))
                super.close()
            }
        }
        val racing = Socket()
        val running = Socket()
        try {
            val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
            val grant = """[{"id":"root","tree":"$tree","name":"Shared","tail":false,"until":0}]"""
            for (peer in listOf(a, b)) prefs.edit().putString("folders.${peer.pin}", grant).commit()
            FolderShares.setMode(app, b.pin, FolderMode.RUNNING)
            for (socket in listOf(old, racing)) assertTrue(sessions.attach(socket, a.pin) { true })
            assertTrue(sessions.attach(running, b.pin) { true })
            val attempt = SendAttempt(old)
            FolderShares.begin(app, old, a.pin, false, "root", attempt)
            FolderShares.begin(app, running, b.pin, false, "root", SendAttempt(running))
            val slow = object : ContextWrapper(app) {
                override fun getSharedPreferences(name: String, mode: Int): SharedPreferences {
                    entered.countDown()
                    check(release.await(10, SECONDS))
                    return super.getSharedPreferences(name, mode)
                }
            }
            val inFlight = pool.submit {
                assertThrows(FolderError::class.java) {
                    FolderShares.begin(slow, racing, a.pin, false, "root", SendAttempt(racing))
                }
            }
            assertTrue(entered.await(5, SECONDS))
            pool.submit { FolderShares.foreground(false) }.get(1, SECONDS)
            assertThrows(InterruptedIOException::class.java) { attempt.checkRunning() }
            assertTrue(closing.await(1, SECONDS))
            pool.submit { FolderShares.foreground(true) }.get(1, SECONDS)
            release.countDown()
            inFlight.get(5, SECONDS)
            assertThrows(InterruptedIOException::class.java) { FolderShares.checkRead(app, old, false) }
            FolderShares.begin(app, racing, a.pin, false, "root", SendAttempt(racing))
            FolderShares.checkRead(app, racing, false)
            FolderShares.foreground(false)
            assertTrue(FolderShares.roots(app, racing, a.pin, false).isEmpty())
            FolderShares.checkRead(app, running, false)
        } finally {
            release.countDown()
            for (socket in listOf(old, racing, running)) {
                FolderShares.finish(socket)
                sessions.detach(socket)
                socket.close()
            }
            FolderShares.foreground(false)
            FolderShares.service(false)
            Bridge.stopped()
        }
    }
}
