package com.flitkin.bridge

import android.net.LinkProperties
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Assume.assumeNotNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.ConscryptMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class TailPairTest {
    private val pin = "ab".repeat(32)
    private val ip = "100.64.0.12"
    private val prefix = "flitkin-tail:1:$pin:"
    private val proof = ManualProof(ByteArray(32) { it.toByte() })
    private val ready = byteArrayOf(1, 1, 1, 2, 80, 67)

    @Test fun qrIsOnlyAVersionedCertificateAndLiteralAddress() {
        for (host in listOf(ip, "fd7a:115c:a1e0::3")) {
            val qr = TailQr.parse(prefix + host)
            assertEquals(pin, qr.pin)
            assertEquals(host, qr.host)
        }
        for (invalid in listOf("10.0.0.8", "100.064.0.1", "100.256.0.1", "100.63.1.1", "[fd7a:115c:a1e0::1]",
            "::ffff:100.64.0.1", "fd7a:115c:a1e0::1%wlan0", "pc.lab.ts.net", "$ip:27485", "$ip ", "$ip#123456"))
            assertThrows(IllegalArgumentException::class.java) { TailQr.parse(prefix + invalid) }
        for (invalid in listOf(prefix.replace(":1:", ":2:"), prefix.replace(pin, pin.uppercase()), prefix.dropLast(2), "FK3|"))
            assertThrows(IllegalArgumentException::class.java) { TailQr.parse(invalid + ip) }
    }

    @Test fun privateNamesRequireAnExclusiveMagicDnsResolver() {
        val props = LinkProperties()
        assertFalse(props.hasMagicDns())
        val magicDns = InetAddress.getByName("100.100.100.100")
        props.setDnsServers(listOf(magicDns))
        assertTrue(props.hasMagicDns())
        props.setDnsServers(listOf(magicDns, InetAddress.getByName("192.0.2.1")))
        assertFalse(props.hasMagicDns())
    }

    @Test fun autoMatchUsesOneScopedMagicNameAndRequiresAVerifiedNewRoute() {
        assertEquals("office-pc.lab.ts.net", tailMagicHost("Office-PC.local", "lab.ts.net."))
        assertEquals("office-pc.lab.ts.net", tailMagicHost("Office PC", "lab.ts.net"))
        for (domain in listOf(null, "corp.example", "lab.ts.net.attacker", "ts.net", "one.ts.net two.ts.net"))
            assertNull(tailMagicHost("Office-PC", domain))
        for (name in listOf("pc.evil.org", "192.168.1.1", "x/pc", "-pc", "")) assertNull(tailMagicHost(name, "lab.ts.net"))
        val edit = DeviceDraft(Computer(pin, "Office-PC", tailHint = ip))
        edit.route = TailRoute("", automatic = true)
        assertFalse(edit.canSave(ip))
        edit.lastTest = RouteCheck.Success(checkNotNull(edit.resolved(ip)), TailTest(R.string.vpn, ip, 20, null))
        assertTrue(edit.canSave(ip))
        assertFalse(edit.canSave("100.64.0.21"))
    }

    @Test fun qrCannotOverrideAnotherIdentityOrGrantCellularAndStandby() {
        val qr = TailQr.parse(prefix + ip)
        val peer = Computer(pin, "Desk")
        val edit = DeviceDraft(peer)
        assertThrows(IllegalArgumentException::class.java) { edit.scanned(TailQr.parse(prefix.replace(pin, "0".repeat(64)) + ip)) }
        assertNull(edit.route)
        assertThrows(IllegalArgumentException::class.java) { DeviceDraft(peer.copy(expires = Long.MAX_VALUE)).scanned(qr) }
        assertThrows(IllegalArgumentException::class.java) { DeviceDraft(peer.copy(phoneAddress = "192.168.1.5")).scanned(qr) }
        edit.scanned(qr)
        assertEquals(TailRoute(ip), edit.route)
        assertFalse(edit.canSave(null))
    }

    @Test fun bothApprovalsPrecedeDurableSaveAndReceipt() = runBlocking {
        val sent = ByteArrayOutputStream()
        val input = DataInputStream((ready + byteArrayOf(1, 1)).inputStream())
        var saved = false
        tailPairExchange(input, sent, "A", proof, { name, code ->
            assertEquals("PC", name)
            assertEquals("498971", code)
            assertArrayEquals(byteArrayOf(1, 2, 1, 65), sent.toByteArray())
            true
        }) { name, key ->
            assertEquals("PC", name)
            assertEquals("54450aff30694125cb496113bbb2ee12c7648db2b1ced0b47ea5898500427962", key.joinToString("") { "%02x".format(it) })
            assertEquals(1, input.available())
            assertArrayEquals(byteArrayOf(1, 2, 1, 65, 1), sent.toByteArray())
            saved = true
        }
        assertTrue(saved)
        assertArrayEquals(byteArrayOf(1, 2, 1, 65, 1, 1), sent.toByteArray())
    }

    @Test fun invalidStatusHelloOrEitherDeclineCannotSave() {
        for (reply in listOf(byteArrayOf(2), byteArrayOf(3), byteArrayOf(4), byteArrayOf(5), byteArrayOf(0),
            byteArrayOf(1, 1, 2, 1, 65), byteArrayOf(1, 2, 1, 1, 65), byteArrayOf(1, 1, 1, 0),
            byteArrayOf(1, 1, 1, 1, 10), ready + byteArrayOf(2), ready + byteArrayOf(1, 1))) {
            val sent = ByteArrayOutputStream()
            assertThrows(Exception::class.java) {
                runBlocking {
                    withTimeout(1500) {
                        tailPairExchange(DataInputStream(reply.inputStream()), sent, "A", proof, { _, _ ->
                            if (reply.size == ready.size + 1) awaitCancellation()
                            assertEquals(ready.size + 2, reply.size)
                            false
                        }) { _, _ -> fail("unexpected save") }
                    }
                }
            }.also { assertFalse(it is TimeoutCancellationException) }
            if (reply.size == ready.size + 2) assertEquals(2, sent.toByteArray().last().toInt())
        }
    }

    @Test fun explicitMagicDnsSurvivesAnAddressChangeWithoutEnablingReceiving() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        val route = TailRoute("studio.lab.ts.net")
        val discovery = proof.tag("FlitKin/5/computer-discovery")
        try {
            for (invalid in listOf(TailRoute("local.example"), route.copy(receive = true), route.copy(automatic = true))) {
                assertThrows(IllegalArgumentException::class.java) {
                    Computers.saveTailPair(app, pin, "Studio", invalid, discovery) {}
                }
            }
            Computers.saveTailPair(app, pin, "Studio", route, discovery) {}
            val peer = Computers.all.value.single { it.pin == pin }
            assertEquals(route, peer.route)
            assertNull(peer.tailHint)
            assertEquals(route, peer.route?.resolve("100.64.0.42"))
        } finally { Computers.remove(app, pin) }
    }

    @Test fun receiptLossIsNotASecondPairAndDesktopIsNotStoredAsAPhone() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        val route = TailRoute(ip, automatic = true)
        val key = proof.tag("FlitKin/5/computer-discovery")
        try {
            val error = assertThrows(PairFailure::class.java) {
                runBlocking {
                    tailPairExchange(DataInputStream((ready + byteArrayOf(1)).inputStream()), ByteArrayOutputStream(),
                        "A", proof, { _, _ -> true }) { name, discovery -> Computers.saveTailPair(app, pin, name, route, discovery) {} }
                }
            }
            assertEquals(PairProblem.SAVE_RECEIPT, error.problem)
            val peer = Computers.all.value.single { it.pin == pin }
            assertEquals(route, peer.route)
            assertEquals(ip, peer.tailHint)
            assertTrue(peer.permanent && !peer.mobile && peer.clipSync == 0)
            assertArrayEquals(key, Computers.keys[pin])
            assertThrows(IllegalStateException::class.java) { Computers.saveTailPair(app, pin, "Other", route, key) {} }
            assertEquals(peer, Computers.all.value.single { it.pin == pin })
        } finally { Computers.remove(app, pin) }
        assertThrows(CancellationException::class.java) {
            Computers.saveTailPair(app, pin, "Desk", route, key) { throw CancellationException() }
        }
        assertFalse(Computers.trusted(pin))
    }

    @ConscryptMode(ConscryptMode.Mode.OFF)
    @Test fun interop() {
        val path = System.getenv("FLITKIN_TAIL_PAIR_FIXTURE")
        assumeNotNull(path)
        val root = File(path!!)
        val (tls, desktop) = tailTestTLS(root)
        val host = pinOf(desktop.encoded)
        val port = root.resolve("port").readText().toInt()
        fun connect() = tls.socketFactory.createSocket(InetAddress.getByName("127.0.0.1"), port) as SSLSocket
        connect().use { socket ->
            val identity = socket.tailPairIdentity(host)
            assertEquals(host, identity.first)
            assertEquals(pinOf(root.resolve("phone.der").readBytes()), identity.second)
            val input = DataInputStream(socket.inputStream)
            // JDK 17 lacks a TLS exporter API. The loopback fixture supplies this session’s Go exporter.
            val key = ByteArray(32).also(input::readFully)
            runBlocking {
                tailPairExchange(input, socket.outputStream, "Android", ManualProof(key), { _, code ->
                    code == root.resolve("code").readText()
                }) { _, discovery -> root.resolve("discovery").writeBytes(discovery) }
            }
        }
        connect().use { socket ->
            socket.verifyDesktop(host)
            socket.openData(TAIL_PROBE)
        }
    }
}
