package com.flitkin.bridge

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun PhotoDialog(visible: Boolean, close: () -> Unit, top: @Composable () -> Unit,
                         bottom: @Composable () -> Unit, content: @Composable () -> Unit) {
    Dialog(onDismissRequest = close, properties = DialogProperties(
        usePlatformDefaultWidth = false, decorFitsSystemWindows = false
    )) {
        FullScreenBars(dark = true)
        val window = (LocalView.current.parent as? DialogWindowProvider)?.window
        DisposableEffect(window, visible) {
            val bars = window?.let { WindowCompat.getInsetsController(it, it.decorView) }
            if (!visible) {
                bars?.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
                bars?.hide(WindowInsetsCompat.Type.systemBars())
            }
            onDispose { if (!visible) bars?.show(WindowInsetsCompat.Type.systemBars()) }
        }
        CompositionLocalProvider(LocalAppearance provides Appearance.DARK) {
            MaterialTheme(colorScheme = nightColors) {
                Surface(Modifier.fillMaxSize(), color = Color.Black, contentColor = Color.White) {
                    content()
                    AnimatedVisibility(visible, enter = fadeIn(tween(180)), exit = fadeOut(tween(180))) {
                        val safe = WindowInsets.systemBarsIgnoringVisibility.union(WindowInsets.displayCutout)
                        val shade = Color.Black.copy(alpha = .8f)
                        Column(Modifier.fillMaxSize()) {
                            Column(Modifier.fillMaxWidth().background(Brush.verticalGradient(listOf(shade, Color.Transparent)))
                                .windowInsetsPadding(safe.only(WindowInsetsSides.Top + WindowInsetsSides.Horizontal))
                                .padding(bottom = 16.dp)) { top() }
                            Spacer(Modifier.weight(1f))
                            Column(Modifier.fillMaxWidth().background(Brush.verticalGradient(listOf(Color.Transparent, shade)))
                                .windowInsetsPadding(safe.only(WindowInsetsSides.Bottom + WindowInsetsSides.Horizontal))
                                .padding(top = 16.dp, bottom = 8.dp)) { bottom() }
                        }
                    }
                }
            }
        }
    }
}
