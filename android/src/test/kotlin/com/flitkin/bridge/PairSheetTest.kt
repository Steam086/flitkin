package com.flitkin.bridge

import android.bluetooth.BluetoothManager
import android.content.ClipData
import android.content.ClipboardManager
import android.content.pm.PackageManager
import android.graphics.Insets
import android.view.WindowInsets
import androidx.compose.runtime.*
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import java.net.InetAddress
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w320dp-h640dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PairSheetTest {
    @get:Rule val rule = createComposeRule()

    @Test fun pasteIsExplicitAndCannotSubmitStaleOrIncompleteInformation() {
        val clipboard = RuntimeEnvironment.getApplication().getSystemService(ClipboardManager::class.java)
        fun copy(text: String) = clipboard.setPrimaryClip(ClipData.newPlainText("配对", text))
        copy("192.168.1.8:54321#012345")
        var available by mutableStateOf(true)
        var target: ManualJoin? = null
        rule.setContent { BridgeTheme { PairInput(available, {}) { target = it } } }
        val paste = rule.onNodeWithText(tr(R.string.paste_pairing))
        val connect = rule.onNodeWithText(tr(R.string.connect))
        connect.assertIsNotEnabled()
        paste.performClick()
        rule.onNodeWithText("012345").assertExists()
        connect.assertIsEnabled()
        copy("invalid")
        paste.performClick()
        rule.onNodeWithText(tr(R.string.invalid_pair_info), substring = true).assertExists()
        connect.assertIsNotEnabled()
        copy("[2001:db8::2]:54322")
        paste.performClick()
        connect.assertIsNotEnabled()
        val code = rule.onNodeWithText(tr(R.string.pairing_code))
        code.assertIsFocused().performTextInput("12345x")
        rule.onNodeWithText(tr(R.string.enter_six_digits)).assertExists()
        code.performTextReplacement("001234")
        rule.runOnIdle { available = false }
        connect.assertIsNotEnabled()
        rule.runOnIdle { available = true }
        connect.assertIsEnabled().performClick()
        rule.runOnIdle {
            assertEquals(InetAddress.getByName("2001:db8::2"), target?.ip)
            assertEquals(54322, target?.port)
            assertEquals("001234", target?.code)
        }
    }

    @Test
    @Config(qualifiers = "zh-rCN-w640dp-h320dp-land-night-mdpi", fontScale = 1.8f)
    fun landscapeLargeTextKeepsErrorsAndConnectAboveKeyboard() {
        var connected = false
        rule.setContent { BridgeTheme { PairInput(true, {}) { connected = true } } }
        rule.onNodeWithText(tr(R.string.ip_address)).performScrollTo().performTextInput("192.168.1.8:54321#012345")
        val port = rule.onNodeWithText(tr(R.string.port))
        port.performScrollTo().performClick()
        rule.runOnIdle {
            ShadowDialog.getLatestDialog().window!!.decorView.dispatchApplyWindowInsets(WindowInsets.Builder()
                .setInsets(WindowInsets.Type.ime(), Insets.of(0, 0, 0, 164))
                .setVisible(WindowInsets.Type.ime(), true).build())
        }
        port.performScrollTo().performTextReplacement("65536")
        rule.onNodeWithText(tr(R.string.port_range), substring = true).performScrollTo().assertIsDisplayed()
        val connect = rule.onNodeWithText(tr(R.string.connect))
        connect.assertIsNotEnabled()
        port.performScrollTo().performTextReplacement("54321")
        connect.performScrollTo().assertIsDisplayed()
        assertTrue(connect.fetchSemanticsNode().boundsInRoot.bottom <= 320 - 164)
        connect.performClick()
        rule.runOnIdle { assertTrue(connected) }
    }

    @Test fun bluetoothDiscoveryRunsWithoutAWifiAddressAndStopsOnDismiss() {
        val app = RuntimeEnvironment.getApplication()
        shadowOf(app.packageManager).setSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE, true)
        shadowOf(app).grantPermissions(*nearbyPermissions)
        val adapter = app.getSystemService(BluetoothManager::class.java).adapter
        shadowOf(adapter).setEnabled(true)
        val scanner = shadowOf(adapter.bluetoothLeScanner)
        var open by mutableStateOf(true)
        rule.setContent {
            BridgeTheme {
                if (open) LocalPairPanel(BridgeState(Phase.WAITING), { open = false }) { fail("No LAN route") }
            }
        }
        rule.runOnIdle { assertEquals(1, scanner.scanCallbacks.size) }
        rule.onNodeWithText(tr(R.string.search_both)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.stop_discovery)).performClick()
        rule.runOnIdle { assertTrue(scanner.scanCallbacks.isEmpty()) }
    }

    @Test fun bluetoothSightingWithoutALanShowsOnlyTheTemporaryId() {
        val peer = LocalEndpoint("abcdef" + "1".repeat(50), InetAddress.getByName("192.168.1.8"), 54321,
            PairBeacon(ByteArray(16), 1234))
        rule.setContent {
            BridgeTheme {
                LocalPairSheet(listOf(listOf(peer)), 110, tr(R.string.search_bluetooth), false, false,
                    false, {}, {}, choose = null)
            }
        }
        rule.onNodeWithText(tr(R.string.wifi_unavailable)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.computer_id, "ABCDEF")).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.bluetooth_only)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.pair)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.check_id)).assertDoesNotExist()
    }

    @Test fun pairAgainKeepsBothRoutesAndRequiresTheInvitationCode() {
        val id = "abcdef" + "1".repeat(50)
        val v4 = LocalEndpoint(id, InetAddress.getByName("192.168.1.8"), 54321, pairAgain = true)
        val v6 = v4.copy(ip = InetAddress.getByName("2001:db8::2"))
        var selected by mutableStateOf<LocalEndpoint?>(null)
        rule.setContent {
            BridgeTheme {
                if (selected == null) {
                    LocalPairSheet(listOf(listOf(v4, v6)), 110, tr(R.string.search_lan), false, false,
                        false, {}, {}) { selected = it }
                } else PairInput(true, {}, selected) { fail("Missing pairing code") }
            }
        }
        rule.onNodeWithText(tr(R.string.ip_version4)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.ip_version6)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.pair_again)).performScrollTo().assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.connect)).assertIsNotEnabled()
        rule.runOnIdle { assertEquals(v4.copy(alternate = v6), selected) }
    }

    @Test fun desktopRequestStillRequiresTheUserToEnterItsCode() {
        val peer = LocalEndpoint("abc123" + "1".repeat(50), InetAddress.getByName("192.168.1.8"), 54321)
        var status by mutableStateOf(PhonePresence("CD1234", false))
        var selected by mutableStateOf<LocalEndpoint?>(null)
        rule.setContent {
            BridgeTheme {
                if (selected == null) {
                    LocalPairBody(listOf(listOf(peer)), mapOf(peer.id to status), 115, tr(R.string.search_lan),
                        false, false, false, {}, null, {}) { selected = it }
                } else PairInput(true, {}, selected) { fail("Invitation cannot approve pairing") }
            }
        }
        rule.onNodeWithText(tr(R.string.nearby_phone_id, "CD1234")).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.pair)).performScrollTo().assertIsDisplayed()
        rule.runOnIdle { status = status.copy(invited = true) }
        rule.onNodeWithText(tr(R.string.nearby_phone_invited)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.enter_code)).performScrollTo().assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.connect)).assertIsNotEnabled()
        rule.runOnIdle { assertEquals(peer, selected) }
    }

    @Test fun discoveryShowsGuidancePreservesRouteChoiceAndStops() {
        val id = "abcdef" + "1".repeat(50)
        val v4 = LocalEndpoint(id, InetAddress.getByName("192.168.1.8"), 54321)
        val v6 = LocalEndpoint(id, InetAddress.getByName("2001:db8::2"), 54322, PairBeacon(ByteArray(16), 1234))
        var seconds by mutableIntStateOf(120)
        var rows by mutableStateOf(emptyList<List<LocalEndpoint>>())
        var asking by mutableStateOf(false)
        var stopped = false
        val selected = mutableListOf<LocalEndpoint>()
        rule.setContent {
            BridgeTheme {
                LocalPairSheet(rows, seconds, tr(R.string.no_nearby_permission), true, asking,
                    false, { stopped = true }, { asking = true }, { selected += it })
            }
        }
        rule.onNodeWithText(tr(R.string.looking_computers)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.enable_bluetooth_search)).performClick().assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.waiting_permission)).assertIsDisplayed()
        rule.runOnIdle { asking = false; seconds = 110 }
        rule.onNodeWithText(qty(R.plurals.seconds_left, 110)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.no_computers)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.no_nearby_permission), substring = true).assertIsDisplayed()
        rule.runOnIdle { rows = listOf(listOf(v4, v6)) }
        rule.onNodeWithText(qty(R.plurals.computers_found, 1)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.no_computers)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.ble_lan), substring = true).assertIsDisplayed()
        for (id in listOf(R.string.auto_address, R.string.ip_version4, R.string.ip_version6)) {
            rule.onNodeWithText(tr(id)).performScrollTo().performClick()
        }
        rule.runOnIdle { rows = listOf(listOf(v4)) }
        rule.onNodeWithText(tr(R.string.auto_address)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.pair)).performClick()
        rule.onNodeWithText(tr(R.string.stop_discovery)).performClick()
        rule.runOnIdle {
            assertEquals(listOf(v4.copy(alternate = v6), v4, v6, v4), selected)
            assertTrue(stopped)
        }
    }
}
