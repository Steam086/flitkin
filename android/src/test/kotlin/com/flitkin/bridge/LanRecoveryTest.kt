package com.flitkin.bridge

import android.content.Context
import android.net.IpPrefix
import android.net.LinkProperties
import android.net.RouteInfo
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import java.net.Inet6Address
import java.net.InetAddress
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetwork

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [33])
class LanRecoveryTest {
    @Test fun tileUsesSavedModeWithoutChangingThePreference() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val tile = Robolectric.buildService(BridgeTile::class.java).get()
        for (mode in listOf(RunMode.RESIDENT, RunMode.TEMPORARY)) {
            Bridge.stopped()
            try {
                app.startup.edit { putString("mode", mode.name) }
                tile.onClick()
                assertEquals(Phase.STARTING, Bridge.state.value.phase)
                assertEquals(mode, Bridge.state.value.mode)
                assertEquals(mode == RunMode.RESIDENT, app.startup.getBoolean("enabled", false))
                assertEquals(mode, app.preferredMode)
            } finally { Bridge.stopped() }
        }
    }

    @Test fun preserveLegacyPowerFlagsAndOnlyNegotiateInQuietMode() {
        assertEquals(16, inboxState(0, true, true))
        assertEquals(20, inboxState(0, true, false))
        assertEquals(18, inboxState(6, true, true))
        assertEquals(15, inboxState(15, false, false))
    }

    @Test fun noExtraClipboardLeaseWhenTimerAndDesktopPollOverlap() {
        val lease = ClipRenewal()
        lease.sent(0)
        var count = 0
        for (i in 1..120) {
            val now = i * 30_000L
            val firstPoll = i % 2 == 0
            for (poll in listOf(firstPoll, !firstPoll)) {
                if (lease.due(now, poll)) {
                    count++
                    lease.sent(now)
                }
            }
        }
        assertEquals(120, count)
        assertFalse(lease.due(3_623_999L, true))
        assertTrue(lease.due(3_624_000L, true))
        lease.sent(3_624_000L)
        assertTrue(lease.due(3_654_000L, false))
    }

    @Test fun clipboardAlignsOutOfPhasePollsAndFallsBackOnLoss() {
        val lease = ClipRenewal()
        lease.sent(0)
        assertFalse(lease.due(15_000, true))
        assertFalse(lease.due(30_000, false))
        assertTrue(lease.due(45_000, true))
        lease.sent(45_000)
        assertFalse(lease.due(60_000, false))
        assertTrue(lease.due(75_000, true))
        lease.sent(75_000)
        assertFalse(lease.due(85_000, true))
        assertFalse(lease.due(90_000, false))
        assertTrue(lease.due(120_000, false))
    }

    @Test fun oneScopedBroadcastPerPeerPerMinute() {
        val local = InetAddress.getByName("192.168.2.9")
        val link = WifiLink(ShadowNetwork.newInstance(10), local, emptyList(), prefix = 23)
        assertEquals("192.168.3.255", discoveryBroadcast(link)?.hostAddress)
        for (prefix in listOf(null, 0, 31, 32)) assertNull(discoveryBroadcast(link.copy(prefix = prefix)))
        val budget = BroadcastBudget()
        assertTrue(budget.take("a", 0))
        assertFalse(budget.take("a", 59_999))
        assertTrue(budget.take("b", 59_999))
        assertTrue(budget.take("a", 60_000))
        val manual = BroadcastBudget(3_000L)
        assertTrue(manual.take("a", 60_000))
        assertFalse(manual.take("a", 62_999))
        assertTrue(manual.take("a", 63_000))
        assertFalse(budget.take("a", 63_000))
    }

    @Test fun backgroundScansYieldToForegroundAndRespectGlobalLimitsAndReplay() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        assertTrue(app.startup.getBoolean(BLE_TRANSFER, BLE_TRANSFER_DEFAULT))
        val budget = TransferScanBudget()
        val starts = RecoveryStarts()
        val first = Job()
        val second = Job()
        assertTrue(budget.reserve(first, 0, 1, starts))
        budget.enter()
        assertTrue(first.isCancelled)
        assertFalse(budget.reserve(second, BACKGROUND_BLE_EVENT_COOLDOWN_MS, 2, starts))
        budget.leave()
        assertEquals(1L, budget.tryReserve(second, BACKGROUND_BLE_EVENT_COOLDOWN_MS - 1, 2, starts))
        assertEquals(-1L, budget.tryReserve(second, BACKGROUND_BLE_EVENT_COOLDOWN_MS, 1, starts))
        repeat(3) { assertEquals(0L, starts.reserve(BACKGROUND_BLE_EVENT_COOLDOWN_MS)) }
        assertTrue(budget.tryReserve(second, BACKGROUND_BLE_EVENT_COOLDOWN_MS, 2, starts) > 0L)
        assertTrue(budget.reserve(second, 30_000L, 2, starts))
        second.cancel()
    }

    @Test fun selfCheckRestartsOnlyDeadUdpReaderAndNeverAfterShutdown() {
        val calls = AtomicInteger()
        val listener = DiscoveryListener()
        try {
            repeat(2) {
                val started = CountDownLatch(1)
                val finish = CountDownLatch(1)
                lateinit var worker: Thread
                listener.ensure {
                    worker = Thread.currentThread()
                    calls.incrementAndGet()
                    started.countDown()
                    finish.await(5, TimeUnit.SECONDS)
                }
                assertTrue(started.await(3, TimeUnit.SECONDS))
                listener.ensure { calls.incrementAndGet() }
                finish.countDown()
                worker.join(3000)
                assertFalse(worker.isAlive)
            }
        } finally { listener.close() }
        val after = CountDownLatch(1)
        listener.ensure { after.countDown() }
        assertFalse(after.await(100, TimeUnit.MILLISECONDS))
        assertEquals(2, calls.get())
    }

    @Test
    @Config(sdk = [31, 33])
    fun ipv6DefaultRouteLossAndRestorationUpdateInPlaceAndExportDiagnostics() {
        val local4 = InetAddress.getByName("192.168.10.15")
        val stable6 = InetAddress.getByName("2001:db8:1:2::1") as Inet6Address
        val temp6 = InetAddress.getByName("2001:db8:1:2::2") as Inet6Address
        val routeCtor = RouteInfo::class.java.getDeclaredConstructor(
            IpPrefix::class.java, InetAddress::class.java, String::class.java
        ).apply { isAccessible = true }
        fun route(prefix: String, length: Int, gateway: String?) =
            routeCtor.newInstance(IpPrefix(InetAddress.getByName(prefix), length), gateway?.let(InetAddress::getByName), "wlan0")
        val onLink = LinkProperties().apply {
            interfaceName = "wlan0"
            addRoute(route("0.0.0.0", 0, "192.168.10.1"))
            addRoute(route("fe80::", 64, null))
            addRoute(route("2001:db8:1:2::", 64, null))
        }
        assertFalse(hasIPv6DefaultRoute(onLink))
        val routed = LinkProperties().apply {
            interfaceName = "wlan0"
            onLink.routes.forEach(::addRoute)
            addRoute(route("::", 0, "fe80::1"))
        }
        assertTrue(hasIPv6DefaultRoute(routed))

        val net = ShadowNetwork.newInstance(123)
        val withRoute = WifiLink(net, local4, listOf(stable6, temp6), prefix = 24, ipv6DefaultRoute = true)
        val withoutRoute = withRoute.copy(ipv6DefaultRoute = false)
        assertNotEquals(withRoute, withoutRoute)
        val bound = setOf(stable6, temp6)
        assertEquals(listOf(stable6, temp6), withRoute.reorderedListeners(withoutRoute, bound))
        assertEquals(listOf(stable6, temp6), withoutRoute.reorderedListeners(withRoute, bound))
        assertTrue(Ipv6Failure.NoDefaultRoute.message.isNotBlank())
        val remote = InetAddress.getByName("2001:db8:1:3::7")
        val state = BridgeState(boundV6 = listOf(stable6), ipv6Failure = Ipv6Failure.NoDefaultRoute,
            ipv6Routes = onLink.specificIPv6Routes())
        assertTrue(state.missingIPv6Route(remote))
        assertFalse(state.missingIPv6Route(InetAddress.getByName("2001:db8:8::7")))
        onLink.addRoute(route("2001:db8:1:3::", 64, "fe80::2"))
        val specific = onLink.specificIPv6Routes()
        assertFalse(state.copy(ipv6Routes = specific).missingIPv6Route(remote))
        assertEquals(listOf(stable6, temp6), withoutRoute.reorderedListeners(withoutRoute.copy(ipv6Routes = specific), bound))

        val now = System.currentTimeMillis()
        for ((level, status) in listOf(LogLevel.WARN to LogStatus.WARNING, LogLevel.INFO to LogStatus.OK)) {
            val line = DiagnosticRecord(1, LogEvent.DISCOVERY, level, status, time = now, stage = LanStage.NETWORK).json().toString()
            assertNotNull(DiagnosticRecord.forExport(line, now))
        }
    }

    @Test fun missingDefaultRouteSkipsOnlyUnroutedReconnectTargetsUntilRecovery() {
        val local = InetAddress.getByName("192.168.10.15")
        val stable = InetAddress.getByName("2001:db8:1:2::1") as Inet6Address
        val temporary = InetAddress.getByName("2001:db8:1:2::2") as Inet6Address
        val state = BridgeState(Phase.LISTENING, local.hostAddress!!, listOf(stable, temporary),
            ipv6Failure = Ipv6Failure.NoDefaultRoute)
        val v4 = InetAddress.getByName("192.168.10.20")
        val neighbor = InetAddress.getByName("2001:db8:1:2::3")
        val remote = InetAddress.getByName("2001:db8:1:3::4")
        val ticket = NearbyTicket("pin", 1120, ByteArray(20), listOf(v4, remote, neighbor).map {
            java.net.InetSocketAddress(it, 45678)
        })
        fun targets(s: BridgeState) = nearbyDials(s, ticket, local, 24).map { it.remote.address }
        assertEquals(listOf(v4, neighbor, neighbor), targets(state))
        assertEquals(listOf(v4, remote, neighbor, remote, neighbor), targets(state.copy(ipv6Failure = null)))
    }

    @Test fun wifiDiagnosticsDistinguishAddressRotationFromRouteRecoveryAndWifiLoss() {
        val wifi = WifiLink(ShadowNetwork.newInstance(128), InetAddress.getByName("192.168.10.15"),
            listOf(InetAddress.getByName("2001:db8:1:2::1") as Inet6Address))
        val missing = wifi.copy(ipv6DefaultRoute = false)
        val rotated = missing.copy(ipv6 = listOf(InetAddress.getByName("2001:db8:1:2::2") as Inet6Address))
        Diagnostics.wifi(null, wifi, LanStage.NETWORK)
        Diagnostics.wifi(wifi, missing, LanStage.HEALTH)
        Diagnostics.wifi(missing, rotated, LanStage.RESUME)
        Diagnostics.wifi(rotated, wifi, LanStage.RECHECK)
        Diagnostics.wifi(wifi, null, LanStage.NETWORK)
        val rows = businessEvents(LogEvent.DISCOVERY, LogEvent.SERVICE_NETWORK)
        assertEquals(listOf("wifi_changed", "ipv6_no_default_route", "ipv6_route_restored", "wifi_lost"),
            rows.map { it.getString("Reason") })
        assertEquals(listOf("network", "health", "recheck", "network"), rows.map { it.getString("Stage") })
        assertEquals(listOf("ok", "warning", "ok", "ok"), rows.map { it.getString("Status") })
        assertFalse(rows.toString().contains("192.168."))
        assertFalse(rows.toString().contains("2001:db8"))
    }

    @Test fun routeReasonsSurvivePrivateDiagnosticExport() {
        val now = System.currentTimeMillis()
        for ((reason, trigger) in listOf("ipv6_no_default_route" to LanStage.NETWORK,
            "ipv6_route_restored" to LanStage.RECHECK, "ipv6_route_restored" to LanStage.MANUAL,
            "ipv6_route_restored" to LanStage.RESUME, "ipv6_no_default_route" to LanStage.HEALTH,
            "wifi_changed" to LanStage.NETWORK, "wifi_lost" to LanStage.NETWORK,
            "vpn_active" to LanStage.VPN, "vpn_inactive" to LanStage.VPN)) {
            val event = if (reason.startsWith("ipv6_")) LogEvent.DISCOVERY else LogEvent.SERVICE_NETWORK
            val line = DiagnosticRecord(1, event, LogLevel.INFO, LogStatus.OK, time = now,
                stage = trigger, reason = reason).json()
            val exported = DiagnosticRecord.parse(line.toString(), now)
            assertEquals(reason, exported?.getString("Reason"))
            assertEquals(trigger.name.lowercase(), exported?.getString("Stage"))
            assertNull(DiagnosticRecord.forExport(line.put("Reason", "192.168.1.23").toString(), now))
        }
    }

    @Test fun lostRouteSuspendsCachedV6NoticesAndRecoveryResumesThemInPlace() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val pin = "c".repeat(64)
        val local = InetAddress.getByName("192.168.10.15")
        val source = InetAddress.getByName("2001:db8:1:2::1") as Inet6Address
        val peer = InetAddress.getByName("2001:db8:1:3::1")
        val wifi = WifiLink(ShadowNetwork.newInstance(127), local, listOf(source))
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val waits = Channel<Long>(Channel.UNLIMITED)
        val gate = CompletableDeferred<Unit>()
        Computers.savePair(app, pin, "Desktop", false, peer, null, true)
        Bridge.started(RunMode.RESIDENT)
        try {
            java.net.Socket().use { socket ->
                assertTrue(Computers.sessions.attach(socket, pin) { true })
                try { Computers.learnLAN(app, socket, pin, peer) } finally { Computers.sessions.detach(socket) }
            }
            Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = local.hostAddress!!,
                boundV6 = listOf(source), wifiNetwork = wifi.network, ipv6Failure = Ipv6Failure.NoDefaultRoute) }
            LanNotices(app, wifi, power) { ms -> waits.trySend(ms); gate.await() }.use { notices ->
                notices.disconnected(pin, source)
                assertNull(kotlinx.coroutines.withTimeoutOrNull(200) { waits.receive() })
                Bridge.updateSession { it.copy(ipv6Failure = null) }
                notices.routeRestored()
                assertEquals(1_000L, withTimeout(3_000) { waits.receive() })
            }
        } finally {
            gate.complete(Unit)
            power.stop()
            Bridge.stopped()
            Computers.remove(app, pin)
        }
    }

    @Test fun manualRetryCoalescesWithoutPostponingTheBurst() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val pin = "d".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(125), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val waits = Channel<Pair<Long, CompletableDeferred<Unit>>>(Channel.UNLIMITED)
        Computers.savePair(app, pin, "Desktop", false, InetAddress.getByName("192.168.10.20"), null, true)
        Bridge.started(RunMode.RESIDENT)
        try {
            LanNotices(app, wifi, power) { ms ->
                val gate = CompletableDeferred<Unit>()
                waits.send(ms to gate)
                gate.await()
            }.use { notices ->
                notices.retry(pin)
                for (pause in listOf(1000L, 2000L, 4000L, 8000L)) {
                    val (ms, gate) = withTimeout(3000) { waits.receive() }
                    assertEquals(pause, ms)
                    repeat(3) { notices.retry(pin) }
                    gate.complete(Unit)
                }
                assertNull(kotlinx.coroutines.withTimeoutOrNull(200) { waits.receive() })
                notices.retry(pin)
                val (_, connected) = withTimeout(3000) { waits.receive() }
                notices.connected(pin)
                connected.complete(Unit)
                assertNull(kotlinx.coroutines.withTimeoutOrNull(200) { waits.receive() })
                notices.retry(pin)
                val (_, revoked) = withTimeout(3000) { waits.receive() }
                Computers.remove(app, pin)
                revoked.complete(Unit)
                assertNull(kotlinx.coroutines.withTimeoutOrNull(200) { waits.receive() })
            }
        } finally {
            power.stop()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun routeRestoredTriggersFastDesktopRecoveryOnlyForMissingPeers() = runBlocking {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val pin = "f".repeat(64)
        val local4 = InetAddress.getByName("192.168.10.15")
        val desktop4 = InetAddress.getByName("192.168.10.20")
        val wifi = WifiLink(ShadowNetwork.newInstance(124), local4, emptyList(), prefix = 24)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val waits = Channel<Long>(Channel.UNLIMITED)
        val gate = CompletableDeferred<Unit>()
        Computers.savePair(app, pin, "Mac", false, desktop4, null, true)
        Bridge.started(RunMode.RESIDENT)
        try {
            LanNotices(app, wifi, power) { millis ->
                waits.trySend(millis)
                gate.await()
            }.use { notices ->
                Bridge.updateSession { it.withControls(setOf(pin)) }
                notices.routeRestored()
                kotlinx.coroutines.delay(100)
                assertTrue(waits.tryReceive().isFailure)

                notices.sleep()
                Bridge.updateSession { it.withControls(emptySet()) }
                notices.routeRestored()
                kotlinx.coroutines.delay(100)
                assertTrue(waits.tryReceive().isFailure)
            }

            LanNotices(app, wifi, power) { millis ->
                waits.trySend(millis)
                gate.await()
            }.use { notices ->
                notices.routeRestored()
                assertEquals(1_000L, withTimeout(3_000) { waits.receive() })
            }
        } finally {
            gate.complete(Unit)
            power.stop()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }
}
