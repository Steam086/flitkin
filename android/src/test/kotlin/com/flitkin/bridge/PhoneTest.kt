package com.flitkin.bridge

import java.io.*
import java.net.InetAddress
import java.nio.file.Files
import java.security.KeyStore
import java.security.cert.CertificateException
import java.security.cert.CertificateNotYetValidException
import java.security.cert.X509Certificate
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import javax.net.ssl.*
import org.junit.Assert.*
import org.junit.Test

class PhoneTest {
    private val remote = InetAddress.getByName("192.168.1.17")
    private val token = ByteArray(32) { (it + 128).toByte() }

    @Test fun singleUseInviteFormatAndScannerValidation() {
        val original = Invitation("手机 A", remote, 40000, "aa".repeat(32), token, 1120, true)
        val text = original.qrText()
        val parsed = Invitation.parse(text, 1000)
        assertTrue(parsed.mobile)
        assertEquals(text, parsed.qrText())
        assertArrayEquals(token, parsed.token)
        assertFalse(Invitation.parse(text.replace("FK3A", "FK3"), 1000).mobile)
        assertThrows(IllegalArgumentException::class.java) { Invitation.parse(text, 1120) }
        assertThrows(IllegalArgumentException::class.java) {
            Invitation.parse(text.replace("192.168.1.17", "2001:db8::1"), 1000)
        }
        fun claim(name: String, secret: ByteArray = token): String {
            val bytes = name.encodeToByteArray()
            return readScanner(DataInputStream((secret + bytes.size.toByte() + bytes).inputStream()), token)
        }
        assertEquals("手机 B", claim("手机 B"))
        assertThrows(IllegalArgumentException::class.java) { claim("B", ByteArray(32)) }
        for (bad in listOf("", " ", "a\nb", "a\u202eb", "B".repeat(65))) {
            assertThrows(IllegalArgumentException::class.java) { claim(bad) }
        }
    }

    @Test fun discoveryRejectsForgedReplayedAndRelayedAddresses() {
        val query = phoneQuery(token, ByteArray(16))
        assertSame(token, findKey(query, listOf(token)))
        val reply = addressReply(token, query, remote, null)
        assertTrue(validPhoneReply(token, query, reply, remote))
        assertFalse(validPhoneReply(token, query, reply, InetAddress.getByName("192.168.1.18")))
        assertFalse(validPhoneReply(token, phoneQuery(token, ByteArray(16) { 1 }), reply, remote))
        assertFalse(validPhoneReply(ByteArray(32), query, reply, remote))
        reply[12]++
        assertFalse(validPhoneReply(token, query, reply, remote))
    }

    private fun identity(name: String, vararg options: String): KeyStore {
        val dir = Files.createTempDirectory("phone-test").toFile()
        try {
            val file = File(dir, "test.p12")
            val process = ProcessBuilder("${System.getProperty("java.home")}/bin/keytool", "-genkeypair",
                "-alias", name, "-dname", "CN=$name", "-keyalg", "EC", "-storetype", "PKCS12",
                "-keystore", file.path, "-storepass", "testing", *options).redirectErrorStream(true).start()
            check(process.waitFor(15, TimeUnit.SECONDS) && process.exitValue() == 0) {
                process.inputStream.bufferedReader().readText()
            }
            return KeyStore.getInstance("PKCS12").apply {
                file.inputStream().use { load(it, "testing".toCharArray()) }
            }
        } finally { dir.deleteRecursively() }
    }

