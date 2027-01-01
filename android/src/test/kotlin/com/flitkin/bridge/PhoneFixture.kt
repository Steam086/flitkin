package com.flitkin.bridge

import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.InetSocketAddress
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import org.junit.Assert.*

internal class PhoneFixture(
    private val server: SSLServerSocket, private val invite: Invitation
) {
    private val saved = Computer(invite.pin, "Test desktop")
    val key = ByteArray(32) { (it + 1).toByte() }

    private fun request(kind: Int, extended: Boolean = false, block: (DataInputStream, DataOutputStream) -> Unit) {
        (server.accept() as SSLSocket).use { socket ->
            socket.soTimeout = if (extended) 15_000 else 6000
            socket.enableData()
            socket.startHandshake()
            assertEquals(saved.pin, pinOf(socket.session.peerCertificates.first().encoded))
            val input = DataInputStream(socket.inputStream)
            val output = DataOutputStream(socket.outputStream)
            val request = socket.receiveOpen()
            assertEquals(kind, request.code)
            assertTrue(permitted(saved, false, kind, 0, request.wake))
            if (kind == TAIL_HINT) block(input, output)
            socket.acceptOpen(request, if (extended) allowedCaps(kind, false, inbound = true) else requiredCaps(kind))
            assertEquals(extended, socket.batchWire())
            if (request.wake && extended) {
                assertTrue(socket.screenWire() && socket.searchWire() && socket.mediaWire())
            }
            if (kind == TAIL_HINT) return
            block(input, output)
        }
    }

    fun enroll() = request(ENROLL) { _, out ->
        out.write(key)
        out.write(InetAddress.getByName("2001:db8:1::2").address)
        out.flush()
    }

    fun recoveryProbe() = request(CALLBACK) { _, out ->
        out.write(invite.ip.address)
        out.flush()
    }

    private fun fastBatch() {
        val content = ByteArray(RESUME_MIN.toInt() + 17) { (it % 251).toByte() }
        val offset = CHECKPOINT + 777
        request(TAIL_UPLOAD, true) { input, output ->
            repeat(2) { i ->
                val header = readManifest(input, output, firstKind = input.offerKind())
                assertEquals(i, header.index)
                assertEquals(2, header.count)
                val token = input.token()
                val name = header.files.first().name
                if (i == 0) {
                    val digest = readPayload(input, output, 0, ByteArrayOutputStream()) {}
                    sendReceipt(output, digest, name)
                } else {
                    output.writeByte(1)
                    output.writeLong(offset.toLong())
                    output.flush()
                    val hash = java.security.MessageDigest.getInstance("SHA-256")
                    val proof = readPrefix(content.inputStream(), ByteArray(17001), hash, offset.toLong(), true) {}
                    assertArrayEquals(proof, ByteArray(proof.size).also(input::readFully))
                    output.writeByte(1)
                    output.flush()
                    val tail = ByteArray(content.size - offset).also(input::readFully)
                    assertArrayEquals(content.copyOfRange(offset, content.size), tail)
                    val digest = hash.digest(tail)
                    assertArrayEquals(digest, ByteArray(32).also(input::readFully))
                    SavedReceipts.remember(saved.pin, Proof(token, digest), "confirmed.bin")
                }
            }
        }
        request(TAIL_UPLOAD, true) { input, output ->
            assertEquals(OFFER_RECEIPT, input.offerKind())
            SavedReceipts.answer(saved.pin, input, output)
        }
        request(TAIL_STANDBY, true) { input, output ->
            output.standby(OFFER, TAIL_UPLOAD)
            assertEquals(StandbyFrame(ACCEPT, TAIL_UPLOAD), input.standbyFrame())
            val files = listOf(FileMetadata("resume.bin", content.size.toLong()), FileMetadata("end.bin", 0))
            val id = java.util.UUID.randomUUID()
            files.forEachIndexed { i, file ->
                val source = if (i == 0) content.inputStream() else byteArrayOf().inputStream()
                var first = true
                assertEquals(file.name, sendDocument(input, output, source, file.name, file.size,
                    manifest = Manifest(id, 2, i, files), extended = true, resume = i == 0) {
                    if (first) assertEquals(if (i == 0) offset.toLong() else 0L, it)
                    first = false
                })
            }
        }
    }

    fun run() {
        DatagramSocket(null).use { udp ->
            udp.bind(InetSocketAddress(27483))
            udp.soTimeout = 8000
            enroll()
            val packet = DatagramPacket(ByteArray(53), 53)
            do {
                packet.length = 53
                udp.receive(packet)
            } while (packet.address != invite.ip || packet.length != 52)
            val query = packet.data.copyOf(52)
            assertSame(key, findKey(query, listOf(key)))
            val reply = addressReply(key, query, invite.ip, null)
            udp.send(DatagramPacket(reply, reply.size, packet.address, packet.port))
        }
        request(CONTROL) { input, output ->
            fun heartbeat() {
                output.status(STATE_TAIL_HINTS, invite.ip.address)
            }
            heartbeat()
            enroll()
            request(TAIL_HINT) { hints, _ ->
                assertEquals("100.64.0.9", readTailHint(hints))
            }
            repeat(2) {
                assertEquals(StandbyFrame(PING), input.standbyFrame())
                heartbeat()
            }
        }
        request(0) { _, output ->
            output.write(invite.ip.address)
            output.flush()
            enroll()
        }
        val sessions = Sessions()
        val gate = ReceiveGate(sessions) { 0 }
        val temporary = saved.copy(expires = System.currentTimeMillis() + 60_000)
        var prompts = 0
        repeat(3) { index ->
            request(TAIL_UPLOAD) { input, output ->
                val offer = readManifest(input, output, firstKind = input.offerKind())
                assertEquals(if (index < 2) 2 else 1, offer.count)
                sessions.attach(input, saved.pin) { true }
                val batch = gate.approve(input, temporary, offer, { req ->
                    prompts++
                    req.answer.offer(req.files.size == if (index == 0) 2 else 1)
                }) {}
                assertEquals(if (index < 2) 1 else 2, prompts)
                val (name, size) = batch.files[batch.index]
                assertEquals("测试照片.bin", name)
                val expected = if (index == 1) ByteArray(700001) { (it % 251).toByte() } else byteArrayOf()
                assertEquals(expected.size.toLong(), size)
                val stream = ByteArrayOutputStream()
                val digest = readPayload(input, output, size, stream) {}
                assertArrayEquals(expected, stream.toByteArray())
                gate.saved(temporary, batch)
                sessions.detach(input)
                if (index != 2) sendReceipt(output, digest, if (index == 0) name else "测试照片 (1).bin")
            }
        }
        fastBatch()
        val id = java.util.UUID.randomUUID()
        val items = listOf(FileMetadata("来自手机.txt", 0), FileMetadata("来自手机.txt", 360000))
        repeat(3) { index ->
            if (index == 1) {
                request(CONTROL) { _, output ->
                    output.status(STATE_PASSIVE, invite.ip.address)
                    enroll()
                }
            }
            if (index == 1) request(TAIL_STANDBY, extended = true) { input, output ->
                output.standby(SCREEN, Outbox.SCREEN_SLEEP)
                output.standby(SCREEN, Outbox.SCREEN_ACTIVE)
                output.flush()
                assertEquals(StandbyFrame(SCREEN_ACK, Outbox.SCREEN_ACTIVE), input.standbyFrame())
                output.standby(SCREEN, Outbox.SCREEN_SLEEP)
                output.flush()
            }
            request(TAIL_STANDBY) { input, output ->
                if (index == 1) {
                    assertEquals(StandbyFrame(PING), input.standbyFrame())
                    output.status(0)
                    output.standby(PONG)
                    output.standby(PING)
                }
                output.standby(OFFER, TAIL_UPLOAD)
                if (index == 1) assertEquals(StandbyFrame(PONG), input.standbyFrame())
                assertEquals(StandbyFrame(ACCEPT, TAIL_UPLOAD), input.standbyFrame())
                if (index == 2) {
                    sendClipboardFixture(input, output)
                    return@request
                }
                val data = "手机".repeat(index * 60000).encodeToByteArray()
                val actual = sendDocument(input, output, data.inputStream(), "来自手机.txt", data.size.toLong(),
                    manifest = Manifest(id, 2, index, items)) {}
                assertEquals(if (index == 0) "来自手机.txt" else "来自手机 (1).txt", actual)
            }
        }
        var item: FolderItem? = null
        repeat(3) { index ->
            request(TAIL_STANDBY) { input, output ->
                output.standby(OFFER, TAIL_BROWSE)
                output.flush()
                assertEquals(StandbyFrame(ACCEPT, TAIL_BROWSE), input.standbyFrame())
                if (index < 2) {
                    FolderCall(saved, item?.id.orEmpty()).sendRequest(output)
                    assertEquals(2, input.read())
                    item = readFolderPage(input, HistoryValue.LAN.stored, roots = index == 0).items.single()
                    assertEquals(if (index == 0) "手机共享" else "测试照片.bin", item?.name)
                } else {
                    val call = FolderCall(saved, file = item)
                    call.sendRequest(output)
                    assertEquals(1, input.read())
                    call.validate(readManifest(input, output))
                    val digest = readPayload(input, output, 0, ByteArrayOutputStream()) {}
                    sendReceipt(output, digest, "测试照片.bin")
                }
            }
        }
        val treeSteps = listOf(0, 7, 8, 0, 7, 8, 3)
        for (step in (0..6) + treeSteps) {
            request(FOLDER_CHANNEL, extended = step == 6) { input, output ->
                folderFixture(input, output, step, extended = step == 6)
            }
        }
    }
}

