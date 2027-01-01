package com.flitkin.bridge

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import kotlin.math.roundToInt
import kotlinx.coroutines.*

internal data class SharedFavorite(val peer: Computer, val tag: String?, val root: FolderItem,
                                   val route: String, val place: FolderPlace)

@Composable
internal fun SharedFavorites(rows: List<SharedFavorite>, pending: Int, reservedHeight: Dp,
                             open: (SharedFavorite, SearchDestination) -> Unit) {
    val cardHeight = (reservedHeight - 48.dp).coerceAtLeast(0.dp)
    val slots = (cardHeight / 64.dp).roundToInt().coerceAtMost(3)
    val placeholders = (slots - rows.size).coerceIn(0, pending)
    if (rows.isEmpty() && placeholders == 0) return
    val app = LocalContext.current.applicationContext
    val order = rememberFolderDisplay().order
    var all by remember { mutableStateOf(false) }
    var requested by remember { mutableStateOf<SharedFavorite?>(null) }
    var failure by remember { mutableStateOf<UiMessage?>(null) }
    fun dismiss() { all = false; requested = null; failure = null }
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { dismiss() }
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
    @Composable fun row(item: SharedFavorite) {
        val (peer, tag, root, _, place) = item
        val device = peer.name + (tag?.let { " $it" } ?: "")
        val detail = if (place.path.isEmpty()) device else tr(R.string.detail_pair, device, root.name + place.parent)
        CompositionLocalProvider(LocalFolderPalette provides peer.folderPalette) {
            val name = place.name.ifEmpty { root.name }
            var info by remember(item) { mutableStateOf(false) }
            fun request() { failure = null; requested = item }
            PlaceRow(place, name, detail, target == null, item == target, ::request, details = { info = true })
            if (info) EntryDetails(SearchName(place.parent, name, place.directory, place.size, place.modified), detail,
                tr(if (place.directory) R.string.open_folder else R.string.open_file), { info = false }, ::request)
        }
    }
    Row(Modifier.fillMaxWidth().padding(start = 6.dp).heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(painterResource(R.drawable.ic_favorite), null, Modifier.size(20.dp), tint = MaterialTheme.colorScheme.tertiary)
        Spacer(Modifier.width(8.dp))
        Text(tr(R.string.folder_favorites), Modifier.weight(1f).semantics { heading() }, style = MaterialTheme.typography.titleMedium)
        if (rows.size > 3) TextButton({ all = true }, enabled = target == null,
            colors = ButtonDefaults.textButtonColors().whileReading()) { Text(tr(R.string.all_favorites)) }
    }
    Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp)) {
        Column(Modifier.padding(horizontal = 14.dp).heightIn(min = cardHeight)) {
            rows.take(3).forEachIndexed { index, item ->
                if (index > 0) HorizontalDivider(Modifier.padding(start = 36.dp))
                row(item)
            }
            if (placeholders > 0) {
                val fill = MaterialTheme.colorScheme.surfaceContainerHighest
                Column(Modifier.weight(1f).semantics { contentDescription = tr(R.string.rechecking_access) }) {
                    repeat(placeholders) { index ->
                        if (rows.isNotEmpty() || index > 0) HorizontalDivider(Modifier.padding(start = 36.dp))
                        Row(Modifier.fillMaxWidth().weight(1f), verticalAlignment = Alignment.CenterVertically) {
                            Spacer(Modifier.size(24.dp).background(fill, RoundedCornerShape(6.dp)))
                            Column(Modifier.weight(1f).padding(horizontal = 12.dp),
                                verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Spacer(Modifier.fillMaxWidth(.56f).height(12.dp).background(fill, RoundedCornerShape(6.dp)))
                                Spacer(Modifier.fillMaxWidth(.78f).height(8.dp).background(fill, RoundedCornerShape(4.dp)))
                            }
                        }
                    }
                }
            }
        }
    }
    if (all) BridgeSheet(::dismiss) {
        Column(Modifier.fillMaxHeight(.84f).padding(horizontal = 16.dp)) {
            TaskSheetHeader(tr(R.string.folder_favorites), ::dismiss)
            failure?.let { BridgeSheetNotice(it.render(), error = true) }
            LazyColumn { items(rows) { row(it) } }
        }
    } else failure?.let { BridgeSheetNotice(it.render(), error = true) }
}