    private fun context(own: KeyStore, other: KeyStore): SSLContext {
        val km = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm())
        km.init(own, "testing".toCharArray())
        val tm = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm())
        tm.init(other)
        return SSLContext.getInstance("TLSv1.3").apply { init(km.keyManagers, tm.trustManagers, null) }
    }

    private fun connect(server: SSLContext, client: SSLContext, accept: (SSLSocket) -> Unit,
                        data: Boolean = false, dial: (SSLSocket) -> Unit) {
        val local = InetAddress.getLoopbackAddress()
        (server.serverSocketFactory.createServerSocket(0, 1, local) as SSLServerSocket).use { listener ->
            listener.configureRelayTLS()
            listener.soTimeout = 5000
            val job = CompletableFuture.runAsync {
                (listener.accept() as SSLSocket).use { socket ->
                    socket.soTimeout = 5000
                    if (data) socket.enableData()
                    socket.startHandshake()
                    accept(socket)
                }
            }
            (client.socketFactory.createSocket(local, listener.localPort) as SSLSocket).use {
                it.soTimeout = 5000
                dial(it)
            }
            job.get(6, TimeUnit.SECONDS)
        }
    }

    @Test fun relayRequiresTls13() {
        val store = identity("phone")
        val tls = context(store, store)
        assertThrows(SSLHandshakeException::class.java) {
            connect(tls, tls, {}) {
                it.enabledProtocols = arrayOf("TLSv1.2")
                it.startHandshake()
            }
        }
        connect(tls, tls, { assertEquals("TLSv1.3", it.session.protocol) }) { it.startHandshake() }
    }

    @Test fun missingAlpnRejectsEveryDataChannelBeforeOpen() {
        val store = identity("desktop")
        val pin = pinOf(store.getCertificate("desktop").encoded)
        val tls = context(store, store)
        for (op in listOf(TAIL_PROBE, TAIL_UPLOAD, TAIL_STANDBY, TAIL_BROWSE, ClipWire.CHANNEL)) {
            connect(tls, tls, { assertEquals(-1, it.inputStream.read()) }) { socket ->
                assertThrows(SSLProtocolException::class.java) { socket.verifyDesktop(pin); socket.openData(op) }
            }
        }
    }

    @Test fun requiredCapsAreNeverRetriedWithAWeakerOffer() {
        val store = identity("desktop")
        val pin = pinOf(store.getCertificate("desktop").encoded)
        val tls = context(store, store)
        for (op in listOf(TAIL_UPLOAD, TAIL_STANDBY, TAIL_BROWSE, ClipWire.CHANNEL)) {
            connect(tls, tls, { socket ->
                val offer = socket.receiveOpen()
                assertEquals(requiredCaps(op) or (if (op == ClipWire.CHANNEL) 0L else CAP_BATCH), offer.required)
                socket.outputStream.write(ControlFrame(READY).encode())
                assertEquals(-1, socket.inputStream.read())
            }, data = true) { socket ->
                socket.verifyDesktop(pin)
                assertThrows(NegotiationFailure::class.java) { socket.openData(op) }
                assertFalse(socket.batchWire())
            }
        }
        connect(tls, tls, { socket ->
            val offer = socket.receiveOpen()
            assertEquals(requiredCaps(TAIL_BROWSE), offer.required)
            socket.acceptOpen(offer, requiredCaps(TAIL_BROWSE))
        }, data = true) { socket ->
            socket.verifyDesktop(pin)
            socket.openData(TAIL_BROWSE, streaming = true)
            assertFalse(socket.batchWire())
        }
    }

    @Test fun mutualTlsUsesOnlyTheDisplayedIdentityWithOtherEcKeysPresent() {
        val alias = "FlitKinPhoneTLS"
        val store = KeyStore.getInstance("PKCS12").apply { load(null, null) }
        for (name in listOf("unrelated", alias)) {
            val source = identity(name)
            store.setKeyEntry(name, source.getKey(name, "testing".toCharArray()), charArrayOf(),
                source.getCertificateChain(name))
        }
        val keys = Identity.keyManager(store)
        val expected = store.getCertificate(alias)
        assertNull(keys.getPrivateKey("unrelated"))
        assertNull(keys.getCertificateChain("unrelated"))
        assertNull(keys.chooseServerAlias("RSA", null, null))
        val trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(store) }
        val tls = SSLContext.getInstance("TLSv1.3").apply { init(arrayOf(keys), trust.trustManagers, null) }
        connect(tls, tls, { assertEquals(expected, it.session.peerCertificates.first()) },
            dial = { assertEquals(expected, it.session.peerCertificates.first()) })
    }

    @Test fun futurePeerCertificateIsRejectedWithItsStartTimeOnlyAfterPinValidation() {
        val cert = identity("future", "-startdate", "+8H").getCertificate("future") as X509Certificate
        val pin = pinOf(cert.encoded)
        for (trust in listOf(Identity.peerTrust(null, false, joining = true), Identity.peerTrust(pin, false))) {
            val error = assertThrows(PeerNotYetValidException::class.java) {
                trust.checkServerTrusted(arrayOf(cert), "EC")
            }
            assertEquals(cert.notBefore.time, error.validFrom)
            assertTrue(error.cause is CertificateNotYetValidException)
        }
        val mismatch = assertThrows(CertificateException::class.java) {
            Identity.peerTrust("00".repeat(32), false).checkServerTrusted(arrayOf(cert), "EC")
        }
        assertFalse(mismatch is CertificateNotYetValidException)
    }

    @Test fun qrTrustIsIsolatedFromNormalLanAndPinnedOutboundConnections() {
        val cert = identity("guest").getCertificate("guest") as X509Certificate
        val chain = arrayOf(cert)
        val pin = pinOf(cert.encoded)
        val normal = Identity.peerTrust(null, inviting = false)
        val qr = Identity.peerTrust(null, inviting = true)
        val outbound = Identity.peerTrust(pin, inviting = false)
        assertThrows(CertificateException::class.java) { normal.checkClientTrusted(chain, "EC") }
        assertThrows(CertificateException::class.java) { normal.checkServerTrusted(chain, "EC") }
        assertThrows(CertificateException::class.java) { qr.checkClientTrusted(emptyArray(), "EC") }
        qr.checkClientTrusted(chain, "EC")
        outbound.checkServerTrusted(chain, "EC")
        assertThrows(CertificateException::class.java) {
            Identity.peerTrust("00".repeat(32), inviting = false).checkServerTrusted(chain, "EC")
        }
        Computers.probing(pin, remote, Long.MAX_VALUE) {
            normal.checkClientTrusted(chain, "EC")
            assertThrows(CertificateException::class.java) { outbound.checkClientTrusted(chain, "EC") }
            assertFalse(Computers.allowed(pin, 2, 0, remote))
        }
        assertThrows(CertificateException::class.java) { normal.checkClientTrusted(chain, "EC") }
    }

    @Test fun mutualTlsPairingAndReverseOffersInBothDirections() {
        val first = identity("first")
        val second = identity("second")
        val a = context(first, second)
        val b = context(second, first)
        val aPin = pinOf(first.getCertificate("first").encoded)
        val bPin = pinOf(second.getCertificate("second").encoded)
        val invite = Invitation("A", remote, 30000, aPin, token, System.currentTimeMillis()/1000 + 120, true)
        var firstCode = ""
        var secondCode = ""
        var firstKey: ByteArray? = null
        var secondKey: ByteArray? = null
        connect(a, b, { socket ->
            val model = readScanner(DataInputStream(socket.inputStream), invite.token)
            acceptScanner(socket, invite, model, { name, code ->
                assertEquals("B", name)
                firstCode = code
                true
            }, { pin ->
                assertEquals(bPin, pin)
                assertTrue(Computers.allowed(aPin, 0, 0, remote))
                assertFalse(Computers.allowed(aPin, 8, 0, remote))
                Computers.observeProbe(aPin, remote)
            }) { pin, key -> assertEquals(bPin, pin); firstKey = key }
        }) { socket ->
            exchange(socket, invite, "B", { code -> secondCode = code; true }) { secondKey = it }
        }
        assertEquals(firstCode, secondCode)
        assertEquals(32, firstKey!!.size)
        assertArrayEquals(firstKey, secondKey)
        assertFalse(firstKey.contentEquals(token))
        assertFalse(Computers.trusted(aPin))

        for (mismatch in listOf(true, false)) {
            connect(a, b, { socket ->
                assertEquals(-1, socket.inputStream.read())
            }) { socket ->
                var claims = 0
                val route = if (mismatch) invite.copy(pin = "00".repeat(32)) else invite
                val result = runCatching {
                    exchange(socket, route, "B", { fail("unexpected confirmation"); false },
                        { claims++; false }) { fail("unexpected save") }
                }
                if (mismatch) {
                    assertTrue(result.exceptionOrNull() is SSLPeerUnverifiedException)
                    assertEquals(0, claims)
                } else {
                    result.getOrThrow()
                    assertEquals(1, claims)
                }
            }
        }

        connect(a, b, { socket ->
            readScanner(DataInputStream(socket.inputStream), invite.token)
            socket.outputStream.write("123456".encodeToByteArray())
            assertEquals(1, socket.inputStream.read())
            socket.outputStream.write(1)
            socket.outputStream.flush()
        }) { socket ->
            val error = assertThrows(PairFailure::class.java) {
                exchange(socket, invite, "B", { true }) { fail("saved without probe") }
            }
            assertEquals(PairProblem.REVERSE_VERIFY, error.problem)
        }
        assertFalse(Computers.trusted(aPin))

        val desktop = invite.copy(mobile = false)
        for ((status, problem) in listOf(2 to PairProblem.REVERSE_TIMEOUT, 3 to PairProblem.REVERSE_REFUSED,
            4 to PairProblem.REVERSE_CONNECT, 5 to PairProblem.REVERSE_VERIFY, 99 to null, -1 to null)) {
            connect(a, b, { socket ->
                readScanner(DataInputStream(socket.inputStream), desktop.token)
                socket.outputStream.write("123456".encodeToByteArray())
                assertEquals(1, socket.inputStream.read())
                if (status >= 0) socket.outputStream.write(status)
            }) { socket ->
                val error = assertThrows(IOException::class.java) {
                    exchange(socket, desktop, "B", { true }) { fail("saved on failed probe") }
                }
                assertEquals(problem, (error as? PairFailure)?.problem)
            }
            assertFalse(Computers.trusted(aPin))
        }

        connect(a, b, { socket ->
            val model = readScanner(DataInputStream(socket.inputStream), invite.token)
            assertThrows(IllegalStateException::class.java) {
                acceptScanner(socket, invite, model, { _, _ -> false }, { fail("unexpected probe") }) { _, _ -> fail() }
            }
        }) { socket ->
            val result = runCatching { exchange(socket, invite, "B", { true }) { fail("unexpected save") } }
            val cause = result.exceptionOrNull()
            assertTrue(cause is IOException || cause is IllegalStateException)
        }
        assertFalse(Computers.trusted(aPin))

        for ((server, client) in listOf(a to b, b to a)) {
            val bytes = ByteArray(160000) { it.toByte() }
            connect(server, client, { socket ->
                val input = DataInputStream(socket.inputStream)
                val output = DataOutputStream(socket.outputStream)
                val meta = readMetadata(input, output)
                val sink = ByteArrayOutputStream()
                val digest = readPayload(input, output, meta.size, sink) {}
                assertArrayEquals(bytes, sink.toByteArray())
                sendReceipt(output, digest, meta.name)
            }) { socket ->
                val input = DataInputStream(socket.inputStream)
                val output = DataOutputStream(socket.outputStream)
                assertEquals(1, input.read())
                assertEquals("直传.jpg", sendDocument(input, output, bytes.inputStream(), "直传.jpg", bytes.size.toLong()) {})
            }
            connect(server, client, { socket ->
                val input = DataInputStream(socket.inputStream)
                val output = DataOutputStream(socket.outputStream)
                output.standby(PING)
                output.standby(OFFER, TAIL_UPLOAD)
                assertEquals(StandbyFrame(PONG), input.standbyFrame())
                assertEquals(StandbyFrame(ACCEPT, TAIL_UPLOAD), input.standbyFrame())
                assertEquals("照片.jpg", sendDocument(input, output, bytes.inputStream(), "照片.jpg", bytes.size.toLong()) {})
            }) { socket ->
                val input = DataInputStream(socket.inputStream)
                val output = DataOutputStream(socket.outputStream)
                assertTrue(awaitOffer(input, output))
                output.standby(ACCEPT, TAIL_UPLOAD)
                val meta = readManifest(input, output, firstKind = input.offerKind()).files.single()
                val sink = ByteArrayOutputStream()
                val digest = readPayload(input, output, meta.size, sink) {}
                assertArrayEquals(bytes, sink.toByteArray())
                sendReceipt(output, digest, meta.name)
            }
        }
    }
}
