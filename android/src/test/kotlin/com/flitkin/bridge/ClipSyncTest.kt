package com.flitkin.bridge

import android.Manifest
import android.app.Application
import android.app.NotificationManager
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.net.Uri
import android.os.Looper
import android.os.PowerManager
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.time.Duration
import java.util.concurrent.CountDownLatch
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import kotlin.concurrent.thread
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowToast

internal fun clipboardExchange(tls: SSLContext, port: Int, pin: String) {
    val app = ApplicationProvider.getApplicationContext<Application>()
    shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
    shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
    app.createBridgeChannels()
    val board = app.getSystemService(ClipboardManager::class.java)
    val notifications = app.getSystemService(NotificationManager::class.java)
    val address = InetAddress.getByName("127.0.0.1")
    Computers.savePair(app, pin, "Test", false, address, null, true)
    Computers.configure(app, pin, "Test", null, true, clipSync = 21)
    board.setPrimaryClip(ClipData.newPlainText("test", "原内容"))
    fun text() = board.primaryClip?.getItemAt(0)?.text.toString()
    ClipSync(app).use { sync ->
        sync.start()
        (tls.socketFactory.createSocket(address, port) as SSLSocket).use { socket ->
            socket.verifyDesktop(pin)
            check(Computers.sessions.attach(socket, pin) { true })
            socket.openData(ClipWire.CHANNEL)
            val reader = FutureTask { sync.serve(socket, pin, inbound = false, tail = true) }
            thread(isDaemon = true) { reader.run() }
            fun await(label: String, condition: () -> Boolean) {
                repeat(400) {
                    if (condition()) return
                    if (reader.isDone) reader.get()
                    shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(10))
                    Thread.sleep(10)
                }
                fail(label)
            }
            try {
                await("reconnect notice") { notifications.activeNotifications.any {
                    it.notification.channelId == CLIP_SYNC_CHANNEL
                } }
                assertEquals("原内容", text())
                sync.probe(true)
                await("manual payload") { text() == "人工拉取" }
                board.setPrimaryClip(ClipData.newPlainText("test", "用户复制"))
                sync.probe(true)
                await("repeat manual pull") { text() == "人工拉取" }
                assertTrue(sync.publish(1, "手机共享".encodeToByteArray(), setOf(pin)))
                await("live push") { text() == "电脑推送" }
            } finally { Computers.sessions.detach(socket) }
        }
    }
    Computers.remove(app, pin)
}

class ClipWireTest {
    @Test fun splitsWithoutTruncatingOrBreakingSurrogates() {
        val text = "a".repeat(SYSTEM_TEXT_LIMIT / 3 - 1) + "🌙汉".repeat(42000)
        val parts = clipboardParts(text)
        assertEquals(text, parts.joinToString(""))
        assertTrue(parts.size > 1 && parts.all { !it.last().isHighSurrogate() && it.encodeToByteArray().size <= SYSTEM_TEXT_LIMIT })
    }
    private fun candidate(pin: String, born: Long, seq: Long = 1, epoch: Long = 1) =
        ClipCandidate(pin, ClipFrame(4, 1, epoch = epoch, seq = seq), born, true)
    @Test fun missingPeerCannotOverwriteNewerCopy() {
        val ledger = ClipLedger()
        val a = candidate("a", 100)
        val b = candidate("b", 900)
        assertSame(b, ledger.choose(listOf(b), 1000, false))
        assertNull(ledger.choose(listOf(a, b), 2000, false))
        assertSame(b, ledger.choose(listOf(a, b), 150000, true))
        assertNull(ledger.choose(listOf(b), 601000, true))
    }
    @Test fun tieCannotSelectOlderThanLocalCopy() {
        val ledger = ClipLedger()
        ledger.observe(500)
        val a = candidate("a", 490)
        val b = candidate("b", 510)
        assertSame(b, ledger.choose(listOf(a, b), 600, false))
        assertNull(ledger.choose(listOf(a), 620, false))
    }
    @Test fun tieWindowAndEpochReset() {
        val ledger = ClipLedger()
        val list = listOf(candidate("c", 500), candidate("b", 410, 10000), candidate("a", 320))
        assertEquals("b", ledger.choose(list, 1000, false)?.pin)
        assertNull(ledger.choose(list, 1200, false))
        assertEquals("b", ledger.choose(listOf(candidate("b", 1230, 1, 2)), 1300, false)?.pin)
        ledger.observe(1500)
        assertNull(ledger.choose(listOf(candidate("z", 1499)), 1600, false))
    }
    @Test fun rejectsCorruptOrOversizedFrames() {
        val data = "copy".encodeToByteArray()
        val f = ClipFrame(4, 1, 0, 1, 2, 0, data.size, ClipWire.digest(data), data)
        val bytes = ByteArrayOutputStream().also { f.write(DataOutputStream(it)) }.toByteArray()
        fun read() = DataInputStream(bytes.inputStream()).use { ClipWire.read(it, it.read()) }
        assertArrayEquals(data, read().data)
        assertEquals(75 + data.size, bytes.size)
        bytes[2] = 3
        assertThrows(IllegalArgumentException::class.java) { read() }
        bytes[2] = 1
        bytes[bytes.lastIndex] = 0
        assertThrows(IllegalArgumentException::class.java) { read() }
        assertFalse(f.copy(size = ClipWire.INLINE).validLength(ClipWire.INLINE))
        assertFalse(f.copy(op = 9, size = Int.MAX_VALUE).validLength(Int.MAX_VALUE))
    }

