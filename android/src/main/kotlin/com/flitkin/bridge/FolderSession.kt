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
    }

    private companion object {
        const val PIN = "folderExpanded"
        const val ACTIVE = "folderExpandedAt"
    }
}

internal data class FolderSummary(val peer: Computer, val labels: List<Pair<String, FolderAccess>>, val message: UiMessage?)

internal class FolderSession(app: Context) {
    val memory = FolderMemory(app.getSharedPreferences("computers", Context.MODE_PRIVATE))
    val scroll = LazyListState()
    val localScroll = LazyListState()
    val localThumbnails = FolderThumbnailPool(localThumbnailBudget())
    var localExpanded by mutableStateOf(true)
    var devicesExpanded by mutableStateOf(true)
    val folded = mutableStateMapOf<String, Boolean>()
    var trees: List<Uri>? = null
    var favoriteHeight = -1
    var showingLocal by mutableStateOf(false)
    val activeScroll get() = if (showingLocal) localScroll else scroll
    val local = java.util.IdentityHashMap<Computer, LocalFolders>()
    val summaries = mutableMapOf<String, FolderSummary>()
    var shortcut = false

    fun select(pin: String) {
        showingLocal = false
        devicesExpanded = true
        folded.remove(pin)
        memory.select(pin)
        shortcut = true
    }
}
