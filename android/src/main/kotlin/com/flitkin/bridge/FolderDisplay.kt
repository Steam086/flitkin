package com.flitkin.bridge

import android.content.Context
import android.content.SharedPreferences
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.core.content.edit

internal enum class FolderDensity(val columns: Int, @param:androidx.annotation.StringRes private val labelId: Int) {
    AUTO(0, R.string.auto), TWO(2, R.string.columns_two), THREE(3, R.string.columns_three), FOUR(4, R.string.columns_four), FIVE(5, R.string.columns_five);

    val label get() = tr(labelId)
}


internal val folderInset = 12.dp
internal val folderGridGap = 6.dp
private val minCellWidth = 68.dp
private val autoCellWidth = 79.dp
private const val DENSE_ART_HEIGHT_RATIO = .88f
private const val REGULAR_ART_HEIGHT_RATIO = .80f

internal data class FolderGrid(val columns: Int, val cellWidth: Dp, private val scale: Float, private val short: Boolean) {
    val dense = cellWidth < 100.dp * scale
    val compact = dense && columns == 5
    val textInset = if (dense) 1.dp else 3.dp
    val artHeight = when {
        short && !dense -> 76.dp
        dense -> (cellWidth * DENSE_ART_HEIGHT_RATIO).coerceIn(68.dp, 88.dp)
        cellWidth < 132.dp * scale -> (cellWidth * REGULAR_ART_HEIGHT_RATIO).coerceIn(84.dp, 108.dp)
        else -> (cellWidth / 1.6f).coerceIn(92.dp, 160.dp)
    }
}

internal fun folderGrid(width: Dp, fontScale: Float, density: FolderDensity, short: Boolean = false): FolderGrid {
    val available = (width - folderInset * 2).coerceAtLeast(0.dp)
    val scale = fontScale.coerceAtLeast(1f)
    fun fit(minimum: Dp) = ((available + folderGridGap) / (minimum * scale + folderGridGap))
        .toInt().coerceIn(1, 5)
    val limit = fit(minCellWidth)
    val columns = if (density == FolderDensity.AUTO) fit(autoCellWidth).coerceAtLeast(2).coerceAtMost(limit)
        else density.columns.coerceAtMost(limit)
    return FolderGrid(columns, (available - folderGridGap * (columns - 1)) / columns, scale, short)
}

internal data class FolderDisplay(
    val grid: Boolean = false,
    val thumbnails: Boolean = true,
    val remoteThumbnails: Boolean = false,
    val choosePlayer: Boolean = false,
    val density: FolderDensity = FolderDensity.AUTO,
    val order: FolderOrder = FolderOrder()
) {
    val summary get() = if (grid) tr(R.string.grid_summary, density.label) else tr(R.string.list_view)

    fun loadsArtwork(remote: Boolean) = thumbnails && (!remote || remoteThumbnails)

    fun save(context: Context) {
        context.folderDisplay.edit {
            putBoolean("grid", grid)
            putInt("columns", density.columns)
            putString("sortField", order.field.name)
            putBoolean("sortDescending", order.descending)
            putBoolean("foldersFirst", order.foldersFirst)
            putBoolean("thumbnails", thumbnails)
            putBoolean("remoteThumbnails", remoteThumbnails)
            putBoolean("choosePlayer", choosePlayer)
        }
    }
}

internal val Context.folderDisplay get() = getSharedPreferences("folder-display", Context.MODE_PRIVATE)
private fun SharedPreferences.readDisplay(): FolderDisplay {
    val columns = all["columns"]
    return FolderDisplay(
        grid = getBoolean("grid", false), thumbnails = getBoolean("thumbnails", true),
        remoteThumbnails = getBoolean("remoteThumbnails", false), choosePlayer = getBoolean("choosePlayer", false),
        order = FolderOrder(SortField.entries.find { it.name == all["sortField"] } ?: SortField.NAME,
            all["sortDescending"] as? Boolean ?: false, all["foldersFirst"] as? Boolean ?: true),
        density = FolderDensity.entries.find { it.columns == columns } ?: FolderDensity.AUTO
    )
}

@Composable
internal fun rememberFolderDisplay(): FolderDisplay {
    val prefs = LocalContext.current.folderDisplay
    var current by remember(prefs) { mutableStateOf(prefs.readDisplay()) }
    DisposableEffect(prefs) {
        val listener = SharedPreferences.OnSharedPreferenceChangeListener { source, _ -> current = source.readDisplay() }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        current = prefs.readDisplay()
        onDispose { prefs.unregisterOnSharedPreferenceChangeListener(listener) }
    }
    return current
}