    @Test fun retryBudgetMatchesFastAndImmediateRecoveryRules() {
        val retry = ClipRetry()
        var now = 1_000L
        fun check(established: Boolean, duration: Long, wantDelay: Long, immediate: Boolean = false) {
            val end = now + duration
            retry.finish(now, end, established, immediate)
            assertEquals(wantDelay, retry.nextAt - end)
            now = retry.nextAt
        }
        check(established = false, duration = 0L, wantDelay = 30_000L)
        check(established = true, duration = 1_000L, wantDelay = 1_000L)
        check(established = false, duration = 0L, wantDelay = 2_000L)
        check(established = true, duration = 1_000L, wantDelay = 4_000L)
        check(established = false, duration = 0L, wantDelay = 8_000L)
        check(established = false, duration = 0L, wantDelay = 30_000L)
        check(established = true, duration = 30_000L, wantDelay = 1_000L)
        // Unlock liveness eviction retries immediately once, then falls into fast backoff if it fails.
        check(established = true, duration = 35_000L, wantDelay = 0L, immediate = true)
        check(established = false, duration = 0L, wantDelay = 2_000L)
    }

    @Test fun renewalAlignsWithPeriodicPollAndFallsBackIfPollStops() {
        val renewal = ClipRenewal()
        renewal.sent(0L)
        assertFalse(renewal.due(23_999L, poll = true))
        assertFalse(renewal.due(30_000L, poll = false))
        assertTrue(renewal.due(30_000L, poll = true))
        renewal.sent(30_000L)
        assertFalse(renewal.due(31_000L, poll = false))
        assertTrue(renewal.due(60_000L, poll = false))
    }
}

private class FakeSSLSocket(private val delegate: Socket) : SSLSocket() {
    override fun getInputStream(): InputStream = delegate.inputStream
    override fun getOutputStream(): OutputStream = delegate.outputStream
    override fun setSoTimeout(timeout: Int) { delegate.soTimeout = timeout }
    override fun getSoTimeout(): Int = delegate.soTimeout
    override fun close() = delegate.close()
    override fun isClosed(): Boolean = delegate.isClosed
    override fun getSupportedCipherSuites(): Array<String> = emptyArray()
    override fun getEnabledCipherSuites(): Array<String> = emptyArray()
    override fun setEnabledCipherSuites(suites: Array<out String>?) {}
    override fun getSupportedProtocols(): Array<String> = emptyArray()
    override fun getEnabledProtocols(): Array<String> = emptyArray()
    override fun setEnabledProtocols(protocols: Array<out String>?) {}
    override fun getSession(): javax.net.ssl.SSLSession = throw UnsupportedOperationException()
    override fun addHandshakeCompletedListener(listener: javax.net.ssl.HandshakeCompletedListener?) {}
    override fun removeHandshakeCompletedListener(listener: javax.net.ssl.HandshakeCompletedListener?) {}
    override fun startHandshake() {}
    override fun setUseClientMode(mode: Boolean) {}
    override fun getUseClientMode(): Boolean = true
    override fun setNeedClientAuth(need: Boolean) {}
    override fun getNeedClientAuth(): Boolean = false
    override fun setWantClientAuth(want: Boolean) {}
    override fun getWantClientAuth(): Boolean = false
    override fun setEnableSessionCreation(flag: Boolean) {}
    override fun getEnableSessionCreation(): Boolean = false
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w320dp-h680dp-mdpi", fontScale = 1.3f)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ClipNoticeTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val pin = "43".repeat(32)
    private val board = app.getSystemService(ClipboardManager::class.java)

    private fun withPeer(grant: Int = 4, test: (ClipSync, DataInputStream, DataOutputStream) -> Unit) {
        shadowOf(app).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        val address = InetAddress.getLoopbackAddress()
        Computers.savePair(app, pin, "Desk", false, address, null, true)
        Computers.configure(app, pin, "Desk", null, true, clipSync = grant)
        board.setPrimaryClip(ClipData.newPlainText("test", "Local"))
        try {
            ClipSync(app).use { sync ->
                sync.start()
                withLink(sync, pin) { input, out -> test(sync, input, out) }
            }
        } finally { Computers.remove(app, pin) }
    }

    private fun withLink(sync: ClipSync, pin: String, test: (DataInputStream, DataOutputStream) -> Unit) {
        val address = InetAddress.getLoopbackAddress()
        ServerSocket(0, 1, address).use { server ->
            FakeSSLSocket(Socket(address, server.localPort)).use { socket ->
                server.accept().use { remote ->
                    remote.soTimeout = 2500
                    val input = DataInputStream(remote.inputStream)
                    val out = DataOutputStream(remote.outputStream)
                    check(Computers.sessions.attach(socket, pin) { true })
                    val reader = thread(isDaemon = true) {
                        try { sync.serve(socket, pin, inbound = false) }
                        catch (_: java.net.SocketException) { check(socket.isClosed) }
                    }
                    try {
                        assertEquals(ClipWire.STATE, input.frame().op)
                        ClipFrame(ClipWire.STATE, ClipWire.ACTIVE or ClipWire.TEXT, epoch = 1).write(out)
                        assertEquals(ClipWire.PROBE, input.frame().op)
                        test(input, out)
                    } finally {
                        socket.close()
                        reader.join(2000)
                        Computers.sessions.detach(socket)
                    }
                }
            }
        }
    }

    private fun DataInputStream.frame() = ClipWire.read(this, read())
    private fun offer(id: Long, text: String): ClipFrame {
        val data = text.encodeToByteArray()
        return ClipFrame(ClipWire.DIRECT, ClipWire.TEXT or ClipWire.PRIVATE, id = id,
            epoch = 1, seq = id, size = data.size, hash = ClipWire.digest(data))
    }

    private fun notice(seq: Long, part: Int = 0) = runBlocking {
        withTimeout(3000) { ClipSync.pending.first { it?.candidate?.frame?.seq == seq && it.part == part }!! }
    }

