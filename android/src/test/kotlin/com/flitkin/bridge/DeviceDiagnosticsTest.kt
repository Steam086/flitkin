package com.flitkin.bridge

import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import java.net.Socket
import java.time.LocalTime
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DeviceDiagnosticsTest {
    @get:Rule val rule = createComposeRule()

    private val peer = Computer("0123456789abcdef".repeat(4), "办公电脑",
        route = TailRoute("office.example.ts.net"))
    private val sample = TailTest(R.string.vpn, "100.64.0.7", 28,
        TailDetails("100.64.0.9", "100.64.0.7", 4500, "phone", "office", R.string.derp_relay),
        LocalTime.of(9, 10, 11))

    @Test fun displayedRoutesAndFailuresFollowTheLanguageWithoutAnotherProbe() {
        val app = ApplicationProvider.getApplicationContext<android.content.Context>()
        val saved = sample.copy(networkId = R.string.vpn_mobile)
        val failure = RouteCheck.Failure(checkNotNull(peer.route), R.string.check_magicdns)
        assertEquals("DERP 中继", saved.details?.path)
        val hint = failure.message
        try {
            AppText.select(app, AppLanguage.ENGLISH)
            assertEquals("DERP relay", saved.details?.path)
            assertEquals("VPN (mobile data)", saved.network)
            assertNotEquals(hint, failure.message)
            assertEquals("office", saved.details?.desktopNode)
        } finally {
            AppText.select(app, AppLanguage.SYSTEM)
        }
    }

    @Test fun detailsShowSavedIdentityAndCopyTheCompleteUnformattedPin() {
        rule.setContent {
            BridgeTheme {
                DeviceManageSheet(PeerStatus(peer, false, false), peer, BridgeState(), emptySet(), null, {}, {}, {})
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.edit_device_name)).performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("新名字")
        rule.onNodeWithText(tr(R.string.device_details)).performScrollTo().performClick()
        rule.onNodeWithText(peer.name).assertExists()
        rule.onNodeWithText("新名字").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.saved_details)).assertExists()
        rule.onNodeWithText("指纹尾号 #89abcdef", substring = true).assertExists()
        rule.onNodeWithText(tr(R.string.no_expiration)).assertExists()
        rule.onNodeWithText(RouteMode.AUTO.label).assertExists()
        rule.onNodeWithText(peer.pin).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.copy_fingerprint)).performScrollTo().assertHeightIsAtLeast(48.dp).performClick()
        rule.onNodeWithText(tr(R.string.copied)).assertExists()
        val app = ApplicationProvider.getApplicationContext<Context>()
        assertEquals(peer.pin, app.getSystemService(ClipboardManager::class.java).primaryClip?.getItemAt(0)?.text)
        rule.onNodeWithContentDescription(tr(R.string.back_manage)).performClick()
        rule.onNodeWithText("新名字").assertExists()
    }

    @Test fun historicalProbeCannotMakeChannelsLiveAndEditsDoNotChangeSavedPolicy() {
        val edit = DeviceDraft(peer)
        val draft = TailRoute("100.64.0.7", mode = RouteMode.TAIL)
        edit.route = draft
        edit.lastTest = RouteCheck.Success(draft, sample)
        var state by mutableStateOf(BridgeState(Phase.LISTENING))
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, 2f)) {
                MaterialTheme(colorScheme = nightColors) {
                    Column(Modifier.size(276.dp, 240.dp).verticalScroll(rememberScrollState())) {
                        DeviceDiagnostics(peer, edit, edit.route, state, emptySet(), null)
                    }
                }
            }
        }
        rule.onNodeWithText(tr(R.string.currently_offline)).assertExists()
        rule.onNodeWithText(RouteMode.AUTO.label).assertExists()
        rule.onNodeWithText("尚未保存的设置：仅 Tailscale", substring = true).assertExists()
        rule.onNodeWithText("最近一次测试 · 09:10:11").performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.named_detail, tr(R.string.computer), "office")).assertExists()
        rule.onNodeWithText(tr(R.string.named_detail, tr(R.string.phone_source), "phone")).assertExists()
        rule.onNodeWithText("100.64.0.9").assertExists()
        rule.onNodeWithText(tr(R.string.derp_relay)).assertExists()
        rule.onNodeWithText("4.5 ms").assertExists()
        rule.onNodeWithText("28 ms").performScrollTo().assertIsDisplayed()
        rule.runOnIdle {
            state = state.withControls(setOf(peer.pin)).copy(incoming = listOf(peer.pin to "Tailscale"))
        }
        rule.onNode(hasText(tr(R.string.lan)) and hasText(tr(R.string.connected))).performScrollTo().assertIsDisplayed()
        rule.onNode(hasText(tr(R.string.tailscale_name)) and hasText(tr(R.string.receiving_status)))
            .performScrollTo().assertIsDisplayed()
        rule.runOnIdle { edit.route = draft.copy(host = "100.64.0.8") }
        rule.onNodeWithText(tr(R.string.derp_relay)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.test_connection)).performScrollTo().assertHeightIsAtLeast(48.dp)
        assertFalse(edit.canSave(null))
    }

    @Test
    @Config(qualifiers = "zh-rCN-w640dp-h320dp-land-mdpi")
    fun temporaryPhoneShowsAddressChangeButNoRemoteActionsInLandscape() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val old = InetAddress.getByName("192.168.1.5")
        val next = InetAddress.getByName("192.168.1.8")
        Computers.savePair(app, peer.pin, "手机", false, old, ByteArray(32), false)
        val phone = Computers.all.value.single { it.pin == peer.pin }
        val socket = Socket()
        try {
            assertTrue(Computers.sessions.attach(socket, phone.pin) { true })
            Computers.learnLAN(app, socket, phone.pin, next, HistoryValue.CACHE.stored, android.os.SystemClock.elapsedRealtime())
            rule.setContent {
                BridgeTheme {
                    DeviceManageSheet(PeerStatus(phone, false, false), phone, BridgeState(), emptySet(), null, {}, {}, {})
                }
            }
            rule.onNodeWithText(tr(R.string.device_details)).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.temporary_device)).performScrollTo().assertIsDisplayed()
            rule.onNodeWithText("到期", substring = true).assertExists()
            rule.onNodeWithContentDescription(tr(R.string.back_manage)).performClick()
            rule.onNodeWithText(tr(R.string.connection_diagnostics)).performScrollTo().performClick()
            rule.onNodeWithText(tr(R.string.currently_offline)).assertExists()
            rule.onNodeWithText("192.168.1.8").performScrollTo().assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.previous_address, "192.168.1.5")).assertExists()
            rule.onNodeWithText("已验证缓存 · 建连", substring = true).assertExists()
            rule.onNode(hasText(tr(R.string.tailscale_name)) and hasText(tr(R.string.unsupported))).assertExists()
            rule.onNodeWithText(tr(R.string.test_connection)).assertDoesNotExist()
        } finally {
            Computers.sessions.detach(socket)
            socket.close()
            Computers.remove(app, peer.pin)
        }
    }

    @Test fun onlyEnabledAutomaticDiagnosticsProbeOnEntryAndManualVerificationIsRevokedOnRetry() {
        val edit = DeviceDraft(peer)
        val calls = AtomicInteger()
        var detailed by mutableStateOf(false)
        var route by mutableStateOf(TailRoute("100.64.0.7", automatic = true))
        rule.setContent {
            BridgeTheme {
                RouteTest(edit, route, detailed) { _, pin, target ->
                    check(pin == peer.pin && !target.cellular)
                    if (calls.incrementAndGet() > 2) throw TailConnectionFailure(R.string.no_network)
                    sample.copy(details = null)
                }
            }
        }
        rule.runOnIdle {
            assertEquals(0, calls.get())
            detailed = true
            route = route.copy(mode = RouteMode.LAN)
        }
        rule.runOnIdle {
            assertEquals(0, calls.get())
            route = route.copy(mode = RouteMode.AUTO)
        }
        waitFor(tr(R.string.update_service))
        rule.onNodeWithText(tr(R.string.round_trip)).assertDoesNotExist()
        rule.onNodeWithText("100.64.0.7").assertExists()
        rule.runOnIdle {
            assertEquals(1, calls.get())
            route = route.copy(automatic = false)
            edit.route = route
        }
        rule.runOnIdle {
            assertEquals(1, calls.get())
            assertFalse(edit.canSave(null))
        }
        rule.onNodeWithText(tr(R.string.test_connection)).performClick()
        waitFor(tr(R.string.identity_verified))
        assertTrue(edit.canSave(null))
        rule.onNodeWithText(tr(R.string.test_connection)).performClick()
        waitFor(tr(R.string.no_network))
        assertFalse(edit.canSave(null))
        rule.onNodeWithText(tr(R.string.identity_verified)).assertDoesNotExist()
    }

    private fun waitFor(text: String) = rule.waitUntil(5000) {
        rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty()
    }
}
