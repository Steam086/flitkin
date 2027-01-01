package com.flitkin.bridge

import android.app.Application
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.Inet6Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowNetwork

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ClientTransferTest {
    @get:Rule val rule = createEmptyComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desktop", "Desktop")
    private val file = FolderItem("FKT1file", "photo.jpg", 10, 1)

    @Before fun start() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
    }

    @After fun stop() {
        Bridge.stopped()
        Computers.remove(app, peer.pin)
    }

    @Test @Config(sdk = [33])
    fun tileAsksUntilTheLastUploadOrBatchDownloadWaitingForAChannelHasStopped() = runBlocking {
        val upload = launch(start = CoroutineStart.UNDISPATCHED) {
            val source = FolderUpload(app, SendSource.Text("test"), FileMetadata("file.txt", 4))
            FolderCall.transfer(listOf(FolderCall(peer, "dir", upload = source))) { _, _ -> fail() }
        }
        assertTrue(transferInProgress())
        val download = launch(start = CoroutineStart.UNDISPATCHED) {
            val files = listOf(file, file.copy(id = "other", name = "second.jpg"))
            FolderCall.transfer(files.map { FolderCall(peer, file = it) }) { _, _ -> fail() }
        }
        upload.cancelAndJoin()
        assertTrue(transferInProgress())
        val tile = Robolectric.buildService(BridgeTile::class.java).get()
        tile.onClick()
        assertEquals(StopActivity::class.java.name, shadowOf(app).nextStartedActivity.component?.className)
        assertTrue(Bridge.state.value.enabled)
        download.cancelAndJoin()
        assertFalse(transferInProgress())
        tile.onClick()
        assertFalse(Bridge.state.value.enabled)
        assertNull(shadowOf(app).nextStartedActivity)
    }

    @Test fun oneShotProtectsTheRequestUntilFailureAndDoesNotCountTheIdleSheet() = runBlocking {
        val wifi = WifiLink(ShadowNetwork.newInstance(101), InetAddress.getByName("192.168.1.2"), emptyList())
        val changed = wifi.copy(ipv6 = listOf(InetAddress.getByName("2001:db8::2") as Inet6Address))
        val lan = ShotLan(BridgeState(Phase.LISTENING, ip4 = "192.168.1.2", wifiNetwork = wifi.network), 24)
        val checking = CountDownLatch(1)
        val release = CountDownLatch(1)
        val endpoints = object : AbstractList<InetSocketAddress>() {
            override val size = 1
            override fun get(index: Int): InetSocketAddress {
                checking.countDown()
                check(release.await(10, TimeUnit.SECONDS))
                return InetSocketAddress(InetAddress.getLoopbackAddress(), 0)
            }
        }
        val session = OneShotSession(app, lan, ShotRequest(endpoints = endpoints))
        assertFalse(transferInProgress())
        val task = launch(Dispatchers.IO) { session.run() }
        try {
            assertTrue(checking.await(5, TimeUnit.SECONDS))
            assertTrue(preserveWifiForTransfer(wifi, changed))
            assertFalse(preserveWifiForTransfer(wifi, null))
            assertFalse(preserveWifiForTransfer(wifi, changed.copy(network = ShadowNetwork.newInstance(102))))
            assertFalse(preserveWifiForTransfer(wifi, changed.copy(local = InetAddress.getByName("192.168.1.3"))))
        } finally { release.countDown() }
        task.join()
        assertTrue((session.stage.value as ShotStage.Message).finished)
        assertFalse(preserveWifiForTransfer(wifi, changed))
        assertFalse(transferInProgress())
    }

    @Test fun closingWaitsForConfirmationAndTracksChangesWhileTheDialogIsOpen() = runBlocking {
        fun begin() = launch(start = CoroutineStart.UNDISPATCHED) {
            Bridge.withClientTransfer { awaitCancellation() }
        }
        val first = begin()
        val active = Robolectric.buildActivity(StopActivity::class.java).setup().use {
            rule.onNodeWithText(tr(R.string.stop_and_close)).assertIsDisplayed()
            first.cancelAndJoin()
            rule.onNodeWithText(tr(R.string.turn_off_bridge)).assertIsDisplayed()
            val next = begin()
            rule.onNodeWithText(tr(R.string.continue_transfer)).performClick()
            assertTrue(next.isActive)
            assertTrue(Bridge.state.value.enabled)
            next
        }
        Robolectric.buildActivity(StopActivity::class.java).setup().use {
            rule.onNodeWithText(tr(R.string.stop_and_close)).performClick()
            withTimeout(3000) { active.join() }
            assertTrue(active.isCancelled)
            assertFalse(Bridge.state.value.enabled)
            assertFalse(transferInProgress())
        }
    }

    @Test fun lateReleaseCannotClearTheNextSessionAndExceptionsDoNotLeak() = runBlocking {
        val drain = CompletableDeferred<Unit>()
        val previous = launch(start = CoroutineStart.UNDISPATCHED) {
            Bridge.withClientTransfer {
                try { awaitCancellation() }
                finally { withContext(NonCancellable) { withTimeout(3000) { drain.await() } } }
            }
        }
        Bridge.stopped()
        assertFalse(transferInProgress())
        Bridge.started(RunMode.RESIDENT)
        try {
            Bridge.withClientTransfer {
                drain.complete(Unit)
                previous.join()
                assertTrue(transferInProgress())
                throw java.io.EOFException()
            }
        } catch (_: java.io.EOFException) { }
        assertFalse(transferInProgress())
    }
}
