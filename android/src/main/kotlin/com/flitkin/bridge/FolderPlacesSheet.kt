package com.flitkin.bridge

import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.*

internal class FolderFavorite(
    val places: FolderPlaces, path: String, item: FolderItem?, private val changed: (UiMessage) -> Unit
) {
    private val place = when {
        item == null -> FolderPlace(places.root.id, path)
        item.directory -> FolderPlace(places.root.id, "$path/${item.name}")
        else -> FolderPlace(places.root.id, "$path/${item.name}", item.size, item.modified)
    }
    val title get() = places.root.name + place.path
    val saved = place in places.favorites
    val label get() = tr(if (saved) R.string.remove_folder_favorite else R.string.add_folder_favorite)

    fun toggle() {
        if (!places.current()) return
        val message = try {
            if (saved) places.remove(false, place) else places.add(place)
            msg(if (saved) R.string.folder_favorite_removed else R.string.folder_favorite_added)
        } catch (e: FolderError) { e.detail }
        changed(message)
    }
}

internal fun SearchLocation.placeAction(): SearchAction {
    val file = page?.items?.getOrNull(index % FOLDER_PAGE_SIZE) ?: return SearchAction.LOCATE
    return when {
        file.playableVideo -> SearchAction.PLAY
        file.previewable || file.inMediaStrip(page.media) -> SearchAction.PREVIEW
        else -> SearchAction.LOCATE
    }
}

@Composable
internal fun FolderPlacesSheet(
    reader: FolderPlaceReader, current: FolderFavorite, dismiss: () -> Unit,
    failed: (FolderError) -> Unit, open: (FolderPlace, SearchLocation, SearchAction) -> Unit
) {
    val places = current.places
    var recent by remember { mutableStateOf(false) }
    var confirm by remember { mutableStateOf(false) }
    var ready by remember(reader) { mutableStateOf(false) }
    var requested by remember(reader) { mutableStateOf<FolderPlace?>(null) }
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) {
        requested = null
        ready = false
    }
    LaunchedEffect(reader, requested, lifecycle) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            val target = requested
            try {
                if (target == null) {
                    while (isActive) {
                        reader.verify()
                        ready = true
                        delay(FOLDER_ACCESS_CHECK_MS)
                    }
                } else {
                    val location = withContext(Dispatchers.Default) { reader.locate(target) }
                    ensureActive()
                    if (requested != target || !places.current()) return@repeatOnLifecycle
                    open(target, location, location.placeAction())
                }
            } catch (e: Exception) {
                ensureActive()
                failed(e as? FolderError ?: FolderError(msg(R.string.locate_failed)))
            }
        }
    }
    val rows = if (recent) places.recents else places.favorites
    val enabled = ready && requested == null
    val favoritesScroll = rememberLazyListState()
    val recentsScroll = rememberLazyListState()
    BridgeSheet(dismiss) {
        Column(Modifier.fillMaxWidth().fillMaxHeight(.84f).padding(horizontal = 16.dp)) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Text(current.title, Modifier.weight(1f), style = MaterialTheme.typography.titleMedium,
                    maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                IconButton(dismiss) { Icon(painterResource(R.drawable.ic_close), tr(R.string.close)) }
            }
            FilledTonalButton({ dismiss(); current.toggle() }, enabled = enabled, modifier = Modifier.fillMaxWidth(),
                colors = ButtonDefaults.filledTonalButtonColors().whileReading(),
                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 8.dp)) {
                Icon(painterResource(if (current.saved) R.drawable.ic_check else R.drawable.ic_favorite),
                    null, Modifier.size(18.dp))
                Spacer(Modifier.width(6.dp))
                Text(tr(if (current.saved) R.string.unfavorite_current_folder else R.string.favorite_current_folder),
                    textAlign = TextAlign.Center)
            }
            BridgeTabs(listOf(false, true), recent, { tr(if (it) R.string.recent_folders else R.string.folder_favorites) },
                Modifier.padding(vertical = 8.dp)) { if (requested == null) recent = it }
            Box(Modifier.fillMaxWidth().weight(1f), contentAlignment = Alignment.Center) {
                if (!ready) FolderReadProgress(Modifier.align(Alignment.TopCenter))
                else if (rows.isEmpty()) Text(tr(if (recent) R.string.no_recent_folders else R.string.no_folder_favorites),
                    Modifier.padding(20.dp), textAlign = TextAlign.Center, style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                else LazyColumn(Modifier.fillMaxSize(), state = if (recent) recentsScroll else favoritesScroll,
                    contentPadding = PaddingValues(bottom = 16.dp)) {
                    items(rows, key = { it.path }) { place ->
                        val name = place.name.ifEmpty { places.root.name }
                        PlaceRow(place, name, place.parent.ifEmpty { tr(R.string.root_directory) },
                            enabled, requested == place, { requested = place }) {
                            IconButton({ places.remove(recent, place) }, enabled = enabled,
                                colors = IconButtonDefaults.iconButtonColors(disabledContentColor = LocalContentColor.current)) {
                                Icon(painterResource(R.drawable.ic_close), tr(R.string.remove_named, name))
                            }
                        }
                    }
                    item {
                        TextButton({ confirm = true }, enabled = enabled, modifier = Modifier.fillMaxWidth(),
                            colors = ButtonDefaults.textButtonColors().whileReading()) {
                            Text(tr(if (recent) R.string.clear_recent_list else R.string.clear_favorite_list))
                        }
                    }
                }
            }
        }
    }
    if (confirm) BridgeConfirmDialog({ confirm = false },
        tr(if (recent) R.string.clear_recent_folders else R.string.clear_folder_favorites), tr(R.string.clear),
        { confirm = false; places.clear(recent) }, destructive = true) { Text(tr(R.string.keep_files)) }
}

@Composable
internal fun PlaceRow(place: FolderPlace, name: String, detail: String, enabled: Boolean, loading: Boolean,
                      open: () -> Unit, details: (() -> Unit)? = null,
                      contentPadding: PaddingValues = PaddingValues(0.dp), trailing: @Composable () -> Unit = {}) {
    val kind = historyFileKind(name)
    Row(Modifier.fillMaxWidth().combinedClickable(enabled = enabled, role = Role.Button, onClick = open,
        onLongClickLabel = tr(R.string.view_details), onLongClick = details)
        .heightIn(min = 64.dp).padding(contentPadding), verticalAlignment = Alignment.CenterVertically) {
        if (showRowIcons) Icon(painterResource(if (place.directory) R.drawable.ic_folder else kind.icon),
            if (place.directory) tr(R.string.folder) else null,
            Modifier.width(folderIconWidth).height(20.dp),
            tint = if (place.directory) folderColor else kind.palette.icon(LocalAppearance.current.isDark()))
        Column(Modifier.weight(1f).padding(start = if (showRowIcons) 10.dp else 0.dp, end = 4.dp, top = 8.dp, bottom = 8.dp),
            verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(name, style = MaterialTheme.typography.bodyLarge.copy(fontSize = 15.sp),
                fontWeight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis)
            Text(detail, maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (loading) FolderReadProgress(Modifier.padding(top = 4.dp))
        }
        trailing()
    }
}
