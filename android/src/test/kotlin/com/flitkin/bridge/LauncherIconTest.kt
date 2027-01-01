package com.flitkin.bridge

import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.drawable.AdaptiveIconDrawable
import android.graphics.drawable.Drawable
import android.os.Build
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35], qualifiers = "mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class LauncherIconTest {
    private fun render(layer: Drawable, size: Int = 108): Bitmap {
        val bitmap = Bitmap.createBitmap(size, size, Bitmap.Config.ARGB_8888)
        layer.setBounds(0, 0, size, size)
        layer.draw(Canvas(bitmap))
        return bitmap
    }

    @Test fun appIconIsDarkWhileLauncherAndPinnedShortcutStayGreenInBothThemes() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val pm = app.packageManager
        val launcher = requireNotNull(pm.getLaunchIntentForPackage(app.packageName)?.component)
        val launcherIcon = pm.getActivityInfo(launcher, 0).iconResource
        for (night in listOf(false, true)) {
            val context = app.createConfigurationContext(Configuration().apply {
                uiMode = if (night) Configuration.UI_MODE_NIGHT_YES else Configuration.UI_MODE_NIGHT_NO
            })
            val defaultIcon = context.getDrawable(app.applicationInfo.icon) as AdaptiveIconDrawable
            val icon = context.getDrawable(launcherIcon) as AdaptiveIconDrawable
            val shortcut = context.getDrawable(R.drawable.bridge) as AdaptiveIconDrawable
            val foreground = render(icon.foreground)
            val green = 0xFFD4F26A.toInt()
            val ink = 0xFF1A2000.toInt()
            assertEquals(ink, render(defaultIcon.background).getPixel(54, 54))
            val defaultForeground = render(defaultIcon.foreground)
            assertEquals(green, defaultForeground.getPixel(54, 40))
            for (image in listOf(icon, shortcut)) {
                assertEquals(green, render(image.background).getPixel(54, 54))
                val small = render(image, 48)
                for (x in listOf(9, 15, 24, 32, 38)) assertEquals(ink, small.getPixel(x, 32))
                for (x in listOf(12, 18, 29, 35)) assertEquals(green, small.getPixel(x, 32))
            }
            assertEquals(ink, foreground.getPixel(54, 40))
            val mono = if (Build.VERSION.SDK_INT >= 33) render(requireNotNull(icon.monochrome)) else null
            for (y in 0 until 108) for (x in 0 until 108) {
                val alpha = Color.alpha(foreground.getPixel(x, y))
                assertEquals(alpha, Color.alpha(defaultForeground.getPixel(x, y)))
                if (mono != null) assertEquals(alpha, Color.alpha(mono.getPixel(x, y)))
                if (alpha > 0) assertTrue((x - 53.5) * (x - 53.5) + (y - 53.5) * (y - 53.5) <= 33 * 33)
            }
        }
    }
}