@Composable
internal fun FolderDisplaySheet(
    display: FolderDisplay, layout: FolderGrid? = null, sortHint: String? = null,
    dismiss: () -> Unit, change: (FolderDisplay) -> Unit
) {
    val colors = MaterialTheme.colorScheme
    TaskListSheet(tr(R.string.view_sort), dismiss, stopLabel = tr(R.string.done)) {
        item { FolderViewPicker(display.grid) { change(display.copy(grid = it)) } }
        if (display.grid) item {
            Text(tr(R.string.grid_density), Modifier.padding(top = 12.dp, bottom = 8.dp).semantics { heading() },
                style = MaterialTheme.typography.titleSmall)
            DensityPicker(display.density) { change(display.copy(density = it)) }
            val hint = when {
                display.density == FolderDensity.AUTO -> if (layout == null) tr(R.string.auto_columns)
                    else qty(R.plurals.adaptive_columns, layout.columns)
                layout != null && display.density.columns > layout.columns ->
                    qty(R.plurals.limited_columns, layout.columns)
                else -> tr(R.string.fewer_columns)
            }
            Text(hint, Modifier.padding(top = 8.dp).semantics { liveRegion = LiveRegionMode.Polite },
                style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
        item {
            HorizontalDivider(Modifier.padding(vertical = 16.dp), color = colors.outlineVariant)
            Text(tr(R.string.sort_by), Modifier.padding(bottom = 8.dp).semantics { heading() }, style = MaterialTheme.typography.titleSmall)
        }
        val order = display.order
        if (sortHint != null) item {
            Text(sortHint, style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
        } else {
            item {
                BridgeTabs(SortField.entries, order.field, { it.label }) {
                    change(display.copy(order = order.copy(field = it)))
                }
            }
            item {
                Text(tr(R.string.sort_order), Modifier.padding(top = 16.dp, bottom = 8.dp).semantics { heading() },
                    style = MaterialTheme.typography.titleSmall)
                BridgeTabs(listOf(false, true), order.descending, { desc ->
                    when (order.field) {
                        SortField.NAME -> if (desc) tr(R.string.descending) else tr(R.string.ascending)
                        SortField.SIZE -> if (desc) tr(R.string.largest_first) else tr(R.string.smallest_first)
                        SortField.MODIFIED -> if (desc) tr(R.string.newest_first) else tr(R.string.oldest_first)
                    }
                }) { change(display.copy(order = order.copy(descending = it))) }
            }
            item {
                Row(Modifier.fillMaxWidth().heightIn(min = 64.dp)
                    .toggleable(order.foldersFirst, role = Role.Switch) {
                        change(display.copy(order = order.copy(foldersFirst = it)))
                    }, verticalAlignment = Alignment.CenterVertically) {
                    Text(tr(R.string.folders_first), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    BridgeSwitch(order.foldersFirst)
                }
                if (order.field == SortField.SIZE && !order.foldersFirst)
                    Text(tr(R.string.no_folder_sizes), style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant)
            }
        }
    }
}

@Composable
private fun DensityPicker(current: FolderDensity, change: (FolderDensity) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val minimum = maxOf(48.dp, 36.dp * LocalDensity.current.fontScale)
    FlowRow(Modifier.fillMaxWidth().selectableGroup(), horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp)) {
        for (option in FolderDensity.entries) {
            val selected = option == current
            Surface(Modifier.weight(1f).widthIn(min = minimum), shape = RoundedCornerShape(12.dp),
                color = if (selected) colors.primaryContainer else colors.surfaceContainer,
                contentColor = if (selected) colors.onPrimaryContainer else colors.onSurfaceVariant,
                border = if (selected) BorderStroke(1.dp, colors.tertiary) else null) {
                Column(Modifier.selectable(selected, role = Role.RadioButton) { change(option) }
                    .heightIn(min = 48.dp).padding(vertical = 8.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    GridSample(option)
                    Text(option.label, style = MaterialTheme.typography.labelMedium,
                        fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium)
                }
            }
        }
    }
}

@Composable
private fun GridSample(option: FolderDensity) {
    val tint = LocalContentColor.current
    val count = if (option == FolderDensity.AUTO) 4 else option.columns
    Canvas(Modifier.size(32.dp, 22.dp)) {
        val gap = 2.dp.toPx()
        val side = (size.width + gap) / count - gap
        val rows = if (count == 2) 2 else count - 1
        val height = (size.height + gap) / rows - gap
        repeat(rows) { row ->
            repeat(count) { column ->
                val faded = option == FolderDensity.AUTO && column == count - 1
                drawRoundRect(if (faded) tint.copy(alpha = .4f) else tint,
                    Offset(column * (side + gap), row * (height + gap)), Size(side, height),
                    CornerRadius(1.dp.toPx()))
            }
        }
    }
}

@Composable
private fun FolderViewPicker(grid: Boolean, change: (Boolean) -> Unit) {
    val colors = MaterialTheme.colorScheme
    Row(Modifier.fillMaxWidth().selectableGroup(),
        horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        for (icons in listOf(false, true)) {
            val selected = grid == icons
            val outer = 20.dp
            val inner = 4.dp
            Surface(Modifier.weight(1f),
                shape = if (icons) RoundedCornerShape(inner, outer, outer, inner)
                    else RoundedCornerShape(outer, inner, inner, outer),
                color = if (selected) colors.primaryContainer else colors.surfaceContainer,
                contentColor = if (selected) colors.onPrimaryContainer else colors.onSurfaceVariant,
                border = if (selected) BorderStroke(1.dp, colors.tertiary) else null) {
                Row(Modifier.selectable(selected, role = Role.RadioButton) { change(icons) }
                    .heightIn(min = 48.dp).padding(vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally)) {
                    Icon(painterResource(if (icons) R.drawable.ic_view_grid else R.drawable.ic_view_list), null,
                        Modifier.size(20.dp))
                    Text(if (icons) tr(R.string.grid_view) else tr(R.string.list_view), style = MaterialTheme.typography.labelLarge,
                        fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium)
                }
            }
        }
    }
}
