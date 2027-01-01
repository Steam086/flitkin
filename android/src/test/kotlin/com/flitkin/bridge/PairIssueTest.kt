package com.flitkin.bridge

import android.net.ConnectivityManager
import android.net.LinkAddress
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import androidx.compose.runtime.*
import org.robolectric.RuntimeEnvironment
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import java.net.Inet6Address
import java.net.InetAddress
import java.security.cert.CertificateNotYetValidException
import javax.net.ssl.SSLHandshakeException
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.shadows.ShadowNetwork
import org.robolectric.shadows.ShadowNetworkCapabilities
import org.robolectric.shadows.ShadowNetworkInfo
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w320dp-h640dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PairIssueTest {
    @get:Rule val rule = createComposeRule()

    private fun task(ip: String = "192.168.1.8", camera: Boolean = true, mobile: Boolean = false) =
        Pairing(Invitation("Test", InetAddress.getByName(ip), 3000, "a".repeat(64), ByteArray(32), 1200, mobile), camera)

    @Test fun nearbySelectionAsksOnlyForCode() {
        val endpoint = LocalEndpoint("abcdef" + "1".repeat(50), InetAddress.getByName("192.168.1.8"), 54321)
        var chosen: ManualJoin? = null
        rule.setContent { BridgeTheme { PairInput(true, {}, endpoint) { chosen = it } } }
        rule.onNodeWithText("ABCDEF", substring = true).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.port)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.ip_address)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.connect)).assertIsNotEnabled()
        rule.onNode(hasSetTextAction()).performTextInput("012345")
        rule.onNodeWithText(tr(R.string.connect)).assertIsEnabled().performClick()
        rule.runOnIdle {
            assertEquals(endpoint.ip, chosen?.ip)
            assertEquals(endpoint.port, chosen?.port)
            assertEquals(endpoint.id, chosen?.localID)
            assertEquals("012345", chosen?.code)
        }
    }

    @Test fun languageSwitchKeepsTheRetryAndUpdatesAnExistingIssue() {
        val app = RuntimeEnvironment.getApplication()
        val issue = task().issue(PairFailure(PairProblem.TIMEOUT), true, false)
        val original = issue.detail
        val nearby = NearbyError(msg(R.string.allow_nearby))
        try {
            AppText.select(app, AppLanguage.ENGLISH)
            assertEquals("IPv4 connection timed out", issue.title)
            assertNotEquals(original, issue.detail)
            assertEquals(PairRetry.SCAN, issue.retry)
            assertEquals(tr(R.string.allow_nearby), nearby.message)
        } finally {
            AppText.select(app, AppLanguage.SYSTEM)
        }
        assertEquals(original, issue.detail)
    }

    @Test fun cyclicNetworkErrorsHaveBoundedClassification() {
        val first = java.io.IOException()
        val second = java.io.IOException(first)
        first.initCause(second)
        assertEquals(16, first.boundedCauses().count())
        assertEquals("IOException", socketReason(first))
        assertEquals(PairRetry.SCAN, task().issue(first, true, false).retry)
    }

    @Test fun guidanceMatchesNetworkAndSource() {
        val error = PairFailure(PairProblem.TIMEOUT)
        val scan = task()
        val photo = task(camera = false).issue(error, true, false)
        assertEquals(PairRetry.PHOTO, photo.retry)
        assertTrue(photo.detail.contains("选择新二维码"))
        assertNull(scan.issue(error, false, false).tip)
        assertNull(task(mobile = true).issue(error, true, false).tip)
        assertEquals("试试 IPv6", scan.issue(PairFailure(PairProblem.SUBNET), true, false).tip)
        val v6 = task("2001:db8::8")
        assertEquals("改用 IPv4 配对", v6.issue(PairFailure(PairProblem.NO_IPV6), false, false).tip)
        val blocked = v6.issue(PairFailure(PairProblem.SUBNET), true, false)
        assertEquals(PairRetry.NEARBY, blocked.retry)
        assertTrue(blocked.detail.contains("附近设备"))
        assertEquals(PairRetry.SCAN, task("2001:db8::8", mobile = true).issue(PairFailure(PairProblem.SUBNET), true, false).retry)
        assertEquals("IPv6 连接超时", v6.issue(error, false, false).title)
        assertEquals("双向验证未完成", scan.issue(IllegalStateException(), true, true).title)
        val typed = Pairing(ManualJoin.parse("192.168.1.8", "3000", "012345"))
        assertEquals(PairRetry.MANUAL, typed.issue(error, true, false).retry)
    }

    private val local4 = "192.168.1.5"
    private val local6 = InetAddress.getByName("2001:db8:10::5") as Inet6Address

    @Suppress("DEPRECATION")
    private fun wifi(cm: ConnectivityManager, id: Int): Network {
        val net = ShadowNetwork.newInstance(id)
        val shadow = shadowOf(cm)
        shadow.addNetwork(net, ShadowNetworkInfo.newInstance(android.net.NetworkInfo.DetailedState.CONNECTED,
            ConnectivityManager.TYPE_WIFI, 0, true, true))
        shadow.setNetworkCapabilities(net, ShadowNetworkCapabilities.newInstance().also {
            shadowOf(it).addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
        })
        shadow.setLinkProperties(net, LinkProperties().apply {
            interfaceName = "wlan0"
            setLinkAddresses(listOf(LinkAddress::class.java.getConstructor(String::class.java).newInstance("$local4/24")))
        })
        return net
    }

    @Test fun onlyAnIdentifiedWifiCanFailTheSubnetCheck() {
        val app = RuntimeEnvironment.getApplication()
        val cm = app.getSystemService(ConnectivityManager::class.java)
        shadowOf(cm).clearAllNetworks()
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(ip4 = local4, boundV6 = listOf(local6)) }
        fun failure(join: Pairing) = assertThrows(PairFailure::class.java) {
            join.connect(app) { _, _, _ -> fail("unexpected confirmation") }
        }.problem
        try {
            assertEquals(PairProblem.WIFI, failure(task("2001:db8:12::8")))
            val net = wifi(cm, 121)
            Bridge.updateSession { it.copy(wifiNetwork = net) }
            assertEquals(PairProblem.SUBNET, failure(task("2001:db8:12::8")))
            assertEquals(PairProblem.SUBNET, failure(task("192.168.2.8")))
            assertEquals(PairProblem.SUBNET, failure(Pairing(ManualJoin.parse("2001:db8:11::8", "3000", "012345"))))
        } finally {
            Bridge.stopped()
        }
    }

    @Test fun dualChecksBothSubnetsBeforeAnyConnection() {
        val app = RuntimeEnvironment.getApplication()
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val net = wifi(cm, 121)
        val invitation = Invitation.parse("FK4|TWFj|192.168.2.8|3000|${"aa".repeat(32)}|${"bb".repeat(32)}|1120|2001:db8:12::8|4000", 1000)
        val task = Pairing(invitation, true)
        Bridge.started(RunMode.RESIDENT)
        try {
            Bridge.updateSession { it.copy(ip4 = local4, boundV6 = listOf(local6), wifiNetwork = net) }
            val failure = assertThrows(PairRoutesFailed::class.java) {
                task.connect(app) { _, _, _ -> fail("unexpected confirmation") }
            }
            val issue = task.issue(failure, true, false)
            assertNull(issue.tip)
            assertEquals(PairRetry.NEARBY, issue.retry)
            assertTrue(issue.detail.contains("/47"))
            assertTrue(issue.detail.contains("未发起连接"))
            assertFalse(issue.detail.contains("VPN"))
        } finally {
            Bridge.stopped()
        }
    }

    @Test fun reconnectReportsMissingRouteOnlyForAnEligiblePairedPeer() {
        val app = RuntimeEnvironment.getApplication()
        val network = wifi(app.getSystemService(ConnectivityManager::class.java), 125)
        val pin = "d".repeat(64)
        val ticket = NearbyTicket(pin, System.currentTimeMillis() / 1000 + 60, ByteArray(20),
            listOf(java.net.InetSocketAddress(InetAddress.getByName("2001:db8:11::9"), 45678)))
        Computers.savePair(app, pin, "Desktop", false, InetAddress.getByName("192.168.1.8"), null, true)
        Bridge.started(RunMode.RESIDENT)
        try {
            Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = local4, wifiNetwork = network,
                boundV6 = listOf(local6), ipv6Failure = Ipv6Failure.NoDefaultRoute) }
            for (source in listOf(LanStage.QR, LanStage.BLE)) {
                val error = assertThrows(NearbyError::class.java) {
                    kotlinx.coroutines.runBlocking { app.reconnectNearby(ticket, source) }
                }
                assertEquals(R.string.ipv6_no_default_route, error.hint)
                assertEquals(tr(R.string.ipv6_no_default_route), error.message)
            }
            Computers.configure(app, pin, "Desktop", TailRoute("100.64.0.8", RouteMode.TAIL), true)
            val denied = assertThrows(NearbyError::class.java) {
                kotlinx.coroutines.runBlocking { app.reconnectNearby(ticket, LanStage.QR) }
            }
            assertNull(denied.reason)
            assertEquals(tr(R.string.tail_only), denied.message)
            val failures = businessEvents(LogEvent.RECONNECT).filter { it.optString("Status") == "failed" }
            assertEquals(listOf("candidates", "candidates", "policy"), failures.map { it.getString("Stage") })
            assertEquals(listOf("ipv6_no_default_route", "ipv6_no_default_route", ""), failures.map { it.optString("Reason") })
            assertTrue(failures.all { it.getInt("Attempts") == 0 })
        } finally {
            Bridge.stopped()
            Computers.remove(app, pin)
        }
    }

    @Test fun saveNeedsTheOriginalNetworkAndBoundAddressNotItsRank() {
        val cm = RuntimeEnvironment.getApplication().getSystemService(ConnectivityManager::class.java)
        val network = wifi(cm, 121)
        val otherNetwork = wifi(cm, 122)
        val second = InetAddress.getByName("2001:db8:10::6") as Inet6Address
        val start = BridgeState(Phase.LISTENING, local4, listOf(local6, second), wifiNetwork = network)
        val source = start.pairSource(InetAddress.getByName("2001:db8:10::7"))
        val current = start.copy(boundV6 = listOf(second, local6))
        assertNotEquals(start.ip6, current.ip6)
        assertTrue(current.keepsPairSource(start, source, cm))
        assertTrue(current.copy(boundV6 = listOf(local6)).keepsPairSource(start, source, cm))
        assertFalse(current.copy(boundV6 = listOf(second)).keepsPairSource(start, source, cm))
        assertFalse(current.copy(wifiNetwork = otherNetwork).keepsPairSource(start, source, cm))
        assertFalse(current.copy(ip4 = "192.168.1.6").keepsPairSource(start, source, cm))
        assertFalse(current.copy(phase = Phase.STOPPING).keepsPairSource(start, source, cm))
        assertFalse(current.disconnected(true).keepsPairSource(start, source, cm))
        assertTrue(current.copy(boundV6 = emptyList()).keepsPairSource(start, InetAddress.getByName(local4), cm))
        shadowOf(cm).setLinkProperties(network, LinkProperties())
        assertFalse(current.keepsPairSource(start, source, cm))
    }

    @Test fun reorderCanReuseOnlyTheSocketsActuallyBoundOnThisWifi() {
        val wifi = WifiLink(ShadowNetwork.newInstance(121), InetAddress.getByName(local4),
            listOf(local6, InetAddress.getByName("2001:db8:10::6") as Inet6Address), prefix = 24)
        val next = wifi.copy(ipv6 = wifi.ipv6.reversed())
        val bound = wifi.ipv6.toSet()
        assertEquals(next.ipv6, wifi.reorderedListeners(next, bound))
        assertEquals(listOf(local6), wifi.reorderedListeners(next, setOf(local6)))
        assertNull(wifi.reorderedListeners(next, emptySet()))
        assertNull(wifi.reorderedListeners(next.copy(ipv6 = listOf(local6)), bound))
        assertNull(wifi.reorderedListeners(next.copy(prefix = 23), bound))
        assertNull(wifi.reorderedListeners(next.copy(local = InetAddress.getByName("192.168.1.6")), bound))
        assertNull(wifi.reorderedListeners(next.copy(network = ShadowNetwork.newInstance(122)), bound))
    }

    @Test fun futureCertificateIsDistinguishedFromOtherHandshakeFailures() {
        val manual = Pairing(ManualJoin.parse("192.168.1.8", "3000", "012345"))
        val failure = SSLHandshakeException("handshake").apply { initCause(CertificateNotYetValidException()) }
        val issue = manual.issue(failure, true, false)
        assertEquals("设备证书尚未生效", issue.title)
        assertEquals(PairRetry.MANUAL, issue.retry)
        assertTrue(issue.detail.contains("系统时间"))
        assertEquals("双向验证未完成", manual.issue(failure, true, true).title)
        val start = java.time.LocalDateTime.of(2030, 2, 3, 7, 8, 9).atZone(java.time.ZoneId.systemDefault())
        val cause = PeerNotYetValidException(start.toInstant().toEpochMilli(), CertificateNotYetValidException())
        val scan = task().issue(SSLHandshakeException("handshake").apply { initCause(cause) }, true, false)
        assertEquals(PairRetry.SCAN, scan.retry)
        assertTrue(checkNotNull(scan.tip).contains("2030-02-03 07:08:09"))
        assertTrue(scan.detail.contains("刷新邀请"))
        assertNull(manual.issue(java.security.cert.CertificateException(), true, false).tip)
    }

    @Test fun explanationsRequireEvidenceOfTheFailedStage() {
        val scan = task("2001:db8::8")
        val manual = Pairing(ManualJoin.parse("2001:db8::8", "3000", "012345"))
        for ((join, prefix) in listOf(scan to "/47", manual to "/48")) {
            val blocked = join.issue(PairFailure(PairProblem.SUBNET), true, false)
            assertTrue(blocked.title.contains("前缀"))
            assertTrue(blocked.detail.contains(prefix))
            assertTrue(blocked.detail.contains("未发起连接"))
            assertTrue(join.issue(PairFailure(PairProblem.REFUSED), true, false).title.contains("被拒绝"))
            val timeout = join.issue(PairFailure(PairProblem.REVERSE_TIMEOUT), true, true)
            assertEquals("电脑回连超时", timeout.title)
            assertTrue(timeout.detail.contains("27481"))
            assertFalse(join.issue(java.io.EOFException(), true, true).title.contains("回连"))
            assertFalse(join.issue(java.net.SocketTimeoutException(), true, true).title.contains("回连"))
            assertEquals("确认超时", join.issue(PairFailure(PairProblem.CONFIRM_TIMEOUT), true, false).title)
            assertEquals("设备证书验证失败", join.issue(java.security.cert.CertificateException(), true, false).title)
            assertEquals("未收到保存确认", join.issue(PairFailure(PairProblem.SAVE_RECEIPT), true, true).title)
        }
    }

    @Test fun retryAndDismissRemainReachableWithLargeText() {
        RuntimeEnvironment.setFontScale(2f)
        try {
            val issue = task("2001:db8::8").issue(PairFailure(PairProblem.REVERSE_TIMEOUT), true, true)
            rule.setContent { BridgeTheme { PairIssueDialog(issue, true, {}, {}) } }
            rule.onNodeWithText(tr(R.string.scan_again)).assertIsDisplayed().assertIsEnabled()
            rule.onNodeWithText(tr(R.string.close)).assertIsDisplayed()
        } finally {
            RuntimeEnvironment.setFontScale(1f)
        }
    }

    @Test fun failureStaysVisibleAndRetryTracksConnectivity() {
        val issue = task().issue(PairFailure(PairProblem.SUBNET), true, false)
        var available by mutableStateOf(true)
        var retries = 0
        var closed = false
        rule.setContent {
            BridgeTheme { PairIssueDialog(issue, available, { closed = true }, { retries++ }) }
        }
        rule.onNodeWithText(tr(R.string.ipv4_mismatch)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.try_ipv6)).assertIsDisplayed()
        rule.onNodeWithText("切换地址", substring = true).assertIsDisplayed()
        rule.runOnIdle { available = false }
        rule.onNodeWithText(tr(R.string.scan_again)).assertIsDisplayed().assertIsNotEnabled()
        rule.runOnIdle { available = true }
        rule.onNodeWithText(tr(R.string.scan_again)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.close)).assertIsDisplayed().performClick()
        assertEquals(1, retries)
        assertTrue(closed)
    }
}
