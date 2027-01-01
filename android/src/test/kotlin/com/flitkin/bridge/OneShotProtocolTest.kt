package com.flitkin.bridge

import java.io.*
import java.net.*
import java.security.interfaces.ECPublicKey
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLException
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.ConscryptMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@ConscryptMode(ConscryptMode.Mode.OFF)
class OneShotProtocolTest {
    private val token = ByteArray(32) { it.toByte() }
    private val qr = "FKT1|192.168.0.9|65535|${"ab".repeat(32)}|${token.toHexString()}|120"
    private val offer = OneShotManifest("A", listOf(FileMetadata("a.txt", 3), FileMetadata("图", 0)))

    @Test fun qrValidatesBothAddressesBeforeDialing() {
        assertEquals(qr, OneShotQR.parse(qr, 1).format())
        val dual = OneShotQR.parse("$qr|2001:db8::1|1024", 119)
        assertArrayEquals(token, dual.token)
        assertEquals(dual.endpoints, OneShotQR.parse(dual.format(), 1).endpoints)
        assertThrows(IllegalArgumentException::class.java) { OneShotQR.parse(qr, 120) }
        for (bad in listOf(qr.uppercase(), "$qr|host|1234", "$qr|::ffff:192.168.1.4|4567",
            qr.replace("65535", "1023"), qr.replace("192.168.0.9", "8.8.8.8"), "$qr|fe80::1%3|2222",
            qr.replace(token.toHexString(), "abcd"))) {
            assertThrows(IllegalArgumentException::class.java) { OneShotQR.parse(bad, 1) }
        }
    }

    @Test fun udpV1PacketMatchesGoAndChecksSourceNonceLengthAndExpiry() {
        val nonce = token.copyOf(16)
        val ask = shotQuery(nonce)
        assertEquals("4654313f" + nonce.toHexString() + "00".repeat(22), ask.toHexString())
        val ip = InetAddress.getByName("192.168.1.25")
        val hint = ShotHint("1122334455667788", InetSocketAddress(ip, 65534), 1234)
        val reply = shotReply(ask, hint)!!
        assertEquals("46543121" + nonce.toHexString() + "1122334455667788fffec0a8011900000000000004d2", reply.toHexString())
        assertEquals(hint, shotHint(reply, nonce, ip, 1233))
        assertNull(shotHint(reply, nonce, ip, 1234))
        assertNull(shotHint(reply, nonce, InetAddress.getByName("192.168.1.26"), 1))
        assertNull(shotHint(reply, ByteArray(16), ip, 1))
        assertNull(shotHint(reply.copyOf(43), nonce, ip, 1))
        assertNull(shotReply(ask.apply { this[41] = 1 }, hint))
    }

    private fun wire(data: ByteArray, output: ByteArrayOutputStream = ByteArrayOutputStream()) =
        OneShotWire(DataInputStream(data.inputStream()), DataOutputStream(output))

    @Test fun manifestAndReceiptUseOneShotFraming() {
        val out = ByteArrayOutputStream()
        wire(byteArrayOf(), out).apply { offer(offer); receipt("图") }
        assertEquals("000141000000020005612e74787400000000000000030003e59bbe0000000000000000010003e59bbe",
            out.toByteArray().toHexString())
        assertEquals(offer, wire(out.toByteArray()).manifest())
        for (bad in listOf("0081", "000000000000", "000000002711", "00000000000100012f0000000000000000",
            "0000000000010001610004000000000001", "000000000001000161ffffffffffffffff")) {
            assertThrows(Exception::class.java) { wire(bad.hexToByteArray()).manifest() }
        }
    }

    @Test fun failedOrAbandonedCodeAttemptsExhaustExactlyFiveSlots() {
        var closed = 0
        val attempts = ShotAttempts { closed++ }
        repeat(5) {
            assertThrows(IllegalArgumentException::class.java) { wire(ByteArray(256)).checkCode(token, "123456", attempts) }
        }
        assertEquals(1, closed)
        assertFalse(attempts.reserve())
        val parallel = ShotAttempts {}
        repeat(5) { assertTrue(parallel.reserve()) }
        assertFalse(parallel.reserve())
    }

    @Test fun payloadRequiresDigestAndReceiptWithoutAnExtraReadyByte() {
        val sent = ByteArrayOutputStream()
        assertEquals("a", wire("01000161".hexToByteArray(), sent).send("abc".byteInputStream(), 3) {})
        assertEquals("616263" + pinOf("abc".encodeToByteArray()), sent.toByteArray().toHexString())
        assertThrows(IOException::class.java) {
            readPayload(wire(ByteArray(35)).input, null, 3, ByteArrayOutputStream()) {}
        }
        assertThrows(IllegalStateException::class.java) { wire(byteArrayOf(0)).send("".byteInputStream(), 0) {} }
    }

    @Test fun claimClosesBothListenersAndOtherHandshakesBeforeTransferEnds() = runBlocking {
        withTimeout(5000) {
            val ip = InetAddress.getLoopbackAddress()
            val a = ServerSocket(0, 8, ip)
            val b = ServerSocket(0, 8, ip)
            val pending = CompletableDeferred<Unit>()
            val allow = CompletableDeferred<Unit>()
            val job = async(Dispatchers.IO) {
                serveOneShot(listOf(a, b), shotNow() + 120, authenticate = { raw, _ ->
                    pending.complete(Unit)
                    if (raw.getInputStream().read() == 1) raw else null
                }) { raw ->
                    raw.getOutputStream().write(1)
                    allow.await()
                    raw.getOutputStream().write(2)
                }
            }
            Socket(ip, a.localPort).use { slow ->
                slow.soTimeout = 3000
                pending.await()
                Socket(ip, b.localPort).use { good ->
                    good.soTimeout = 3000
                    good.getOutputStream().write(1)
                    assertEquals(1, good.getInputStream().read())
                    assertTrue(a.isClosed && b.isClosed)
                    assertEquals(-1, slow.getInputStream().read())
                    allow.complete(Unit)
                    assertEquals(2, good.getInputStream().read())
                }
            }
            job.await()
        }
    }

