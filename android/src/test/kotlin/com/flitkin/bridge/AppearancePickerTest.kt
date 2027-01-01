package com.flitkin.bridge

import android.content.res.Configuration
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.view.drawToBitmap
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class AppearancePickerTest {
    @get:Rule val rule = createComposeRule()

    @Test
    @Config(qualifiers = "zh-rCN-w390dp-h844dp-mdpi", fontScale = 1f)
    fun lightSettingsUseBareIcons() = checkSettingsIcons(dayColors)

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h680dp-night-mdpi", fontScale = 1.2f)
    fun darkSettingsUseBareIcons() = checkSettingsIcons(nightColors)

    private fun checkSettingsIcons(colors: ColorScheme) {
        lateinit var view: android.view.View
        var auto by mutableStateOf(true)
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
                    Column {
                        SettingsScreen(BridgeState(), rememberScrollState(), true, true, RunMode.RESIDENT,
                            auto, false, {}, {}, {}, { auto = it }, {})
                    }
                }
            }
        }
        fun left(id: Int) = rule.onNodeWithText(tr(id), useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.left
        fun checkIcon(id: Int) {
            val label = tr(id)
            val row = rule.onNodeWithText(label).performScrollTo().assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val image = rule.runOnIdle { view.drawToBitmap() }
            val x = row.left.toInt() + 16
            val y = row.center.y.toInt()
            var hasIcon = false
            for (dy in -16 until 16) for (dx in 0 until 32) {
                val pixel = image.getPixel(x + dx, y + dy)
                if (dx >= 20 || dy !in -10 until 10) assertEquals(label, colors.surface.toArgb(), pixel)
                if (pixel == colors.onSurfaceVariant.toArgb()) hasIcon = true
            }
            assertTrue(label, hasIcon)
            assertEquals(x + 36f, left(id))
        }
        checkIcon(R.string.quick_send)
        checkIcon(R.string.restore_on_boot)
        rule.onNodeWithText(tr(R.string.restore_on_boot)).assertIsOn().performClick().assertIsOff()
        checkIcon(R.string.restore_on_boot)
        checkIcon(R.string.battery)
        val advanced = rule.onNodeWithText(tr(R.string.advanced_background)).performScrollTo()
            .assertIsDisplayed().assertHasClickAction().fetchSemanticsNode().boundsInRoot
        assertEquals(advanced.left + 16f, left(R.string.advanced_background))
        assertEquals(left(R.string.advanced_background), left(R.string.advanced_background_hint))
        rule.onNodeWithText(tr(R.string.diagnostics_export)).performScrollTo().assertHasClickAction()
        assertEquals(left(R.string.diagnostics_export), left(R.string.diagnostics_hint))
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h680dp-night-mdpi", fontScale = 1.6f)
    fun currentSessionChangesKeepTheNextModeInPlace() {
        var state by mutableStateOf(BridgeState())
        rule.setContent {
            BridgeTheme {
                Column(Modifier.fillMaxSize()) {
                    SettingsScreen(state, rememberScrollState(), true, false, RunMode.RESIDENT,
                        true, false, {}, {}, {}, {}, {})
                }
            }
        }
        val next = rule.onNodeWithText(tr(R.string.mode_next, RunMode.RESIDENT.label))
        val preference = rule.onNodeWithText(RunMode.RESIDENT.label)
        preference.performScrollTo().assertIsSelected()
        val anchor = preference.fetchSemanticsNode().boundsInRoot
        val hint = next.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        for (mode in RunMode.entries) {
            rule.runOnIdle { state = BridgeState(Phase.LISTENING, mode = mode) }
            rule.onNodeWithText(tr(R.string.mode_current, mode.label)).assertIsDisplayed()
            assertEquals(hint, next.fetchSemanticsNode().boundsInRoot)
            assertEquals(anchor, preference.assertIsSelected().fetchSemanticsNode().boundsInRoot)
        }
    }

    @Test fun changingModeKeepsDependentRowsInPlaceAcrossRapidReversals() {
        var mode by mutableStateOf(RunMode.RESIDENT)
        rule.setContent {
            BridgeTheme {
                Column(Modifier.fillMaxSize()) {
                    SettingsScreen(BridgeState(), rememberScrollState(), true, true, mode, true, false,
                        {}, {}, { mode = it }, {}, {})
                }
            }
        }
        val resident = rule.onNodeWithText(tr(R.string.resident))
        val temporary = rule.onNodeWithText(tr(R.string.temporary))
        val restore = rule.onNodeWithText(tr(R.string.restore_on_boot))
        val battery = rule.onNodeWithText(tr(R.string.battery))
        val anchor = resident.fetchSemanticsNode().boundsInRoot
        val start = battery.fetchSemanticsNode().boundsInRoot.top
        rule.mainClock.autoAdvance = false
        val positions = try {
            temporary.performClick()
            val frames = List(8) {
                rule.mainClock.advanceTimeByFrame()
                assertEquals(anchor, resident.fetchSemanticsNode().boundsInRoot)
                battery.fetchSemanticsNode().boundsInRoot.top
            }
            temporary.assertIsSelected()
            restore.assertIsNotEnabled()
            resident.performClick()
            repeat(4) { rule.mainClock.advanceTimeByFrame() }
            temporary.performClick()
            frames
        } finally {
            rule.mainClock.autoAdvance = true
        }
        restore.assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.requires_background)).assertExists()
        val end = battery.fetchSemanticsNode().boundsInRoot.top
        assertTrue("row positions: $start, $positions, $end", positions.all { it == start } && end == start)
        resident.performClick().assertIsSelected()
        restore.assertIsEnabled().assertIsOn()
        assertEquals(start, battery.fetchSemanticsNode().boundsInRoot.top)
        assertEquals(anchor, resident.fetchSemanticsNode().boundsInRoot)
    }

    @Test
    @Config(qualifiers = "zh-rCN-w320dp-h680dp-night-mdpi", fontScale = 1.6f)
    fun settingsStayReachableWithLargeText() {
        rule.setContent {
            BridgeTheme {
                Column(Modifier.fillMaxSize()) {
                    SettingsScreen(BridgeState(), rememberScrollState(), false, false, RunMode.RESIDENT,
                        true, false, {}, {}, {}, {}, {})
                }
            }
        }
        val settings = listOf(R.string.transfers_notifications, R.string.destination_folder,
            R.string.background_settings, R.string.resident, R.string.restore_on_boot, R.string.advanced_background,
            R.string.connections_group, R.string.hotspot_bluetooth, R.string.network_information,
            R.string.appearance_settings, R.string.system_default, R.string.light, R.string.dark,
            R.string.help_group, R.string.help_tasks, R.string.diagnostics_export)
        val destination = tr(R.string.destination_folder)
        val row = rule.onNodeWithText(destination).fetchSemanticsNode().boundsInRoot
        val title = rule.onNodeWithText(destination, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        assertEquals(row.left + 16f, title.left)
        for (id in settings) {
            rule.onNodeWithText(tr(id)).performScrollTo().assertIsDisplayed()
        }
        rule.onNodeWithText(tr(R.string.shared_preferences)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.choose_player)).performScrollTo().assertIsEnabled().assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performScrollTo().performClick()
    }

    @Test fun settingsApplyImmediatelyAndRememberOverrides() {
        var systemDark by mutableStateOf(false)
        var generation by mutableIntStateOf(0)
        var background = Color.Unspecified
        var history = Color.Unspecified
        rule.setContent {
            val config = Configuration(LocalConfiguration.current)
            config.uiMode = (config.uiMode and Configuration.UI_MODE_NIGHT_MASK.inv()) or
                (if (systemDark) Configuration.UI_MODE_NIGHT_YES else Configuration.UI_MODE_NIGHT_NO)
            CompositionLocalProvider(LocalConfiguration provides config) {
                key(generation) {
                    BridgeTheme {
                        val colors = MaterialTheme.colorScheme
                        val device = historyDeviceColor
                        SideEffect { background = colors.background; history = device }
                        Surface(Modifier.fillMaxSize(), color = colors.background) {
                            Column {
                                SettingsScreen(BridgeState(), rememberScrollState(), true, false,
                                    RunMode.RESIDENT, true, false, {}, {}, {}, {}, {})
                            }
                        }
                    }
                }
            }
        }
        fun check(label: String, dark: Boolean) {
            rule.onNodeWithText(label).performScrollTo().assertIsDisplayed().assertIsSelected()
            rule.runOnIdle {
                assertEquals(if (dark) nightColors.background else dayColors.background, background)
                assertEquals(if (dark) Color(0xFFC4C7C5) else dayColors.secondary, history)
            }
        }
        check(tr(R.string.system_default), false)
        rule.runOnIdle { systemDark = true }
        check(tr(R.string.system_default), true)
        rule.onNodeWithText(tr(R.string.light)).performClick()
        check(tr(R.string.light), false)
        rule.runOnIdle { generation++ }
        check(tr(R.string.light), false)
        rule.onNodeWithText(tr(R.string.dark)).performClick()
        rule.runOnIdle { systemDark = false; generation++ }
        check(tr(R.string.dark), true)
        rule.onNodeWithText(tr(R.string.system_default)).performClick()
        check(tr(R.string.system_default), false)
    }
}
