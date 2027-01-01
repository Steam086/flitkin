package com.flitkin.bridge

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.lerp
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.unit.dp

private fun DrawScope.roundBox(color: Color, x: Float, y: Float, w: Float, h: Float, radius: Float) {
    drawRoundRect(color, Offset(x, y), Size(w, h), CornerRadius(radius))
}

@Composable
internal fun LocalFolderIllustration() {
    val colors = MaterialTheme.colorScheme
    val ink = folderColor
    val paper = if (LocalAppearance.current.isDark()) colors.surfaceContainerHighest else colors.surface
    val tint = folderContainerColor
    Canvas(if (showRowIcons) Modifier.size(192.dp, 132.dp) else Modifier.size(128.dp, 88.dp)) {
        scale(size.width / 192f, size.height / 132f, Offset.Zero) {
            drawOval(ink.copy(alpha = .1f), Offset(34f, 112f), Size(128f, 10f))
            rotate(-5f, Offset(94f, 72f)) {
                drawPath(Path().apply {
                    moveTo(32f, 98f)
                    lineTo(32f, 39f)
                    quadraticTo(32f, 29f, 42f, 29f)
                    lineTo(69f, 29f)
                    cubicTo(80f, 29f, 79f, 40f, 90f, 40f)
                    lineTo(139f, 40f)
                    quadraticTo(149f, 40f, 149f, 50f)
                    lineTo(149f, 98f)
                    quadraticTo(149f, 109f, 138f, 109f)
                    lineTo(43f, 109f)
                    quadraticTo(32f, 109f, 32f, 98f)
                    close()
                }, ink)
                roundBox(tint, 41f, 39f, 94f, 58f, 7f)
                rotate(12f, Offset(95f, 54f)) {
                    roundBox(paper, 53f, 19f, 85f, 71f, 8f)
                    roundBox(ink.copy(alpha = .4f), 64f, 31f, 24f, 4f, 2f)
                    roundBox(ink.copy(alpha = .2f), 64f, 41f, 56f, 4f, 2f)
                }
                drawPath(Path().apply {
                    moveTo(32f, 98f)
                    lineTo(37f, 65f)
                    quadraticTo(38f, 56f, 48f, 56f)
                    lineTo(147f, 56f)
                    quadraticTo(158f, 56f, 156f, 67f)
                    lineTo(151f, 99f)
                    quadraticTo(150f, 109f, 139f, 109f)
                    lineTo(43f, 109f)
                    quadraticTo(32f, 109f, 32f, 98f)
                    close()
                }, lerp(ink, tint, .28f))
                roundBox(tint, 50f, 70f, 27f, 4f, 2f)
            }
            val badge = Offset(144f, 94f)
            drawCircle(colors.background, 26f, badge)
            drawCircle(colors.primary, 22f, badge)
            val end = Offset(151f, 87f)
            drawLine(colors.onPrimary, Offset(137f, 101f), end, 3.5f, StrokeCap.Round)
            drawLine(colors.onPrimary, Offset(138f, 87f), end, 3.5f, StrokeCap.Round)
            drawLine(colors.onPrimary, Offset(151f, 100f), end, 3.5f, StrokeCap.Round)
        }
    }
}

@Composable
internal fun PairDevicesIllustration() {
    val colors = MaterialTheme.colorScheme
    val ink = colors.primary
    Canvas(if (showRowIcons) Modifier.size(144.dp, 84.dp) else Modifier.size(108.dp, 63.dp)) {
        scale(size.width / 144f, size.height / 84f, Offset.Zero) {
            roundBox(ink, 11f, 9f, 91f, 56f, 9f)
            roundBox(colors.primaryContainer, 16f, 14f, 81f, 46f, 5f)
            roundBox(ink, 47f, 64f, 19f, 9f, 1f)
            roundBox(ink, 33f, 71f, 47f, 4f, 2f)
            roundBox(colors.surface, 83f, 20f, 45f, 60f, 11f)
            roundBox(ink, 87f, 24f, 37f, 55f, 8f)
            roundBox(colors.primaryContainer, 91f, 28f, 29f, 47f, 5f)
            roundBox(ink, 100f, 70f, 11f, 2f, 1f)
            drawLine(colors.tertiary, Offset(53f, 37f), Offset(68f, 37f), 3f, StrokeCap.Round)
            drawLine(colors.tertiary, Offset(68f, 37f), Offset(88f, 50f), 3f, StrokeCap.Round)
            drawLine(colors.tertiary, Offset(88f, 50f), Offset(105f, 50f), 3f, StrokeCap.Round)
            for (point in listOf(Offset(53f, 37f), Offset(105f, 50f))) {
                drawCircle(colors.tertiary, 6f, point)
                drawCircle(colors.primaryContainer, 2.5f, point)
            }
        }
    }
}
