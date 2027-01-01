package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.net.Inet6Address
import java.net.InetAddress
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.CyclicBarrier
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import javax.net.ssl.SSLPeerUnverifiedException
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class PairRaceTest {
    private val qr = "FK4|TWFj|192.168.1.2|3000|${"aa".repeat(32)}|${"bb".repeat(32)}|1120|2001:db8:11::5|4000"
    private val invite = Invitation.parse(qr, 1000)

    @Test fun exactlyTwoNumericLanEndpointsWithOneIdentity() {
        assertEquals("192.168.1.2", invite.ip.hostAddress)
        assertEquals(3000, invite.port)
        val alt = checkNotNull(invite.alternate)
        assertEquals(InetAddress.getByName("2001:db8:11::5"), alt.address)
        assertEquals(4000, alt.port)
        for (bad in listOf(qr + "|extra", qr.dropLast(5), qr.replace("FK4", "FK3"), qr.replace("FK4", "FK3A"),
            qr.replace("192.168.1.2", "2001:db8::1"), qr.replace("192.168.1.2", "8.8.8.8"),
            qr.replace("3000", "80"), qr.replace("4000", "65536"), qr.replace("4000", "+4000"),
            qr.replace("1120", "1000"), qr.replace("1120", "1151"))) {
            assertThrows(IllegalArgumentException::class.java) { Invitation.parse(bad, 1000) }
        }
        for (bad in listOf("localhost", "192.168.1.3", "::1", "fe80::1%1", "fd00::1", "::ffff:c0a8:101")) {
            assertThrows(IllegalArgumentException::class.java) { Invitation.parse(qr.replace("2001:db8:11::5", bad), 1000) }
        }
    }

    @Test fun fastV4ClaimsOnlyOnceEvenIfReverseVerificationFails() {
        val race = PairRace(PairDial(invite))
        val calls = AtomicInteger()
        val error = assertThrows(PairFailure::class.java) {
            race.run { dial, claim ->
                calls.incrementAndGet()
                assertSame(race.first, dial)
                assertTrue(claim())
                throw PairFailure(PairProblem.REVERSE_VERIFY)
            }
        }
        assertEquals(PairProblem.REVERSE_VERIFY, error.problem)
        assertEquals(1, calls.get())
        assertTrue(race.first.raw.isClosed)
    }

    @Test fun blockedIpv4FallsBackWithoutLeakingItsVpnHint() {
        val race = PairRace(PairDial(invite))
        race.run { dial, claim ->
            if (dial === race.first) {
                dial.vpnRestricted = true
                throw PairFailure(PairProblem.UNREACHABLE)
            }
            val selected = dial.target as Invitation
            assertTrue(selected.ip is Inet6Address)
            assertEquals(invite.pin, selected.pin)
            assertArrayEquals(invite.token, selected.token)
            assertEquals(invite.expires, selected.expires)
            assertTrue(claim())
            assertTrue(race.first.raw.isClosed)
        }
        assertEquals(invite.alternate!!.address, race.selected.target.ip)
        assertFalse(race.selected.vpnRestricted)
        assertTrue(race.selected.raw.isClosed)
    }

    @Test fun concurrentHandshakesProduceOneClaim() {
        val race = PairRace(PairDial(invite))
        val both = CyclicBarrier(2)
        val claims = AtomicInteger()
        race.run { _, claim ->
            both.await(3, TimeUnit.SECONDS)
            if (claim()) claims.incrementAndGet()
        }
        assertEquals(1, claims.get())
    }

    @Test fun cancellationClosesBothSocketsBeforeEitherCanClaim() {
        val race = PairRace(PairDial(invite))
        val ready = CountDownLatch(2)
        val release = CountDownLatch(1)
        val claims = AtomicInteger()
        val closed = AtomicInteger()
        val result = CompletableFuture.runAsync {
            race.run { dial, claim ->
                ready.countDown()
                release.await(3, TimeUnit.SECONDS)
                if (dial.raw.isClosed) closed.incrementAndGet()
                if (claim()) claims.incrementAndGet()
            }
        }
        assertTrue(ready.await(3, TimeUnit.SECONDS))
        race.cancel()
        release.countDown()
        result.get(3, TimeUnit.SECONDS)
        assertEquals(2, closed.get())
        assertEquals(0, claims.get())
    }

    @Test fun reportBothFailuresButNeverHideCertificateErrors() {
        val race = PairRace(PairDial(invite))
        val error = assertThrows(PairRoutesFailed::class.java) {
            race.run { dial, _ ->
                dial.vpnRestricted = dial === race.first
                throw PairFailure(if (dial === race.first) PairProblem.UNREACHABLE else PairProblem.TIMEOUT)
            }
        }
        val issue = Pairing(invite, true).issue(error, true, false)
        assertEquals(tr(R.string.wifi_binding_limited), issue.tip)
        assertTrue(issue.detail.contains("IPv4 不可达，IPv6 超时"))
        assertFalse(issue.detail.contains("切换地址"))
        assertTrue(issue.detail.length < 50)
        val next = PairRace(PairDial(invite))
        assertThrows(SSLPeerUnverifiedException::class.java) {
            next.run { dial, _ ->
                if (dial === next.first) throw PairFailure(PairProblem.SUBNET)
                throw SSLPeerUnverifiedException("wrong pin")
            }
        }
    }

    @Test fun matchingBoundAddressCanBeNonPreferred() {
        fun local(text: String) = InetAddress.getByName(text) as Inet6Address
        val first = local("2001:db8:40::1")
        val second = local("2001:db8:10::2")
        val phone = BridgeState(Phase.LISTENING, "192.168.1.5", listOf(first, second))
        val ip = invite.alternate!!.address
        assertEquals(second, phone.pairSource(ip, qr = true))
        assertFalse(sameIPv6Site(phone.pairSource(ip, qr = false), ip, qr = false))
    }
}
