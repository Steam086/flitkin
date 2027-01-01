package com.flitkin.bridge

import android.graphics.Bitmap
import androidx.annotation.DrawableRes
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.CutCornerShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

internal data class FolderGridRow(val nameLines: Int = 1, val hasFile: Boolean = false)

@Composable
internal fun folderGridNameStyle(layout: FolderGrid) = when {
    layout.compact -> MaterialTheme.typography.bodySmall
    layout.dense -> MaterialTheme.typography.bodySmall.copy(fontSize = 13.sp, lineHeight = 17.sp)
    else -> MaterialTheme.typography.bodyMedium
}.copy(textAlign = TextAlign.Center)

@Composable
internal fun FolderEntry(
    item: FolderItem, layout: FolderGrid?, selected: Boolean, selecting: Boolean, busy: Boolean,
    artwork: FolderArtwork?, media: Boolean, highlighted: Boolean, navigate: () -> Unit, preview: () -> Unit,
    open: (choose: Boolean) -> Unit, toggle: () -> Unit, details: () -> Unit, count: Int?, saveGallery: () -> Unit,
    copies: List<TransferRecord>, download: () -> Unit, favorite: () -> FolderFavorite?, gridRow: FolderGridRow = FolderGridRow()
) {
    val video = remember(item) { item.playableVideo }
    val canPreview = remember(item, media) { item.previewable || item.inMediaStrip(media) }
    val copy = if (copies.isEmpty()) null else rememberLocalCopy(copies)
    var inspectCopy by remember(item) { mutableStateOf(false) }
    val localActions = copy?.let { { inspectCopy = true } }
    if (inspectCopy && copy != null) DownloadedFile(copy, download, preview.takeIf { canPreview }) { inspectCopy = false }
    val action = when {
        item.directory -> tr(R.string.enter_folder)
        selecting -> if (selected) tr(R.string.deselect) else tr(R.string.select_item)
        video -> tr(R.string.play)
        copy != null -> tr(R.string.open_local)
        canPreview -> tr(R.string.preview)
        else -> tr(R.string.select_item)
    }
    FolderCardContent(item, layout, gridRow, artwork, busy, video, canPreview, action, selected, selecting,
        highlighted, count, copy != null, toggle,
        longLabel = tr(if (item.directory) R.string.view_folder_details else R.string.select_files),
        longPress = if (item.directory) details else toggle,
        click = {
            when {
                item.directory -> navigate()
                selecting -> toggle()
                video -> open(false)
                localActions != null -> localActions()
                canPreview -> preview()
                else -> toggle()
            }
        }) { label, onImage ->
        if (item.directory) {
            EntryAction(R.drawable.ic_folder_info, tr(R.string.details_named, item.name), !busy, null, false, details)
        } else FileMenu(item, label, busy, open, preview, toggle, download, localActions, saveGallery, favorite, layout, onImage)
    }
}

@Composable
internal fun LocalFolderEntry(item: FolderItem, layout: FolderGrid?, gridRow: FolderGridRow, artwork: FolderArtwork?,
                              busy: Boolean, highlighted: Boolean, open: () -> Unit, details: () -> Unit, preview: () -> Unit,
                              choose: () -> Unit, send: () -> Unit) {
    val video = item.playableVideo
    val canPreview = item.previewable || item.inMediaStrip(true)
    val action = tr(when {
        item.directory -> R.string.enter_folder
        video -> R.string.play
        canPreview -> R.string.preview
        else -> R.string.open_file
    })
    FolderCardContent(item, layout, gridRow, artwork, busy, video, canPreview, action, highlighted = highlighted,
        longLabel = tr(if (item.directory) R.string.view_folder_details else R.string.open_with),
        longPress = if (item.directory) details else choose,
        click = if (canPreview && !video) preview else open) { label, onImage ->
        if (!item.directory) {
            val sendLabel = tr(R.string.send_local_file, item.name)
            if (layout == null) EntryAction(R.drawable.ic_send, sendLabel, !busy, null, false, send)
            EntryMenu(item, label, busy, layout, onImage) { dismiss ->
                OpenFileActions(video, busy, dismiss, choose, preview)
                DropdownMenuItem(text = { Text(sendLabel) }, leadingIcon = { Icon(painterResource(R.drawable.ic_send), null) },
                    enabled = !busy, onClick = { dismiss(); send() })
            }
        }
    }
}

