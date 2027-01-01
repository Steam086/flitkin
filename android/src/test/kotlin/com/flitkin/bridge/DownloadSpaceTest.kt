package com.flitkin.bridge

import android.content.Context
import android.os.Environment
import android.os.storage.StorageManager
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.nio.file.Path
import java.util.UUID
import java.util.concurrent.atomic.AtomicInteger
import org.junit.After
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowEnvironment
import org.robolectric.shadows.ShadowStorageManager

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], shadows = [DownloadSpaceTest.Volumes::class])
class DownloadSpaceTest {
    @Implements(StorageManager::class)
    class Volumes : ShadowStorageManager() {
        @Implementation fun getUuidForPath(path: File): UUID =
            if (path == Environment.getExternalStorageDirectory()) external else StorageManager.UUID_DEFAULT

        companion object { var external: UUID = StorageManager.UUID_DEFAULT }
    }

    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val dir = File(app.noBackupFilesDir, "folder-parts")
    private val pin = UUID.randomUUID().toString()
    private val meta = FileMetadata("report.bin", RESUME_MIN)
    private val prefix = ByteArray(32768) { (it % 251).toByte() }
    private val required = meta.size + DOWNLOAD_RESERVE
    private val free = required - prefix.size
    private val scope = Inbox.directory

    @After fun cleanup() {
        Volumes.external = StorageManager.UUID_DEFAULT
        dir.listFiles()?.forEach { it.delete() }
        FolderParts.expire(app)
    }

    private fun interrupted(offset: Long, source: ByteArray = prefix, file: FileMetadata = meta,
                            inbox: Boolean = true, sourceScope: String = scope, progress: (Long) -> Unit = {}) {
        val reply = ByteArrayOutputStream()
        val output = ByteArrayOutputStream()
        val pending = FolderParts.Pending(output) { output.toByteArray().inputStream() }
        BatchSocket().use { socket ->
            assertThrows(EOFException::class.java) {
                FolderParts.receive(app, socket, DataInputStream(source.inputStream()), DataOutputStream(reply),
                    pin, false, sourceScope, file, progress, pending, inbox) { _, _ -> fail("published an incomplete file") }
            }
        }
        val ack = DataInputStream(reply.toByteArray().inputStream())
        assertEquals(1, ack.read())
        assertEquals(offset, ack.readLong())
    }

    private fun offer(available: Long = free, file: FileMetadata = meta, inbox: Boolean = true) =
        FolderParts.reclaimable(app, pin, scope, file, inbox, available)

    @Test fun onlyMatchingSameVolumePrefixCanBeFreedAndNextOfferStartsAtZero() {
        val other = meta.copy(name = "other.bin")
        interrupted(0, file = other)
        interrupted(0)
        assertNull(offer(free - 1))
        assertNull(offer(required))
        assertNull(offer(file = meta.copy(size = meta.size + 1)))
        assertNull(offer(file = meta.copy(name = "another.bin")))
        assertNull(offer(inbox = false))
        assertNull(FolderParts.reclaimable(app, "other", scope, meta, true, free))
        assertNull(FolderParts.reclaimable(app, pin, "other", meta, true, free))
        Volumes.external = UUID.randomUUID()
        assertNull(offer())
        Volumes.external = StorageManager.UUID_DEFAULT
        val choice = checkNotNull(offer())
        assertEquals(prefix.size.toLong(), choice.bytes)
        assertEquals(2, dir.listFiles()!!.size)
        assertTrue(choice.discard())
        assertFalse(choice.discard())
        assertNotNull(offer(file = other))
        assertNull(offer())
        interrupted(0)
        assertFalse(choice.discard())
        assertNotNull(offer())
    }

