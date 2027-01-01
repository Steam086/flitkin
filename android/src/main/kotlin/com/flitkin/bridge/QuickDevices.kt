package com.flitkin.bridge

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.ShortcutInfo
import android.content.pm.ShortcutManager
import android.graphics.drawable.Icon
import androidx.core.content.edit
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel

internal const val QUICK_PASTE = "${BuildConfig.APPLICATION_ID}.PASTE"
internal const val QUICK_PHOTO = "${BuildConfig.APPLICATION_ID}.PHOTO"
internal const val QUICK_DEFAULT = "quickDefault"
internal const val QUICK_INSTANT = "quickInstant"
internal const val QUICK_PUBLISH = "quickPublish"

internal val Computer.quickEligible get() = permanent && !mobile
internal val FileMetadata.canCopyImage get() = size in 1..CLIPBOARD_IMAGE_LIMIT &&
    name.imageFormat in setOf("PNG", "JPG", "JPEG", "JFIF", "WEBP", "BMP", "GIF")

internal fun quickPeers(peers: List<Computer>, preferred: String?) =
    peers.filter { it.quickEligible }.sortedByDescending { it.pin == preferred }

internal fun Computer.shortcutId() = "device-" +
    java.security.MessageDigest.getInstance("SHA-256").digest(pin.encodeToByteArray())
        .take(16).joinToString("") { "%02x".format(it) }

internal object QuickDevices {
    val homeActions get() = mapOf(QUICK_PASTE to tr(R.string.quick_paste), QUICK_PHOTO to tr(R.string.quick_photo))
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val updates = Channel<Context>(Channel.CONFLATED)

    init {
        scope.launch {
            for (app in updates) {
                try {
                    ShareEntry.reconcile(app)
                    publish(app)
                } catch (e: RuntimeException) {
                    Diagnostics.warn(LogEvent.SHORTCUT, e)
                }
            }
        }
    }

    fun changed(app: Context, peers: List<Computer>) {
        val pin = app.startup.getString(QUICK_DEFAULT, null)
        if (pin != null && peers.none { it.pin == pin && it.quickEligible }) {
            app.startup.edit { remove(QUICK_DEFAULT); remove(QUICK_INSTANT) }
        }
        ShareEntry.clearRevoked(app)
        updates.trySend(app.applicationContext)
    }

    internal fun publish(app: Context) {
        val manager = app.getSystemService(ShortcutManager::class.java)
        val prefs = app.startup
        val computers = Computers.all.value
        val peers = if (prefs.getBoolean(QUICK_PUBLISH, true))
            quickPeers(computers, prefs.getString(QUICK_DEFAULT, null))
                .take(minOf(4, manager.maxShortcutCountPerActivity)) else emptyList()
        val old = manager.dynamicShortcuts
        val shortcuts = peers.mapIndexed { index, peer ->
            val label = if (computers.count { it.name == peer.name } > 1)
                peer.name.takeUtf16(16) + " · " + peer.fingerprintSuffix(computers, 6) else peer.name
            val id = peer.shortcutId()
            ShortcutInfo.Builder(app, id)
                .setActivity(ComponentName(app, Main::class.java))
                .setShortLabel(label).setRank(index)
                .setIcon(Icon.createWithResource(app, R.drawable.quick_computer))
                .setCategories(setOf("${BuildConfig.APPLICATION_ID}.DEVICE"))
                .setIntent(Intent(app, QuickShortcut::class.java).setAction(QUICK_PHOTO)
                    .putExtra(Intent.EXTRA_SHORTCUT_ID, id))
                .build()
        }
        val obsolete = old.map { it.id } - shortcuts.map { it.id }.toSet()
        if (obsolete.isNotEmpty()) manager.removeDynamicShortcuts(obsolete)
        val previous = old.associateBy { it.id }
        val changed = shortcuts.any { next ->
            val existing = previous[next.id]
            existing == null || existing.shortLabel != next.shortLabel || existing.rank != next.rank
        }
        if (changed) manager.setDynamicShortcuts(shortcuts)
    }

    fun refreshLanguage(app: Context) {
        scope.launch {
            try {
                val manager = app.getSystemService(ShortcutManager::class.java)
                val labels = homeActions
                val changes = manager.pinnedShortcuts.mapNotNull { old ->
                    val label = labels[old.id] ?: return@mapNotNull null
                    if (old.isImmutable || old.shortLabel == label) return@mapNotNull null
                    ShortcutInfo.Builder(app, old.id).setShortLabel(label).build()
                }
                if (changes.isNotEmpty() && !manager.updateShortcuts(changes))
                    Diagnostics.warn(LogEvent.SHORTCUT)
            } catch (e: RuntimeException) {
                Diagnostics.warn(LogEvent.SHORTCUT, e)
            }
        }
    }

    fun delivered(context: Context, pin: String) {
        try {
            if (!context.startup.getBoolean(QUICK_PUBLISH, true)) return
            val peer = Computers.all.value.find { it.quickEligible && it.pin == pin } ?: return
            context.getSystemService(ShortcutManager::class.java).reportShortcutUsed(peer.shortcutId())
        } catch (e: RuntimeException) {
            Diagnostics.warn(LogEvent.SHORTCUT, e)
        }
    }

    fun pin(app: Context, action: String, label: String): Boolean = runCatching {
        val manager = app.getSystemService(ShortcutManager::class.java)
        manager.isRequestPinShortcutSupported && manager.requestPinShortcut(
            ShortcutInfo.Builder(app, action).setShortLabel(label)
                .setIcon(Icon.createWithResource(app, R.drawable.bridge))
                .setIntent(Intent(app, QuickShortcut::class.java).setAction(action)).build(), null)
    }.onFailure { Diagnostics.warn(LogEvent.SHORTCUT, it) }.getOrDefault(false)
}
