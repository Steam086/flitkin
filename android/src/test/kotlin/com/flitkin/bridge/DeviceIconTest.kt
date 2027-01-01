package com.flitkin.bridge

import android.content.Context
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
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
class DeviceIconTest {
    @get:Rule val rule = createComposeRule()

    @Test fun renameSheetSavesIconWithoutRenamingAndUnpairClearsIt() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val pin = "a".repeat(64)
        val ip = InetAddress.getLoopbackAddress()
        fun peer() = Computers.all.value.single { it.pin == pin }
        Computers.savePair(app, pin, "PC", false, ip, null, true)
        try {
            val original = peer()
            var saved = false
            rule.setContent {
                BridgeTheme {
                    DeviceManageSheet(PeerStatus(original, false, false), original, BridgeState(),
                        emptySet(), null, {}, { saved = !it }, {}, DeviceManageStart.Rename)
                }
            }
            rule.onNodeWithText(tr(R.string.device_icon_default)).assertIsSelected()
            rule.onNodeWithText(tr(R.string.device_icon_laptop)).performClick()
            rule.onNodeWithText(tr(R.string.device_icon_workstation)).performClick().assertIsSelected()
            rule.onNodeWithText(tr(R.string.device_icon_default)).performClick()
            rule.onNodeWithText(tr(R.string.save)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.device_icon_linux)).performClick().assertIsSelected()
            assertEquals(original, peer())
            rule.onNodeWithText(tr(R.string.save)).assertIsEnabled().performClick()
            rule.waitUntil(5000) { saved }
            assertEquals(original.copy(deviceIcon = DeviceIcon.LINUX), peer())
            Computers.configure(app, pin, "New name", null, true)
            Computers.savePair(app, pin, "PC", true, ip, null, true)
            assertEquals(R.drawable.ic_linux, peer().icon)
            Computers.remove(app, pin)
            Computers.savePair(app, pin, "PC", false, ip, null, true)
            assertEquals(DeviceIcon.DEFAULT, peer().deviceIcon)
        } finally {
            Computers.remove(app, pin)
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-night-mdpi", fontScale = 1.6f)
    fun pencilEditsTemporaryPhoneAndCanRestoreDefault() {
        val peer = Computer("b", "Phone", phoneAddress = "192.168.1.2",
            expires = Long.MAX_VALUE, deviceIcon = DeviceIcon.ANDROID)
        rule.setContent {
            BridgeTheme {
                DeviceManageSheet(PeerStatus(peer, false, false), peer, BridgeState(),
                    emptySet(), null, {}, {}, {})
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.edit_device_name)).performClick()
        rule.onNodeWithText(tr(R.string.device_icon_android)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.device_icon_windows)).performScrollTo().performClick().assertIsSelected()
        val server = rule.onNodeWithText(tr(R.string.device_icon_server)).performScrollTo().performClick().assertIsSelected()
        val miniPC = rule.onNodeWithText(tr(R.string.device_icon_mini_pc)).performScrollTo().performClick().assertIsSelected()
        assertEquals(server.fetchSemanticsNode().boundsInRoot.width, miniPC.fetchSemanticsNode().boundsInRoot.width, 1f)
        rule.onNodeWithText(tr(R.string.device_icon_mac)).performScrollTo().performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.device_icon_default)).performScrollTo().performClick().assertIsSelected()
        rule.onNodeWithText(FolderPalette.SLATE.label).performScrollTo().assertIsSelected()
        val teal = rule.onNodeWithText(FolderPalette.TEAL.label).performScrollTo().performClick().assertIsSelected()
        assertTrue(teal.fetchSemanticsNode().boundsInRoot.height >= 48f)
        val rose = rule.onNodeWithText(FolderPalette.ROSE.label).performScrollTo().performClick().assertIsSelected()
        val graphite = rule.onNodeWithText(FolderPalette.GRAPHITE.label).performScrollTo()
        assertEquals(teal.fetchSemanticsNode().boundsInRoot.width, rose.fetchSemanticsNode().boundsInRoot.width, 1f)
        assertEquals(teal.fetchSemanticsNode().boundsInRoot.width, graphite.fetchSemanticsNode().boundsInRoot.width, 1f)
        rule.onNodeWithText(tr(R.string.save)).assertIsEnabled()
    }

    @Test fun pairedDevicesGetDistinctDefaultColorsAndPersistExplicitSlate() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val ip = InetAddress.getLoopbackAddress()
        val pins = listOf("1".repeat(64), "2".repeat(64), "3".repeat(64), "4".repeat(64))
        fun byPin(pin: String) = Computers.all.value.single { it.pin == pin }
        try {
            Computers.savePair(app, pins[0], "A-Mac", false, ip, null, true)
            Computers.savePair(app, pins[1], "B-Linux", false, ip, null, true)
            Computers.savePair(app, pins[2], "C-Temp", false, ip, null, false)
            assertEquals(FolderPalette.SLATE, byPin(pins[0]).folderPalette)
            assertEquals(FolderPalette.AMBER, byPin(pins[1]).folderPalette)
            assertEquals(FolderPalette.TEAL, byPin(pins[2]).folderPalette)

            // Removing one device keeps remaining device colors stable and reuses the freed color.
            Computers.remove(app, pins[1])
            assertEquals(FolderPalette.SLATE, byPin(pins[0]).folderPalette)
            assertEquals(FolderPalette.TEAL, byPin(pins[2]).folderPalette)
            Computers.savePair(app, pins[3], "D-Phone", false, ip, null, true)
            assertEquals(FolderPalette.AMBER, byPin(pins[3]).folderPalette)

            // Explicitly choosing slate on a temporary device persists even across re-pairing.
            Computers.configure(app, pins[2], "C-Temp", null, false, folderPalette = FolderPalette.SLATE)
            assertEquals(FolderPalette.SLATE, byPin(pins[2]).folderPalette)
            Computers.savePair(app, pins[2], "C-Temp", true, ip, null, false)
            assertEquals(FolderPalette.SLATE, byPin(pins[2]).folderPalette)
        } finally {
            pins.forEach { runCatching { Computers.remove(app, it) } }
        }
    }
}
