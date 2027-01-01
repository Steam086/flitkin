package com.flitkin.bridge

import androidx.compose.material3.ColorScheme
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import org.junit.Assert.assertTrue
import org.junit.Test

class BridgeThemeTest {
    @Test fun lightTheme() = verifyContrast(dayColors, dark = false)
    @Test fun darkTheme() = verifyContrast(nightColors, dark = true)

    private fun verifyContrast(colors: ColorScheme, dark: Boolean) = with(colors) {
        val text = listOf(
            "page title" to onBackground,
            "section and version" to onSurfaceVariant
        )
        for ((name, color) in text) checkContrast(name, color, background)
        checkContrast("help button", primary, background)
        checkContrast("row title", onSurface, surface)
        checkContrast("row summary", onSurfaceVariant, surface)
        checkContrast("secondary text on raised controls", onSurfaceVariant, surfaceContainerHighest)
        checkContrast("disabled action hint", onSurfaceVariant, surfaceContainer)
        checkContrast("selected tab", onPrimaryContainer, primaryContainer)
        checkContrast("status bar", if (dark) Color.White else Color.Black, background)
        checkContrast("selected filename", onSurface, primaryContainer)
        checkContrast("selected metadata", onSurfaceVariant, primaryContainer)
        checkContrast("missing file in selection", error, primaryContainer)
        checkContrast("direction filter", onSurfaceVariant, surfaceVariant)
        checkContrast("dialog text", onSurfaceVariant, surfaceContainerHigh)
        checkContrast("action", primary, surface)
        checkContrast("service label", secondary, surface)
        checkContrast("online label", tertiary, surface)
        val badges = if (dark) nightBadges else dayBadges
        for ((name, badge) in listOf("running" to badges.running, "sent" to badges.sent, "received" to badges.received)) {
            checkContrast(name, badge.icon, badge.container)
        }
        for (direction in listOf(badges.sent, badges.received)) {
            checkContrast("transfer arrow", direction.icon, surface)
            checkContrast("selected transfer arrow", direction.icon, primaryContainer)
        }
        assertTrue("direction badges should have similar brightness",
            kotlin.math.abs(badges.sent.container.luminance() - badges.received.container.luminance()) < 0.1f)
        checkContrast("error", error, surface)
        checkContrast("add tile", onPrimaryContainer, primaryContainer)
        assertTrue("selected content and supporting controls should differ", primaryContainer != secondaryContainer)
        checkContrast("send label", onPrimary, primary)
        checkContrast("navigation label", onSurfaceVariant, surfaceContainer)
        checkContrast("active label", primary, if (dark) surfaceContainerHighest else surface)
        checkContrast("toolbar icon", onSurfaceVariant, surfaceContainer, 3f)
        checkContrast("selected recipient", onSurface, primaryContainer)
        checkContrast("selected recipient order", onTertiary, tertiary)
        checkContrast("mode status", tertiary, primaryContainer, 3f)
        checkContrast("recipient details", onSurfaceVariant, surfaceContainerHigh)
        checkContrast("online indicator", tertiary, surfaceVariant, 3f)
        checkContrast("tray indicator", tertiary, surfaceContainer, 3f)
        checkContrast("floating action icon", onTertiaryContainer, tertiaryContainer)
        checkContrast("ready in picker", tertiary, surfaceContainer)
        checkContrast("transfer status", onSurfaceVariant, surface)
        checkContrast("stop batch", primary, surface)
        checkContrast("connection details", onSurfaceVariant, surfaceContainer)
        checkContrast("direction filter background", onSurfaceVariant, surfaceContainer)
        checkContrast("send to device", primary, surfaceContainer)
        for (palette in FolderPalette.entries) {
            val icon = palette.icon(dark)
            val container = palette.container(dark)
            checkContrast("folder ${palette.id} on container", icon, container)
            checkContrast("folder ${palette.id} on surface", icon, surface)
            checkContrast("folder ${palette.id} on background", icon, background)
            checkContrast("folder ${palette.id} on selected", icon, primaryContainer)
            assertTrue("folder ${palette.id} container should differ from selected container", container != primaryContainer)
            assertTrue("folder ${palette.id} icon should differ from online accent", icon != tertiary)
        }
        checkContrast("switch track", primary, surface, 3f)
        checkContrast("switch outline", outline, surface, 3f)
    }

    private fun checkContrast(name: String, foreground: Color, background: Color, minimum: Float = 4.5f) {
        val first = foreground.luminance()
        val second = background.luminance()
        val ratio = (maxOf(first, second) + 0.05f) / (minOf(first, second) + 0.05f)
        assertTrue("$name contrast $ratio is below $minimum", ratio >= minimum)
    }
}
