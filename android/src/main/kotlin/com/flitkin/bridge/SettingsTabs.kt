package com.flitkin.bridge

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.ColorScheme
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
internal fun <T> SettingsTabs(options: List<T>, current: T, label: (T) -> String, onSelect: (T) -> Unit) {
    BridgeTabs(options, current, label, Modifier.padding(horizontal = 10.dp, vertical = 6.dp), onSelect)
}

@Composable
internal fun AppearancePicker(current: Appearance, onSelect: (Appearance) -> Unit) = BoxWithConstraints(Modifier.fillMaxWidth()) {
    if (!showRowIcons || maxWidth < 232.dp) {
        SettingsTabs(Appearance.entries, current, { it.label }, onSelect)
        return@BoxWithConstraints
    }
    val colors = MaterialTheme.colorScheme
    val shape = RoundedCornerShape(12.dp)
    Row(Modifier.fillMaxWidth().selectableGroup().padding(horizontal = 12.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        for (mode in Appearance.entries) {
            val selected = mode == current
            Column(Modifier.weight(1f).clip(shape).selectable(selected, role = Role.RadioButton) { onSelect(mode) },
                horizontalAlignment = Alignment.CenterHorizontally) {
                Box(Modifier.fillMaxWidth().height(62.dp).clip(shape)
                    .border(if (selected) 2.dp else 1.dp, if (selected) colors.tertiary else colors.outlineVariant, shape)) {
                    Canvas(Modifier.fillMaxSize()) {
                        if (mode != Appearance.DARK) themePreview(dayColors)
                        if (mode != Appearance.LIGHT) {
                            clipRect(left = if (mode == Appearance.SYSTEM) size.width / 2 else 0f) {
                                themePreview(nightColors)
                            }
                        }
                    }
                    if (selected) Icon(painterResource(R.drawable.ic_check), null,
                        Modifier.align(Alignment.TopEnd).padding(5.dp).size(18.dp)
                            .background(colors.tertiary, CircleShape).padding(3.dp), tint = colors.onTertiary)
                }
                Text(mode.label, Modifier.padding(top = 6.dp), style = MaterialTheme.typography.labelMedium,
                    fontSize = 13.sp, letterSpacing = 0.sp, textAlign = TextAlign.Center,
                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                    color = if (selected) colors.tertiary else colors.onSurfaceVariant)
            }
        }
    }
}

private fun DrawScope.themePreview(colors: ColorScheme) {
    val x = 10.dp.toPx()
    val y = 11.dp.toPx()
    val width = size.width - 2 * x
    val round = CornerRadius(3.dp.toPx())
    drawRect(colors.surfaceContainer)
    drawRoundRect(colors.primary, Offset(x, y), Size(width * 0.46f, 4.dp.toPx()), round)
    drawRoundRect(colors.surface, Offset(x, y * 2), Size(width, 30.dp.toPx()), CornerRadius(7.dp.toPx()))
    drawRoundRect(colors.onSurface.copy(alpha = 0.67f), Offset(x + 7.dp.toPx(), 31.dp.toPx()),
        Size(width * 0.42f, 4.dp.toPx()), round)
    drawRoundRect(colors.onSurface.copy(alpha = 0.26f), Offset(x + 7.dp.toPx(), 39.dp.toPx()),
        Size(width * 0.3f, 3.dp.toPx()), round)
    drawCircle(colors.tertiary, 4.dp.toPx(), Offset(size.width - x - 11.dp.toPx(), 37.dp.toPx()))
}
