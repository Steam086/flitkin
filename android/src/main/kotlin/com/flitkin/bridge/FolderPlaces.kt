package com.flitkin.bridge

import android.content.Context
import android.content.SharedPreferences
import androidx.annotation.MainThread
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.core.content.edit
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.withTimeoutOrNull
import org.json.JSONArray
import org.json.JSONObject

internal const val MAX_FOLDER_FAVORITES = 128
internal const val MAX_RECENT_FOLDERS = 32

internal data class FolderPlace(val grant: String, val path: String, val size: Long = -1, val modified: Long = 0) {
    val directory get() = size == -1L
    val name get() = path.substringAfterLast('/')
    val parent get() = path.substringBeforeLast('/')

    fun samePath(other: FolderPlace) = grant == other.grant && path == other.path

    fun valid(): Boolean {
        if (!grant.isFolderHandle() || size !in -1L..MAX_FILE_BYTES) return false
        if (path.isEmpty()) return directory
        if (!path.startsWith('/') || path.encodeToByteArray().size > TREE_PATH_BYTES) return false
        val parts = path.substring(1).split('/')
        return parts.size <= TREE_DEPTH + 1 && parts.all { part ->
            runCatching { validFileName(part.encodeToByteArray()) == part }.getOrDefault(false)
        }
    }
}

internal class FolderPlaces private constructor(
    private val prefs: SharedPreferences, private val peer: Computer, val root: FolderItem, val paired: StateFlow<Boolean>
) {
    companion object {
        private val pairings = mutableMapOf<String, MutableStateFlow<Boolean>>()
        private fun key(pin: String, recent: Boolean) = if (recent) "folderRecents.$pin" else "folderFavorites.$pin"

        private fun trusted(peer: Computer) = peer.permanent && Computers.all.value.any {
            it.pin == peer.pin && it.permanent && it.mobile == peer.mobile && it.route == peer.route
        }

        @Composable
        fun rememberSavedPlaces(app: Context, peer: Computer): List<FolderPlace> {
            val prefs = remember(app) { app.getSharedPreferences("computers", Context.MODE_PRIVATE) }
            var saved by remember(peer, prefs) { mutableStateOf(read(prefs, peer, false)) }
            DisposableEffect(peer, prefs) {
                val listener = SharedPreferences.OnSharedPreferenceChangeListener { _, name ->
                    if (name == null || name == key(peer.pin, false)) saved = read(prefs, peer, false)
                }
                prefs.registerOnSharedPreferenceChangeListener(listener)
                onDispose { prefs.unregisterOnSharedPreferenceChangeListener(listener) }
            }
            return if (trusted(peer)) saved else emptyList()
        }

        private fun read(prefs: SharedPreferences, peer: Computer, recent: Boolean): List<FolderPlace> {
            val raw = runCatching { prefs.getString(key(peer.pin, recent), null) }.getOrNull() ?: return emptyList()
            val limit = if (recent) MAX_RECENT_FOLDERS else MAX_FOLDER_FAVORITES
            if (raw.length > limit * (2 * TREE_PATH_BYTES)) return emptyList()
            val array = runCatching { JSONArray(raw) }.getOrNull() ?: return emptyList()
            return (0 until minOf(array.length(), limit)).mapNotNull { index ->
                runCatching {
                    val row = array.getJSONObject(index)
                    FolderPlace(row.getString("grant"), row.getString("path"), row.getLong("size"), row.getLong("modified"))
                        .takeIf { it.valid() && (!recent || it.directory) }
                }.getOrNull()
            }.distinctBy { it.grant to it.path }
        }

        @MainThread
        fun clearFavorites(app: Context, peer: Computer, expected: List<FolderPlace>) {
            val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
            synchronized(Computers.sessions) {
                if (trusted(peer) && read(prefs, peer, false) == expected) {
                    prefs.edit { remove(key(peer.pin, false)) }
                }
            }
        }

        fun open(app: Context, peer: Computer, root: FolderItem): FolderPlaces? {
            if (!root.directory || root.access == FolderAccess.DROP || !root.id.isFolderHandle()) return null
            val pairing = synchronized(Computers.sessions) {
                if (!trusted(peer)) return null
                pairings.getOrPut(peer.pin) { MutableStateFlow(true) }
            }
            return FolderPlaces(app.getSharedPreferences("computers", Context.MODE_PRIVATE), peer, root, pairing)
        }

        // Called in the pairing transaction, including a new pairing with the same certificate.
        fun forget(edit: SharedPreferences.Editor, pin: String) {
            pairings.remove(pin)?.value = false
            edit.remove(key(pin, false)).remove(key(pin, true))
        }
    }

    private fun read(recent: Boolean) = read(prefs, peer, recent)

    private fun scoped(rows: List<FolderPlace>) = rows.filter { it.grant == root.id }
    private val saved by lazy { mutableStateOf(scoped(read(false))) }
    private val visited by lazy { mutableStateOf(scoped(read(true))) }
    val favorites get() = if (paired.value) saved.value else emptyList()
    val recents get() = if (paired.value) visited.value else emptyList()

    fun current() = paired.value && trusted(peer)

    @MainThread private fun change(recent: Boolean, update: (List<FolderPlace>) -> List<FolderPlace>) {
        if (!current()) return
        val before = read(recent)
        val rows = update(before)
        if (rows != before) {
            val array = JSONArray()
            for (row in rows) array.put(JSONObject().put("grant", row.grant).put("path", row.path)
                .put("size", row.size).put("modified", row.modified))
            val key = key(peer.pin, recent)
            val value = if (rows.isEmpty()) null else array.toString()
            synchronized(Computers.sessions) {
                if (!current()) return
                prefs.edit { putString(key, value) }
            }
        }
        if (recent) visited.value = scoped(rows) else saved.value = scoped(rows)
    }

    @MainThread fun visit(path: String) {
        val place = FolderPlace(root.id, path)
        if (place.valid()) change(true) { rows -> (listOf(place) + rows.filterNot(place::samePath)).take(MAX_RECENT_FOLDERS) }
    }

    @MainThread fun add(place: FolderPlace) {
        require(place.grant == root.id)
        if (!place.valid()) throw FolderError(msg(R.string.path_too_long))
        change(false) { rows ->
            val others = rows.filterNot(place::samePath)
            if (others.size >= MAX_FOLDER_FAVORITES) throw FolderError(msg(R.string.folder_favorites_full))
            listOf(place) + others
        }
    }

    @MainThread fun remove(recent: Boolean, place: FolderPlace) {
        require(place.grant == root.id)
        change(recent) { it - place }
    }

    @MainThread fun clear(recent: Boolean) = change(recent) { rows -> rows.filterNot { it.grant == root.id } }
}

