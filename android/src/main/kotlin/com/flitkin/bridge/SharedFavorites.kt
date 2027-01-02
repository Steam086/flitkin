package com.flitkin.bridge

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import kotlin.math.roundToInt
import kotlinx.coroutines.*

internal data class SharedFavorite(val peer: Computer, val tag: String?, val root: FolderItem,
                                   val route: String, val place: FolderPlace)

internal val favoriteSectionGap = 8.dp
internal val favoriteFooterHeight = 48.dp

@Composable
internal fun SharedFavorites(rows: List<SharedFavorite>, pending: Int, reservedHeight: Dp,
                             expanded: Boolean, toggle: () -> Unit,
                             open: (SharedFavorite, SearchDestination) -> Unit) {
    if (rows.isEmpty() && pending == 0) return
    val colors = MaterialTheme.colorScheme
    val app = LocalContext.current.applicationContext
    val order = rememberFolderDisplay().order
    var all by remember { mutableStateOf(false) }
    var requested by remember { mutableStateOf<SharedFavorite?>(null) }
    var failure by remember { mutableStateOf<UiMessage?>(null) }
    fun dismiss() { all = false; requested = null; failure = null }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { dismiss() }
    LaunchedEffect(all, rows.isEmpty()) { if (all && rows.isEmpty()) dismiss() }
    val target = requested
    if (target != null) LaunchedEffect(target, target in rows, order) {
        if (target !in rows) {
            requested = null
            return@LaunchedEffect
        }
        val (peer, _, root, route, place) = target
        try {
            val places = FolderPlaces.open(app, peer, root) ?: throw FolderError(msg(R.string.refresh_share_route))
            val sorted: ReadSorted = { id, offset, query, tail ->
                FolderCall(peer, id, offset, sorted = query, listingTail = tail).run()
            }
            val reader = FolderPlaceReader(places, route, order, sorted.takeIf { root.id.startsWith(SORT_PREFIX) }) { id, offset ->
                FolderCall(peer, id, offset, listingTail = route == "Tailscale").run()
            }
            val location = withContext(Dispatchers.Default) { reader.locate(place) }
            ensureActive()
            if (requested == target && places.current()) {
                open(target, location.destination(root, route, place.name, location.placeAction()))
            }
        } catch (e: Exception) {
            ensureActive()
            failure = (e as? FolderError)?.detail ?: msg(R.string.locate_failed)
        } finally {
            if (requested == target) requested = null
        }
    }
    fun remove(item: SharedFavorite) {
        if (requested == item) requested = null
        failure = null
        FolderPlaces.open(app, item.peer, item.root)?.remove(false, item.place)
    }
    @Composable fun row(item: SharedFavorite, directRemove: Boolean, contentPadding: PaddingValues) {
        val (peer, tag, root, _, place) = item
        val device = peer.name + (tag?.let { " $it" } ?: "")
        val detail = if (place.path.isEmpty()) device else tr(R.string.detail_pair, device, root.name + place.parent)
        CompositionLocalProvider(LocalFolderPalette provides peer.folderPalette) {
            val name = place.name.ifEmpty { root.name }
            var info by remember(item) { mutableStateOf(false) }
            fun request() { failure = null; requested = item }
            PlaceRow(place, name, detail, target == null, item == target, ::request, details = { info = true },
                contentPadding = contentPadding) {
                if (directRemove) {
                    IconButton({ remove(item) }, enabled = target == null,
                        colors = IconButtonDefaults.iconButtonColors(disabledContentColor = LocalContentColor.current)) {
                        Icon(painterResource(R.drawable.ic_unfavorite), tr(R.string.remove_named, name))
                    }
                } else {
                    IconButton({ info = true }, modifier = Modifier.size(48.dp), enabled = target == null) {
                        Icon(painterResource(R.drawable.ic_more), tr(R.string.more_actions, name),
                            Modifier.size(20.dp), tint = colors.onSurfaceVariant)
                    }
                }
            }
            if (info) EntryDetails(SearchName(place.parent, name, place.directory, place.size, place.modified), detail,
                tr(if (place.directory) R.string.open_folder else R.string.open_file), { info = false }, ::request) {
                HorizontalDivider(color = colors.outlineVariant)
                SheetActionRow(R.drawable.ic_unfavorite, colors.onSurfaceVariant, tr(R.string.remove_folder_favorite),
                    tr(R.string.remove_keeps_files), enabled = target == null) {
                    info = false
                    remove(item)
                }
            }
        }
    }
    FolderGroupTitle(tr(R.string.folder_favorites), rows.size, expanded, Modifier.fillMaxWidth(),
        icon = R.drawable.ic_favorite, iconTint = colors.tertiary, toggle = toggle)
    FolderFold(expanded) {
        val showFooter = rows.size > 3
        val pendingFooter = !showFooter && rows.size + pending > 3
        val footerReserved = if (showFooter || pendingFooter) favoriteFooterHeight + DividerDefaults.Thickness else 0.dp
        val bodyHeight = (reservedHeight - 48.dp - favoriteSectionGap).coerceAtLeast(0.dp)
        val rowsHeight = (bodyHeight - footerReserved).coerceAtLeast(0.dp)
        val slots = (rowsHeight / 64.dp).roundToInt().coerceAtMost(3)
        val placeholders = (slots - rows.size).coerceIn(0, pending)
        val cardPadding = PaddingValues(start = folderRowIndent)
        if (rows.isNotEmpty() || placeholders > 0) Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp)) {
            Column(Modifier.heightIn(min = bodyHeight)) {
                rows.take(3).forEachIndexed { index, item ->
                    if (index > 0) HorizontalDivider(Modifier.padding(start = folderDividerStart), color = colors.outlineVariant)
                    row(item, directRemove = false, contentPadding = cardPadding)
                }
                if (placeholders > 0) {
                    val fill = colors.surfaceContainerHighest
                    Column(Modifier.semantics { contentDescription = tr(R.string.rechecking_access) }) {
                        repeat(placeholders) { index ->
                            if (rows.isNotEmpty() || index > 0) {
                                HorizontalDivider(Modifier.padding(start = folderDividerStart), color = colors.outlineVariant)
                            }
                            Row(Modifier.fillMaxWidth().height(64.dp).padding(start = folderRowIndent, end = 16.dp),
                                verticalAlignment = Alignment.CenterVertically) {
                                if (showRowIcons) Box(Modifier.width(folderIconWidth), contentAlignment = Alignment.Center) {
                                    Spacer(Modifier.size(22.dp).background(fill, RoundedCornerShape(6.dp)))
                                }
                                Column(Modifier.weight(1f).padding(start = if (showRowIcons) 10.dp else 0.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                    Spacer(Modifier.fillMaxWidth(.56f).height(12.dp).background(fill, RoundedCornerShape(6.dp)))
                                    Spacer(Modifier.fillMaxWidth(.78f).height(8.dp).background(fill, RoundedCornerShape(4.dp)))
                                }
                            }
                        }
                    }
                }
                if (showFooter) {
                    HorizontalDivider(color = colors.outlineVariant)
                    Row(
                        Modifier.fillMaxWidth()
                            .clickable(enabled = target == null, role = Role.Button) { all = true }
                            .heightIn(min = favoriteFooterHeight)
                            .padding(horizontal = 16.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.Center
                    ) {
                        Text(
                            tr(R.string.all_favorites),
                            style = MaterialTheme.typography.labelLarge,
                            fontWeight = FontWeight.Medium,
                            color = if (target == null) colors.primary else colors.onSurfaceVariant
                        )
                        Spacer(Modifier.width(4.dp))
                        Icon(
                            painterResource(R.drawable.chevron),
                            null,
                            Modifier.size(16.dp).rotate(-90f),
                            tint = if (target == null) colors.secondary else colors.onSurfaceVariant
                        )
                    }
                } else if (pendingFooter) {
                    HorizontalDivider(color = colors.outlineVariant)
                    Box(Modifier.fillMaxWidth().height(favoriteFooterHeight), contentAlignment = Alignment.Center) {
                        Spacer(Modifier.width(96.dp).height(10.dp)
                            .background(colors.surfaceContainerHighest, RoundedCornerShape(5.dp)))
                    }
                }
            }
        }
    }
    Spacer(Modifier.height(favoriteSectionGap))
    if (all) BridgeSheet(::dismiss) {
        Column(Modifier.fillMaxHeight(.84f).padding(horizontal = 16.dp)) {
            TaskSheetHeader(tr(R.string.folder_favorites), ::dismiss)
            failure?.let { BridgeSheetNotice(it.render(), error = true) }
            LazyColumn(contentPadding = PaddingValues(bottom = 16.dp)) {
                itemsIndexed(rows, key = { _, item -> "${item.peer.pin}|${item.root.id}|${item.place.path}" }) { index, item ->
                    if (index > 0) HorizontalDivider(
                        Modifier.padding(start = if (showRowIcons) folderIconWidth + 10.dp else 0.dp),
                        color = colors.outlineVariant
                    )
                    row(item, directRemove = true, contentPadding = PaddingValues(0.dp))
                }
            }
        }
    } else failure?.let { BridgeSheetNotice(it.render(), error = true) }
}
