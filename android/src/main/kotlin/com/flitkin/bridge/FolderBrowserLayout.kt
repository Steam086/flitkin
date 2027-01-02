package com.flitkin.bridge

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties

@Composable
internal fun FolderBrowserDialog(display: FolderDisplay, back: () -> Unit, palette: FolderPalette = LocalFolderPalette.current,
                                 content: @Composable (Dp, FolderGrid) -> Unit) {
    val dialog = LocalFolderDialog.current
    DisposableEffect(dialog) {
        dialog?.value = true
        onDispose { dialog?.value = false }
    }
    Dialog(onDismissRequest = back, properties = DialogProperties(
        usePlatformDefaultWidth = false, decorFitsSystemWindows = false
    )) {
        FullScreenBars()
        CompositionLocalProvider(LocalFolderPalette provides palette) {
            Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
                BoxWithConstraints(Modifier.fillMaxSize().safeDrawingPadding(), contentAlignment = Alignment.TopCenter) {
                    val width = maxWidth.coerceAtMost(1080.dp)
                    content(width, folderGrid(width, LocalDensity.current.fontScale, display.density, short = maxHeight < 420.dp))
                }
            }
        }
    }
}

@Composable
internal fun PreservePlaybackScroll(scroll: LazyGridState, playing: Boolean) {
    if (playing) DisposableEffect(scroll) {
        // A wider grid may round the first visible index down to the preceding row.
        val index = scroll.firstVisibleItemIndex
        val offset = scroll.firstVisibleItemScrollOffset
        onDispose { scroll.requestScrollToItem(index, offset) }
    }
}

internal fun LazyGridState.displayAnchor(anchor: Int, display: FolderDisplay, layout: FolderGrid): Int {
    val first = firstVisibleItemIndex
    val columns = if (display.grid) layout.columns else 1
    return if (anchor < first || (canScrollForward && anchor >= first + columns)) first else anchor
}

@Composable
internal fun BrowserDisplaySheet(display: FolderDisplay, layout: FolderGrid, scroll: LazyGridState, anchor: Int,
                                 hint: String?, dismiss: () -> Unit, reorder: () -> Unit = {}) {
    val context = LocalContext.current
    var draft by remember { mutableStateOf(display.order) }
    FolderDisplaySheet(display.copy(order = draft), layout, hint, dismiss = {
        dismiss()
        if (draft != display.order && hint == null) {
            reorder()
            display.copy(order = draft).save(context)
        }
    }) { next ->
        draft = next.order
        val visual = next.copy(order = display.order)
        if (visual != display) {
            scroll.requestScrollToItem(anchor)
            visual.save(context)
        }
    }
}

@Composable
private fun FolderTopBar(back: () -> Unit, label: String, selecting: Boolean = false,
                         content: @Composable RowScope.() -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = 56.dp)
        .padding(horizontal = 8.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
        IconButton(back) { Icon(painterResource(if (selecting) R.drawable.ic_close else R.drawable.ic_back), label) }
        content()
    }
}