    @Test fun bothReceivePathsDeclineBeforeBodyAndRecheckFreeSpaceOnRetry() {
        val external = Environment.getExternalStorageDirectory()
        ShadowEnvironment.setExternalStorageDirectory(object : Path by external.toPath() {
            override fun toFile() = object : File(external.path) {
                override fun getUsableSpace() = free
            }
        })
        val peer = Computer(pin, "Laptop")
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val relay = Robolectric.buildService(Relay::class.java).get()
        val header = Manifest(null, 1, 0, listOf(meta)).header()
        val feed = InboxFeedback()
        val item = FolderItem("item", meta.name, meta.size, 42)
        fun lowSpace(inbox: Boolean): DownloadSpace {
            val request = header + (if (inbox) ByteArray(16) else byteArrayOf()) + prefix
            val input = DataInputStream(request.inputStream())
            val reply = ByteArrayOutputStream()
            BatchSocket().use { socket ->
                check(Computers.sessions.attach(socket, pin) { true })
                try {
                    val error = assertThrows(DownloadSpace::class.java) {
                        if (inbox) {
                            val session = InboxBatch().apply { feedback = InboxProgress(peer.name, feed) }
                            Inbox.receive(app, socket, peer, input, DataOutputStream(reply), power, session = session,
                                onSaved = { _, _, _, _, _, _ -> fail() }, publish = { fail() })
                        } else {
                            val pull = FolderCall(peer, file = item, resume = true)
                            relay.receiveFile(socket, input, DataOutputStream(reply), peer, power, "LAN", {}, pull)
                        }
                    }
                    assertArrayEquals(if (inbox) byteArrayOf(20, 0, 1, 1) else byteArrayOf(1, 0), reply.toByteArray())
                    assertEquals(prefix.size, input.available())
                    return error
                } finally { Computers.sessions.detach(socket) }
            }
        }
        try {
            for (inbox in listOf(true, false)) {
                interrupted(0, inbox = inbox, sourceScope = if (inbox) scope else item.modified.toString())
                val action = checkNotNull(lowSpace(inbox).checkpoint)
                assertTrue(action.discard())
                assertNull(lowSpace(inbox).checkpoint)
            }
        } finally {
            ShadowEnvironment.setExternalStorageDirectory(external.toPath())
            power.stop()
        }
    }

    @Test fun folderDownloadCannotDeleteAnActiveChangedOrExpiredCheckpoint() {
        interrupted(0, inbox = false)
        val choice = checkNotNull(offer(inbox = false))
        var verified = false
        interrupted(prefix.size.toLong(), byteArrayOf(), inbox = false) {
            assertFalse(choice.discard())
            assertNull(offer(inbox = false))
            verified = true
        }
        assertTrue(verified)
        val part = dir.listFiles()!!.single()
        val changed = checkNotNull(offer(inbox = false))
        part.appendBytes(byteArrayOf(7))
        assertFalse(changed.discard())
        val replaced = checkNotNull(offer(inbox = false))
        val replacement = File.createTempFile("other", ".part", dir)
        part.copyTo(replacement, overwrite = true)
        assertTrue(replacement.setLastModified(part.lastModified()))
        assertTrue(replacement.renameTo(part))
        assertFalse(replaced.discard())
        val newer = checkNotNull(offer(inbox = false))
        assertTrue(part.setLastModified(System.currentTimeMillis() - 86_401_000))
        assertNull(offer(inbox = false))
        assertFalse(newer.discard())
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w360dp-h720dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class CheckpointReviewTest {
    @get:Rule val rule = createComposeRule()

    @Test fun aBackgroundFailureOffersOneExplicitDecisionAndNeverResends() {
        val feed = InboxFeedback()
        val job = InboxProgress("Laptop", feed)
        val meta = FileMetadata("private.bin", RESUME_MIN)
        val calls = AtomicInteger()
        val part = ResumeCheckpoint(meta.name, 1L shl 20) { calls.incrementAndGet(); true }
        job.begin(Manifest(null, 1, 0, listOf(meta)))
        val notice = checkNotNull(job.finish(DownloadSpace(part)))
        assertFalse(feed.finish(notice))
        assertEquals(R.string.storage_low, notice.problemId)
        assertFalse(notice.problem!!.contains(meta.name))
        feed.foreground = true
        rule.setContent { BridgeTheme { InboxOverlay(feed = feed) } }
        rule.onNodeWithText("释放 ", substring = true).performClick()
        rule.onNodeWithText(meta.name, substring = true).assertIsDisplayed()
        rule.mainClock.advanceTimeBy(31_000)
        rule.onNodeWithText(tr(R.string.cancel)).performClick()
        assertEquals(0, calls.get())
        rule.onNodeWithText("释放 ", substring = true).performClick()
        rule.onNodeWithText(tr(R.string.discard_checkpoint)).performClick()
        rule.waitUntil(5000) { feed.notice.value?.problemId == R.string.checkpoint_cleared_inbox }
        rule.onNodeWithText(tr(R.string.checkpoint_cleared_inbox)).assertIsDisplayed()
        rule.onNodeWithText("释放 ", substring = true).assertDoesNotExist()
        assertEquals(1, calls.get())
        assertEquals(0, feed.notice.value?.saved)
    }
}
