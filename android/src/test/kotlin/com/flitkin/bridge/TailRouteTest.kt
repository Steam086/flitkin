package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.ConscryptMode
import java.io.*
import java.net.InetAddress
import java.net.Socket
import java.net.SocketTimeoutException
import java.net.UnknownHostException
import java.security.KeyFactory
import java.security.KeyStore
import java.security.cert.CertificateFactory
import java.security.spec.PKCS8EncodedKeySpec
import java.util.concurrent.CountDownLatch
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicLong
import javax.net.ssl.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Assume.assumeNotNull
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class TailRouteTest {
    @Test fun automaticAddressesAreOptionalAndScoped() {
        val pending = TailRoute("", automatic = true, receive = true)
        assertFalse(pending.resolve(null).enabled)
        val active = pending.resolve("100.64.0.7")
        assertTrue(active.enabled && active.receive && !active.cellular)
        assertEquals("", active.storedHost)
        assertEquals("100.64.0.9", active.resolve("100.64.0.9").host)
        val manual = TailRoute("pc.example.ts.net")
        assertEquals(manual, manual.resolve("100.64.0.9"))
        assertFalse(active.copy(mode = RouteMode.LAN).resolve("100.64.0.8").enabled)
    }

    @Test fun acceptOnlyBinaryTailnetAddresses() {
        fun parse(bytes: ByteArray) = readTailHint(DataInputStream(bytes.inputStream()))
        for (ip in listOf("100.64.0.9", "fd7a:115c:a1e0::1")) {
            val address = InetAddress.getByName(ip)
            assertEquals(address.hostAddress, parse(byteArrayOf(address.address.size.toByte()) + address.address))
        }
        for (invalid in listOf(byteArrayOf(4, 1), byteArrayOf(5), byteArrayOf(4, 127, 0, 0, 1),
            byteArrayOf(4, 10, 0, 0, 1), byteArrayOf(16) + ByteArray(16))) {
            assertThrows(IOException::class.java) { parse(invalid) }
        }
    }

    @Test fun endpoints() {
        for (host in listOf("100.64.0.1", "100.127.255.254", "fd7a:115c:a1e0::12", "pc.example.ts.net"))
            assertTrue(host, tailHost(host))
        for (host in listOf("100.63.0.1", "100.128.0.1", "::1", "fd7a:115c:a1e1::12", "example.ts.net",
            "pc.example.ts.net.evil", "a..ts.net", "localhost", "http://pc.example.ts.net", "192.168.1.10"))
            assertFalse(host, tailHost(host))
    }

    @Test fun mobileIsOptInAndVpnRequired() {
        assertFalse(allowedNetwork(false, true, false, true))
        assertFalse(allowedNetwork(true, false, false, false))
        assertFalse(allowedNetwork(true, true, true, false))
        assertTrue(allowedNetwork(true, false, true, true))
        assertTrue(allowedNetwork(true, true, false, false))
    }

    @Test fun standbyAndSelection() {
        val pc = Computer("pin", "PC", route = TailRoute("100.64.0.1"))
        val state = BridgeState(Phase.WAITING, tailConfigured = true)
        fun status(peer: Computer, pins: Set<String> = emptySet()) = state.peerStatuses(listOf(peer), pins).single()
        assertTrue(status(pc).canSend)
        assertFalse(status(pc).online)
        assertNull(status(pc).connectedVia)
        val online = state.copy(online = setOf(pc.pin)).peerStatuses(listOf(pc), emptySet()).single()
        assertEquals("Tailscale", online.via)
        assertEquals(HistoryValue.LAN.stored, online.connectedVia)
        assertEquals("Tailscale", state.copy(tailOnline = setOf(pc.pin))
            .peerStatuses(listOf(pc), emptySet()).single().connectedVia)
        assertEquals(HistoryValue.LAN.stored, status(pc, setOf(pc.pin)).via)
        assertFalse(status(pc.copy(route = pc.route!!.copy(mode = RouteMode.LAN))).canSend)
        val only = pc.copy(route = pc.route.copy(mode = RouteMode.TAIL))
        assertFalse(permitted(only, false, 2, 0))
        assertEquals("Tailscale", status(only, setOf(pc.pin)).via)
        assertTrue(state.copy(tailOnline = setOf(pc.pin)).disconnected(false).peerStatuses(listOf(pc), emptySet()).single().online)
        val out = ByteArrayOutputStream()
        assertTrue(awaitOffer(DataInputStream(byteArrayOf(16, 0, 0, 16, 0, 0, 19, 0, 1, 1).inputStream()), DataOutputStream(out)))
        assertArrayEquals(byteArrayOf(17, 0, 0, 17, 0, 0), out.toByteArray())
    }

    @Test fun dataProbeFailuresGiveRouteSpecificAdviceAndCancellationIsNotAFailure() {
        val route = TailRoute("office.lab.ts.net")
        fun failure(e: Exception) = runBlocking { checkTailRoute(route) { throw e } as RouteCheck.Failure }
        val pin = SSLHandshakeException("unverified").apply { initCause(SSLPeerUnverifiedException("wrong peer")) }
        for ((error, advice) in listOf(
            pin to R.string.tail_data_identity,
            SSLException("handshake") to R.string.tail_secure_failed,
            UnknownHostException() to R.string.check_magicdns,
            SocketTimeoutException() to R.string.check_tail_port,
            TailConnectionFailure(R.string.check_vpn) to R.string.check_vpn,
            TailConnectionFailure(R.string.tail_mobile_blocked) to R.string.tail_mobile_blocked
        )) {
            val check = failure(error)
            assertEquals(route, check.route)
            assertEquals(tr(advice), check.message)
        }
        assertThrows(CancellationException::class.java) { failure(CancellationException()) }
    }

    @Test fun diagnosticsCompatibilityAndBounds() {
        val manual = TailRoute("pc.example.ts.net")
        val request = ByteArrayOutputStream()
        assertNull(requestDetails(DataInputStream(byteArrayOf().inputStream()), request, manual))
        assertArrayEquals(byteArrayOf(68, 2), request.toByteArray())
        val packet = ByteArrayOutputStream()
        DataOutputStream(packet).apply {
            writeByte(1)
            writeByte(16)
            write(InetAddress.getByName("fd7a:115c:a1e0::1").address)
            write(byteArrayOf(4,100,64,0,9))
            writeInt(4500)
            write(byteArrayOf(0,0,2))
        }
        val data = packet.toByteArray()
        fun parse(bytes: ByteArray) = requestDetails(DataInputStream(bytes.inputStream()), ByteArrayOutputStream(), manual)
        assertEquals("DERP 中继", parse(data)?.path)
        assertEquals(4500, parse(data)?.rttMicros)
        assertThrows(IOException::class.java) { parse(data.copyOf(data.size - 1)) }
        assertThrows(IOException::class.java) { parse(data.clone().apply { this[size-3] = 127 }) }
        assertThrows(IOException::class.java) { parse(byteArrayOf(1,4,10,0,1,2)) }
    }

    @ConscryptMode(ConscryptMode.Mode.OFF)
    @Test fun interop() {
        val path = System.getenv("FLITKIN_TAIL_FIXTURE")
        assumeNotNull(path)
        val root = File(path!!)
        val (tls, desktop) = tailTestTLS(root)
        fun request(op: Int, block: (DataInputStream, DataOutputStream) -> Unit) {
            val port = root.resolve("port").readText().toInt()
            (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket).use {
                it.verifyDesktop(pinOf(desktop.encoded))
                it.openData(op)
                val input = DataInputStream(it.inputStream)
                block(input, DataOutputStream(it.outputStream))
            }
        }
        clipboardExchange(tls, root.resolve("port").readText().toInt(), pinOf(desktop.encoded))
        request(TAIL_PROBE) { input, out ->
            val sample = checkNotNull(requestDetails(input, out, TailRoute("100.64.0.9", automatic = true)))
            assertEquals("100.64.0.17", sample.phoneIP)
            assertEquals("100.64.0.9", sample.desktopIP)
            assertEquals("phone-proxy", sample.phoneNode)
            assertEquals("workstation", sample.desktopNode)
            assertEquals("直连", sample.path)
            assertTrue(sample.rttMicros > 0)
        }
        val port = root.resolve("port").readText().toInt()
        Socket("127.0.0.1", port).use { plain ->
            plain.sendBufferSize = 16 * 1024
            val socket = tls.socketFactory.createSocket(plain, "127.0.0.1", port, true) as SSLSocket
            socket.verifyDesktop(pinOf(desktop.encoded))
            socket.openData(TAIL_UPLOAD)
            val input = DataInputStream(socket.inputStream)
            val out = DataOutputStream(socket.outputStream)
            val cancelled = CountDownLatch(1)
            val attempt = SendAttempt(plain) { cancelled.countDown() }
            val started = CountDownLatch(1)
            val counter = AtomicLong()
            val source = object : InputStream() {
                override fun read() = -1
                override fun read(b: ByteArray, off: Int, len: Int) = len
            }
            val worker = FutureTask {
                assertThrows(IOException::class.java) {
                    sendDocument(input, out, source, "中止.bin", 106862676L, attempt, extended = true, resume = true) { sent ->
                        counter.set(sent)
                        if (sent >= 32 * 1024) started.countDown()
                    }
                }
            }
            Thread(worker).start()
            assertTrue(started.await(3, TimeUnit.SECONDS))
            val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(1500)
            var blocked: Long
            do {
                blocked = counter.get()
                Thread.sleep(150)
                assertTrue("upload never stalled", System.nanoTime() < deadline)
            } while (counter.get() != blocked)
            assertFalse(worker.isDone)
            val start = System.nanoTime()
            attempt.abort()
            worker.get(1, TimeUnit.SECONDS)
            // A blocked writer can wake before the cancellation thread finishes close().
            val remaining = TimeUnit.SECONDS.toNanos(1) - (System.nanoTime() - start)
            assertTrue("socket close did not finish", cancelled.await(remaining, TimeUnit.NANOSECONDS))
            assertTrue(plain.isClosed)
            assertFalse(attempt.digestStarted)
            println("TLS upload cancelled after $blocked bytes in ${(System.nanoTime() - start) / 1_000_000} ms")
        }
        val bytes = ByteArray(600001) { (it % 251).toByte() }
        request(TAIL_UPLOAD) { input, out ->
            assertEquals("来自手机.bin", sendDocument(input, out, bytes.inputStream(), "来自手机.bin", bytes.size.toLong(), extended = true) {})
        }
        request(TAIL_UPLOAD, ::sendClipboardFixture)
        request(TAIL_UPLOAD) { input, out ->
            val shot = root.resolve("published/相片.png").readBytes()
            assertTrue(sendDocument(input, out, shot.inputStream(),
                "shot.png", shot.size.toLong(), clipboard = true, picture = true) {}.isEmpty())
        }
        var lost: Pair<java.util.UUID, ByteArray>? = null
        repeat(2) { index ->
            request(TAIL_STANDBY) { input, out ->
                assertTrue(awaitOffer(input, out))
                out.standby(ACCEPT, TAIL_UPLOAD)
                val (name, size) = readManifest(input, out, firstKind = input.offerKind()).files.single()
                val token = input.token()
                assertEquals("来自桌面.bin", name)
                val stream = ByteArrayOutputStream()
                val digest = readPayload(input, out, size, stream) {}
                assertArrayEquals(bytes, stream.toByteArray())
                if (index == 0) sendReceipt(out, digest, name) else lost = token to digest
            }
        }
        request(TAIL_STANDBY) { input, out ->
            assertTrue(awaitOffer(input, out))
            out.standby(ACCEPT, TAIL_UPLOAD)
            assertEquals(OFFER_RECEIPT, input.offerKind())
            val (token, digest) = checkNotNull(lost)
            assertEquals(token, input.token())
            assertArrayEquals(digest, ByteArray(32).also(input::readFully))
            out.writeByte(0)
            out.flush()
        }

        val peer = Computer(pinOf(desktop.encoded), "desktop")
        fun list(id: String): List<FolderItem> {
            lateinit var page: FolderPage
            request(TAIL_BROWSE) { input, out ->
                FolderCall(peer, id).sendRequest(out)
                assertEquals(2, input.read())
                page = readFolderPage(input, "Tailscale", roots = id.isEmpty())
            }
            return page.items
        }
        val shared = list("").single()
        assertEquals("资料", shared.name)
        assertEquals(FolderAccess.ADD, shared.access)
        val items = list(shared.id)
        assertEquals(setOf("empty", "资料.pdf", "seek.mkv", "相片.png"), items.map { it.name }.toSet())
        (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket).use { socket ->
            socket.verifyDesktop(peer.pin)
            socket.openData(TAIL_BROWSE)
            assertTrue(socket.searchWire() && socket.mediaWire() && socket.treeOp() == STREAM_TREE)
            val input = DataInputStream(socket.inputStream)
            val query = ProviderQuery("?资P", false)
            FolderCall(peer, shared.id, search = query).sendRequest(DataOutputStream(socket.outputStream), PROVIDER_SEARCH)
            assertEquals(PROVIDER_SEARCH, input.read())
            val matches = readProviderMatches(input, query.text)
            assertEquals(4, matches.progress.scanned)
            assertEquals("/资料.pdf", matches.results.rows.single().path)
        }
        for (op in listOf(STREAM_TREE, FIND_CHILD)) {
            (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket).use { socket ->
                socket.verifyDesktop(peer.pin)
                socket.openData(TAIL_BROWSE)
                assertEquals(STREAM_TREE, socket.treeOp())
                val input = DataInputStream(socket.inputStream)
                val rows = mutableListOf<SearchName>()
                val call = if (op == STREAM_TREE) FolderCall(peer, shared.id, tree = { rows.addAll(it) })
                    else FolderCall(peer, shared.id, find = "资料.pdf")
                call.sendRequest(DataOutputStream(socket.outputStream), socket.treeOp())
                assertEquals(op, input.read())
                if (op == STREAM_TREE) {
                    readTree(input, op, {}) { rows.addAll(it) }
                    assertEquals(items.map { it.name }.toSet(), rows.map { it.name }.toSet())
                } else {
                    assertEquals(0, input.readInt())
                    assertEquals(2, input.read())
                    assertEquals("资料.pdf", readFolderPage(input, "Tailscale").items.single().name)
                }
            }
        }
        val movie = items.single { it.name == "seek.mkv" }
        val photo = items.single { it.name == "相片.png" }
        request(TAIL_BROWSE) { input, out ->
            val previews = mutableMapOf<FolderItem, ByteArray?>()
            val batch = ThumbnailBatch(listOf(movie, photo), true) { file, bytes -> previews[file] = bytes }
            FolderCall(peer, shared.id, thumbnails = batch).sendRequest(out)
            assertEquals(THUMBNAILS, input.read())
            batch.read(input) {}
            assertEquals(listOf(movie, photo), previews.keys.toList())
            assertNull(previews[movie])
            val jpeg = checkNotNull(previews[photo])
            assertTrue(jpeg.size in 1..THUMBNAIL_BYTES)
            val image = javax.imageio.ImageIO.read(jpeg.inputStream())
            assertEquals(320, image.width)
            assertEquals(180, image.height)
        }
        (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket).use { socket ->
            socket.verifyDesktop(peer.pin)
            socket.openData(TAIL_BROWSE)
            assertTrue(socket.mediaWire())
            assertTrue(socket.batchWire())
            assertEquals(STREAM_TREE, socket.treeOp())
            val input = DataInputStream(socket.inputStream)
            val slots = mutableListOf<FolderItem>()
            val batch = MediaBatch(listOf(photo, movie), true, MediaVariant.PREVIEW) { file, header, jpeg ->
                slots.add(file)
                if (file == photo) {
                    assertEquals(MediaHeader(MediaStatus.OK, false, 640, 360, 640, 360), header)
                    assertEquals(640, javax.imageio.ImageIO.read(checkNotNull(jpeg).inputStream()).width)
                } else {
                    assertTrue(header.video)
                    assertNotEquals(MediaStatus.OK, header.status)
                    assertNull(jpeg)
                }
            }
            FolderCall(peer, shared.id, thumbnails = batch).sendRequest(DataOutputStream(socket.outputStream))
            assertEquals(MEDIA, input.read())
            batch.read(input) {}
            assertEquals(listOf(photo, movie), slots)
        }
        val paced = root.resolve("stream-port").takeIf { it.exists() }?.readText()?.toInt()
        (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), paced ?: port) as SSLSocket).use { socket ->
            socket.verifyDesktop(peer.pin)
            socket.openData(TAIL_BROWSE, streaming = true)
            val input = DataInputStream(socket.inputStream)
            val output = DataOutputStream(socket.outputStream)
            val buffer = StreamBuffer(movie)
            FolderCall(peer, file = movie, stream = buffer).sendRequest(output)
            assertEquals(STREAM_FILE, input.read())
            val worker = kotlin.concurrent.thread {
                try { buffer.exchange(socket, input, output) {} } catch (_: IOException) { }
            }
            buffer.use {
                val bytes = ByteArray(32)
                val start = System.nanoTime()
                assertEquals(6, it.read(0, 6, bytes))
                val first = System.nanoTime()
                assertEquals("header", String(bytes, 0, 6))
                val chunk = ByteArray(128 * 1024)
                val zeros = ByteArray(chunk.size)
                repeat(384) { n ->
                    assertEquals(chunk.size, it.read((n + 1L) * chunk.size, chunk.size, chunk))
                    assertArrayEquals(zeros, chunk)
                }
                val seek = System.nanoTime()
                assertEquals(5, it.read((5L shl 30) + 11, 32, bytes))
                val end = System.nanoTime()
                println("TLS loopback, ms: first read ${(first-start)/1e6}, 48 MiB ${(seek-first)/1e6}, seek ${(end-seek)/1e6}")
                assertEquals("index", String(bytes, 0, 5))
                assertEquals(6, it.read(0, 6, bytes))
                assertEquals("header", String(bytes, 0, 6))
                if (paced != null) {
                    val times = LongArray(20)
                    val target = ByteArray(32 * 1024)
                    for (i in times.indices) {
                        val base = (i + 1L) shl 26
                        repeat(12 + i % 6) { j ->
                            assertEquals(chunk.size, buffer.read(base + j.toLong() * chunk.size, chunk.size, chunk))
                            assertArrayEquals(zeros, chunk)
                        }
                        java.util.concurrent.locks.LockSupport.parkNanos(26_214_400)
                        val before = System.nanoTime()
                        assertEquals(target.size, buffer.read(base + (3L shl 30), target.size, target))
                        times[i] = System.nanoTime() - before
                        assertTrue(target.all { byte -> byte == (i + 1).toByte() })
                    }
                    times.sort()
                    println("Paced TLS 100ms/10Mbps n=20 p50=${times[9]/1e6} p95=${times[18]/1e6} max=${times[19]/1e6} ms")
                }
            }
            worker.join(5000)
            assertFalse(worker.isAlive)
        }
        items.filterNot { it == movie || it == photo }.forEach { file ->
            request(TAIL_BROWSE) { input, out ->
                val call = FolderCall(peer, file = file)
                call.sendRequest(out)
                assertEquals(1, input.read())
                call.validate(readManifest(input, out))
                val stream = ByteArrayOutputStream()
                val digest = readPayload(input, out, file.size, stream) {}
                assertEquals(if (file.name == "empty") "" else "共享文件", stream.toString("UTF-8"))
                sendReceipt(out, digest, file.name)
            }
        }
        val pdf = items.single { it.name == "资料.pdf" && it.previewable }
        request(TAIL_BROWSE) { input, out ->
            val preview = root.resolve("preview")
            val call = FolderCall(peer, file = pdf, preview = preview)
            Socket().use { token ->
                Computers.sessions.attach(token, peer.pin) { true }
                try {
                    call.exchange(token, "Tailscale", input, out) { error("unexpected download") }
                    assertEquals("共享文件", preview.readText())
                } finally { Computers.sessions.detach(token) }
            }
        }
        request(TAIL_BROWSE) { input, out ->
            FolderCall(peer, shared.id, mkdir = "子目录").sendRequest(out)
            assertEquals(MAKE_DIR, input.read())
        }
        val upload = ByteArray(RESUME_MIN.toInt()) { (it % 239).toByte() }
        val meta = FileMetadata("from-phone.bin", RESUME_MIN)
        val prefix = 543211
        repeat(2) { pass ->
            request(TAIL_BROWSE) { input, out ->
                out.writeByte(PUT_FILE)
                out.writeByte(shared.id.length)
                out.writeBytes(shared.id)
                out.writeInt(0)
                out.flush()
                assertEquals(PUT_FILE, input.read())
                if (pass == 0) {
                    out.write(Manifest(null, 1, 0, listOf(meta)).header())
                    out.token(java.util.UUID.randomUUID())
                    out.flush()
                    assertEquals(1, input.read())
                    assertEquals(0L, input.readLong())
                    out.write(upload, 0, prefix)
                    out.flush()
                } else {
                    var first = -1L
                    val actual = sendDocument(input, out, upload.inputStream(), meta.name, meta.size, resume = true, extended = true) {
                        if (first < 0) first = it
                    }
                    assertEquals(prefix.toLong(), first)
                    assertEquals(meta.name, actual)
                }
            }
        }
        (tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket).use { socket ->
            socket.verifyDesktop(peer.pin)
            socket.openData(TAIL_STANDBY)
            assertTrue(socket.screenWire())
            val input = DataInputStream(socket.inputStream)
            val output = DataOutputStream(socket.outputStream)
            assertEquals(BROWSE_OFFER, nextOffer(input, output))
            output.standby(ACCEPT, TAIL_BROWSE)
            output.flush()
            assertEquals(STREAM_TREE, input.read())
            assertEquals("root", ByteArray(input.readUnsignedByte()).also(input::readFully).decodeToString())
            assertEquals(0, input.readInt())
            output.writeByte(STREAM_TREE)
            val frames = TreeFrames(output) {}
            frames.add(0, FolderItem("", "资料", -1, 1))
            repeat(65536) { frames.add(1, FolderItem("", "年度报告$it.pdf", 20, 2)) }
            frames.finish(true)
        }
        repeat(7) { step ->
            request(TAIL_STANDBY) { input, out ->
                assertEquals(BROWSE_OFFER, nextOffer(input, out))
                out.standby(ACCEPT, TAIL_BROWSE)
                out.flush()
                folderFixture(input, out, step, extended = true)
            }
        }
    }
}

internal fun tailTestTLS(root: File): Pair<SSLContext, java.security.cert.Certificate> {
    val cf = CertificateFactory.getInstance("X.509")
    fun cert(file: String) = root.resolve(file).inputStream().use { cf.generateCertificate(it) }
    val key = KeyFactory.getInstance("EC").generatePrivate(PKCS8EncodedKeySpec(root.resolve("phone.key").readBytes()))
    val desktop = cert("desktop.der")
    val store = KeyStore.getInstance("PKCS12").apply {
        load(null)
        setKeyEntry("phone", key, charArrayOf(), arrayOf(cert("phone.der")))
        setCertificateEntry("desktop", desktop)
    }
    val km = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply { init(store, charArrayOf()) }
    val tm = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(store) }
    val tls = SSLContext.getInstance("TLS").apply { init(km.keyManagers, tm.trustManagers, null) }
    return tls to desktop
}
