package com.flitkin.bridge

import android.content.ClipData
import android.content.Intent
import android.net.Uri
import androidx.test.core.app.ApplicationProvider
import java.io.IOException
import java.net.InetAddress
import java.net.Socket
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class ShareBoundaryTest {
    @Test fun metadataAndBatchBoundaries() {
        val name = "界".repeat(73) + "x"
        val limit = 64L shl 30
        assertEquals(name, FileMetadata(name, limit).normalized().name)
        assertThrows(IOException::class.java) { FileMetadata(name + "x", limit).normalized() }
        assertThrows(IllegalArgumentException::class.java) { FileMetadata(name, limit + 1).normalized() }
        for (count in listOf(9999, 10000, 10001)) {
            val batch = Manifest(java.util.UUID.randomUUID(), count, 0, List(count) { FileMetadata("a", 1) })
            if (count > 10000) assertThrows(IllegalArgumentException::class.java) { batch.header() }
            else assertTrue(batch.header().isNotEmpty())
        }
    }

    @Test fun deviceLabelsKeepWholeCodePoints() {
        for (limit in listOf(16, 64)) {
            val prefix = "a".repeat(limit - 1)
            assertEquals(prefix, (prefix + "😀").takeUtf16(limit))
            val exact = prefix.dropLast(1) + "😀"
            assertEquals(exact, (exact + "b").takeUtf16(limit))
            assertEquals("e\u0301", "e\u0301".takeUtf16(limit))
        }
    }

    @Test fun announcementCapsOnlyEligiblePhones() {
        for (n in listOf(31, 32, 33)) {
            val phones = List(n) { Computer("p$it", "Phone $it", "192.168.1.2") }
            val devices = listOf(Computer("pc", "Desktop"), Computer("expired", "Old", "192.168.1.3", expires = 1)) + phones
            assertEquals(phones.take(32), announcementPeers(devices))
        }
    }

    @Test fun textReadersKeepUnicodeAcrossPreviewAndChunkBoundaries() {
        val prefix = "a".repeat(159)
        val value = prefix + "🙂" + "字".repeat(8191 - 161) + "📎".repeat(9000) + "\n"
        val source = SendSource.Text(value)
        val expected = value.encodeToByteArray()
        assertEquals(prefix, source.preview)
        assertEquals(expected.size.toLong(), source.metadata.size)
        val one = source.open()
        assertEquals(0, one.read(ByteArray(0)))
        assertEquals('a'.code, one.read())
        assertArrayEquals(expected, source.open().use { it.readBytes() })
        assertArrayEquals(expected.copyOfRange(1, expected.size), one.use { it.readBytes() })
        assertEquals(-1, one.read())
        assertEquals(0, one.read(ByteArray(0)))
    }

    @Test fun oversizedTextNeverReplacesDraftOrBecomesAPartialShare() {
        val text = "b".repeat(MAX_INLINE_TEXT_UNITS + 1)
        val draft = SendDraft()
        draft.paste("keep")
        draft.paste(text)
        assertEquals("keep", draft.input.text)
        assertEquals(tr(R.string.inline_text_limit), draft.error?.render())
        draft.edit(androidx.compose.ui.text.input.TextFieldValue(text))
        assertEquals("keep", draft.input.text)
        val intent = Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, text)
        assertThrows(InlineTextTooLong::class.java) { intent.sharedFiles() }
        val limit = text.dropLast(1)
        val item = intent.putExtra(Intent.EXTRA_TEXT, limit).sharedFiles().single() as SendSource.Text
        assertEquals(MAX_INLINE_TEXT_UNITS.toLong(), item.metadata.size)
    }

    @Test fun ownReadOnlyProvidersNeverBecomeExternalSendSources() {
        val document = Uri.parse("content://documents.example/report.pdf")
        for (authority in listOf(trayAuthority, videoAuthority)) {
            for (prefix in listOf("", "10@", "10%40")) {
                val own = Uri.parse("content://$prefix$authority/1/photo.jpg")
                val share = Intent(Intent.ACTION_SEND).putExtra(Intent.EXTRA_STREAM, own)
                assertTrue(share.sharedFiles().isEmpty())
                val clip = Intent(Intent.ACTION_SEND_MULTIPLE).apply {
                    clipData = ClipData.newRawUri("file", document).apply { addItem(ClipData.Item(own)) }
                }
                assertTrue(clip.sharedFiles().isEmpty())
                assertNull(listOf(document, own).pickedDocuments(persistable = true))
            }
        }
        assertNull(listOf(Uri.parse("file:///tmp/report.pdf")).pickedDocuments())
        assertEquals(document, checkNotNull(listOf(document).pickedDocuments()).single().uri)
        assertNull(List(MAX_BATCH_FILES + 1) { document }.pickedDocuments())
    }

    @Test fun overlayHintRequiresTheMatchingSession() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        val original = "c".repeat(64)
        val other = "d".repeat(64)
        val hint = "100.64.0.5"
        val socket = Socket()
        try {
            Computers.savePair(app, original, "Test", false, InetAddress.getLoopbackAddress(), null, true)
            assertTrue(Computers.sessions.attach(socket, other) { true })
            assertThrows(IOException::class.java) { Computers.learnTail(app, socket, original, hint) }
            assertNull(Computers.all.value.single { it.pin == original }.tailHint)
            Computers.sessions.detach(socket)
            assertTrue(Computers.sessions.attach(socket, original) { true })
            Computers.learnTail(app, socket, original, hint)
            assertEquals(hint, Computers.all.value.single { it.pin == original }.tailHint)
        } finally {
            Computers.sessions.detach(socket)
            socket.close()
            if (Computers.all.value.any { it.pin == original }) Computers.remove(app, original)
        }
    }
}
