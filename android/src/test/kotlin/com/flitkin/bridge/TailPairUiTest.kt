package com.flitkin.bridge

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import java.net.ConnectException
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CompletableDeferred
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.5f)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class TailPairUiTest {
    @get:Rule val rule = createComposeRule()

    @Test fun withoutLanOrReceivingTailscaleIsStillAvailableAndMobileIsOff() {
        rule.setContent {
            BridgeTheme { Column {
                PairingPanel(BridgeState(), rememberLazyListState(), true, {}, false, { error("LAN") }, {}, {}, {}, emptyList(), {}) {}
            } }
        }
        rule.onNodeWithText(tr(R.string.more_pairing_methods)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.tail_pair_action)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.tail_scan)).performScrollTo().assertIsDisplayed().assertIsEnabled()
        rule.onNodeWithText(tr(R.string.mobile_data)).performScrollTo().assertIsOff()
        val connect = rule.onNodeWithText(tr(R.string.connect))
        connect.assertIsNotEnabled()
        val host = rule.onNode(hasSetTextAction())
        host.performScrollTo().performTextReplacement("192.168.1.2")
        connect.assertIsNotEnabled()
        host.performTextReplacement("pc.lab.ts.net")
        connect.performScrollTo().assertIsDisplayed().assertIsEnabled()
    }

    @Test fun matchedHintIsTestedBeforeSaveAndStaleTestsCannotApproveAnUpdatedHint() {
        val first = "100.64.0.2"
        val second = "100.64.0.3"
        val peer = Computer("a".repeat(64), "Desk", tailHint = first)
        val edit = DeviceDraft(peer)
        var hint by mutableStateOf(first)
        val started = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        rule.setContent {
            BridgeTheme {
                val route = edit.resolved(hint)
                if (route == null) DeviceConnection(edit, null, hint)
                else RouteTest(edit, route, false, autoCheck = !edit.canSave(hint)) { _, pin, test ->
                    assertEquals(peer.pin, pin)
                    assertTrue(test.automatic && !test.receive && !test.cellular)
                    if (test.host == first) {
                        started.complete(Unit)
                        release.await()
                    }
                    TailTest(R.string.vpn, test.host, 4, null)
                }
            }
        }
        assertFalse(started.isCompleted)
        rule.onNodeWithText(tr(R.string.add_discovered_tail)).performClick()
        rule.runOnIdle { assertEquals(first, edit.resolved(hint)?.host) }
        rule.mainClock.advanceTimeBy(700)
        rule.waitUntil(5000) { started.isCompleted }
        rule.runOnIdle { assertFalse(edit.canSave(first)); hint = second }
        rule.mainClock.advanceTimeBy(700)
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.identity_verified)).fetchSemanticsNodes().isNotEmpty() }
        rule.runOnIdle {
            release.complete(Unit)
            assertFalse(edit.canSave(first))
            assertTrue(edit.canSave(second))
            assertNull(peer.route)
        }
    }

    @Test
    @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi", fontScale = 1.5f)
    fun knownQrOnlyOpensTheMatchingTrustedComputersDraft() {
        val peer = Computer("b".repeat(64), "Office")
        val qr = TailQr.parse("flitkin-tail:1:${peer.pin}:100.64.0.2")
        var selected: Computer? = null
        rule.setContent {
            BridgeTheme {
                TailPairContent(qr, listOf(peer), {}, {}) { computer, ticket ->
                    assertSame(qr, ticket)
                    selected = computer
                }
            }
        }
        rule.onNodeWithText(tr(R.string.connect)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.named_detail, tr(R.string.connection), peer.name))
            .performScrollTo().assertIsDisplayed().performClick()
        rule.runOnIdle { assertEquals(peer, selected) }
    }

    private val route = TailRoute("100.64.0.12", automatic = true)
    private val saved = Computer("c".repeat(64), "Studio", route = route, tailHint = route.host)
    private fun waitFor(text: String) = rule.waitUntil(5000) {
        rule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty()
    }

    @Test fun savedPairingRetriesOnlyThePinnedDataProbeAndShowsTheResult() {
        val release = CompletableDeferred<Unit>()
        val calls = AtomicInteger()
        var selected: Computer? = null
        rule.setContent {
            BridgeTheme { Column(Modifier.verticalScroll(rememberScrollState())) {
                TailPairResult(saved, saved, confirmed = true, dismiss = {}, connection = { selected = it }) { _, pin, tested, expected ->
                    assertEquals(saved.pin, pin)
                    assertEquals(saved, expected)
                    assertEquals(route, tested)
                    assertFalse(tested.receive || tested.cellular)
                    when (calls.incrementAndGet()) {
                        1 -> throw TailConnectionFailure(R.string.tail_mobile_blocked)
                        2 -> release.await()
                        else -> error("extra probe")
                    }
                    TailTest(R.string.vpn_wifi, tested.host, 42, null)
                }
            } }
        }
        waitFor(tr(R.string.tail_mobile_blocked))
        rule.onNodeWithText(tr(R.string.tail_pair_saved)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.tail_saved_unreachable)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.tail_pair_ready)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.tail_retry_probe)).performScrollTo().assertIsDisplayed().performClick()
        waitFor(tr(R.string.tail_testing_data))
        rule.onNodeWithText(tr(R.string.tail_mobile_blocked)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.tail_retry_probe)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.tail_confirm)).assertDoesNotExist()
        release.complete(Unit)
        waitFor(tr(R.string.tail_pair_ready))
        rule.onNodeWithText(tr(R.string.tail_saved_unreachable)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.remote_on_send)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.connection_diagnostics)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.vpn_wifi)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.named_detail, tr(R.string.connection), saved.name)).performScrollTo().assertIsDisplayed().performClick()
        rule.runOnIdle {
            assertEquals(saved, selected)
            assertEquals(2, calls.get())
        }
    }

    @Test @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi", fontScale = 1.5f)
    fun missingSaveReceiptRequiresAnExplicitTestAndNeverBecomesASaveConfirmation() {
        val calls = AtomicInteger()
        rule.setContent {
            BridgeTheme { Column(Modifier.verticalScroll(rememberScrollState())) {
                TailPairResult(saved, saved, confirmed = false, dismiss = {}, connection = {}) { _, _, _, _ ->
                    if (calls.incrementAndGet() == 1) throw ConnectException()
                    TailTest(R.string.vpn_wifi, route.host, 12, null)
                }
            } }
        }
        val hint = tr(R.string.no_save_hint, tr(R.string.computer))
        rule.onNodeWithText(hint).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.tail_pair_saved)).assertDoesNotExist()
        assertEquals(0, calls.get())
        rule.onNodeWithText(tr(R.string.test_connection)).performScrollTo().assertIsDisplayed().performClick()
        waitFor(tr(R.string.check_tail_port))
        rule.onNodeWithText(tr(R.string.tail_pair_failed)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.tail_retry_probe)).performScrollTo().assertIsDisplayed().performClick()
        waitFor(tr(R.string.tail_pair_ready))
        rule.onNodeWithText(hint).assertExists()
        rule.onNodeWithText(tr(R.string.tail_pair_saved)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.done)).performScrollTo().assertIsDisplayed()
        assertEquals(2, calls.get())
    }

    @Test fun aChangedRouteOrRevokedTrustInvalidatesTheInFlightProbe() {
        var current by mutableStateOf<Computer?>(saved)
        val started = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        rule.setContent {
            BridgeTheme { Column(Modifier.verticalScroll(rememberScrollState())) {
                TailPairResult(saved, current, confirmed = true, dismiss = {}, connection = {}) { _, _, _, _ ->
                    check(started.complete(Unit))
                    release.await()
                    TailTest(R.string.vpn, route.host, 30, null)
                }
            } }
        }
        rule.waitUntil(5000) { started.isCompleted }
        rule.runOnIdle { current = saved.copy(route = route.copy(mode = RouteMode.LAN)) }
        rule.onNodeWithText(tr(R.string.tail_pair_changed)).assertExists()
        release.complete(Unit)
        for (other in listOf(saved.copy(expires = Long.MAX_VALUE), saved.copy(phoneAddress = "192.0.2.4"), null)) {
            rule.runOnIdle { current = other }
            rule.onNodeWithText(tr(R.string.tail_pair_ready)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.tail_retry_probe)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.named_detail, tr(R.string.connection), saved.name)).assertDoesNotExist()
        }
    }

    @Test fun openingConnectionAfterPairingDoesNotApplyAnotherQrOrModifyTheRoute() {
        rule.setContent {
            BridgeTheme { DeviceManageSheet(PeerStatus(saved, true, false), saved, BridgeState(), emptySet(), null,
                {}, {}, {}, start = DeviceManageStart.Connection) }
        }
        rule.onNodeWithText(tr(R.string.receive_remotely)).performScrollTo().assertIsOff()
        rule.onNodeWithText(tr(R.string.mobile_data)).performScrollTo().assertIsOff()
        rule.onNodeWithText(tr(R.string.automatic_tail)).performScrollTo().assertIsOn()
        rule.onNodeWithContentDescription(tr(R.string.back_manage)).performClick()
        rule.onNodeWithText(tr(R.string.save)).assertDoesNotExist()
    }
}
