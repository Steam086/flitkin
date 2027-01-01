package com.flitkin.bridge

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.hardware.display.DisplayManager
import android.os.Build
import android.os.PowerManager
import androidx.compose.animation.core.*
import androidx.compose.material3.MotionScheme
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalView
import androidx.core.content.ContextCompat

internal object ReducedSheetMotion : MotionScheme by MotionScheme.standard() {
    override fun <T> defaultSpatialSpec() = tween<T>(120, easing = LinearOutSlowInEasing)
    override fun <T> fastEffectsSpec() = tween<T>(100, easing = FastOutLinearInEasing)
    override fun <T> defaultEffectsSpec() = tween<T>(100, easing = LinearEasing)
}

@Composable
internal fun rememberReducedSheetMotion(): Boolean {
    val view = LocalView.current
    val context = view.context
    val power = remember(context) { context.getSystemService(PowerManager::class.java) }
    fun reduced(): Boolean {
        val rate = view.display?.refreshRate ?: 0f
        return power.isPowerSaveMode || (rate > 0f && rate <= 60f)
    }
    var reduce by remember(view) { mutableStateOf(reduced()) }
    DisposableEffect(view) {
        val displays = context.getSystemService(DisplayManager::class.java)
        val listener = object : DisplayManager.DisplayListener {
            override fun onDisplayAdded(displayId: Int) = Unit
            override fun onDisplayRemoved(displayId: Int) = Unit
            override fun onDisplayChanged(displayId: Int) {
                if (view.display?.displayId == displayId) reduce = reduced()
            }
        }
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) { reduce = reduced() }
        }
        if (Build.VERSION.SDK_INT >= 36) {
            displays.registerDisplayListener(context.mainExecutor, DisplayManager.EVENT_TYPE_DISPLAY_REFRESH_RATE, listener)
        } else {
            displays.registerDisplayListener(listener, null)
        }
        ContextCompat.registerReceiver(context, receiver, IntentFilter(PowerManager.ACTION_POWER_SAVE_MODE_CHANGED),
            ContextCompat.RECEIVER_NOT_EXPORTED)
        reduce = reduced()
        onDispose {
            context.unregisterReceiver(receiver)
            displays.unregisterDisplayListener(listener)
        }
    }
    return reduce
}
