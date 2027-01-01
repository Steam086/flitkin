package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.ConscryptMode
import org.junit.Assert.*
import org.junit.Assume.assumeNotNull
import org.junit.Test
import java.io.DataInputStream
import java.io.File
import java.net.ConnectException
import java.net.DatagramSocket
import java.net.Inet6Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Socket
import java.net.SocketAddress
import java.net.SocketException
import java.net.SocketTimeoutException
import java.security.KeyFactory
import java.security.KeyStore
import java.security.cert.CertificateFactory
import java.security.spec.PKCS8EncodedKeySpec
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import java.util.Base64
import java.util.UUID
import javax.imageio.ImageIO
import javax.net.ssl.*

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class PairingTest {
    @Test fun deniedUdpSelectionNeverFallsBackToWildcard() {
        val local = InetAddress.getByName("127.0.0.1")
        val port = DatagramSocket(0).use { it.localPort }
        for (failure in listOf(SocketException("EPERM"), SecurityException("VPN"))) {
            DatagramSocket(null).use { server ->
                server.bindLanDiscovery(local, port, { assertSame(failure, it) }) { throw failure }
                assertEquals(local, server.localAddress)
                assertEquals(port, server.localPort)
            }
            DatagramSocket(null).use { sender ->
                sender.bindLanDiscovery(local) { throw failure }
                assertEquals(local, sender.localAddress)
            }
        }
        DatagramSocket(null).use { server ->
            server.bindLanDiscovery(local, port) {}
            assertTrue(server.localAddress.isAnyLocalAddress)
        }
    }

    @Test fun lanBindingKeepsSourceWithOrWithoutVpn() {
        val local = InetAddress.getByName("127.0.0.1")
        for (failure in listOf(null, SocketException("EPERM"), SecurityException("VPN"))) {
            Socket().use { raw ->
                var attempts = 0
                val result = raw.bindLanSource(local) {
                    assertSame(raw, it)
                    assertFalse(it.isBound)
                    attempts++
                    if (failure != null) throw failure
                }
                assertSame(failure, result)
                assertEquals(1, attempts)
                assertTrue(raw.isBound)
                assertEquals(local, raw.localAddress)
            }
        }
    }

    @Test fun selectionFailureIsObservedEvenWhenLocalBindAlsoFails() {
        val local = InetAddress.getByName("127.0.0.1")
        val denied = SecurityException("VPN")
        Socket().use { socket ->
            socket.bind(InetSocketAddress(local, 0))
            var selection: Exception? = null
            assertThrows(SocketException::class.java) {
                socket.bindLanSource(local, { selection = it }) { throw denied }
            }
            assertSame(denied, selection)
        }
    }

    @Test fun deniedNetworkSelectionDoesNotHideSourceBindFailure() {
        val local = InetAddress.getByName("127.0.0.1")
        Socket().use { raw ->
            raw.bind(InetSocketAddress(local, 0))
            val target = ManualJoin.parse("192.168.1.2", "3000", "012345")
            val error = assertThrows(PairFailure::class.java) {
                PairDial(target, raw).connectSocket(local, { true }) { throw SecurityException("VPN") }
            }
            assertEquals(PairProblem.BIND, error.problem)
            assertTrue(error.cause is SocketException)
            assertFalse(raw.isConnected)
        }
    }

    @Test fun localReadinessIsSeparateFromTheRemoteNetwork() {
        val v6 = InetAddress.getByName("2001:db8::2") as Inet6Address
        val wifi = BridgeState(ip4 = "192.168.1.5")
        assertEquals(PairProblem.WIFI, assertThrows(PairFailure::class.java) { BridgeState().pairSource(v6) }.problem)
        assertEquals(PairProblem.NO_IPV6, assertThrows(PairFailure::class.java) { wifi.pairSource(v6) }.problem)
        val other = InetAddress.getByName("2001:db8::3") as Inet6Address
        val active = wifi.copy(boundV6 = listOf(v6, other))
        assertEquals(v6, active.pairSource(InetAddress.getByName("2001:db8::4")))
        for (self in active.boundV6) {
            assertEquals(PairProblem.SELF, assertThrows(PairFailure::class.java) { active.pairSource(self) }.problem)
        }
    }

    @Test fun tcpFailureIsReportedIndependentlyOfVpnSelection() {
        val local = InetAddress.getLoopbackAddress()
        fun attempt(error: Exception, selection: Exception?, vpn: Boolean, expected: PairProblem): Pairing {
            val socket = object : Socket() {
                override fun connect(endpoint: SocketAddress, timeout: Int) {
                    assertEquals(local, localAddress)
                    assertEquals(5000, timeout)
                    throw error
                }
            }
            val dial = PairDial(ManualJoin.parse("2001:db8::2", "3000", "012345"), socket)
            socket.use {
                val failure = assertThrows(PairFailure::class.java) {
                    dial.connectSocket(local, { vpn }) { if (selection != null) throw selection }
                }
                assertEquals(expected, failure.problem)
                assertSame(error, failure.cause)
            }
            return Pairing(dial)
        }
        val timeout = SocketTimeoutException()
        assertFalse(attempt(timeout, null, true, PairProblem.TIMEOUT).vpnRestricted)
        assertFalse(attempt(timeout, SecurityException(), false, PairProblem.TIMEOUT).vpnRestricted)
        assertFalse(attempt(timeout, SocketException("network lost"), true, PairProblem.TIMEOUT).vpnRestricted)
        val denied = attempt(timeout, SocketException("bindSocket: EPERM"), true, PairProblem.TIMEOUT)
        assertTrue(denied.vpnRestricted)
        val issue = denied.issue(PairFailure(PairProblem.TIMEOUT), true, false)
        assertTrue(issue.title.contains("超时"))
        assertTrue(issue.detail.contains("VPN"))
        assertTrue(issue.detail.contains("IPv4"))
        assertTrue(issue.detail.length < 40)
        assertFalse(denied.issue(PairFailure(PairProblem.REVERSE_VERIFY), true, true).detail.contains("VPN"))
        assertTrue(attempt(ConnectException("ECONNREFUSED"), SecurityException(), true, PairProblem.REFUSED).vpnRestricted)
        attempt(ConnectException("ENETUNREACH"), null, false, PairProblem.UNREACHABLE)
        attempt(SocketException("unclassified"), null, false, PairProblem.CONNECT)
    }

    @Test fun strictInvite() {
        val value = "FK3|TWFj|192.168.1.2|3000|${"aa".repeat(32)}|${"bb".repeat(32)}|1120"
        val invite = Invitation.parse(value, 1000)
        assertEquals("Mac", invite.name)
        assertEquals(32, invite.token.size)
        assertEquals(16, Invitation.parse(value.replace("192.168.1.2", "2001:db8::2"), 1000).ip.address.size)
        for (bad in listOf("localhost", "127.0.0.1", "8.8.8.8", "::1", "169.254.0.1", "10.0.0.999")) {
            assertThrows(IllegalArgumentException::class.java) { Invitation.parse(value.replace("192.168.1.2", bad), 1000) }
        }
        for (bad in listOf(value + "|", value.replace("FK3", "FK4"), value.replace("3000", "80"),
            value.replace("1120", "1000"), value.replace("1120", "1200"), value.replace("bb", "xx"))) {
            assertThrows(IllegalArgumentException::class.java) { Invitation.parse(bad, 1000) }
        }
    }

    @Test fun ipv6SiteBoundary() {
        fun ip(value: String) = java.net.InetAddress.getByName(value)
        val local = ip("2001:db8:10:3::1")
        val adjacent = ip("2001:db8:11:3::2")
        for (qr in listOf(false, true)) {
            assertTrue(sameIPv6Site(local, ip("2001:db8:10:5::2"), qr))
            assertEquals(qr, sameIPv6Site(local, adjacent, qr))
            assertEquals(qr, sameIPv6Site(adjacent, local, qr))
            for (other in listOf("2001:db8:f::2", "2001:db8:12::2", "2001:db8:110::2", "192.168.1.5"))
                assertFalse(sameIPv6Site(local, ip(other), qr))
            assertFalse(sameIPv6Site(ip("fd00::1"), ip("fd00::2"), qr))
        }
    }

    @Test fun transientTrustEndsOnFailure() {
        assertThrows(IllegalStateException::class.java) {
            Computers.probing("one", java.net.InetAddress.getLoopbackAddress(), Long.MAX_VALUE) {
                assertTrue(Computers.trusted("one"))
                assertFalse(Computers.trusted("two"))
                error("probe failed")
            }
        }
        assertFalse(Computers.trusted("one"))
    }

    private fun decodeQr(file: File): String {
        val image = ImageIO.read(file)
        val pixels = image.getRGB(0, 0, image.width, image.height, null, 0, image.width)
        return checkNotNull(decodePairImage(image.width, image.height, pixels))
    }

    @ConscryptMode(ConscryptMode.Mode.OFF)
    @Test fun interopPhoneDiscovery() {
        val fixture = System.getenv("FLITKIN_PHONE_DISCOVERY")
        assumeNotNull(fixture)
        val (id, port) = fixture!!.split(",")
        val endpoint = LocalEndpoint(id, InetAddress.getByName("127.0.0.1"), port.toInt())
        val phone = "abcdef0102030405060708090a0b0c0d".hexToByteArray()
        fun exchange(target: LocalEndpoint, statuses: MutableList<PhonePresence>) {
            Socket(target.ip, target.port).use { raw ->
                discoverySocket(raw, target).use { socket ->
                    exchangePhonePresence(socket, target, phone, { statuses.lastOrNull()?.invited != true }) {
                        assertNull(socket.session.localCertificates)
                        statuses += it
                    }
                }
            }
        }
        val statuses = mutableListOf<PhonePresence>()
        assertThrows(PairFailure::class.java) { exchange(endpoint.copy(id = "0".repeat(56)), statuses) }
        assertTrue(statuses.isEmpty())
        exchange(endpoint, statuses)
        assertEquals(listOf(PhonePresence("ABCDEF", false), PhonePresence("ABCDEF", true)), statuses)
    }

    @ConscryptMode(ConscryptMode.Mode.OFF)
    @Test fun interop() {
        val path = System.getenv("FLITKIN_FIXTURE")
        assumeNotNull(path)
        val root = File(path!!)
        val invite = Invitation.parse(decodeQr(root.resolve("window.png")), System.currentTimeMillis() / 1000)
        val hint = checkNotNull(udpPairHint(root.resolve("pair-hint").readBytes(),
            "interop-nonce-01".encodeToByteArray(), invite.ip))
        assertTrue(matchesLocalID(hint.id, invite.pin))
        assertEquals(invite.port, hint.port)
        assertEquals(invite.ip, hint.ip)
        val ble = parsePairBeacon(UUID.fromString(root.resolve("ble-service").readText()),
            root.resolve("ble-field").readBytes(), System.currentTimeMillis() / 1000)
        assertEquals(listOfNotNull(InetSocketAddress(hint.ip, hint.port), invite.alternate),
            ble.map { InetSocketAddress(it.ip, it.port) })
        assertTrue(ble.all { it.id == hint.id && it.beacon?.expires == invite.expires })
        assertArrayEquals(ByteArray(16) { 42 }, ble.first().beacon?.challenge)
        val cf = CertificateFactory.getInstance("X.509")
        fun cert(file: String) = root.resolve(file).inputStream().use { cf.generateCertificate(it) }
        val key = KeyFactory.getInstance("EC").generatePrivate(
            PKCS8EncodedKeySpec(root.resolve("phone.key").readBytes()))
        val store = KeyStore.getInstance("PKCS12").apply {
            load(null)
            setKeyEntry("phone", key, charArrayOf(), arrayOf(cert("phone.der")))
            setCertificateEntry("desktop", cert("desktop.pem"))
        }
        val km = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm()).apply { init(store, charArrayOf()) }
        val tm = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(store) }
        val tls = SSLContext.getInstance("TLS").apply { init(km.keyManagers, tm.trustManagers, null) }
        (tls.serverSocketFactory.createServerSocket() as SSLServerSocket).use { server ->
            server.needClientAuth = true
            server.soTimeout = 12000
            val expected = invite.alternate?.address ?: invite.ip
            server.bind(InetSocketAddress(expected, 27481))
            val probe = CompletableFuture.runAsync {
                (server.accept() as SSLSocket).use { incoming ->
                    incoming.soTimeout = 5000
                    incoming.enableData()
                    incoming.startHandshake()
                    assertTrue(Computers.trusted(invite.pin))
                    assertEquals(invite.pin, pinOf(incoming.session.peerCertificates.first().encoded))
                    val request = incoming.receiveOpen()
                    assertEquals(ControlFrame(OPEN, 0), request)
                    assertEquals(expected, incoming.inetAddress)
                    assertTrue(Computers.allowed(invite.pin, 0, 0, incoming.inetAddress))
                    Computers.observeProbe(invite.pin, incoming.inetAddress)
                    incoming.acceptOpen(request, 0)
                    incoming.outputStream.write(invite.ip.address)
                }
            }
            val race = PairRace(PairDial(invite))
            var saved = 0
            race.run { dial, claim ->
                val route = dial.target as Invitation
                dial.connectSocket(route.ip, { true }) { throw SocketException("EPERM") }
                if (race.dual && dial === race.first) {
                    dial.raw.soTimeout = 4000
                    dial.raw.inputStream.read()
                    error("stalled socket was not cancelled")
                }
                val client = tls.socketFactory.createSocket(dial.raw, route.ip.hostAddress, route.port, true) as SSLSocket
                client.use {
                    exchange(it, route, "Test phone", { code ->
                        val file = root.resolve("code")
                        repeat(100) { if (file.exists() && file.readText() == code) return@exchange true; Thread.sleep(10) }
                        false
                    }, claim) { saved++ }
                }
            }
            assertEquals(1, saved)
            assertEquals(expected, race.selected.target.ip)
            assertTrue(race.selected.vpnRestricted)
            probe.get(5, TimeUnit.SECONDS)
            assertFalse(Computers.trusted(invite.pin))
            val phone = PhoneFixture(server, invite)
            if (race.dual) {
                phone.enroll()
                return
            }
            if (System.getenv("FLITKIN_INTEROP_NEARBY") == "1") phone.enroll() else phone.run()
            repeat(3) { index ->
                val file = root.resolve("nearby$index")
                val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(5)
                while (!file.exists() && System.nanoTime() < deadline) Thread.sleep(10)
                val now = System.currentTimeMillis() / 1000
                val ticket = if (index == 0) NearbyTicket.qr(decodeQr(file), now) else {
                    val (service, id, value) = file.readLines()
                    val uuid = UUID.fromString(service)
                    assertEquals(UUID.fromString(id), nearbyCharacteristic(phone.key, uuid))
                    val record = Base64.getDecoder().decode(value)
                    val bad = record.clone().apply { this[0]++ }
                    assertThrows(java.security.GeneralSecurityException::class.java) {
                        NearbyTicket.decrypt(phone.key, uuid, bad, now)
                    }
                    NearbyTicket.decrypt(phone.key, uuid, record, now)
                }
                assertEquals(invite.pin, ticket.pin)
                val target = ticket.endpoints.single { it.address == invite.ip }
                val reverse = CompletableFuture.runAsync { phone.recoveryProbe() }
                if (index == 2) {
                    val service = UUID.fromString(file.readLines().first())
                    val packet = ticket.returnPacket(phone.key, service, listOf(invite.ip,
                        InetAddress.getByName("2001:db8:c::5"), InetAddress.getByName("2001:db8:c::6")))!!
                    val tmp = root.resolve("reply.tmp")
                    tmp.writeBytes(packet)
                    assertTrue(tmp.renameTo(root.resolve("reply")))
                    reverse.get(5, TimeUnit.SECONDS)
                    return@repeat
                }
                (tls.socketFactory.createSocket(invite.ip, target.port) as SSLSocket).use { client ->
                    val stages = mutableListOf<LanStage>()
                    verifyReconnection(client, ticket, { stages.add(it) }) {}
                    assertEquals(listOf(LanStage.PIN, LanStage.AUTHORIZE, LanStage.HELLO, LanStage.ACK), stages)
                }
                reverse.get(5, TimeUnit.SECONDS)
            }
        }
    }
}
