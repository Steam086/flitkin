package com.flitkin.bridge

import android.content.Intent
import android.os.Looper
import android.os.PowerManager
import android.view.View
import androidx.activity.ComponentDialog
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.compose.ui.unit.dp
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class SheetMotionTest {
    @get:Rule val rule = createComposeRule()

    @Test fun motionTracksBatterySaverAndCurrentDisplayRateIndependently() {
        lateinit var view: View
        var reduced = false
        rule.setContent {
            view = LocalView.current
            val current = rememberReducedSheetMotion()
            SideEffect { reduced = current }
        }
        fun rate(hz: Float, expected: Boolean) {
            rule.runOnIdle {
                val display = shadowOf(view.display)
                display.setRefreshRate(hz)
                // Robolectric's refresh rate setter does not send a display change.
                display.setRotation((view.display.rotation + 1) % 4)
                shadowOf(Looper.getMainLooper()).idle()
            }
            rule.runOnIdle { assertEquals("$hz Hz", expected, reduced) }
        }
        fun saver(enabled: Boolean, expected: Boolean) {
            rule.runOnIdle {
                shadowOf(view.context.getSystemService(PowerManager::class.java)).setIsPowerSaveMode(enabled)
                view.context.sendBroadcast(Intent(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED))
                shadowOf(Looper.getMainLooper()).idle()
            }
            rule.runOnIdle { assertEquals("Battery saver $enabled", expected, reduced) }
        }
        rate(120f, false)
        saver(true, true)
        rate(60f, true)
        saver(false, true)
        rate(60.1f, false)
        rate(59.94f, true)
        rate(90f, false)
        saver(true, true)
        saver(false, false)
    }

    @Test fun reducedBackRespectsDismissalGuardAndFinishesQuicklyAt60Hz() {
        var allowed by mutableStateOf(false)
        var dismissed = false
        rule.setContent {
            val view = LocalView.current
            shadowOf(view.display).setRefreshRate(60f)
            BridgeTheme {
                BridgeSheet(onDismiss = { dismissed = true }, canDismiss = { allowed }) {
                    Spacer(Modifier.height(300.dp))
                }
            }
        }
        val dialog = ShadowDialog.getLatestDialog() as ComponentDialog
        rule.runOnIdle { dialog.onBackPressedDispatcher.onBackPressed() }
        rule.runOnIdle {
            assertFalse(dismissed)
            allowed = true
        }
        rule.waitForIdle()
        rule.mainClock.autoAdvance = false
        try {
            rule.runOnIdle { dialog.onBackPressedDispatcher.onBackPressed() }
            rule.mainClock.advanceTimeBy(48)
            rule.runOnIdle { assertFalse(dismissed) }
            rule.mainClock.advanceTimeBy(96)
            rule.runOnIdle { assertTrue(dismissed) }
        } finally { rule.mainClock.autoAdvance = true }
    }
}
