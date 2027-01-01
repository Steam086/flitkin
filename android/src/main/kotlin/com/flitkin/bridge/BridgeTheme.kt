package com.flitkin.bridge

import android.content.Context
import android.content.SharedPreferences
import android.os.Build
import android.view.Window
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.*
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.content.edit
import androidx.core.view.WindowCompat

internal enum class FolderPalette(
    val id: String,
    @param:androidx.annotation.StringRes private val labelId: Int,
    val dayIcon: Color,
    val dayGridFolderIcon: Color,
    val dayContainer: Color,
    val nightIcon: Color,
    val nightContainer: Color
) {
    SLATE("slate", R.string.palette_slate, Color(0xFF156393), Color(0xFF308ECE), Color(0xFFE7F2FB), Color(0xFF8DCDF4), Color(0xFF1E2C35)),
    AMBER("amber", R.string.palette_amber, Color(0xFF8C5500), Color(0xFFE5A033), Color(0xFFF8EEE4), Color(0xFFDEAE67), Color(0xFF31291C)),
    TEAL("teal", R.string.palette_teal, Color(0xFF00725C), Color(0xFF149B80), Color(0xFFE5F4EF), Color(0xFF67C2A9), Color(0xFF1D2E29)),
    PLUM("plum", R.string.palette_plum, Color(0xFF704589), Color(0xFF975FB8), Color(0xFFF4EDF9), Color(0xFFC39CDC), Color(0xFF2E2733)),
    CLAY("clay", R.string.palette_clay, Color(0xFF954438), Color(0xFFCC6856), Color(0xFFFBECE9), Color(0xFFE39287), Color(0xFF362523)),
    INDIGO("indigo", R.string.palette_indigo, Color(0xFF444F9D), Color(0xFF6675D0), Color(0xFFECF0FC), Color(0xFFA2AFF7), Color(0xFF272937)),
    ROSE("rose", R.string.palette_rose, Color(0xFF913C5D), Color(0xFFC95783), Color(0xFFFBECF0), Color(0xFFED9BBB), Color(0xFF34252B)),
    GRAPHITE("graphite", R.string.palette_graphite, Color(0xFF52565A), Color(0xFF71777D), Color(0xFFEAEAE7), Color(0xFFB0B3B6), Color(0xFF2A2C2F));

    val label get() = tr(labelId)

    fun icon(dark: Boolean) = if (dark) nightIcon else dayIcon
    fun gridFolderIcon(dark: Boolean) = if (dark) nightIcon else dayGridFolderIcon
    fun container(dark: Boolean) = if (dark) nightContainer else dayContainer

    companion object {
        // Exclude graphite from automatic assignment so online devices don't look offline by default.
        val autoDefaults = listOf(SLATE, AMBER, TEAL, PLUM, CLAY, INDIGO, ROSE)

        fun find(id: String?) = entries.find { it.id == id }
        fun fromId(id: String?) = find(id) ?: SLATE

        fun nextDefault(used: Collection<FolderPalette>): FolderPalette {
            val counts = IntArray(autoDefaults.size)
            for (palette in used) {
                val index = autoDefaults.indexOf(palette)
                if (index >= 0) counts[index]++
            }
            var best = 0
            for (i in 1 until autoDefaults.size) {
                if (counts[i] < counts[best]) best = i
            }
            return autoDefaults[best]
        }
    }
}

internal val dayFolderColor = FolderPalette.SLATE.dayIcon
internal val dayFolderContainer = FolderPalette.SLATE.dayContainer
internal val nightFolderColor = FolderPalette.SLATE.nightIcon
internal val nightFolderContainer = FolderPalette.SLATE.nightContainer

internal data class BadgeColors(val icon: Color, val container: Color)

internal data class BridgeBadges(
    val running: BadgeColors,
    val sent: BadgeColors,
    val received: BadgeColors
)

internal val dayColors = lightColorScheme(
    primary = Color(0xFF1F2328),
    onPrimary = Color(0xFFF7F7F5),
    primaryContainer = Color(0xFFEAF3D5),
    onPrimaryContainer = Color(0xFF2A3500),
    secondary = Color(0xFF54585C),
    secondaryContainer = Color(0xFFE2E4DE),
    onSecondaryContainer = Color(0xFF2B2F33),
    tertiary = Color(0xFF4A6B00),
    onTertiary = Color.White,
    tertiaryContainer = Color(0xFFD4F26A),
    onTertiaryContainer = Color(0xFF1A2000),
    background = Color(0xFFF3F4F5),
    onBackground = Color(0xFF1A1C1E),
    surface = Color.White,
    onSurface = Color(0xFF1A1C1E),
    onSurfaceVariant = Color(0xFF54585C),
    surfaceVariant = Color(0xFFE6E9EB),
    surfaceContainer = Color(0xFFEDEFF0),
    surfaceContainerHigh = Color(0xFFF7F8F8),
    surfaceContainerHighest = Color(0xFFDCDFE1),
    inverseSurface = Color(0xFF1F2328),
    inverseOnSurface = Color(0xFFF2F2F0),
    surfaceTint = Color(0xFF1F2328),
    outline = Color(0xFF75787B),
    outlineVariant = Color(0xFFE2E5E7),
    error = Color(0xFFB3261E)
)