    private fun shared(seq: Long, text: String, inline: Boolean = false) =
        offer(seq, text).copy(op = ClipWire.NOTIFY, type = ClipWire.TEXT, id = 0,
            data = if (inline) text.encodeToByteArray() else null)

    private fun assertUninterrupted(notice: ClipNotice) {
        val changed = runBlocking {
            withTimeoutOrNull(400) { ClipSync.pending.first { it?.token != notice.token }; true }
        }
        assertNull("A new offer interrupted the visible action", changed)
    }

    @Test fun sharedOfferWaitsForDirectedCopyAndRequiresFreshConfirmation() = withPeer { sync, input, out ->
        val direct = offer(1, "Directed")
        direct.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val action = notice(1)
        val later = shared(2, "Shared")
        later.write(out)
        assertUninterrupted(action)
        sync.accept(action.token)
        val fetch = input.frame()
        assertTrue(direct.matches(fetch))
        direct.copy(op = ClipWire.DATA, id = fetch.id, data = "Directed".encodeToByteArray()).write(out)
        val restored = notice(2)
        assertNull(restored.candidate.frame.data)
        assertEquals("Directed", board.primaryClip?.getItemAt(0)?.text)
        sync.accept(action.token)
        sync.accept(restored.token)
        assertTrue(later.matches(input.frame()))
    }

