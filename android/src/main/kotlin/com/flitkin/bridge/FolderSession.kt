package com.flitkin.bridge

import android.content.Context
import android.content.SharedPreferences
import android.net.Uri
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit

internal class FolderMemory(private val prefs: SharedPreferences) {
    fun read(now: Long = System.currentTimeMillis()): String? {
        val pin = prefs.getString(PIN, null) ?: return null
        if (pin.isEmpty()) return pin
        val last = prefs.getLong(ACTIVE, 0L)
        return pin.takeIf { last > 0 && now >= last && now - last < 86_400_000L }
    }

    fun select(pin: String, now: Long = System.currentTimeMillis()) {
        prefs.edit {
            putString(PIN, pin)
            if (pin.isEmpty()) remove(ACTIVE) else putLong(ACTIVE, now)
        }
    }

    fun forget(edit: SharedPreferences.Editor, pin: String) {
        if (prefs.getString(PIN, null) == pin) edit.remove(PIN).remove(ACTIVE)
        edit.remove(FOLDED_PREFIX + pin)
    }

    var favoritesExpanded: Boolean
        get() = prefs.getBoolean(FAVORITES_EXPANDED, true)
        set(value) = prefs.edit { putBoolean(FAVORITES_EXPANDED, value) }

    var localExpanded: Boolean
        get() = prefs.getBoolean(LOCAL_EXPANDED, true)
        set(value) = prefs.edit { putBoolean(LOCAL_EXPANDED, value) }

    var devicesExpanded: Boolean
        get() = prefs.getBoolean(DEVICES_EXPANDED, true)
        set(value) = prefs.edit { putBoolean(DEVICES_EXPANDED, value) }

    fun foldedPins(): Set<String> = prefs.all.mapNotNullTo(linkedSetOf()) { (key, value) ->
        if (key.startsWith(FOLDED_PREFIX) && value == true) key.removePrefix(FOLDED_PREFIX) else null
    }

    fun isFolded(pin: String): Boolean = prefs.getBoolean(FOLDED_PREFIX + pin, false)

    fun setFolded(pin: String, folded: Boolean) {
        prefs.edit {
            if (folded) putBoolean(FOLDED_PREFIX + pin, true) else remove(FOLDED_PREFIX + pin)
        }
    }

    private companion object {
        const val PIN = "folderExpanded"
        const val ACTIVE = "folderExpandedAt"
        const val FAVORITES_EXPANDED = "folderFavoritesExpanded"
        const val LOCAL_EXPANDED = "folderLocalExpanded"
        const val DEVICES_EXPANDED = "folderDevicesExpanded"
        const val FOLDED_PREFIX = "folderFolded."
    }
}

internal data class FolderSummary(val peer: Computer, val labels: List<Pair<String, FolderAccess>>, val message: UiMessage?)

internal class FolderSession(app: Context) {
    val memory = FolderMemory(app.getSharedPreferences("computers", Context.MODE_PRIVATE))
    val scroll = LazyListState()
    val localScroll = LazyListState()
    val localThumbnails = FolderThumbnailPool(localThumbnailBudget())
    private var favoritesExpandedState by mutableStateOf(memory.favoritesExpanded)
    private var localExpandedState by mutableStateOf(memory.localExpanded)
    private var devicesExpandedState by mutableStateOf(memory.devicesExpanded)
    var favoritesExpanded: Boolean
        get() = favoritesExpandedState
        set(value) {
            if (favoritesExpandedState != value) {
                favoritesExpandedState = value
                favoriteHeight = -1
                memory.favoritesExpanded = value
            }
        }
    var localExpanded: Boolean
        get() = localExpandedState
        set(value) {
            if (localExpandedState != value) {
                localExpandedState = value
                memory.localExpanded = value
            }
        }
    var devicesExpanded: Boolean
        get() = devicesExpandedState
        set(value) {
            if (devicesExpandedState != value) {
                devicesExpandedState = value
                memory.devicesExpanded = value
            }
        }
    val folded = mutableStateMapOf<String, Boolean>().apply {
        memory.foldedPins().forEach { put(it, true) }
    }
    var trees: List<Uri>? = null
    var favoriteHeight = -1
    var showingLocal by mutableStateOf(false)
    val activeScroll get() = if (showingLocal) localScroll else scroll
    val local = java.util.IdentityHashMap<Computer, LocalFolders>()
    val summaries = mutableMapOf<String, FolderSummary>()
    var shortcut = false

    fun isDeviceFolded(pin: String): Boolean = folded[pin] == true

    fun setDeviceFolded(pin: String, value: Boolean) {
        if (value) folded[pin] = true else folded.remove(pin)
        memory.setFolded(pin, value)
    }

    fun toggleDeviceFolded(pin: String) = setDeviceFolded(pin, !isDeviceFolded(pin))

    fun select(pin: String) {
        showingLocal = false
        devicesExpanded = true
        if (pin.isNotEmpty()) setDeviceFolded(pin, false)
        memory.select(pin)
        shortcut = true
    }
}
