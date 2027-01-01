package com.flitkin.bridge

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.grid.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Brush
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
private fun FolderTopBar(back: () -> Unit, label: String, selecting: Boolean = false, tall: Boolean = false,
                         content: @Composable RowScope.() -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = if (tall) 76.dp else 56.dp)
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
    busy: Boolean, loading: Boolean, back: () -> Unit, exit: (() -> Unit)?, transferring: Boolean, width: Dp,
    refresh: () -> Unit, showDisplay: () -> Unit, places: (() -> Unit)? = null, search: (() -> Unit)? = null, selectLabel: String = "",
    orderLabel: String = display.order.label, selectPage: () -> Unit = {}, streamAction: @Composable () -> Unit = {}
) {
    val colors = MaterialTheme.colorScheme
    val largeType = !showRowIcons
    val local = access == null
    @Composable fun details(modifier: Modifier = Modifier) {
        Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (!selecting) Surface(shape = RoundedCornerShape(5.dp), color = colors.surfaceContainerHighest) {
                Text(access?.label ?: tr(if (largeType) R.string.local_folder_badge else R.string.local_folders),
                    Modifier.padding(horizontal = 5.dp, vertical = 1.dp),
                    style = MaterialTheme.typography.labelSmall, color = colors.onSurfaceVariant, maxLines = 1)
            }
            if (!local) Text(subtitle, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                color = colors.onSurfaceVariant)
        }
    }
    val split = largeType || width < 480.dp
    val icons = IconButtonDefaults.iconButtonColors()
    val actionColors = if (loading && !busy) icons.copy(disabledContentColor = icons.contentColor) else icons
    @Composable fun parentButton() {
        if (!selecting && access != FolderAccess.DROP) {
            IconButton({ up(path.lastIndex - 1) }, Modifier.size(48.dp), enabled = path.size > 1 && !busy && !loading,
                colors = if (path.size > 1) actionColors else icons) {
                Icon(painterResource(R.drawable.ic_back), tr(R.string.parent_folder), Modifier.rotate(90f))
            }
        }
    }
    @Composable fun actions() {
        if (access != FolderAccess.DROP) {
            if (!selecting && (search != null || loading)) IconButton({ search?.invoke() },
                enabled = !busy && !loading && search != null, colors = actionColors) {
                Icon(painterResource(R.drawable.ic_search), tr(R.string.search_files))
            }
            if (selecting && largeType) IconButton(selectPage, enabled = !busy) {
                Icon(painterResource(R.drawable.ic_select_all), selectLabel)
            } else if (selecting) TextButton(selectPage, enabled = !busy, contentPadding = PaddingValues(horizontal = 8.dp)) {
                Text(selectLabel)
            } else IconButton(refresh, enabled = !busy && !loading, colors = actionColors) {
                Icon(painterResource(R.drawable.ic_refresh), tr(R.string.refresh))
            }
            FilledTonalIconButton(showDisplay, modifier = Modifier.semantics { stateDescription = tr(R.string.title_and_subtitle, display.summary, orderLabel) }) {
                Icon(painterResource(if (display.grid) R.drawable.ic_view_grid else R.drawable.ic_view_list),
                    tr(R.string.view_sort))
            }
        }
    }
    FolderTopBar(back, tr(if (selecting) R.string.exit_selection else R.string.back), selecting, tall = !split) {
        if (!split) parentButton()
        Column(Modifier.weight(1f).padding(end = 4.dp)) {
            val style = if (local || largeType || path.size > 1) MaterialTheme.typography.titleMedium
                else MaterialTheme.typography.titleLarge
            if (selecting || (!local && path.size == 1)) {
                Text(title, style = style, fontWeight = FontWeight.Medium, maxLines = 1,
                    overflow = TextOverflow.Ellipsis, modifier = Modifier.heightIn(min = 48.dp)
                        .wrapContentHeight().semantics { heading() })
            } else key(path) {
                BoxWithConstraints {
                    val limit = if (local) Dp.Infinity else maxWidth.coerceAtLeast(48.dp)
                    val scroll = rememberScrollState()
                    val edges = if (!local) Modifier else Modifier.drawWithCache {
                        val clear = colors.background.copy(alpha = 0f)
                        val fade = 14.dp.toPx()
                        val left = Brush.horizontalGradient(listOf(colors.background, clear), endX = fade)
                        val right = Brush.horizontalGradient(listOf(clear, colors.background), startX = size.width - fade)
                        onDrawWithContent {
                            drawContent()
                            if (scroll.canScrollForward) drawRect(left)
                            if (scroll.canScrollBackward) drawRect(right)
                        }
                    }
                    Row(edges.horizontalScroll(scroll, reverseScrolling = true),
                        verticalAlignment = Alignment.CenterVertically) {
                        if (local) Text(subtitle, style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant, maxLines = 1)
                        path.forEachIndexed { index, location ->
                            val current = index == path.lastIndex
                            if (local || index > 0) Icon(painterResource(R.drawable.chevron), null,
                                Modifier.size(16.dp).rotate(-90f), tint = colors.onSurfaceVariant)
                            Box(Modifier.widthIn(min = 48.dp, max = limit).heightIn(min = 48.dp)
                                .then(if (current) Modifier.semantics { heading() }
                                    else Modifier.clickable(enabled = !transferring && !loading, role = Role.Button) { up(index) })
                                .padding(horizontal = 6.dp), contentAlignment = Alignment.Center) {
                                Text(location.name, style = style, maxLines = 1, overflow = TextOverflow.Ellipsis,
                                    fontWeight = if (current) FontWeight.SemiBold else FontWeight.Normal,
                                    color = if (current) colors.onSurface else colors.onSurfaceVariant)
                            }
                        }
                    }
                }
            }
            if (!largeType && !split) details()
        }
        streamAction()
        if (!selecting && places != null) IconButton(places, enabled = !busy && !loading, colors = actionColors) {
            Icon(painterResource(R.drawable.ic_favorite), tr(R.string.folder_places))
        }
        if (!split) actions()
        if (exit != null) IconButton(exit, modifier = Modifier.size(48.dp), enabled = !transferring) {
            Icon(painterResource(R.drawable.ic_close), tr(if (access == null) R.string.exit_local_folder else R.string.exit_shared_folder))
        } else if ((local || !split) && !selecting && access != FolderAccess.DROP) Spacer(Modifier.width(48.dp))
    }
    if (split) Row(Modifier.fillMaxWidth().heightIn(min = 48.dp).padding(horizontal = 8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        parentButton()
        details(Modifier.weight(1f))
        actions()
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
