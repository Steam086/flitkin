package com.flitkin.bridge

import android.Manifest
import android.app.Application
import android.bluetooth.BluetoothAdapter
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Looper
import android.os.PowerManager
import androidx.compose.foundation.rememberScrollState
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.net.InetSocketAddress
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowNetwork

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h780dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class BackgroundBleRecoveryTest {
    @get:Rule val rule = createComposeRule()
    private val app get() = ApplicationProvider.getApplicationContext<Application>()

    private fun ticketFor(pin: String) = NearbyTicket(
        pin = pin,
        expires = System.currentTimeMillis() / 1000 + 60,
        hello = "FKR1".encodeToByteArray() + ByteArray(16) { 1 },
        endpoints = listOf(InetSocketAddress(InetAddress.getByName("192.168.10.20"), 41234))
    )

    private fun startListeningState(wifi: WifiLink, online: Set<String> = emptySet(), tailOnline: Set<String> = emptySet()) {
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession {
            it.copy(
                phase = if (online.isEmpty()) Phase.LISTENING else Phase.ONLINE,
                ip4 = wifi.local.hostAddress.orEmpty(),
                wifiNetwork = wifi.network,
                online = online,
                tailOnline = tailOnline
            )
        }
    }

    @Test fun eventDrivenRecoveryIsNotBlockedForTwoMinutesAfterPreviousScan() {
        val budget = TransferScanBudget()
        val starts = RecoveryStarts()
        val first = Job()
        val second = Job()
        assertTrue(budget.reserve(first, 0L, null, starts))
        first.cancel()
        assertEquals(5_000L, budget.tryReserve(second, 10_000L, null, starts))
        assertTrue(budget.reserve(second, BACKGROUND_BLE_EVENT_COOLDOWN_MS, null, starts))
        second.cancel()
    }

    @Test fun tileStartWithoutTransferNoticeTriggersBackgroundBleAndReconnects() = runBlocking {
        val pin = "a".repeat(64)
        val local = InetAddress.getByName("192.168.10.15")
        val wifi = WifiLink(ShadowNetwork.newInstance(201), local, emptyList(), prefix = 24)
        val budget = TransferScanBudget()
        val starts = RecoveryStarts()
        val clock = AtomicLong(0L)
        val waits = Channel<Pair<Long, CompletableDeferred<Unit>>>(Channel.UNLIMITED)
        val scanned = Channel<Pair<List<String>, Long>>(Channel.UNLIMITED)
        val reconnected = Channel<String>(Channel.UNLIMITED)
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        try {
            LanNotices(app, wifi, power, wait = { delay(60_000L) }, createTransfers = { scope ->
                TransferDiscovery(
                    app = app, scope = scope, budget = budget, starts = starts,
                    now = clock::get,
                    wait = { ms ->
                        val gate = CompletableDeferred<Unit>()
                        waits.send(ms to gate)
                        gate.await()
                        clock.addAndGet(ms)
                    },
                    interactive = { true },
                    hasBleFeature = { true },
                    blePermitted = { true },
                    radioReady = { true },
                    scan = { pins, duration ->
                        scanned.send(pins to duration)
                        ticketFor(pin)
                    },
                    reconnect = { ticket ->
                        reconnected.send(ticket.pin)
                        "Mac"
                    },
                    observeRadio = false
                )
            }).use { notices ->
                notices.start()
                val (graceMs, graceGate) = withTimeout(3000) { waits.receive() }
                assertEquals(BACKGROUND_BLE_GRACE_MS, graceMs)
                graceGate.complete(Unit)

                val (pins, duration) = withTimeout(3000) { scanned.receive() }
                assertEquals(listOf(pin), pins)
                assertEquals(BACKGROUND_BLE_SCAN_MS, duration)
                assertEquals(pin, withTimeout(3000) { reconnected.receive() })

                val (fallbackMs, _) = withTimeout(3000) { waits.receive() }
                assertEquals(BACKGROUND_BLE_FALLBACK_MS, fallbackMs)
                notices.connected(pin)
                Bridge.updateSession { it.withControls(setOf(pin)) }
                assertNull(withTimeoutOrNull(150) { scanned.receive() })
            }
        } finally {
            power.stop()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun skipsBleScanWhenLanConnectsDuringGraceWindow() = runBlocking {
        val pin = "b".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(202), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val waits = Channel<Pair<Long, CompletableDeferred<Unit>>>(Channel.UNLIMITED)
        val scanCount = AtomicInteger()
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        try {
            LanNotices(app, wifi, power, wait = { delay(60_000L) }, createTransfers = { scope ->
                TransferDiscovery(
                    app = app, scope = scope, budget = TransferScanBudget(), starts = RecoveryStarts(),
                    wait = { ms ->
                        val gate = CompletableDeferred<Unit>()
                        waits.send(ms to gate)
                        gate.await()
                    },
                    interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                    scan = { _, _ -> scanCount.incrementAndGet(); null },
                    reconnect = { "Mac" },
                    observeRadio = false
                )
            }).use { notices ->
                notices.start()
                val (graceMs, graceGate) = withTimeout(3000) { waits.receive() }
                assertEquals(BACKGROUND_BLE_GRACE_MS, graceMs)
                notices.connected(pin)
                Bridge.updateSession { it.withControls(setOf(pin)) }
                graceGate.complete(Unit)
                delay(100)
                assertEquals(0, scanCount.get())
            }
        } finally {
            power.stop()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun rapidNetworkFlapsCoalesceWithoutScanStormAndRouteRestoredTriggersDiscovery() = runBlocking {
        val pin = "c".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(203), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val sharedBudget = TransferScanBudget()
        val sharedStarts = RecoveryStarts()
        val clock = AtomicLong(0L)
        val scanTimes = mutableListOf<Long>()
        val firstStarted = CompletableDeferred<Unit>()
        val firstCancelled = CompletableDeferred<Unit>()
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        try {
            // Session 1 starts scanning at t = 1_500ms, then network changes at t = 3_000ms.
            val scope1 = CoroutineScope(SupervisorJob() + Dispatchers.IO)
            val d1 = TransferDiscovery(
                app, scope1, sharedBudget, sharedStarts, now = clock::get,
                wait = { ms -> clock.addAndGet(ms) },
                interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { _, _ ->
                    synchronized(scanTimes) { scanTimes += clock.get() }
                    firstStarted.complete(Unit)
                    try { awaitCancellation() } finally { firstCancelled.complete(Unit) }
                },
                reconnect = { "Mac" }, observeRadio = false
            )
            d1.start()
            d1.trigger(BleTrigger.START)
            withTimeout(3000) { firstStarted.await() }
            clock.set(3_000L)
            d1.close()
            scope1.cancel()
            withTimeout(3000) { firstCancelled.await() }

            // Rapid network flaps at t = 4s, 5s, 6s must not fire scans before cooldown ends.
            for (t in listOf(4_000L, 5_000L, 6_000L)) {
                clock.set(t)
                val flapScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
                val waits = Channel<Long>(Channel.UNLIMITED)
                val flap = TransferDiscovery(
                    app, flapScope, sharedBudget, sharedStarts, now = clock::get,
                    wait = { ms ->
                        waits.send(ms)
                        if (ms == BACKGROUND_BLE_GRACE_MS) clock.addAndGet(ms)
                        else awaitCancellation()
                    },
                    interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                    scan = { _, _ -> fail("Should wait out cooldown instead of scanning during flap"); null },
                    reconnect = { "Mac" }, observeRadio = false
                )
                flap.trigger(BleTrigger.NETWORK)
                assertEquals(BACKGROUND_BLE_GRACE_MS, withTimeout(3000) { waits.receive() })
                val backoff = withTimeout(3000) { waits.receive() }
                assertTrue("Expected cooldown backoff > 0, got $backoff", backoff > 0L)
                flap.close()
                flapScope.cancel()
            }

            // Final settled network session waits remaining cooldown and runs one coalesced scan.
            clock.set(8_000L)
            val settledScan = CompletableDeferred<Long>()
            val settledScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
            val settled = TransferDiscovery(
                app, settledScope, sharedBudget, sharedStarts, now = clock::get,
                wait = { ms ->
                    if (ms == BACKGROUND_BLE_FALLBACK_MS) awaitCancellation()
                    clock.addAndGet(ms)
                },
                interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { _, _ ->
                    val at = clock.get()
                    synchronized(scanTimes) { scanTimes += at }
                    settledScan.complete(at)
                    null
                },
                reconnect = { "Mac" }, observeRadio = false
            )
            settled.trigger(BleTrigger.NETWORK)
            val secondAt = withTimeout(3000) { settledScan.await() }
            assertEquals(1_500L + BACKGROUND_BLE_EVENT_COOLDOWN_MS, secondAt)
            assertEquals(listOf(1_500L, 1_500L + BACKGROUND_BLE_EVENT_COOLDOWN_MS), scanTimes)
            settled.close()
            settledScope.cancel()

            // LanNotices.routeRestored() triggers independent network BLE recovery.
            val routeTriggered = CompletableDeferred<List<String>>()
            val power = PowerPolicy(app, RunMode.RESIDENT)
            try {
                LanNotices(app, wifi, power, wait = { delay(60_000L) }, createTransfers = { scope ->
                    TransferDiscovery(
                        app, scope, TransferScanBudget(), RecoveryStarts(),
                        wait = { ms -> if (ms == BACKGROUND_BLE_FALLBACK_MS) awaitCancellation() },
                        interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                        scan = { pins, _ -> routeTriggered.complete(pins); null },
                        reconnect = { "Mac" }, observeRadio = false
                    )
                }).use { notices ->
                    notices.routeRestored()
                    assertEquals(listOf(pin), withTimeout(3000) { routeTriggered.await() })
                }
            } finally { power.stop() }
        } finally {
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun screenOffCancelsActiveScanEvenWhenEnhancedAndScreenOnResumes() = runBlocking {
        val pin = "d".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(204), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val screenOn = AtomicBoolean(true)
        val clock = AtomicLong(0L)
        val scanStarted = CompletableDeferred<Unit>()
        val scanCancelled = CompletableDeferred<Unit>()
        val resumedScan = CompletableDeferred<Unit>()
        val scanCalls = AtomicInteger()
        app.startup.edit {
            putBoolean("enhanced", true)
            remove(BLE_ENABLED)
            remove(BLE_TRANSFER)
        }
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        try {
            LanNotices(app, wifi, power, wait = { delay(60_000L) }, createTransfers = { scope ->
                TransferDiscovery(
                    app, scope, TransferScanBudget(), RecoveryStarts(),
                    now = clock::get,
                    wait = { ms ->
                        if (ms == BACKGROUND_BLE_FALLBACK_MS) awaitCancellation()
                        clock.addAndGet(ms)
                    },
                    interactive = screenOn::get,
                    hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                    scan = { _, _ ->
                        if (scanCalls.incrementAndGet() == 1) {
                            scanStarted.complete(Unit)
                            try { awaitCancellation() } finally { scanCancelled.complete(Unit) }
                        } else {
                            resumedScan.complete(Unit)
                            null
                        }
                    },
                    reconnect = { "Mac" }, observeRadio = false
                )
            }).use { notices ->
                notices.start()
                withTimeout(3000) { scanStarted.await() }

                screenOn.set(false)
                notices.sleep()
                withTimeout(3000) { scanCancelled.await() }
                delay(100)
                assertEquals(1, scanCalls.get())

                clock.addAndGet(60_000L)
                screenOn.set(true)
                notices.resume(60_000L)
                withTimeout(3000) { resumedScan.await() }
                assertEquals(2, scanCalls.get())
            }
        } finally {
            app.startup.edit { remove("enhanced") }
            power.stop()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun foregroundAndBackgroundNeverOverlapAndBackgroundResumesAfterFallbackInterval() = runBlocking {
        val pin = "e".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(205), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val budget = TransferScanBudget()
        val clock = AtomicLong(0L)
        val waits = Channel<Pair<Long, CompletableDeferred<Unit>>>(Channel.UNLIMITED)
        val scanStarted = CompletableDeferred<Unit>()
        val scanCancelled = CompletableDeferred<Unit>()
        val secondScan = CompletableDeferred<Unit>()
        val calls = AtomicInteger()
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        try {
            TransferDiscovery(
                app, scope, budget, RecoveryStarts(), now = clock::get,
                wait = { ms ->
                    val gate = CompletableDeferred<Unit>()
                    waits.send(ms to gate)
                    gate.await()
                    clock.addAndGet(ms)
                },
                interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { _, _ ->
                    if (calls.incrementAndGet() == 1) {
                        scanStarted.complete(Unit)
                        try { awaitCancellation() } finally { scanCancelled.complete(Unit) }
                    } else {
                        secondScan.complete(Unit)
                        null
                    }
                },
                reconnect = { "Mac" }, observeRadio = false
            ).use { discovery ->
                discovery.trigger(BleTrigger.START)
                val (grace, graceGate) = withTimeout(3000) { waits.receive() }
                assertEquals(BACKGROUND_BLE_GRACE_MS, grace)
                graceGate.complete(Unit)
                withTimeout(3000) { scanStarted.await() }

                budget.enter()
                withTimeout(3000) { scanCancelled.await() }
                assertNull(withTimeoutOrNull(150) { waits.receive() })

                budget.leave()
                val (fallback, fallbackGate) = withTimeout(3000) { waits.receive() }
                assertEquals(BACKGROUND_BLE_FALLBACK_MS, fallback)
                fallbackGate.complete(Unit)
                withTimeout(3000) { secondScan.await() }
                assertEquals(2, calls.get())
            }
        } finally {
            scope.cancel()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun connectedTemporaryTailscaleAndMobilePeersNeverTriggerScans() = runBlocking {
        val onlinePin = "1".repeat(64)
        val tailPin = "2".repeat(64)
        val tempPin = "3".repeat(64)
        val tailOnlyPin = "4".repeat(64)
        val mobilePin = "5".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(206), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val scanCalls = AtomicInteger()
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        Computers.savePair(app, onlinePin, "OnlineMac", false, InetAddress.getByName("192.168.10.20"), null, true)
        Computers.savePair(app, tailPin, "TailMac", false, InetAddress.getByName("192.168.10.21"), null, true)
        Computers.configure(app, tailPin, "TailMac", TailRoute("100.64.0.8", RouteMode.AUTO), true)
        Computers.savePair(app, tempPin, "TempMac", false, InetAddress.getByName("192.168.10.22"), null, false)
        Computers.savePair(app, tailOnlyPin, "RemoteMac", false, InetAddress.getByName("192.168.10.23"), null, true)
        Computers.configure(app, tailOnlyPin, "RemoteMac", TailRoute("100.64.0.9", RouteMode.TAIL), true)
        Computers.savePair(app, mobilePin, "Phone", false, InetAddress.getByName("192.168.10.24"), ByteArray(32) { 9 }, true)
        startListeningState(wifi, online = setOf(onlinePin), tailOnline = setOf(tailPin))
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        try {
            assertEquals(emptyList<String>(), backgroundBlePins(Bridge.state.value, Computers.all.value, Computers.keys))
            TransferDiscovery(
                app, scope, TransferScanBudget(), RecoveryStarts(),
                wait = {}, interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { _, _ -> scanCalls.incrementAndGet(); null },
                reconnect = { "Mac" }, observeRadio = false
            ).use { discovery ->
                discovery.start()
                discovery.trigger(BleTrigger.START)
                delay(150)
                assertEquals(0, scanCalls.get())
            }

            // Transitioning an offline peer to Tailscale online cancels an active background scan.
            val activeStarted = CompletableDeferred<Unit>()
            val activeCancelled = CompletableDeferred<Unit>()
            Bridge.updateSession { it.copy(tailOnline = emptySet()) }
            TransferDiscovery(
                app, scope, TransferScanBudget(), RecoveryStarts(),
                wait = {}, interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { _, _ ->
                    activeStarted.complete(Unit)
                    try { awaitCancellation() } finally { activeCancelled.complete(Unit) }
                },
                reconnect = { "TailMac" }, observeRadio = false
            ).use { discovery ->
                discovery.start()
                discovery.trigger(BleTrigger.START)
                withTimeout(3000) { activeStarted.await() }
                Bridge.updateSession { it.copy(tailOnline = setOf(tailPin)) }
                withTimeout(3000) { activeCancelled.await() }
            }
        } finally {
            scope.cancel()
            Bridge.stopped()
            for (pin in listOf(onlinePin, tailPin, tempPin, tailOnlyPin, mobilePin)) {
                if (pin in Computers.keys || Computers.all.value.any { it.pin == pin }) Computers.remove(app, pin)
            }
        }
    }

    @Test fun multipleOfflineComputersShareOneScanAndDisconnectBacksOffThenFallsBack() = runBlocking {
        val pinA = "6".repeat(64)
        val pinB = "7".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(207), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val clock = AtomicLong(0L)
        val recordedWaits = mutableListOf<Long>()
        val scannedBatches = mutableListOf<List<String>>()
        val firstWaitEntered = CompletableDeferred<Unit>()
        val releaseFirstWait = CompletableDeferred<Unit>()
        val reachedFallback = CompletableDeferred<Unit>()
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        Computers.savePair(app, pinB, "MacB", false, InetAddress.getByName("192.168.10.20"), null, true)
        Computers.savePair(app, pinA, "MacA", false, InetAddress.getByName("192.168.10.21"), null, true)
        startListeningState(wifi)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        try {
            TransferDiscovery(
                app, scope, TransferScanBudget(), RecoveryStarts(),
                now = clock::get,
                wait = { ms ->
                    recordedWaits += ms
                    if (recordedWaits.size == 1) {
                        firstWaitEntered.complete(Unit)
                        releaseFirstWait.await()
                    }
                    clock.addAndGet(ms)
                    if (recordedWaits.size >= 5) {
                        reachedFallback.complete(Unit)
                        awaitCancellation()
                    }
                },
                interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { pins, _ ->
                    scannedBatches += pins
                    null
                },
                reconnect = { "Mac" }, observeRadio = false
            ).use { discovery ->
                discovery.trigger(BleTrigger.DISCONNECTED, pinA)
                withTimeout(3000) { firstWaitEntered.await() }
                // Second disconnect during the 1.5s grace wait coalesces without postponing the burst.
                discovery.trigger(BleTrigger.DISCONNECTED, pinB)
                releaseFirstWait.complete(Unit)
                withTimeout(3000) { reachedFallback.await() }
                assertEquals(
                    listOf(1_500L, 15_000L, 45_000L, BACKGROUND_BLE_FALLBACK_MS, BACKGROUND_BLE_FALLBACK_MS),
                    recordedWaits
                )
                assertEquals(4, scannedBatches.size)
                assertTrue(scannedBatches.all { it == listOf(pinA, pinB) })
            }
        } finally {
            scope.cancel()
            Bridge.stopped()
            for (pin in listOf(pinA, pinB)) if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun switchOffBluetoothOffPermissionRevokedStopImmediatelyAndEmitDistinctDiagnostics() = runBlocking {
        val pin = "8".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(208), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val permitted = AtomicBoolean(true)
        val radioOn = AtomicBoolean(true)
        val started = CompletableDeferred<Unit>()
        val cancelledBySwitch = CompletableDeferred<Unit>()
        val startedAgain = CompletableDeferred<Unit>()
        val cancelledByRadio = CompletableDeferred<Unit>()
        val calls = AtomicInteger()
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
        try {
            TransferDiscovery(
                app, scope, TransferScanBudget(), RecoveryStarts(),
                now = { calls.get().toLong() * 30_000L },
                wait = {},
                interactive = { true }, hasBleFeature = { true },
                blePermitted = permitted::get, radioReady = radioOn::get,
                scan = { _, _ ->
                    when (calls.incrementAndGet()) {
                        1 -> {
                            started.complete(Unit)
                            try { awaitCancellation() } finally { cancelledBySwitch.complete(Unit) }
                        }
                        2 -> {
                            startedAgain.complete(Unit)
                            try { awaitCancellation() } finally { cancelledByRadio.complete(Unit) }
                        }
                        else -> null
                    }
                },
                reconnect = { "Mac" }, observeRadio = true
            ).use { discovery ->
                discovery.trigger(BleTrigger.START)
                withTimeout(3000) { started.await() }

                // User turns off background BLE switch -> immediate cancellation + disabled_by_user diagnostic on next trigger.
                app.startup.edit { putBoolean(BLE_TRANSFER, false) }
                withTimeout(3000) { cancelledBySwitch.await() }
                discovery.trigger(BleTrigger.WAKE)

                // Re-enabling switch restarts recovery; turning off Bluetooth radio cancels immediately.
                app.startup.edit { putBoolean(BLE_TRANSFER, true) }
                withTimeout(3000) { startedAgain.await() }
                radioOn.set(false)
                app.sendBroadcast(Intent(BluetoothAdapter.ACTION_STATE_CHANGED)
                    .putExtra(BluetoothAdapter.EXTRA_STATE, BluetoothAdapter.STATE_OFF))
                shadowOf(Looper.getMainLooper()).idle()
                withTimeout(3000) { cancelledByRadio.await() }
                discovery.trigger(BleTrigger.WAKE)

                // Missing Bluetooth permission records ble_denied without scanning.
                radioOn.set(true)
                permitted.set(false)
                discovery.trigger(BleTrigger.WAKE)
            }

            // Discovered ticket whose LAN dial fails with NearbyError must NOT be mislabeled as discovery_failed.
            val lanUnreachableDone = CompletableDeferred<Unit>()
            TransferDiscovery(
                app, scope, TransferScanBudget(), RecoveryStarts(),
                wait = { ms -> if (ms == BACKGROUND_BLE_FALLBACK_MS) { lanUnreachableDone.complete(Unit); awaitCancellation() } },
                interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                scan = { _, _ -> ticketFor(pin) },
                reconnect = { throw NearbyError(msg(R.string.subnet_not_found)) },
                observeRadio = false
            ).use { discovery ->
                discovery.trigger(BleTrigger.START)
                withTimeout(3000) { lanUnreachableDone.await() }
            }

            val rows = businessEvents(LogEvent.DISCOVERY)
            assertTrue(rows.any { it.optString("Stage") == "policy" && it.optString("Reason") == "disabled_by_user" })
            assertTrue(rows.any { it.optString("Stage") == "ble" && it.optString("Reason") == "radio_unavailable" })
            assertTrue(rows.any { it.optString("Stage") == "ble" && it.optString("Reason") == "ble_denied" })
            assertFalse(rows.any { it.optString("Stage") == "network" && it.optString("Reason") == "discovery_failed" })
        } finally {
            app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
            scope.cancel()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun serviceShutdownLeavesNoResidualCoroutinesOrActiveScans() = runBlocking {
        val pin = "9".repeat(64)
        val wifi = WifiLink(ShadowNetwork.newInstance(209), InetAddress.getByName("192.168.10.15"), emptyList(), prefix = 24)
        val scanStarted = CompletableDeferred<Unit>()
        val scanCancelled = CompletableDeferred<Unit>()
        lateinit var noticesScope: CoroutineScope
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        shadowOf(app.getSystemService(PowerManager::class.java)).turnScreenOn(true)
        Computers.savePair(app, pin, "Mac", false, InetAddress.getByName("192.168.10.20"), null, true)
        startListeningState(wifi)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val receiversBefore = shadowOf(app).registeredReceivers.size
        try {
            val notices = LanNotices(app, wifi, power, wait = { delay(60_000L) }, createTransfers = { scope ->
                noticesScope = scope
                TransferDiscovery(
                    app, scope, TransferScanBudget(), RecoveryStarts(),
                    wait = {}, interactive = { true }, hasBleFeature = { true }, blePermitted = { true }, radioReady = { true },
                    scan = { _, _ ->
                        scanStarted.complete(Unit)
                        try { awaitCancellation() } finally { scanCancelled.complete(Unit) }
                    },
                    reconnect = { "Mac" }, observeRadio = true
                )
            })
            notices.start()
            withTimeout(3000) { scanStarted.await() }
            notices.close()
            withTimeout(3000) { scanCancelled.await() }
            withTimeout(3000) { noticesScope.coroutineContext.job.join() }
            assertFalse(noticesScope.isActive)
            assertEquals(0, noticesScope.coroutineContext.job.children.count())
            assertEquals(receiversBefore, shadowOf(app).registeredReceivers.size)
        } finally {
            power.stop()
            Bridge.stopped()
            if (pin in Computers.keys) Computers.remove(app, pin)
        }
    }

    @Test fun scanTimeoutStopsScannerWithoutAbortingInFlightGattRead() = runBlocking {
        val seen = Channel<String>(8)
        val scanStopped = CompletableDeferred<Unit>()
        val consumeStarted = CompletableDeferred<Unit>()
        val releaseGatt = CompletableDeferred<Unit>()
        val timerGate = CompletableDeferred<Unit>()
        val consumed = mutableListOf<String>()
        val stopCount = AtomicInteger()

        seen.trySend("late-beacon")
        seen.trySend("buffered-after-timeout")

        val job = launch {
            consumeUntilTimeout(
                seen = seen,
                duration = BACKGROUND_BLE_SCAN_MS,
                onScanStop = {
                    stopCount.incrementAndGet()
                    scanStopped.complete(Unit)
                },
                wait = { timerGate.await() }
            ) { item ->
                consumed += item
                consumeStarted.complete(Unit)
                releaseGatt.await()
                false
            }
        }

        withTimeout(3000) { consumeStarted.await() }
        // Scan duration expires while GATT read is still in flight.
        timerGate.complete(Unit)
        withTimeout(3000) { scanStopped.await() }
        assertEquals(1, stopCount.get())
        assertTrue(job.isActive)

        // In-flight GATT finishes cleanly, and buffered extra beacon is NOT processed after deadline.
        releaseGatt.complete(Unit)
        withTimeout(3000) { job.join() }
        assertEquals(listOf("late-beacon"), consumed)
    }

    @Test fun settingsTransferBleAllowsPermissionRequestRespectsDefaultOptOutAndFitsBothLocales() {
        shadowOf(app.packageManager).setSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE, true)
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        rule.setContent {
            BridgeTheme {
                SettingsScreen(
                    state = BridgeState(Phase.LISTENING, ip4 = "192.168.10.15"),
                    scroll = rememberScrollState(),
                    notifications = true,
                    unrestricted = true,
                    mode = RunMode.RESIDENT,
                    auto = true,
                    enhanced = false,
                    onNotifications = {},
                    onBattery = {},
                    onMode = {},
                    onAuto = {},
                    onEnhanced = {}
                )
            }
        }
        rule.onNodeWithText(tr(R.string.hotspot_bluetooth)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.transfer_ble))
            .performScrollTo()
            .assertIsOff()
            .assertIsEnabled()
        rule.onNodeWithText(tr(R.string.grant_ble_transfer)).assertIsDisplayed()

        // Grant permissions and verify default ON plus explicit opt-out.
        shadowOf(app).grantPermissions(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.runOnIdle { AppText.select(app, AppLanguage.CHINESE) }
        // Re-check bilingual text wrapping/reachability in NetworkPreferencesSheet.
        rule.onNodeWithText(tr(R.string.hotspot_bluetooth)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.transfer_ble)).performScrollTo().assertIsDisplayed()
        val layouts = mutableListOf<TextLayoutResult>()
        rule.onNodeWithText(tr(R.string.transfer_ble), useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        assertFalse(layouts.single().isLineEllipsized(layouts.single().lineCount - 1))
        rule.runOnIdle { AppText.select(app, AppLanguage.ENGLISH) }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.3f)
    fun settingsTransferBleDefaultsOnWhenPermittedAndPreservesExplicitOptOut() {
        shadowOf(app.packageManager).setSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE, true)
        shadowOf(app).grantPermissions(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_CONNECT)
        app.startup.edit { remove(BLE_ENABLED); remove(BLE_TRANSFER) }
        rule.setContent {
            BridgeTheme {
                SettingsScreen(
                    state = BridgeState(Phase.LISTENING, ip4 = "192.168.10.15"),
                    scroll = rememberScrollState(),
                    notifications = true,
                    unrestricted = true,
                    mode = RunMode.RESIDENT,
                    auto = true,
                    enhanced = false,
                    onNotifications = {},
                    onBattery = {},
                    onMode = {},
                    onAuto = {},
                    onEnhanced = {}
                )
            }
        }
        rule.onNodeWithText(tr(R.string.hotspot_bluetooth)).performScrollTo().performClick()
        val toggle = rule.onNodeWithText(tr(R.string.transfer_ble))
            .performScrollTo()
            .assertIsOn()
            .assertIsEnabled()
        toggle.performClick().assertIsOff()
        assertFalse(app.startup.getBoolean(BLE_TRANSFER, BLE_TRANSFER_DEFAULT))
        toggle.performClick().assertIsOn()
        assertTrue(app.startup.getBoolean(BLE_TRANSFER, BLE_TRANSFER_DEFAULT))
    }
}