internal fun folderFixture(input: DataInputStream, output: DataOutputStream, step: Int, extended: Boolean = false) {
    val op = input.readUnsignedByte()
    val id = ByteArray(input.readUnsignedByte()).also(input::readFully).decodeToString()
    assertEquals(0, input.readInt())
    assertEquals(listOf("", "root", "item", "item", "root", "root", "large", "root", "album")[step], id)
    assertEquals(listOf(0, 0, 2, 1, MAKE_DIR, PUT_FILE, RESUME_GET, 0, 0)[step], op)
    val data = "%PDF-1.7\nphone".encodeToByteArray()
    val file = FolderItem("item", "手机共享.pdf", data.size.toLong(), 42)
    when (step) {
        0 -> writePage(output, listOf(FolderItem("root", "文档", -1, 0, FolderAccess.ADD)), false, roots = true)
        1, 8 -> writePage(output, listOf(file), false)
        7 -> writePage(output, listOf(FolderItem("album", "资料", -1, 37)), false)
        4 -> {
            assertEquals("新目录", ByteArray(input.readUnsignedByte()).also(input::readFully).decodeToString())
            output.writeByte(MAKE_DIR)
            output.flush()
        }
        5 -> {
            output.writeByte(PUT_FILE)
            output.flush()
            val meta = readManifest(input, output, folderUpload = true).files.single()
            if (extended) input.token()
            assertEquals(FileMetadata("resume-up.bin", RESUME_MIN), meta)
            val skip = 123455
            output.writeByte(1)
            output.writeLong(skip.toLong())
            output.flush()
            val received = ByteArray(RESUME_MIN.toInt()) { if (it < skip) 17 else 0 }
            if (extended) {
                val proof = ByteArray(32).also(input::readFully)
                assertArrayEquals(java.security.MessageDigest.getInstance("SHA-256").digest(received.copyOf(skip)), proof)
                output.writeByte(1)
                output.flush()
            }
            input.readFully(received, skip, received.size - skip)
            assertTrue(received.all { it.toInt() == 17 })
            val digest = java.security.MessageDigest.getInstance("SHA-256").digest(received)
            assertArrayEquals(digest, ByteArray(32).also(input::readFully))
            sendReceipt(output, digest, meta.name)
        }
        6 -> {
            output.writeByte(1)
            output.flush()
            assertEquals(1, input.read())
            val body = ByteArray(RESUME_MIN.toInt()) { 33 }
            var first = -1L
            val actual = sendDocument(input, output, body.inputStream(), "resume-down.bin", RESUME_MIN, resume = true, extended = extended, download = true) {
                if (first < 0) first = it
            }
            assertEquals(765432L, first)
            assertEquals("resume-down.bin", actual)
        }
        else -> {
            output.writeByte(1)
            output.flush()
            assertEquals(1, input.read())
            assertEquals(file.name, sendDocument(input, output, data.inputStream(), file.name, file.size) {})
        }
    }
}

internal fun sendClipboardFixture(input: DataInputStream, output: DataOutputStream) {
    val draft = SendDraft()
    draft.paste("  剪贴板 🌙\r\n第二行  ")
    val batch = checkNotNull(draft.batch(Computer("test", "电脑")))
    val text = batch.file as SendSource.Text
    assertTrue(sendDocument(input, output, text.open(), text.metadata.name,
        text.metadata.size, clipboard = batch.clipboard) {}.isEmpty())
}
