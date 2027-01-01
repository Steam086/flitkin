package com.flitkin.bridge

import android.app.Application
import android.content.Intent
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.system.ErrnoException
import android.system.OsConstants
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import java.io.IOException
import java.net.BindException
import java.net.SocketException
import java.net.SocketTimeoutException
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowNetwork

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS")
class VpnReconnectTest {
    private val app get() = ApplicationProvider.getApplicationContext<Application>()

    @Test fun vpnNetworkRequestMatchesVpnTransportsWithoutNotVpnCapability() {
        val request = vpnNetworkRequest()
        assertTrue(request.hasTransport(NetworkCapabilities.TRANSPORT_VPN))
        assertFalse(request.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN))
    }

    @Test fun relayMonitorsVpnStateChangesAndUnregistersOnDestroy() {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val shadowCm = shadowOf(cm)
        val before = shadowCm.networkCallbacks.size
        val service = Robolectric.buildService(Relay::class.java).create()
        app.startup.edit { putBoolean("enabled", true) }
        try {
            service.get().onStartCommand(Intent(), 0, 1)
            val added = shadowCm.networkCallbacks.size - before
            // TailLinks default callback + Relay Wi-Fi callback + Relay VPN callback.
            assertEquals(3, added)
        } finally {
            service.destroy()
            Bridge.stopped()
            app.startup.edit { remove("enabled") }
        }
        assertEquals(before, shadowCm.networkCallbacks.size)
    }

    @Test fun withLanServerScopeBindsAndRestoresProcessNetworkAroundListenerBind() {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val wifi = ShadowNetwork.newInstance(301)
        val previous = ShadowNetwork.newInstance(302)
        val history = mutableListOf<Network?>()
        var current: Network? = previous

        val (result, scope) = withLanServerScope(
            cm = cm,
            network = wifi,
            probe = { null },
            bindNetwork = { net -> history += net; current = net; true },
            currentNetwork = { current }
        ) {
            assertSame(wifi, current)
            "bound"
        }

        assertEquals("bound", result)
        assertTrue(scope.networkBound)
        assertNull(scope.selectionFailure)
        assertEquals(listOf<Network?>(wifi, previous), history)
        assertSame(previous, current)
    }

    @Test fun withLanServerScopeSkipsProcessBindWhenStrictVpnDeniesProbe() {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val wifi = ShadowNetwork.newInstance(303)
        val denied = SocketException("EPERM")
        var bindCalls = 0

        val (result, scope) = withLanServerScope(
            cm = cm,
            network = wifi,
            probe = { denied },
            bindNetwork = { bindCalls++; true },
            currentNetwork = { null }
        ) { "fallback" }

        assertEquals("fallback", result)
        assertFalse(scope.networkBound)
        assertSame(denied, scope.selectionFailure)
        assertEquals(0, bindCalls)
    }

    @Test fun withLanServerScopeFallsBackAndRestoresOnRaceVpnErrorOrRethrowsBindFailure() {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val wifi = ShadowNetwork.newInstance(304)
        var current: Network? = null
        var attempts = 0

        val (value, scope) = withLanServerScope(
            cm = cm,
            network = wifi,
            probe = { null },
            bindNetwork = { net -> current = net; true },
            currentNetwork = { current }
        ) {
            if (++attempts == 1) throw IOException("socket", ErrnoException("setsockopt", OsConstants.EPERM))
            assertNull(current)
            "recovered"
        }
        assertEquals("recovered", value)
        assertEquals(2, attempts)
        assertFalse(scope.networkBound)
        assertNotNull(scope.selectionFailure)
        assertNull(current)

        assertThrows(BindException::class.java) {
            withLanServerScope(
                cm = cm,
                network = wifi,
                probe = { null },
                bindNetwork = { net -> current = net; true },
                currentNetwork = { current }
            ) { throw BindException("in use") }
        }
        assertNull(current)
    }

    @Test fun withLanServerScopePassesThroughForHotspotWithoutNetwork() {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val (value, scope) = withLanServerScope(cm = cm, network = null) { "hotspot" }
        assertEquals("hotspot", value)
        assertFalse(scope.networkBound)
        assertNull(scope.selectionFailure)
    }

    @Test fun vpnRestrictionClassifierDistinguishesPermissionFromOrdinaryNetworkErrors() {
        assertTrue(SecurityException("VPN").isVpnRestriction())
        assertTrue(SocketException("EPERM").isVpnRestriction())
        assertTrue(IOException(ErrnoException("bind", OsConstants.EPERM)).isVpnRestriction())
        assertTrue(IOException(ErrnoException("bind", OsConstants.EACCES)).isVpnRestriction())
        assertFalse(SocketTimeoutException("timeout").isVpnRestriction())
        assertFalse(BindException("EADDRINUSE").isVpnRestriction())
    }

    @Test fun missingRouteIsNotHiddenByDeniedWifiSelection() {
        val failure = reconnectFailure(SocketTimeoutException(), connected = false, missingRoute = true, vpnRestricted = true)
        assertEquals("ipv6_no_default_route", failure.reason)
        assertEquals(R.string.ipv6_route_and_vpn, failure.hint)
        assertEquals(tr(failure.hint), failure.message)
    }

    @Test fun failedHandshakeIsNotReportedAsBlockedLanAccess() {
        val cause = javax.net.ssl.SSLPeerUnverifiedException("test peer")
        val failure = reconnectFailure(cause, connected = true, missingRoute = true, vpnRestricted = true)
        assertNull(failure.reason)
        assertSame(cause, failure.cause)
        assertEquals(R.string.reconnect_unverified, failure.hint)
        assertEquals(tr(failure.hint), failure.message)
    }

    @Test fun diagnosticRecordAcceptsVpnRestrictedReasonAndStringsExistInBothLocales() {
        val now = System.currentTimeMillis()
        val line = DiagnosticRecord(
            session = 1,
            event = LogEvent.RECONNECT,
            level = LogLevel.WARN,
            status = LogStatus.FAILED,
            time = now,
            stage = LanStage.RACE,
            attempts = 2,
            reason = "vpn_restricted"
        ).json().toString()
        assertNotNull(DiagnosticRecord.forExport(line, now))

        val error = reconnectFailure(SocketTimeoutException(), connected = false, missingRoute = false, vpnRestricted = true)
        assertEquals("vpn_restricted", error.reason)
        assertEquals(R.string.computer_vpn_lan, error.hint)
        try {
            for ((language, setting) in listOf(AppLanguage.ENGLISH to "Allow apps to bypass VPN",
                AppLanguage.CHINESE to "允许应用绕过 VPN")) {
                AppText.select(app, language)
                assertTrue(error.message.contains(setting))
                assertTrue(tr(error.hint).contains(setting))
                assertTrue(tr(R.string.wifi_binding_limited).contains(setting))
                assertTrue(tr(R.string.ipv6_route_and_vpn).contains(setting))
            }
        } finally {
            AppText.select(app, AppLanguage.SYSTEM)
        }
    }
}