    @Test fun missingDirectedCopyRestoresEarlierSharedOfferWithNewToken() = withPeer { sync, input, out ->
        shared(1, "Shared").write(out)
        val initial = notice(1)
        offer(2, "Directed").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        sync.accept(notice(2).token)
        ClipFrame(ClipWire.MISS, id = input.frame().id).write(out)
        val restored = notice(1)
        assertNotEquals(initial.token, restored.token)
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun ordinaryOfferDuringDirectedFetchIsNotLostAtCommit() = withPeer { sync, input, out ->
        val direct = offer(1, "Directed")
        direct.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        sync.accept(notice(1).token)
        val request = input.frame()
        shared(2, "Next").write(out)
        direct.copy(op = ClipWire.DATA, id = request.id, data = "Directed".encodeToByteArray()).write(out)
        assertFalse(notice(2).candidate.canWrite)
        assertEquals("Directed", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun delayedCopiesRetainTheirOriginalExpiryAndRejectStaleActions() = withPeer { sync, input, out ->
        val edit = DeviceDraft(Computers.all.value.single { it.pin == pin })
        rule.setContent {
            BridgeTheme { Column(Modifier.verticalScroll(rememberScrollState())) { ClipPermissions(edit) } }
        }
        val share = shared(1, "Shared")
        share.write(out)
        val old = notice(1)
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 10, 0)).performScrollTo().assertIsDisplayed()
        val direct = offer(2, "Directed")
        direct.copy(age = direct.lifetime - 5000).write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val token = notice(2).token
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 0, 5)).assertIsDisplayed()
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(4300))
        rule.mainClock.advanceTimeBy(1000)
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 0, 1)).assertIsDisplayed()
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(1700))
        rule.mainClock.advanceTimeBy(1000)
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 0, 1)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 0, 0)).assertDoesNotExist()
        sync.accept(token)
        assertNotEquals(old.token, notice(1).token)
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 9, 54)).performScrollTo().assertIsDisplayed()
        offer(3, "Later").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(share.lifetime - 5000))
        sync.pullFrom(pin)
        assertEquals(ClipWire.MANUAL, input.frame().op)
        assertNull(runBlocking { ClipSync.pending.first() })
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun removingOnePeerOnlyDiscardsItsOwnWaitingCopies() {
        val other = "54".repeat(32)
        Computers.savePair(app, other, "Office", false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, other, "Office", null, true, clipSync = 4)
        try {
            withPeer { sync, input, out ->
                withLink(sync, other) { otherInput, otherOut ->
                    shared(1, "Old").write(out)
                    notice(1)
                    offer(2, "First").write(out)
                    assertEquals(ClipWire.ACK, input.frame().op)
                    val first = notice(2)
                    offer(3, "Second").write(otherOut)
                    assertEquals(ClipWire.ACK, otherInput.frame().op)
                    assertSame(first, runBlocking { ClipSync.pending.first() })
                    Computers.configure(app, pin, "Desk", null, true, clipSync = 0)
                    val second = notice(3)
                    assertEquals(other, second.pin)
                    sync.accept(first.token)
                    sync.accept(second.token)
                    val request = otherInput.frame()
                    assertEquals(3L, request.seq)
                    ClipFrame(ClipWire.MISS, id = request.id).write(otherOut)
                    runBlocking { withTimeout(3000) { ClipSync.pending.first { it == null } } }
                    assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
                }
            }
        } finally { Computers.remove(app, other) }
    }

    @Test fun partsSurviveAutomaticAndDirectedOffersInPriorityOrder() =
        withPeer(grant = 4 or ClipWire.AUTO) { sync, input, out ->
            val text = "a".repeat(SYSTEM_TEXT_LIMIT) + "end"
            val frame = offer(1, text)
            frame.write(out)
            assertEquals(ClipWire.ACK, input.frame().op)
            sync.pullFrom(pin)
            frame.copy(op = ClipWire.DATA, id = input.frame().id, data = text.encodeToByteArray()).write(out)
            val first = runBlocking { withTimeout(3000) { ClipSync.pending.first { it?.count == 2 }!! } }
            sync.accept(first.token)
            val second = notice(1, 1)
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(100))
            shared(2, "Auto", inline = true).write(out)
            assertUninterrupted(second)
            assertEquals(text.take(SYSTEM_TEXT_LIMIT), board.primaryClip?.getItemAt(0)?.text)
            offer(3, "Directed").write(out)
            assertEquals(ClipWire.ACK, input.frame().op)
            assertSame(second, runBlocking { ClipSync.pending.first() })
            sync.accept(second.token)
            sync.accept(notice(3).token)
            assertEquals("end", board.primaryClip?.getItemAt(0)?.text)
            ClipFrame(ClipWire.MISS, id = input.frame().id).write(out)
            val deferred = notice(2)
            assertNull(deferred.candidate.frame.data)
            assertFalse(deferred.candidate.canWrite)
            assertEquals("end", board.primaryClip?.getItemAt(0)?.text)
        }

    private fun showHome() {
        val peer = Computers.all.value.single { it.pin == pin }
        rule.setContent {
            BridgeTheme {
                DeviceList(rememberLazyListState(), BridgeState(Phase.ONLINE, online = setOf(pin)),
                    listOf(peer), emptySet(), null, false, {}, {}, emptyList(), {}, {}) {}
            }
        }
    }

    private fun checkOfferLayout(details: String, primary: String, secondary: String) {
        val metadata = rule.onNodeWithText(details).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val copy = rule.onNodeWithText(primary).assertIsDisplayed().assertHasClickAction().fetchSemanticsNode().boundsInRoot
        val dismiss = rule.onNodeWithText(secondary).assertIsDisplayed().assertHasClickAction().fetchSemanticsNode().boundsInRoot
        assertFalse(copy.overlaps(dismiss))
        assertFalse(metadata.overlaps(copy) || metadata.overlaps(dismiss))
        assertTrue(copy.height >= 48 && dismiss.height >= 48)
    }

    @Test fun ignoringAnImageOnHomeRestoresTheSharedTextWithoutFetchingEitherCopy() = withPeer(grant = 12) { sync, input, out ->
        showHome()
        val text = shared(1, "Private body")
        text.write(out)
        val old = notice(1)
        val image = ClipFrame(ClipWire.DIRECT, ClipWire.IMAGE or ClipWire.PRIVATE, id = 2, epoch = 1,
            seq = 2, size = 3 shl 20)
        image.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val details = tr(R.string.clip_sync_details, tr(R.string.clip_sync_direct_mode),
                tr(R.string.clip_sync_image_type), formatSize(image.size.toLong()))
            checkOfferLayout(details, tr(R.string.clip_sync_copy_image), tr(R.string.clip_sync_ignore))
        }
        rule.onNodeWithText(tr(R.string.clip_sync_ignore)).performClick()
        assertNotEquals(old.token, notice(1).token)
        val details = tr(R.string.clip_sync_details, tr(R.string.clip_sync_shared_mode),
            tr(R.string.clip_sync_text_type), formatSize(text.size.toLong()))
        checkOfferLayout(details, tr(R.string.clip_sync_copy_text), tr(R.string.clip_sync_ignore))
        rule.onNodeWithText("Private body").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.clip_sync_ignore)).performClick()
        rule.onNodeWithText(tr(R.string.clip_sync_ready)).assertDoesNotExist()
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
        sync.pullFrom(pin)
        assertEquals(ClipWire.MANUAL, input.frame().op)
    }

    @Test fun dismissalDuringFetchRejectsLateDataAndStaleDismissalsDoNotAffectReplacements() = withPeer { sync, input, out ->
        val frame = offer(1, "Late text")
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val first = notice(1)
        sync.accept(first.token)
        val request = input.frame()
        assertEquals(ClipWire.FETCH, request.op)
        sync.dismiss(first.token)
        assertNull(runBlocking { ClipSync.pending.first() })
        frame.copy(op = ClipWire.DATA, id = request.id, data = "Late text".encodeToByteArray()).write(out)
        offer(2, "Next").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val second = notice(2)
        offer(3, "Replacement").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val replacement = notice(3)
        sync.dismiss(second.token)
        assertSame(replacement, runBlocking { ClipSync.pending.first() })
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun stoppingPartCopyPreservesTheLastPartAndRestoresQueuedOffers() = withPeer(grant = 4 or ClipWire.AUTO) { sync, input, out ->
        val edit = DeviceDraft(Computers.all.value.single { it.pin == pin })
        rule.setContent {
            BridgeTheme {
                Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 12.dp)) { ClipPermissions(edit) }
            }
        }
        val text = "a".repeat(SYSTEM_TEXT_LIMIT) + "end"
        val frame = offer(1, text)
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        rule.onNodeWithText(tr(R.string.clip_sync_copy_text)).performScrollTo().performClick()
        frame.copy(op = ClipWire.DATA, id = input.frame().id, data = text.encodeToByteArray()).write(out)
        runBlocking { withTimeout(3000) { ClipSync.pending.first { it?.count == 2 } } }
        rule.onNodeWithText(tr(R.string.clip_sync_large, 1, 2)).performScrollTo().performClick()
        val second = notice(1, 1)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(100))
        shared(2, "Automatic", inline = true).write(out)
        assertUninterrupted(second)
        offer(3, "Directed").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val details = tr(R.string.clip_sync_details, tr(R.string.clip_sync_direct_mode),
                tr(R.string.clip_sync_text_type), formatSize(frame.size.toLong()))
            val copy = tr(R.string.clip_sync_large, 2, 2)
            rule.onNodeWithText(copy).performScrollTo()
            checkOfferLayout(details, copy, tr(R.string.clip_sync_end_parts))
        }
        rule.onNodeWithText(tr(R.string.clip_sync_end_parts)).performClick()
        val directed = notice(3)
        sync.accept(second.token)
        assertSame(directed, runBlocking { ClipSync.pending.first() })
        rule.onNodeWithText(tr(R.string.clip_sync_ignore)).performScrollTo().performClick()
        assertFalse(notice(2).candidate.canWrite)
        assertEquals(text.take(SYSTEM_TEXT_LIMIT), board.primaryClip?.getItemAt(0)?.text)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(100))
        shared(4, "New", inline = true).write(out)
        rule.waitUntil(3000) { board.primaryClip?.getItemAt(0)?.text == "New" }
    }

    @Test fun notificationDismissalCannotCopyOrDismissAnotherOffer() = withPeer { sync, input, out ->
        app.createBridgeChannels()
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val manager = app.getSystemService(NotificationManager::class.java)
        offer(1, "Secret body").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val first = notice(1)
        val alert = manager.activeNotifications.single { it.notification.channelId == CLIP_SYNC_CHANNEL }.notification
        assertFalse(alert.extras.toString().contains("Secret body"))
        val ignore = shadowOf(alert.actions.single().actionIntent).savedIntent
        val receiver = AcceptClipboard()
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(false)
        receiver.onReceive(app, ignore)
        assertSame(first, notice(1))
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        receiver.onReceive(app, ignore)
        assertNull(runBlocking { ClipSync.pending.first() })
        assertFalse(manager.activeNotifications.any { it.notification.channelId == CLIP_SYNC_CHANNEL })
        offer(2, "New").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val current = notice(2)
        receiver.onReceive(app, ignore)
        assertSame(current, notice(2))
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
        sync.dismiss(current.token)
    }

    @Test fun directedCopyIsReachableOnHomeWithoutNotifications() = withPeer { sync, input, out ->
        showHome()
        val frame = offer(2, "Private text")
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        assertFalse(app.getSystemService(NotificationManager::class.java).activeNotifications.any {
            it.notification.channelId == CLIP_SYNC_CHANNEL
        })
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
        rule.onNodeWithText("Private text").assertDoesNotExist()
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val title = rule.onNodeWithText(tr(R.string.clip_sync_ready)).assertIsDisplayed()
            val button = rule.onNodeWithText(tr(R.string.clip_sync_copy_text)).assertIsDisplayed().assertHasClickAction()
            val timerLabel = tr(R.string.clip_sync_remaining, 5, 0)
            assertEquals(if (language == AppLanguage.ENGLISH) "Expires in 05:00" else "剩余 05:00", timerLabel)
            val timer = rule.onNodeWithText(timerLabel).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertFalse(timer.overlaps(button.fetchSemanticsNode().boundsInRoot))
            assertFalse(title.fetchSemanticsNode().boundsInRoot.overlaps(button.fetchSemanticsNode().boundsInRoot))
        }
        rule.onNodeWithText(tr(R.string.clip_sync_copy_text)).performClick()
        val fetch = input.frame()
        assertEquals(ClipWire.FETCH, fetch.op)
        assertTrue(frame.matches(fetch))
        sync.pullFrom(pin)
        val secondText = "链接 🌙\nval uri = \"https://example.test/path?a=1&b=2\""
        val next = offer(3, secondText)
        next.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        frame.copy(op = ClipWire.DATA, id = fetch.id, data = "Private text".encodeToByteArray()).write(out)
        rule.waitUntil { board.primaryClip?.getItemAt(0)?.text == "Private text" }
        rule.onNodeWithText(tr(R.string.clip_sync_copy_text)).assertIsDisplayed().performClick()
        val second = input.frame()
        assertTrue(next.matches(second))
        next.copy(op = ClipWire.DATA, id = second.id, data = secondText.encodeToByteArray()).write(out)
        rule.waitUntil(3000) { board.primaryClip?.getItemAt(0)?.text == secondText }
        rule.onNodeWithText(tr(R.string.clip_sync_ready)).assertDoesNotExist()
    }

    @Test fun longTextUsesFreshActionsForEachPartAndClearsWhenRevoked() = withPeer { sync, input, out ->
        val edit = DeviceDraft(Computers.all.value.single { it.pin == pin })
        rule.setContent {
            BridgeTheme { Column(Modifier.verticalScroll(rememberScrollState())) { ClipPermissions(edit) } }
        }
        val text = "字".repeat(SYSTEM_TEXT_LIMIT / 3 + 4)
        val frame = offer(5, text).copy(age = 60_000)
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        rule.onNodeWithText(tr(R.string.clip_sync_copy_text)).performScrollTo().performClick()
        val fetch = input.frame()
        frame.copy(op = ClipWire.DATA, id = fetch.id, data = text.encodeToByteArray()).write(out)
        val first = runBlocking { withTimeout(3000) { ClipSync.pending.first { it?.count == 2 }!! } }
        assertNull(first.candidate.frame.data)
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 4, 0)).performScrollTo().assertIsDisplayed()
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(3))
        rule.mainClock.advanceTimeBy(1000)
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 3, 57)).assertIsDisplayed()
        assertSame(first, notice(5))
        rule.onNodeWithText(tr(R.string.clip_sync_large, 1, 2)).performScrollTo().performClick()
        rule.runOnIdle { AppText.select(app, AppLanguage.CHINESE) }
        rule.onNodeWithText(tr(R.string.clip_sync_large, 2, 2)).performScrollTo().assertIsDisplayed().assertHasClickAction()
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 3, 57)).assertIsDisplayed()
        sync.accept(first.token)
        assertEquals(clipboardParts(text).first(), board.primaryClip?.getItemAt(0)?.text)
        Computers.configure(app, pin, "Desk", null, true, clipSync = 0)
        runBlocking { withTimeout(3000) { ClipSync.pending.first { it == null } } }
        rule.onNodeWithText(tr(R.string.clip_sync_large, 2, 2)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.clip_sync_remaining, 3, 57)).assertDoesNotExist()
        assertEquals(clipboardParts(text).first(), board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun imageCopyRequiresConfirmationEvenWithAutoCopy() = withPeer(grant = 12 or ClipWire.AUTO) { sync, input, out ->
        val uri = Uri.parse("content://picker.test/photo.png")
        registerPickerFiles(app, uri)
        val png = checkNotNull(app.contentResolver.openInputStream(uri)).use { it.readBytes() }
        val frame = ClipFrame(ClipWire.DIRECT, ClipWire.IMAGE or ClipWire.PRIVATE,
            id = 15, epoch = 1, seq = 15, size = png.size, hash = ClipWire.digest(png))
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        val notice = checkNotNull(runBlocking { ClipSync.pending.first() })
        assertEquals(tr(R.string.clip_sync_copy_image), notice.label)
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
        sync.accept(notice.token)
        val fetch = input.frame()
        assertTrue(frame.matches(fetch))
        frame.copy(op = ClipWire.DATA, id = fetch.id, data = png).write(out)
        rule.waitUntil(3000) { board.primaryClip?.getItemAt(0)?.uri != null }
        assertTrue(board.primaryClipDescription!!.hasMimeType("image/png"))
        assertTrue(board.primaryClipDescription!!.extras.getBoolean("android.content.extra.IS_SENSITIVE"))
    }

    @Test fun losingTheLinkDuringCopyClearsTheOfferAndExplainsTheFailure() = withPeer { sync, input, out ->
        offer(6, "Interrupted").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        sync.pullFrom(pin)
        assertEquals(ClipWire.FETCH, input.frame().op)
        out.close()
        runBlocking { withTimeout(3000) { ClipSync.pending.first { it == null } } }
        rule.waitUntil(2000) { rule.runOnIdle { ShadowToast.getTextOfLatestToast() == tr(R.string.clip_sync_disconnected) } }
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun autoCopyRetiresOnlyOlderSharedOffers() = withPeer(grant = 4 or ClipWire.AUTO) { _, input, out ->
        offer(10, "Old").copy(op = ClipWire.REPLY, type = ClipWire.TEXT, id = 0, age = 1000).write(out)
        runBlocking { withTimeout(3000) { ClipSync.pending.first { it != null } } }
        fun autoCopy(id: Long, text: String) {
            offer(id, text).copy(op = ClipWire.NOTIFY, type = ClipWire.TEXT, id = 0,
                data = text.encodeToByteArray()).write(out)
            rule.waitUntil(3000) { board.primaryClip?.getItemAt(0)?.text == text }
            ClipFrame(ClipWire.PROBE).write(out)
            assertEquals(ClipWire.MISS, input.frame().op)
        }
        autoCopy(11, "New")
        assertNull(runBlocking { ClipSync.pending.first() })
        offer(12, "Private").write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(100))
        autoCopy(13, "Another")
        assertEquals(12L, runBlocking { ClipSync.pending.first() }?.candidate?.frame?.seq)
    }

    @Test fun manualPullRejectsStaleResponsesAndExplainsMissingContent() = withPeer { sync, input, out ->
        sync.pullFrom(pin)
        val manual = input.frame()
        assertEquals(ClipWire.MANUAL, manual.op)
        ClipFrame(ClipWire.MISS, id = manual.id + 1).write(out)
        val frame = offer(manual.id, "Selected").copy(op = ClipWire.SELECTED, type = ClipWire.TEXT)
        frame.write(out)
        val fetch = input.frame()
        assertEquals(ClipWire.FETCH, fetch.op)
        assertTrue(fetch.matches(frame))
        frame.copy(op = ClipWire.DATA, id = fetch.id, data = "Selected".encodeToByteArray()).write(out)
        rule.waitUntil { board.primaryClip?.getItemAt(0)?.text == "Selected" }
        sync.pullFrom(pin)
        val again = input.frame()
        assertEquals(ClipWire.MANUAL, again.op)
        ClipFrame(ClipWire.MISS, id = again.id).write(out)
        rule.waitUntil { rule.runOnIdle { ShadowToast.getTextOfLatestToast() == tr(R.string.clip_sync_unavailable) } }
        assertEquals("Selected", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun expiredOfferDoesNotTrapTheManualPullButton() = withPeer { sync, input, out ->
        val frame = offer(3, "Expired")
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(frame.lifetime + 1))
        sync.pullFrom(pin)
        assertEquals(ClipWire.MANUAL, input.frame().op)
        assertEquals("Local", board.primaryClip?.getItemAt(0)?.text)
    }

    @Test fun missingOfferDoesNotTrapTheManualPullButton() = withPeer { sync, input, out ->
        val frame = offer(4, "Unavailable")
        frame.write(out)
        assertEquals(ClipWire.ACK, input.frame().op)
        sync.pullFrom(pin)
        val fetch = input.frame()
        assertEquals(ClipWire.FETCH, fetch.op)
        ClipFrame(ClipWire.MISS, id = fetch.id).write(out)
        rule.waitUntil { rule.runOnIdle { ShadowToast.getTextOfLatestToast() != null } }
        sync.pullFrom(pin)
        assertEquals(ClipWire.MANUAL, input.frame().op)
    }

    @Test fun publishRejectsSameSizeImageReplacedAfterReview() = publishImage(changed = true)

    @Test fun publishAcceptsReviewedImageAndClosesOnMainThread() = publishImage(changed = false)

    private fun publishImage(changed: Boolean) {
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        val uri = Uri.parse("content://picker.test/frame.png")
        registerPickerFiles(app, uri)
        val source = SendSource.Document(uri)
        val original = checkNotNull(source.open(app.contentResolver)).use { it.readBytes() }
        val modified = original.copyOf().also { it[it.lastIndex]++ }
        val resolver = shadowOf(app.contentResolver)
        if (changed) resolver.registerInputStreamSupplier(uri) { modified.inputStream() }
        val file = source.review(app.contentResolver)
        resolver.registerInputStreamSupplier(uri) { original.inputStream() }
        Computers.savePair(app, pin, "Desk", false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, pin, "Desk", null, true, clipSync = 2)
        var closedOn: Thread? = null
        try {
            ClipSync(app).use { sync ->
                sync.start()
                val peers = Computers.all.value.filter { it.pin == pin }
                rule.setContent { BridgeTheme { PublishClipboard(source, file, peers) { closedOn = Thread.currentThread() } } }
                rule.onNodeWithText(tr(R.string.clip_sync_publish, "Desk")).performClick()
                rule.waitUntil(5_000) { rule.runOnIdle { ShadowToast.getTextOfLatestToast() != null } }
                if (changed) {
                    assertNull("An unreviewed image was published", closedOn)
                    assertEquals(tr(R.string.source_changed), ShadowToast.getTextOfLatestToast())
                } else {
                    assertSame(Looper.getMainLooper().thread, closedOn)
                    assertEquals(tr(R.string.clip_sync_published), ShadowToast.getTextOfLatestToast())
                }
            }
        } finally { Computers.remove(app, pin) }
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class ClipGrantTest {
    @Test fun consentIsIndependentAndDowngradeClearsIt() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        val pin = "12".repeat(32)
        Computers.savePair(app, pin, "Test", false, InetAddress.getLoopbackAddress(), null, true)
        fun allowed() = Computers.allowed(pin, ClipWire.CHANNEL, 0)
        assertFalse(allowed())
        Computers.configure(app, pin, "Test", null, true, clipSync = 5)
        assertTrue(allowed())
        assertFalse(Computers.all.value.single { it.pin == pin }.clipSync.receives(ClipWire.IMAGE))
        Computers.configure(app, pin, "Test", null, false)
        assertFalse(allowed())
        Computers.configure(app, pin, "Test", null, true)
        assertFalse(allowed())
        Computers.remove(app, pin)
    }

    @Test fun unlockEvictsStaleTailClipLinkAndReconnectsImmediatelyWithoutWaiting30s() = staleLink(false)

    @Test fun lateInitialMissCannotAnswerTheUnlockProbe() = staleLink(true)

    private fun staleLink(lateMiss: Boolean) {
        val app = ApplicationProvider.getApplicationContext<Application>()
        val power = shadowOf(app.getSystemService(PowerManager::class.java))
        power.turnScreenOn(true)
        val pin = "34".repeat(32)
        val loopback = InetAddress.getLoopbackAddress()
        Computers.savePair(app, pin, "Office", false, loopback, null, true)
        Computers.configure(app, pin, "Office", TailRoute("100.64.0.9", receive = true), true, clipSync = 21)
        val peer = Computers.all.value.single { it.pin == pin }
        val clock = AtomicLong(100_000L)
        val dials = AtomicInteger(0)
        val secondConnected = CountDownLatch(1)
        val firstHandshake = CountDownLatch(1)
        val firstSleepState = CountDownLatch(1)
        val owner = CoroutineScope(SupervisorJob() + Dispatchers.IO)

        ServerSocket(0, 4, loopback).use { server ->
            val serverThread = thread(isDaemon = true) {
                // Connection 1: healthy initially, then goes silent on unlock (simulating a half-open dead socket).
                server.accept().use { first ->
                    val input = DataInputStream(first.inputStream)
                    val out = DataOutputStream(first.outputStream)
                    assertEquals(ClipWire.STATE, ClipWire.read(input, input.read()).op)
                    ClipFrame(ClipWire.STATE, ClipWire.TEXT or ClipWire.ACTIVE, epoch = 9L).write(out)
                    val initialProbe = ClipWire.read(input, input.read())
                    assertEquals(ClipWire.PROBE, initialProbe.op)
                    assertEquals(0L, initialProbe.id)
                    val miss = ClipFrame(ClipWire.MISS, id = initialProbe.id)
                    if (!lateMiss) miss.write(out)
                    firstHandshake.countDown()
                    val sleepFrame = ClipWire.read(input, input.read())
                    assertEquals(ClipWire.STATE, sleepFrame.op)
                    assertEquals(0, sleepFrame.type and ClipWire.ACTIVE)
                    firstSleepState.countDown()
                    assertEquals(ClipWire.STATE, ClipWire.read(input, input.read()).op)
                    val wakeProbe = ClipWire.read(input, input.read())
                    assertEquals(ClipWire.PROBE, wakeProbe.op)
                    assertNotEquals(initialProbe.id, wakeProbe.id)
                    if (lateMiss) miss.write(out)
                    // Read until Android evicts and closes the stale connection.
                    while (runCatching { input.read() }.getOrDefault(-1) >= 0) {}
                }
                // Connection 2: immediately redialed after eviction; responds to PROBE and stays alive.
                server.accept().use { second ->
                    val input = DataInputStream(second.inputStream)
                    val out = DataOutputStream(second.outputStream)
                    assertEquals(ClipWire.STATE, ClipWire.read(input, input.read()).op)
                    ClipFrame(ClipWire.STATE, ClipWire.TEXT or ClipWire.ACTIVE, epoch = 9L).write(out)
                    secondConnected.countDown()
                    while (runCatching { input.read() }.getOrDefault(-1) >= 0) {}
                }
            }

            ClipSync(app, now = clock::get, livenessTimeoutMs = 150L, freshMs = 20_000L).use { sync ->
                sync.start()
                val eligible = MutableStateFlow(listOf(peer))
                sync.outbound(owner, eligible) { target ->
                    dials.incrementAndGet()
                    Socket(loopback, server.localPort).use { raw ->
                        val ssl = FakeSSLSocket(raw)
                        check(Computers.sessions.attach(ssl, target.pin) { true })
                        try {
                            sync.serve(ssl, target.pin, inbound = false, tail = true)
                        } finally {
                            Computers.sessions.detach(ssl)
                        }
                    }
                }
                assertTrue("initial clip channel did not connect", firstHandshake.await(3, TimeUnit.SECONDS))

                // Screen turns off -> ClipSync sends inactive STATE.
                power.turnScreenOn(false)
                app.sendBroadcast(Intent(Intent.ACTION_SCREEN_OFF))
                shadowOf(Looper.getMainLooper()).idle()
                assertTrue("sleep state not sent", firstSleepState.await(3, TimeUnit.SECONDS))

                // Screen unlocks -> silent dead socket must be evicted in ~150ms and redialed immediately (< 2s, not 30s).
                clock.addAndGet(40_000L)
                val unlockAt = System.nanoTime()
                power.turnScreenOn(true)
                app.sendBroadcast(Intent(Intent.ACTION_USER_PRESENT))
                shadowOf(Looper.getMainLooper()).idle()
                assertTrue("stale clip link did not reconnect promptly", secondConnected.await(2, TimeUnit.SECONDS))
                val elapsedMs = (System.nanoTime() - unlockAt) / 1_000_000L
                assertTrue("reconnect took too long: ${elapsedMs}ms", elapsedMs < 2_000L)
                assertEquals(2, dials.get())
            }
            owner.cancel()
            serverThread.join(2_000)
        }
        Computers.remove(app, pin)
    }

    @Test fun healthyTailClipLinkAnswersUnlockProbeWithMissAndAlignsOnTailPoll() {
        val app = ApplicationProvider.getApplicationContext<Application>()
        val power = shadowOf(app.getSystemService(PowerManager::class.java))
        power.turnScreenOn(true)
        val pin = "56".repeat(32)
        val loopback = InetAddress.getLoopbackAddress()
        Computers.savePair(app, pin, "Home", false, loopback, null, true)
        Computers.configure(app, pin, "Home", TailRoute("100.64.0.10", receive = true), true, clipSync = 21)
        val clock = AtomicLong(100_000L)
        val ready = CountDownLatch(1)
        val gotSleep = CountDownLatch(1)
        val gotUnlockProbe = CountDownLatch(1)
        val gotAlignedState = CountDownLatch(1)

        ServerSocket(0, 2, loopback).use { server ->
            val serverThread = thread(isDaemon = true) {
                server.accept().use { conn ->
                    val input = DataInputStream(conn.inputStream)
                    val out = DataOutputStream(conn.outputStream)
                    assertEquals(ClipWire.STATE, ClipWire.read(input, input.read()).op)
                    ClipFrame(ClipWire.STATE, ClipWire.TEXT or ClipWire.ACTIVE, epoch = 11L).write(out)
                    val initProbe = ClipWire.read(input, input.read())
                    ClipFrame(ClipWire.MISS, id = initProbe.id).write(out)
                    ready.countDown()

                    // Receive sleep STATE(ACTIVE=0).
                    assertEquals(ClipWire.STATE, ClipWire.read(input, input.read()).op)
                    gotSleep.countDown()

                    // Receive unlock STATE(ACTIVE) + PROBE, reply MISS -> link must stay open.
                    val wakeState = ClipWire.read(input, input.read())
                    assertEquals(ClipWire.STATE, wakeState.op)
                    assertTrue(wakeState.type and ClipWire.ACTIVE != 0)
                    val unlockProbe = ClipWire.read(input, input.read())
                    assertEquals(ClipWire.PROBE, unlockProbe.op)
                    assertTrue(unlockProbe.id != 0L)
                    ClipFrame(ClipWire.MISS, id = unlockProbe.id).write(out)
                    gotUnlockProbe.countDown()

                    // Receive aligned STATE triggered by onTailPoll after >= 24s.
                    val aligned = ClipWire.read(input, input.read())
                    assertEquals(ClipWire.STATE, aligned.op)
                    gotAlignedState.countDown()
                    while (runCatching { input.read() }.getOrDefault(-1) >= 0) {}
                }
            }

            ClipSync(app, now = clock::get, livenessTimeoutMs = 150L, freshMs = 20_000L).use { sync ->
                sync.start()
                Socket(loopback, server.localPort).use { raw ->
                    val ssl = FakeSSLSocket(raw)
                    check(Computers.sessions.attach(ssl, pin) { true })
                    val reader = thread(isDaemon = true) {
                        runCatching { sync.serve(ssl, pin, inbound = false, tail = true) }
                    }
                    try {
                        assertTrue(ready.await(3, TimeUnit.SECONDS))
                        power.turnScreenOn(false)
                        app.sendBroadcast(Intent(Intent.ACTION_SCREEN_OFF))
                        shadowOf(Looper.getMainLooper()).idle()
                        assertTrue(gotSleep.await(3, TimeUnit.SECONDS))

                        clock.addAndGet(30_000L)
                        power.turnScreenOn(true)
                        app.sendBroadcast(Intent(Intent.ACTION_USER_PRESENT))
                        shadowOf(Looper.getMainLooper()).idle()
                        assertTrue(gotUnlockProbe.await(3, TimeUnit.SECONDS))

                        // Wait past livenessTimeoutMs and confirm link stayed open.
                        Thread.sleep(250)
                        assertFalse("healthy link evicted after MISS", raw.isClosed)

                        // onTailPoll before 24s does nothing; after 25s sends aligned STATE.
                        sync.onTailPoll(pin)
                        clock.addAndGet(25_000L)
                        sync.onTailPoll(pin)
                        assertTrue("onTailPoll did not renew Tailscale clip state", gotAlignedState.await(3, TimeUnit.SECONDS))
                    } finally {
                        raw.close()
                        reader.join(2_000)
                        Computers.sessions.detach(ssl)
                    }
                }
            }
            serverThread.join(2_000)
        }
        Computers.remove(app, pin)
    }
}