    @Test fun expiryAndCancellationReleaseListeners() = runBlocking {
        val ip = InetAddress.getLoopbackAddress()
        val expired = ServerSocket(0, 8, ip)
        try {
            serveOneShot(listOf(expired), shotNow(), { raw, _ -> raw }) { fail() }
            fail()
        } catch (e: ShotError) { assertEquals(R.string.shot_expired, e.label) }
        assertTrue(expired.isClosed)
        val server = ServerSocket(0, 8, ip)
        val listening = CompletableDeferred<Unit>()
        val job = launch(Dispatchers.IO) {
            serveOneShot(listOf(server), shotNow() + 120, { raw, _ ->
                listening.complete(Unit)
                raw.getInputStream().read()
            }) { fail() }
        }
        Socket(ip, server.localPort).use { client ->
            withTimeout(3000) {
                listening.await()
                job.cancelAndJoin()
            }
            assertTrue(server.isClosed)
            assertEquals(-1, client.getInputStream().read())
        }
    }

    @Test fun ephemeralCertificateAndTls13BothModes() {
        val cert = OneShotCert()
        cert.certificate.apply {
            checkValidity()
            verify(publicKey)
            assertEquals(3, version)
            assertEquals("CN=FlitKin OneShot", subjectX500Principal.name)
            assertEquals(256, (publicKey as ECPublicKey).params.curve.field.fieldSize)
            assertEquals(25 * 3600_000L, notAfter.time - notBefore.time)
        }
        assertNotEquals(cert.pin, OneShotCert().pin)
        for (mode in listOf(SHOT_QR, SHOT_CODE)) exchange(cert, mode, if (mode == SHOT_QR) cert.pin else null)
        assertThrows(SSLException::class.java) { exchange(cert, SHOT_QR, "f".repeat(64)) }
    }

    private fun exchange(cert: OneShotCert, mode: String, pin: String?) {
        val exporter = ByteArray(32) { 0x42 }
        ServerSocket(0, 1, InetAddress.getLoopbackAddress()).use { listener ->
            listener.soTimeout = 5000
            val server = CompletableFuture.runAsync {
                listener.accept().use { raw ->
                    raw.soTimeout = 5000
                    val socket = cert.context.socketFactory.createSocket(raw, raw.inetAddress.hostAddress,
                        raw.port, true) as SSLSocket
                    socket.startOneShot()
                    assertEquals(mode, socket.applicationProtocol)
                    assertFalse(socket.needClientAuth)
                    val server = OneShotWire(socket)
                    if (mode == SHOT_QR) assertTrue(server.checkQR(exporter, token))
                    else assertTrue(server.checkCode(exporter, "019283", ShotAttempts { fail() }))
                    server.status(1)
                    server.offer(offer)
                    assertEquals(1, server.input.readUnsignedByte())
                    server.status(1)
                    assertEquals("a (1).txt", server.send("abc".byteInputStream(), 3) {})
                    assertEquals("图", server.send("".byteInputStream(), 0) {})
                }
            }
            val socket = oneShotClient(pin).socketFactory.createSocket(listener.inetAddress, listener.localPort) as SSLSocket
            socket.use {
                it.soTimeout = 5000
                it.startOneShot(mode)
                val client = OneShotWire(it)
                client.clientProof(exporter, token.takeIf { mode == SHOT_QR }, "019283")
                assertEquals(offer, client.manifest())
                client.status(1)
                assertEquals(1, client.input.readUnsignedByte())
                for (file in offer.files) {
                    val bytes = ByteArrayOutputStream()
                    readPayload(client.input, null, file.size, bytes) {}
                    assertEquals(if (file.size == 0L) "" else "abc", bytes.toString())
                    client.receipt(if (file.size == 0L) "图" else "a (1).txt")
                }
                server.get(5, TimeUnit.SECONDS)
            }
        }
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35])
class OneShotAndroidTest {
    @Test fun ephemeralIdentityWorksWithoutAnAndroidKeyStore() {
        val server = OneShotCert()
        server.certificate.verify(server.certificate.publicKey)
        assertTrue("TLSv1.3" in server.context.supportedSSLParameters.protocols)
        assertTrue("TLSv1.3" in oneShotClient(server.pin).supportedSSLParameters.protocols)
    }

    @Test fun hotspotDiscoveryRejectsNonLanAndSelf() {
        val local = InetAddress.getByName("192.168.2.1") as Inet4Address
        val state = BridgeState(Phase.LISTENING, ip4 = local.hostAddress!!, hotspot = Hotspot("ap0", local, 24))
        val lan = ShotLan(state, 24)
        assertTrue(lan.accepts(InetAddress.getByName("192.168.2.9")))
        for (ip in listOf("192.168.2.1", "192.168.2.255", "192.168.3.9", "2001:db8::1"))
            assertFalse(lan.accepts(InetAddress.getByName(ip)))
    }
}