@Composable
private fun FolderCardContent(
    item: FolderItem, layout: FolderGrid?, gridRow: FolderGridRow, artwork: FolderArtwork?, busy: Boolean,
    video: Boolean, canPreview: Boolean, action: String, selected: Boolean = false, selecting: Boolean = false,
    highlighted: Boolean = false, count: Int? = null, downloaded: Boolean = false, toggle: (() -> Unit)? = null,
    longLabel: String?, longPress: (() -> Unit)?, click: () -> Unit, trailing: @Composable (String, Boolean) -> Unit
) {
    val grid = layout != null
    val dense = layout?.dense == true
    val colors = MaterialTheme.colorScheme
    val enabled = !busy && (!item.directory || !selecting)
    val label = remember(item, count, AppText.locale) {
        if (item.directory) count?.let { qty(R.plurals.items_count, it) } ?: tr(R.string.folder)
        else formatSize(item.size)
    }
    val shape = RoundedCornerShape(if (dense) 10.dp else 12.dp)
    val modifier = Modifier.fillMaxWidth()
        .clip(shape)
        .then(if (highlighted) Modifier.border(2.dp, colors.tertiary, shape) else Modifier)
        .background(if (selected) colors.primaryContainer else colors.surface)
        .combinedClickable(enabled = enabled, onClickLabel = action, onLongClickLabel = longLabel,
            onLongClick = longPress, onClick = click)
    val nameStyle = if (!grid) MaterialTheme.typography.bodyLarge else folderGridNameStyle(layout)
    @Composable fun name() {
        val style = nameStyle.copy(fontWeight = if (selected) FontWeight.Bold else FontWeight.Medium,
            color = if (selected) colors.onPrimaryContainer else if (item.directory && selecting)
                colors.onSurfaceVariant else colors.onSurface)
        if (item.directory) Text(item.name, maxLines = 2, overflow = TextOverflow.Ellipsis, style = style)
        else HistoryFileName(item.name, style)
    }
    @Composable fun selection() {
        val badgeMargin = if (dense) 4.dp else 6.dp
        val badgeSize = if (dense) 20.dp else 22.dp
        Box(Modifier.size(48.dp).semantics { contentDescription = tr(R.string.select_named, item.name) }
            .toggleable(selected, enabled = !busy, role = Role.Checkbox) { toggle?.invoke() },
            contentAlignment = if (grid) Alignment.TopEnd else Alignment.Center) {
            if (grid) {
                Box(Modifier.padding(top = badgeMargin, end = badgeMargin).size(badgeSize)
                    .background(if (selected) colors.tertiary else Color.Black.copy(alpha = .36f), CircleShape)
                    .border(1.5.dp, Color.White, CircleShape), contentAlignment = Alignment.Center) {
                    if (selected) Icon(painterResource(R.drawable.ic_check), null,
                        Modifier.size(if (dense) 12.dp else 14.dp), tint = colors.onTertiary)
                }
            } else Checkbox(checked = selected, onCheckedChange = null, enabled = !busy,
                colors = CheckboxDefaults.colors(checkedColor = colors.tertiary, checkmarkColor = colors.onTertiary))
        }
    }
    if (grid) {
        Column(modifier) {
            Box(Modifier.fillMaxWidth().height(layout.artHeight).clip(shape)) {
                val bitmap = artwork?.image(item)
                FolderArt(item, video, layout, bitmap, Modifier.fillMaxSize())
                if (video && artwork != null) {
                    VideoDuration(artwork.duration(item), Modifier.align(Alignment.BottomEnd).padding(4.dp))
                }
                Box(Modifier.align(Alignment.TopEnd)) {
                    if (selecting && !item.directory) selection() else if (!item.directory) trailing(label, bitmap != null)
                }
            }
            val meta = when {
                downloaded -> tr(R.string.downloaded)
                layout.compact || item.directory && count == null -> null
                else -> label
            }
            val style = MaterialTheme.typography.bodySmall
            val nameHeight = with(LocalDensity.current) { nameStyle.lineHeight.toDp() * gridRow.nameLines }
            val detailHeight = with(LocalDensity.current) {
                if (gridRow.hasFile && !layout.compact) style.lineHeight.toDp() else 0.dp
            }
            Column(Modifier.fillMaxWidth().padding(horizontal = layout.textInset, vertical = 2.dp)
                .heightIn(min = nameHeight + detailHeight),
                horizontalAlignment = Alignment.CenterHorizontally) {
                Box(Modifier.heightIn(min = nameHeight), contentAlignment = Alignment.TopCenter) { name() }
                if (meta != null) Text(meta, style = if (dense) style.copy(fontSize = 11.sp) else style,
                    color = if (downloaded) colors.primary else colors.onSurfaceVariant,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    } else {
        val date = remember(item.modified, AppText.locale) {
            if (item.modified > 0L) DisplayDate.MODIFIED.format(item.modified) else ""
        }
        Row(modifier.heightIn(min = 72.dp).padding(start = 12.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically) {
            FolderArt(item, video, null, artwork?.image(item), Modifier.size(48.dp).clip(RoundedCornerShape(8.dp)))
            Column(Modifier.weight(1f).padding(start = 12.dp), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                name()
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (downloaded || showRowIcons && !selecting && (video || canPreview)) {
                        Text(if (downloaded) tr(R.string.downloaded) else action, style = MaterialTheme.typography.labelMedium, color = colors.tertiary,
                            fontWeight = FontWeight.Bold, maxLines = 1)
                    }
                    Text(if (!showRowIcons || date.isEmpty()) label else tr(R.string.detail_pair, label, date), style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            if (!item.directory && toggle != null) selection()
            if (!selecting) trailing(label, false)
        }
    }
}

@Composable
private fun FolderArt(item: FolderItem, video: Boolean, layout: FolderGrid?, bitmap: Bitmap?, modifier: Modifier) {
    val grid = layout != null
    val dense = layout?.dense == true
    val kind = remember(item.name, video) { if (video) HistoryFileKind.Video else historyFileKind(item.name) }
    val palette = if (item.directory) LocalFolderPalette.current else kind.palette
    val dark = LocalAppearance.current.isDark()
    Box(modifier, contentAlignment = Alignment.Center) {
        if (bitmap != null) {
            Image(remember(bitmap) { bitmap.asImageBitmap() }, null,
                Modifier.fillMaxSize().background(palette.container(dark)), contentScale = ContentScale.Crop)
            if (video) {
                Icon(painterResource(R.drawable.ic_play), null, Modifier.offset(y = if (dense) 6.dp else 0.dp)
                    .size(if (dense) 26.dp else if (grid) 36.dp else 24.dp)
                    .background(Color.Black.copy(alpha = .58f), CircleShape).padding(if (grid && !dense) 7.dp else 4.dp),
                    tint = Color.White)
            }
        } else {
            val icon = when {
                item.directory -> if (grid) R.drawable.ic_grid_folder else R.drawable.ic_folder
                grid -> kind.gridIcon
                else -> kind.icon
            }
            val size = when {
                !grid -> 24.dp
                item.directory -> (layout.artHeight * .90f).coerceAtMost(80.dp)
                else -> (layout.artHeight * .74f).coerceAtMost(72.dp)
            }
            Icon(painterResource(icon), null, Modifier.offset(y = if (grid && !item.directory) 5.dp else 0.dp).size(size),
                tint = if (grid && item.directory) palette.gridFolderIcon(dark) else palette.icon(dark))
        }
    }
}

internal fun formatDuration(millis: Long): String? =
    if (millis <= 0L) null else formatVideoTime(millis.coerceAtLeast(1000L))

internal fun formatVideoTime(millis: Long): String {
    val seconds = millis / 1000L
    fun two(n: Long) = n.toString().padStart(2, '0')
    val mmss = two(seconds / 60 % 60) + ":" + two(seconds % 60)
    return if (seconds >= 3600) "${seconds / 3600}:$mmss" else mmss
}

@Composable
internal fun VideoDuration(millis: Long, modifier: Modifier) {
    val text = formatDuration(millis) ?: return
    Text(text, modifier.background(Color.Black.copy(alpha = .72f), RoundedCornerShape(4.dp))
        .padding(horizontal = 4.dp, vertical = 1.dp), color = Color.White, maxLines = 1,
        style = MaterialTheme.typography.labelSmall)
}

@Composable
private fun EntryAction(@DrawableRes icon: Int, label: String, enabled: Boolean, layout: FolderGrid?,
                        onImage: Boolean, click: () -> Unit) {
    val tint = MaterialTheme.colorScheme.onSurfaceVariant
    if (layout == null) {
        IconButton(click, enabled = enabled, modifier = Modifier.size(48.dp)) {
            Icon(painterResource(icon), label, tint = tint)
        }
        return
    }
    val dense = layout.dense
    val margin = if (dense && !onImage) 0.dp else if (dense) 4.dp else 6.dp
    // Keep the center of narrow thumbnails outside the menu hit area.
    Box(Modifier.size(48.dp).clip(CutCornerShape(bottomStart = 36.dp))
        .clickable(enabled = enabled, role = Role.Button, onClickLabel = label, onClick = click)
        .semantics { contentDescription = label }, contentAlignment = Alignment.TopEnd) {
        Icon(painterResource(icon), null,
            Modifier.padding(top = margin, end = margin).size(if (dense) 20.dp else 24.dp)
                .then(if (onImage) Modifier.background(Color.Black.copy(alpha = .48f), CircleShape) else Modifier)
                .padding(if (dense) 2.dp else 3.dp),
            tint = if (onImage) Color.White else tint)
    }
}

@Composable
private fun FileMenu(item: FolderItem, size: String, busy: Boolean, open: (Boolean) -> Unit, preview: () -> Unit,
                     toggle: () -> Unit, download: () -> Unit, localActions: (() -> Unit)?, saveGallery: () -> Unit,
                     favorite: () -> FolderFavorite?, layout: FolderGrid?, onImage: Boolean) {
    EntryMenu(item, size, busy, layout, onImage) { dismiss ->
        if (localActions != null && item.playableVideo) DropdownMenuItem(text = { Text(tr(R.string.local_copy)) },
            leadingIcon = { Icon(painterResource(R.drawable.ic_folder_info), null) },
            enabled = !busy, onClick = { dismiss(); localActions() })
        if (item.externalType != null) {
            OpenFileActions(item.videoType != null, busy, dismiss, { open(true) }, preview)
            if (item.videoType == null) DropdownMenuItem(text = { Text(tr(R.string.open_default)) },
                leadingIcon = { Icon(painterResource(R.drawable.ic_document), null) },
                enabled = !busy, onClick = { dismiss(); open(false) })
        }
        favorite()?.let { action ->
            DropdownMenuItem(text = { Text(action.label) },
                leadingIcon = { Icon(painterResource(R.drawable.ic_favorite), null) },
                enabled = !busy, onClick = { dismiss(); action.toggle() })
        }
        if (item.canSaveToGallery) DropdownMenuItem(text = { Text(tr(R.string.save_gallery)) },
            leadingIcon = { Icon(painterResource(R.drawable.ic_photo), null) },
            enabled = !busy, onClick = { dismiss(); saveGallery() })
        DropdownMenuItem(text = { Text(tr(if (localActions != null) R.string.download_again else R.string.download_to_phone)) },
            leadingIcon = { Icon(painterResource(R.drawable.ic_download), null) },
            enabled = !busy, onClick = { dismiss(); download() })
        DropdownMenuItem(text = { Text(tr(R.string.select_download)) },
            leadingIcon = { Icon(painterResource(R.drawable.ic_select_all), null) },
            enabled = !busy, onClick = { dismiss(); toggle() })
    }
}

@Composable
private fun OpenFileActions(video: Boolean, busy: Boolean, dismiss: () -> Unit, choose: () -> Unit, preview: () -> Unit) {
    DropdownMenuItem(text = { Text(tr(R.string.open_with)) },
        leadingIcon = { Icon(painterResource(R.drawable.ic_open_with), null) },
        enabled = !busy, onClick = { dismiss(); choose() })
    if (video) DropdownMenuItem(text = { Text(tr(R.string.preview)) },
        leadingIcon = { Icon(painterResource(R.drawable.ic_video), null) },
        enabled = !busy, onClick = { dismiss(); preview() })
}

@Composable
private fun EntryMenu(item: FolderItem, size: String, busy: Boolean, layout: FolderGrid?, onImage: Boolean,
                      actions: @Composable (() -> Unit) -> Unit) {
    var expanded by remember(item.id) { mutableStateOf(false) }
    Box {
        EntryAction(R.drawable.ic_more, tr(R.string.more_actions, item.name), !busy, layout, onImage) { expanded = true }
        if (expanded) DropdownMenu(expanded = true, onDismissRequest = { expanded = false },
            shape = RoundedCornerShape(16.dp), containerColor = MaterialTheme.colorScheme.surface) {
            Column(Modifier.widthIn(max = 256.dp).padding(horizontal = 16.dp, vertical = 8.dp)) {
                Text(item.name, style = MaterialTheme.typography.titleSmall)
                Text(if (item.modified > 0L) tr(R.string.detail_pair, size, DisplayDate.MODIFIED_TIME.format(item.modified)) else size,
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            HorizontalDivider()
            actions { expanded = false }
        }
    }
}
