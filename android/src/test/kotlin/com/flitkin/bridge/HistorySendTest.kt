package com.flitkin.bridge

import android.app.Application
import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.MediaStore.MediaColumns
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowContentResolver

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h760dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class HistorySendTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val resolver = app.contentResolver
    private val history = TransferHistory.get(app)
    private val peer = Computer("a1".repeat(32), "Office")
    private val original = "original".encodeToByteArray()
    private val digest = Base64.getEncoder().encodeToString(MessageDigest.getInstance("SHA-256").digest(original))
    private val received = TransferRecord("content://receipts.test/letter.txt", "letter.txt", "Studio", original.size.toLong(), 3, digest = digest)
    private val download = received.copy(uri = "content://receipts.test/tree/books/document/report.pdf",
        name = "report.pdf", completedAt = 2, downloadKey = "receipt")
    private val sent = received.copy(name = "sent.txt", completedAt = 1, sent = true)
    @Volatile private var readable = true
    @Volatile private var current = original
    private var directory = Inbox.directory

    @Before fun installProvider() {
        val provider = object : ContentProvider() {
            override fun onCreate() = true
            override fun query(uri: Uri, columns: Array<out String>?, selection: String?,
                               args: Array<out String>?, order: String?): MatrixCursor {
                if (!readable) throw SecurityException("revoked")
                val fields = mapOf(MediaColumns.DISPLAY_NAME to uri.lastPathSegment, MediaColumns.SIZE to current.size,
                    MediaColumns.MIME_TYPE to getType(uri), MediaColumns.RELATIVE_PATH to directory)
                return MatrixCursor(checkNotNull(columns)).apply { addRow(columns.map { fields.getValue(it) }) }
            }
            override fun getType(uri: Uri) = fileMime(uri.lastPathSegment.orEmpty())
            override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
                check(mode == "r")
                val (read, write) = ParcelFileDescriptor.createPipe()
                write.close()
                return read
            }
            override fun insert(uri: Uri, values: ContentValues?) = error("no writes")
            override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?) = error("no writes")
            override fun delete(uri: Uri, where: String?, args: Array<out String>?) = error("no writes")
        }
        provider.attachInfo(app, ProviderInfo().apply { authority = "receipts.test" })
        ShadowContentResolver.registerProviderInternal("receipts.test", provider)
        for (row in listOf(received, download)) shadowOf(resolver).registerInputStreamSupplier(row.receivedFile.location) {
            if (!readable) throw SecurityException("revoked")
            current.inputStream()
        }
    }

    @After fun cleanUp() {
        Computers.remove(app, peer.pin)
        Bridge.stopped()
        history.remove(runBlocking { history.files().first().orEmpty() })
    }

    private fun showHistory() {
        history.recordAll(listOf(received, download, sent))
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, peer.pin, peer.name, TailRoute("100.64.0.5"), true)
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING) }
        val state = Bridge.state.value
        rule.setContent {
            BridgeScreen(state, false, false, true, true, true, 0, RunMode.RESIDENT,
                {}, {}, {}, {}, {}, {}, {}, prepareIdentity = { true })
        }
        rule.onNodeWithContentDescription(tr(R.string.transfer_history)).performClick()
        waitFor(received.name)
    }

    private fun waitFor(text: String, description: Boolean = false) {
        val matcher = if (description) hasContentDescription(text) else hasText(text)
        rule.waitUntil(matcher.description, 5000) { rule.onAllNodes(matcher).fetchSemanticsNodes().isNotEmpty() }
    }

    @Test fun localDownloadOpensAnUnaddressedDraftAlongsideSystemShare() {
        showHistory()
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, download.name)).performClick()
        rule.onNodeWithText(tr(R.string.share)).assertHasClickAction()
        rule.onNodeWithText(tr(R.string.history_send_to)).performClick()
        waitFor(tr(R.string.remove_named, download.name), description = true)
        rule.onNodeWithContentDescription(tr(R.string.remove_named, received.name)).assertDoesNotExist()
        rule.onNodeWithText(peer.name).performScrollTo().assertIsOff().performClick()
        rule.onNodeWithText(tr(R.string.send_to_device, peer.name)).assertIsDisplayed().assertIsEnabled()
        assertNull(Outbox.state.value)
        assertNull(shadowOf(app).peekNextStartedActivity())
    }

    @Test @Config(qualifiers = "zh-rCN-w320dp-h690dp-mdpi", fontScale = 1.5f)
    fun mixedSelectionNeverSilentlyDropsASentReceipt() {
        showHistory()
        rule.onNodeWithText(sent.name).performClick()
        rule.onNodeWithText(tr(R.string.sent_explanation)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.history_send_to)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(received.name).performSemanticsAction(SemanticsActions.OnLongClick)
        rule.onNodeWithText(tr(R.string.select_all)).performClick()
        val action = rule.onNodeWithText(tr(R.string.history_send_to))
        action.assertIsDisplayed().performClick()
        waitFor(tr(R.string.history_received_only))
        rule.onNodeWithText(tr(R.string.new_transfer)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.close)).performClick()
        rule.onNodeWithText(sent.name).performScrollTo().performClick()
        action.assertIsDisplayed().performClick()
        for (row in listOf(received, download)) waitFor(tr(R.string.remove_named, row.name), description = true)
        rule.onNodeWithContentDescription(tr(R.string.remove_named, sent.name)).assertDoesNotExist()
        rule.onNodeWithText(peer.name).performScrollTo().assertIsDisplayed().assertIsOff()
        assertNull(Outbox.state.value)
    }

    @Test fun receiptOffersANewSelectionWithoutReusingTheOriginalSourceOrTarget() {
        showHistory()
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, sent.name)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.history_send_to)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.history_choose_again)).performClick()
        waitFor(tr(R.string.new_transfer))
        rule.onNodeWithText(tr(R.string.photos_videos)).assertIsDisplayed().assertIsEnabled()
        rule.onNodeWithContentDescription(tr(R.string.remove_named, sent.name)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.send_to_device, peer.name)).assertDoesNotExist()
        assertNull(Outbox.state.value)
    }

    @Test fun changeAfterOpeningTheMenuStopsBeforeTheChooser() {
        showHistory()
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, received.name)).performClick()
        current = "modified".encodeToByteArray()
        rule.onNodeWithText(tr(R.string.history_send_to)).performClick()
        waitFor(tr(R.string.history_unavailable))
        rule.onNodeWithText(tr(R.string.new_transfer)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.close)).performClick()
        rule.onNodeWithText(received.name).assertIsDisplayed()
        assertNull(Outbox.state.value)
    }

    @Test fun receiptAndSelectionAreCheckedAcrossIndependentProviderOpens() {
        fun select(file: TransferRecord) = runBlocking { file.forwardDocument(resolver) }
        val doc = select(download)
        assertFalse(doc.persistable)
        val metadata = doc.review(resolver)
        assertArrayEquals(original, doc.openVerified(resolver, metadata).use { it.readBytes() })
        current = "modified".encodeToByteArray()
        assertThrows(SourceChanged::class.java) { doc.openVerified(resolver, metadata).use { it.read() } }
        assertThrows(SourceChanged::class.java) { select(download) }
        current = original
        for (row in listOf(sent, received.copy(name = "renamed.txt"), received.copy(size = 1),
            received.copy(uri = "file:///letter.txt"), received.copy(uri = "content://$videoAuthority/mock"))) {
            assertThrows(SourceChanged::class.java) { select(row) }
        }
        directory = "other/"
        assertThrows(SourceChanged::class.java) { select(received) }
        readable = false
        assertThrows(SourceChanged::class.java) { select(download) }
        assertThrows(SourceChanged::class.java) { doc.openVerified(resolver, metadata) }
    }
}