@Composable
internal fun FolderFileBar(name: String, close: () -> Unit, label: String, position: String = "", actions: @Composable () -> Unit) {
    FolderTopBar(close, label) {
        Column(Modifier.weight(1f).padding(end = 4.dp)) {
            Text(name, Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium,
                maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
            if (position.isNotEmpty()) Text(position, style = MaterialTheme.typography.labelMedium, maxLines = 1)
        }
        actions()
    }
}

@Composable
internal fun FolderBrowserHeader(
    title: String, path: List<FolderLocation>, up: (Int) -> Unit,
    subtitle: String, access: FolderAccess?, display: FolderDisplay, selecting: Boolean = false,
    busy: Boolean, loading: Boolean, back: () -> Unit, exit: () -> Unit, transferring: Boolean, width: Dp,
    route: String? = null, addAction: @Composable () -> Unit = {},
    refresh: () -> Unit, showDisplay: () -> Unit, places: (() -> Unit)? = null, search: (() -> Unit)? = null, selectLabel: String = "",
    orderLabel: String = display.order.label, selectPage: () -> Unit = {}, streamAction: @Composable () -> Unit = {}
) {
    val colors = MaterialTheme.colorScheme
    val compact = width < 350.dp || !showRowIcons
    val browsable = access != FolderAccess.DROP
    val local = access == null
    val permission = access?.label ?: tr(R.string.local_folder_badge)
    val details = if (route == null) permission else tr(R.string.detail_pair, permission, route)
    var location by remember(path, selecting) { mutableStateOf(false) }
    var menu by remember(selecting) { mutableStateOf(false) }
    val icons = IconButtonDefaults.iconButtonColors()
    val actionColors = if (loading && !busy) icons.copy(disabledContentColor = icons.contentColor) else icons
    val ready = !busy && !loading
    FolderTopBar(back, tr(if (selecting) R.string.exit_selection else R.string.back), selecting) {
        Row(Modifier.weight(1f).heightIn(min = 48.dp)
            .then(if (selecting || !browsable) Modifier else Modifier.clickable(
                enabled = !transferring && !loading, role = Role.Button, onClickLabel = tr(R.string.view_location)
            ) { location = true })
            .semantics { heading() }, verticalAlignment = Alignment.CenterVertically) {
            Text(title, Modifier.weight(1f, fill = false), style = MaterialTheme.typography.titleMedium,
                fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (!selecting && browsable) Icon(painterResource(R.drawable.chevron), null, Modifier.padding(start = 4.dp))
        }
        streamAction()
        if (!selecting && browsable) {
            if (!compact && places != null) IconButton(places, enabled = ready, colors = actionColors) {
                Icon(painterResource(R.drawable.ic_favorite), tr(R.string.folder_places))
            }
            if (search != null || loading) IconButton({ search?.invoke() }, enabled = ready && search != null, colors = actionColors) {
                Icon(painterResource(R.drawable.ic_search), tr(R.string.search_files))
            }
            IconButton({ menu = true }) {
                Icon(painterResource(R.drawable.ic_more), tr(R.string.folder_actions))
            }
        }
    }
    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp).padding(start = 16.dp, end = 8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f).padding(end = 4.dp)) {
            val source = if (local && path.size > 1) remember(subtitle, path) {
                path.dropLast(1).joinToString(" / ", prefix = "$subtitle / ") { it.name }
            } else subtitle
            Text(source, style = MaterialTheme.typography.bodyMedium, maxLines = 1,
                overflow = if (local) TextOverflow.StartEllipsis else TextOverflow.Ellipsis)
            if (!selecting) {
                val lines = if (!local && (width - 124.dp) / LocalDensity.current.fontScale < 164.dp) 2 else 1
                Text(details, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant,
                    minLines = lines, maxLines = lines, overflow = TextOverflow.Ellipsis)
            }
        }
        if (selecting) {
            if (!showRowIcons) IconButton(selectPage, enabled = !busy) {
                Icon(painterResource(R.drawable.ic_select_all), selectLabel)
            } else TextButton(selectPage, enabled = !busy, contentPadding = PaddingValues(horizontal = 8.dp)) {
                Text(selectLabel)
            }
        } else addAction()
        if (browsable) IconButton(showDisplay, modifier = Modifier.semantics {
            stateDescription = tr(R.string.title_and_subtitle, display.summary, orderLabel)
        }) {
            Icon(painterResource(if (display.grid) R.drawable.ic_view_grid else R.drawable.ic_view_list), tr(R.string.view_sort))
        }
    }
    if (location && !loading && !transferring) TaskListSheet(tr(R.string.path), { location = false }) {
        item {
            Text(subtitle, style = MaterialTheme.typography.bodyMedium)
            Text(details, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
        items(path.size) { index ->
            val current = index == path.lastIndex
            val action = if (index == path.lastIndex - 1) tr(R.string.parent_folder) else null
            Row(Modifier.fillMaxWidth().then(if (current) Modifier else Modifier.clickable(role = Role.Button, onClickLabel = action) {
                location = false
                up(index)
            }).heightIn(min = 48.dp).padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
                Icon(painterResource(if (current) R.drawable.ic_check else R.drawable.ic_folder), null)
                Text(path[index].name, Modifier.padding(start = 12.dp),
                    fontWeight = if (current) FontWeight.SemiBold else FontWeight.Normal)
            }
        }
    }
    if (menu) TaskListSheet(tr(R.string.folder_actions), { menu = false }) {
        if (compact && places != null) item {
            SheetActionRow(R.drawable.ic_favorite, colors.primary, tr(R.string.folder_places), enabled = ready) {
                menu = false
                places()
            }
        }
        item {
            SheetActionRow(R.drawable.ic_refresh, colors.primary, tr(R.string.refresh), enabled = ready) {
                menu = false
                refresh()
            }
        }
        item {
            SheetActionRow(R.drawable.ic_close, colors.primary,
                tr(if (local) R.string.exit_local_folder else R.string.exit_shared_folder), enabled = !transferring) {
                menu = false
                exit()
            }
        }
    }
}

@Composable
internal fun FolderStreamBar(session: VideoSession, choose: (() -> Unit)? = null) {
    if (session.queue.inlineChoice != null) return
    val colors = MaterialTheme.colorScheme
    val video = session.video
    Surface(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp).height(48.dp),
        shape = RoundedCornerShape(12.dp), color = colors.surfaceContainer) {
        Row(Modifier.padding(start = 14.dp, end = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Icon(painterResource(if (video) R.drawable.ic_play else R.drawable.ic_document),
                tr(if (video) R.string.streaming else R.string.reading), Modifier.size(20.dp), tint = colors.primary)
            Text(session.item.name, Modifier.weight(1f).padding(horizontal = 8.dp),
                style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (choose != null) IconButton(choose) {
                Icon(painterResource(R.drawable.ic_open_with), tr(if (video) R.string.switch_player else R.string.switch_app))
            }
            IconButton(onClick = session::close) {
                Icon(painterResource(R.drawable.ic_stop), tr(if (video) R.string.stop_streaming else R.string.stop_reading))
            }
        }
    }
}

@Composable
internal fun FolderStreamMenu(session: VideoSession, active: Boolean, choose: (() -> Unit)? = null) {
    if (session.queue.inlineChoice != null) return
    val colors = MaterialTheme.colorScheme
    val (icon, label) = when {
        !active -> R.drawable.ic_link to R.string.stream_standby
        session.video -> R.drawable.ic_video to R.string.streaming
        else -> R.drawable.ic_document to R.string.reading
    }
    val status = tr(label)
    val video = session.video
    var expanded by remember(session) { mutableStateOf(false) }
    Box {
        IconButton({ expanded = true }) {
            Icon(painterResource(icon), status, tint = if (active) colors.primary else colors.onSurfaceVariant)
        }
        BridgeDropdownMenu(expanded, onDismissRequest = { expanded = false }) {
            Column(Modifier.widthIn(max = 256.dp).padding(horizontal = 16.dp, vertical = 8.dp)) {
                Text(status, style = MaterialTheme.typography.titleSmall)
                Text(session.item.name, style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            HorizontalDivider()
            if (choose != null) DropdownMenuItem(text = { Text(tr(if (video) R.string.switch_player else R.string.switch_app)) },
                leadingIcon = { Icon(painterResource(R.drawable.ic_open_with), null) },
                onClick = { expanded = false; choose() })
            DropdownMenuItem(text = { Text(tr(if (video) R.string.stop_streaming else R.string.stop_reading)) },
                leadingIcon = { Icon(painterResource(R.drawable.ic_stop), null) },
                onClick = { expanded = false; session.close() })
        }
    }
}

@Composable
internal fun FolderEmptyState(message: String, busy: Boolean, refresh: () -> Unit, extra: @Composable () -> Unit = {}) {
    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Icon(painterResource(R.drawable.ic_folder), null, Modifier.size(48.dp), tint = folderColor)
        Text(message, style = MaterialTheme.typography.titleMedium)
        extra()
        TextButton(refresh, enabled = !busy) { Text(tr(R.string.reload)) }
    }
}

@Composable
internal fun FolderNotice(message: String, busy: Boolean, dismiss: () -> Unit) {
    Surface(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 4.dp),
        shape = RoundedCornerShape(12.dp), color = MaterialTheme.colorScheme.surfaceContainer) {
        Row(Modifier.padding(start = 14.dp), verticalAlignment = Alignment.CenterVertically) {
            Text(message, Modifier.weight(1f).padding(vertical = 12.dp, horizontal = 2.dp)
                .semantics { liveRegion = LiveRegionMode.Polite }, style = MaterialTheme.typography.bodyMedium,
                maxLines = 3, overflow = TextOverflow.Ellipsis)
            if (!busy) IconButton(dismiss) { Icon(painterResource(R.drawable.ic_close), tr(R.string.dismiss_notice), Modifier.size(18.dp)) }
        }
    }
}

@Composable
internal fun FolderFiles(
    page: FolderWindow, state: LazyGridState, display: FolderDisplay, layout: FolderGrid,
    selection: Map<Int, FolderItem>, source: DownloadSource,
    busy: Boolean, retaining: Boolean, highlight: String?, paused: Boolean, checking: State<Boolean>,
    cache: FolderArtwork?, loadArtwork: ThumbnailLoader,
    navigate: (FolderItem) -> Unit, inspect: (FolderItem) -> Unit, directories: FolderDirectoryCache,
    favorite: (FolderItem) -> FolderFavorite?,
    preview: (Int, FolderItem) -> Unit, open: (FolderItem, Boolean) -> Unit,
    saveGallery: (Int, FolderItem) -> Unit, download: (Int, FolderItem) -> Unit, toggle: (Int, FolderItem) -> Unit
) {
    val grid = display.grid
    val blocked = busy || retaining
    val downloads = rememberDownloads(page, source)
    LoadFolderArtwork(page, state, cache,
        paused || blocked || selection.isNotEmpty(), checking, loadArtwork)
    FolderItems(page, state, display, layout, selection, retaining) { index, row, gridRow ->
        val item = row.display
        FolderEntry(item, if (grid) layout else null, index in selection, selection.isNotEmpty(), blocked, cache, page.media,
            highlighted = item.id == highlight && selection.isEmpty(),
            navigate = { navigate(row.item) }, preview = { preview(index, row.item) },
            copies = downloads[item].orEmpty(), download = { download(index, row.item) },
            saveGallery = { saveGallery(index, row.item) }, favorite = { favorite(row.item) },
            open = { open(row.item, it) }, toggle = { toggle(index, row.item) }, details = { inspect(row.item) },
            count = if (item.directory) {
                val tail = page.route == "Tailscale"
                val cached = directories.find(row.item.id, tail) ?: directories.find(row.countId, tail)
                if (cached != null) SideEffect { row.countId = cached.location.id }
                cached?.window?.itemCount(cached.location.offset)
            } else null, gridRow = gridRow)
    }
}

@Composable
internal fun FolderItems(page: FolderWindow, state: LazyGridState, display: FolderDisplay, layout: FolderGrid,
                         selection: Map<Int, FolderItem> = emptyMap(), retaining: Boolean = false,
                         entry: @Composable (Int, FolderWindow.Row, FolderGridRow) -> Unit) {
    val grid = display.grid
    val measurer = rememberTextMeasurer()
    val gridNameStyle = folderGridNameStyle(layout)
    LazyVerticalGrid(columns = GridCells.Fixed(if (grid) layout.columns else 1),
        state = state, userScrollEnabled = !retaining,
        modifier = Modifier.fillMaxSize()
            .then(if (grid) Modifier.background(MaterialTheme.colorScheme.surface) else Modifier)
            .then(if (retaining) Modifier.clearAndSetSemantics { } else Modifier.semantics { testTag = "folder-items" }),
        contentPadding = PaddingValues(start = folderInset, end = folderInset, top = if (grid) 10.dp else 4.dp, bottom = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(folderGridGap),
        verticalArrangement = Arrangement.spacedBy(if (grid) 8.dp else 4.dp)) {
        items(page.total, key = { page.display(it)?.id ?: it }, contentType = { page.display(it)?.directory }) { index ->
            val row = page.row(index)
            if (row == null) {
                Spacer(Modifier.fillMaxWidth().height(if (grid) layout.artHeight + 56.dp else 72.dp))
                return@items
            }
            val gridRow = if (grid) rememberGridRow(page, index, layout, selection, gridNameStyle, measurer)
                else FolderGridRow()
            entry(index, row, gridRow)
        }
    }
}

@Composable
private fun rememberGridRow(
    page: FolderWindow, index: Int, layout: FolderGrid, selection: Map<Int, FolderItem>,
    nameStyle: TextStyle, measurer: TextMeasurer
): FolderGridRow {
    val density = LocalDensity.current
    val rowStart = (index / layout.columns) * layout.columns
    val rowEnd = minOf(rowStart + layout.columns, page.total)
    val items = (rowStart until rowEnd).mapNotNull { pos ->
        page.display(pos)?.let { Triple(pos, it, pos in selection) }
    }
    return remember(items, layout, nameStyle, density, measurer) {
        val cellPx = with(density) { layout.cellWidth.roundToPx() }
        val insetPx = with(density) { layout.textInset.roundToPx() }
        val textWidth = (cellPx - 2 * insetPx).coerceAtLeast(1)
        var maxLines = 1
        for ((_, item, isSelected) in items) {
            val style = nameStyle.copy(fontWeight = if (isSelected) FontWeight.Bold else FontWeight.Medium)
            val lines = measurer.measure(
                item.name,
                style = style,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                constraints = Constraints(maxWidth = textWidth)
            ).lineCount.coerceIn(1, 2)
            if (lines > maxLines) maxLines = lines
        }
        FolderGridRow(maxLines, items.any { !it.second.directory })
    }
}