internal val nightColors = darkColorScheme(
    primary = Color(0xFFE6E7E3),
    onPrimary = Color(0xFF18191B),
    primaryContainer = Color(0xFF2B351D),
    onPrimaryContainer = Color(0xFFDCEBA8),
    secondary = Color(0xFFBEC2C5),
    secondaryContainer = Color(0xFF34363A),
    onSecondaryContainer = Color(0xFFE2E4E6),
    tertiary = Color(0xFFC6EB5E),
    onTertiary = Color(0xFF1A2000),
    tertiaryContainer = Color(0xFFC6EB5E),
    onTertiaryContainer = Color(0xFF1A2000),
    background = Color(0xFF0E0F11),
    onBackground = Color(0xFFE6E7E3),
    surface = Color(0xFF18191B),
    onSurface = Color(0xFFE6E7E3),
    onSurfaceVariant = Color(0xFFBEC2C5),
    surfaceVariant = Color(0xFF303235),
    surfaceContainer = Color(0xFF222326),
    surfaceContainerHigh = Color(0xFF26272A),
    surfaceContainerHighest = Color(0xFF3A3B3F),
    inverseSurface = Color(0xFFE6E7E3),
    inverseOnSurface = Color(0xFF18191B),
    surfaceTint = Color(0xFFE6E7E3),
    outline = Color(0xFF8E9195),
    outlineVariant = Color(0xFF2E3033),
    error = Color(0xFFFFB4AB)
)

internal val dayBadges = BridgeBadges(
    running = BadgeColors(dayColors.tertiary, Color(0xFFEFF5DF)),
    sent = BadgeColors(Color(0xFF405900), Color(0xFFE1EDBF)),
    received = BadgeColors(Color(0xFF474C43), Color(0xFFE3E5DF))
)

internal val nightBadges = BridgeBadges(
    running = BadgeColors(nightColors.tertiary, Color(0xFF272E1C)),
    sent = BadgeColors(Color(0xFFDEF59C), Color(0xFF394823)),
    received = BadgeColors(Color(0xFFEFF1EA), Color(0xFF40443E))
)

internal val bridgeBadges: BridgeBadges
    @Composable get() = if (LocalAppearance.current.isDark()) nightBadges else dayBadges

internal enum class Appearance(@param:androidx.annotation.StringRes private val labelId: Int) {
    SYSTEM(R.string.system_default), LIGHT(R.string.light), DARK(R.string.dark);

    val label get() = tr(labelId)

    @Composable
    fun isDark() = when (this) {
        SYSTEM -> isSystemInDarkTheme()
        LIGHT -> false
        DARK -> true
    }
}

private const val THEME = "theme"
private val Context.appearancePrefs get() = getSharedPreferences("appearance", Context.MODE_PRIVATE)
private fun SharedPreferences.appearance(): Appearance {
    val saved = getString(THEME, null)
    return Appearance.entries.find { it.name == saved } ?: Appearance.SYSTEM
}

internal fun Context.setAppearance(mode: Appearance) {
    appearancePrefs.edit { putString(THEME, mode.name) }
}

internal val LocalAppearance = compositionLocalOf { Appearance.SYSTEM }

@Composable
private fun rememberAppearance(): Appearance {
    val prefs = LocalContext.current.appearancePrefs
    var mode by remember(prefs) { mutableStateOf(prefs.appearance()) }
    DisposableEffect(prefs) {
        val listener = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
            if (key == THEME || key == null) mode = prefs.appearance()
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        mode = prefs.appearance()
        onDispose { prefs.unregisterOnSharedPreferenceChangeListener(listener) }
    }
    return mode
}

internal val historyDeviceColor: Color
    @Composable get() = if (LocalAppearance.current.isDark()) Color(0xFFC4C7C5) else MaterialTheme.colorScheme.secondary

internal val LocalFolderPalette = compositionLocalOf { FolderPalette.SLATE }

internal val folderColor: Color
    @Composable get() = LocalFolderPalette.current.icon(LocalAppearance.current.isDark())

internal val folderContainerColor: Color
    @Composable get() = LocalFolderPalette.current.container(LocalAppearance.current.isDark())

@Composable
internal fun FullScreenBars(dark: Boolean = LocalAppearance.current.isDark()) {
    val window = (LocalView.current.parent as? DialogWindowProvider)?.window ?: return
    SideEffect {
        window.bridgeSystemBars(dark)
        window.setDimAmount(0f)
    }
}

@Suppress("DEPRECATION")
internal fun Window.bridgeSystemBars(dark: Boolean) {
    if (Build.VERSION.SDK_INT < 35) {
        statusBarColor = android.graphics.Color.TRANSPARENT
        isStatusBarContrastEnforced = false
    }
    val bars = WindowCompat.getInsetsController(this, decorView)
    bars.isAppearanceLightStatusBars = !dark
    bars.isAppearanceLightNavigationBars = !dark
}

@Composable
internal fun BridgeTheme(content: @Composable () -> Unit) {
    val mode = rememberAppearance()
    val dark = mode.isDark()
    val activity = LocalActivity.current
    if (activity is RelayActivity) SideEffect { activity.window.bridgeSystemBars(dark) }
    val order = remember { mutableStateOf(emptyMap<String, Int>()) }
    CompositionLocalProvider(LocalAppearance provides mode, LocalDeviceOrder provides order) {
        MaterialTheme(colorScheme = if (dark) nightColors else dayColors, content = content)
    }
}
