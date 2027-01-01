package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.security.MessageDigest
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class SendDraftTest {
    private val computer = Computer("paired-pin", "电脑")

    @Test fun leavingProtectsBothTabsAndTextDeliveryKeepsTheFileSelection() {
        val draft = SendDraft()
        assertNull(draft.lossOnExit())
        draft.documents = listOf(SendSource.Document(android.net.Uri.parse("content://picker.test/report.pdf")))
        assertEquals(DraftLoss.Files, draft.lossOnExit())
        assertNull(draft.lossOnExit(consumingFiles = true))
        draft.paste("草稿")
        assertEquals(DraftLoss.Both, draft.lossOnExit())
        assertEquals(DraftLoss.Text, draft.lossOnExit(consumingFiles = true))
        val selection = draft.documents
        draft.pending = "text-batch"
        assertTrue(draft.resumeFiles())
        assertNull(draft.pending)
        assertEquals(SendKind.File, draft.kind)
        assertSame(selection, draft.documents)
        assertEquals("", draft.input.text)
        assertEquals(DraftLoss.Files, draft.lossOnExit())
        draft.documents = emptyList()
        assertFalse(draft.resumeFiles())
        draft.paste("草稿")
        assertEquals(DraftLoss.Text, draft.lossOnExit())
    }

    @Test fun toolbarAndDeviceShortcutBothStartWithFiles() {
        assertEquals(SendKind.File, SendDraft().kind)
        assertEquals(SendKind.File, SendDraft(computer).kind)
    }

    @Test fun emptyOrNonTextClipboardLeavesExistingInputAlone() {
        val draft = SendDraft(computer)
        draft.paste(null)
        assertEquals(SendKind.Text, draft.kind)
        assertNotNull(draft.error)
        assertFalse(draft.canSend)
        assertNull(draft.batch(computer))
        draft.edit(TextFieldValue(" \n\t"))
        assertNull(draft.error)
        assertNull(draft.batch(computer))
        val prior = TextFieldValue("内容", TextRange(1))
        draft.edit(prior)
        draft.paste("   ")
        assertEquals(prior, draft.input)
        assertNotNull(draft.error)
    }

    @Test fun pasteReplacesSelectionAndContinuesAtTheCursor() {
        val draft = SendDraft()
        draft.edit(TextFieldValue("abcde", TextRange(4, 1)))
        draft.paste("🌙")
        assertEquals(TextRange(3), draft.input.selection)
        draft.paste("\n中文")
        assertEquals("a🌙\n中文e", draft.input.text)
        draft.kind = SendKind.File
        assertNull(draft.batch(computer))
        draft.kind = SendKind.Text
        assertTrue(draft.canSend)
        assertEquals("a🌙\n中文e", draft.input.text)
        draft.edit(TextFieldValue())
        assertNull(draft.batch(computer))
    }

    @Test fun editedTextReachesThePinnedDeviceAsOneCompleteUtf8File() {
        val draft = SendDraft()
        draft.clipboard = false
        draft.paste("原文")
        val text = "  首行\r\n" + "中文 🌙\t".repeat(3000) + "\n  "
        draft.edit(TextFieldValue(text))
        val batch = checkNotNull(draft.batch(computer))
        draft.edit(TextFieldValue())
        assertFalse(batch.clipboard)
        assertSame(computer, batch.computer)
        val file = batch.files.single() as SendSource.Text
        val bytes = text.encodeToByteArray()
        assertEquals(FileMetadata("分享文本.txt", bytes.size.toLong()), file.metadata)
        val receipt = ByteArrayOutputStream()
        receipt.write(1)
        sendReceipt(DataOutputStream(receipt), MessageDigest.getInstance("SHA-256").digest(bytes), "分享文本 (1).txt")
        val wire = ByteArrayOutputStream()
        val name = sendDocument(DataInputStream(receipt.toByteArray().inputStream()), DataOutputStream(wire),
            file.open(), file.metadata.name, file.metadata.size) {}
        assertEquals("分享文本 (1).txt", name)
        val incoming = DataInputStream(wire.toByteArray().inputStream())
        val reply = DataOutputStream(ByteArrayOutputStream())
        assertEquals(file.metadata, readMetadata(incoming, reply))
        val received = ByteArrayOutputStream()
        readPayload(incoming, reply, file.metadata.size, received) {}
        assertArrayEquals(bytes, received.toByteArray())
    }

    @Test fun clipboardIsAnExplicitSingleTextOfferToAComputer() {
        val draft = SendDraft()
        draft.paste("会议记录 🌙")
        val phone = computer.copy(phoneAddress = "192.168.1.2")
        assertNull(draft.batch(phone))
        assertTrue(checkNotNull(draft.batch(computer)).clipboard)
        draft.pending = "in-flight"
        assertNull(draft.batch(computer))
        draft.pending = null
        draft.paste("文".repeat(350000))
        assertNull(draft.batch(computer))
        assertNotNull(draft.error)
        draft.clipboard = false
        assertFalse(checkNotNull(draft.batch(phone)).clipboard)
        assertFalse(SendBatch(computer, listOf(SendSource.Text("分享"))).clipboard)
    }

    @Test fun clipboardWaitsForPermissionAndRequiresExactReceipt() {
        val text = "  中文 🌙\r\n"
        val body = text.encodeToByteArray()
        val digest = MessageDigest.getInstance("SHA-256").digest(body)
        val wire = ByteArrayOutputStream()
        fun send(reply: ByteArray): String {
            wire.reset()
            return sendDocument(DataInputStream(reply.inputStream()), DataOutputStream(wire),
                body.inputStream(), "not-a-file", body.size.toLong(), clipboard = true) {}
        }
        assertThrows(ClipboardFailure::class.java) { send(byteArrayOf(2)) }
        assertEquals(7, wire.size())
        assertThrows(java.io.IOException::class.java) { send(byteArrayOf()) }
        assertEquals(7, wire.size())
        assertThrows(ClipboardFailure::class.java) { send(byteArrayOf(1, 0)) }
        for (reply in listOf(byteArrayOf(1), byteArrayOf(1, 1) + ByteArray(32))) {
            assertTrue(assertThrows(MissingReceipt::class.java) { send(reply) }.clipboard)
        }
        assertEquals("", send(byteArrayOf(1, 1) + digest))
        val input = DataInputStream(wire.toByteArray().inputStream())
        assertEquals(OFFER_TEXT, input.offerKind())
        assertEquals(body.size, input.readInt())
        assertArrayEquals(body + digest, input.readBytes())
    }
}