internal class FolderPlaceReader(
    private val places: FolderPlaces, private val route: String, private val order: FolderOrder,
    sorted: ReadSorted?, private val read: SearchPage
) {
    private val root = places.root
    private val search = FolderSearch(root.id, route, sorted, read = read)

    suspend fun verify() {
        if (!places.current()) throw FolderError(msg(R.string.refresh_share_route), invalidated = true)
        val roots = read("", 0)
        currentCoroutineContext().ensureActive()
        if (!places.current() || roots.route != route || roots.items.singleOrNull { it.id == root.id } != root)
            throw FolderError(msg(R.string.refresh_share_route), invalidated = true)
    }

    suspend fun locate(place: FolderPlace): SearchLocation {
        if (place.grant != root.id || !place.valid() || place !in places.favorites && place !in places.recents)
            throw FolderError(msg(R.string.folder_place_changed))
        verify()
        if (place.path.isEmpty()) return SearchLocation(emptyList())
        val hit = SearchName(place.parent, place.name, place.directory, place.size, place.modified)
        val result = try {
            withTimeoutOrNull(TREE_TIMEOUT_MS) { search.locate(hit, order) } ?: throw FolderError(msg(R.string.locate_failed))
        } catch (e: FolderError) {
            if (e.invalidated || e.retryable) throw e
            throw FolderError(msg(R.string.folder_place_changed))
        }
        if (!place.directory) {
            val item = result.page?.items?.getOrNull(result.index % FOLDER_PAGE_SIZE)
            if (item == null || item.size != place.size || item.modified != place.modified)
                throw FolderError(msg(R.string.folder_place_changed))
        }
        verify()
        return result
    }
}
