package com.flitkin.bridge

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalContext
import androidx.core.content.edit

internal enum class ShareEntry(suffix: String, @get:StringRes val label: Int, @get:DrawableRes val icon: Int) {
    MAC("Mac", R.string.share_mac, R.drawable.share_mac),
    LINUX("Linux", R.string.share_linux, R.drawable.share_linux),
    ONE("One", R.string.share_one, R.drawable.share_one),
    TWO("Two", R.string.share_two, R.drawable.share_two);

    val component = ComponentName(BuildConfig.APPLICATION_ID, "${BuildConfig.APPLICATION_ID}.ShareTo$suffix")
    private val key = component.className

    fun pin(context: Context) = context.startup.getString(key, null)

    private fun setEnabled(pm: PackageManager, enabled: Boolean) {
        val state = if (enabled) PackageManager.COMPONENT_ENABLED_STATE_ENABLED
            else PackageManager.COMPONENT_ENABLED_STATE_DEFAULT
        if (pm.getComponentEnabledSetting(component) != state)
            pm.setComponentEnabledSetting(component, state, PackageManager.DONT_KILL_APP)
    }

    companion object {
        fun from(intent: Intent) = entries.firstOrNull { it.component == intent.component }

        fun bindings(context: Context) = entries.mapNotNull { entry ->
            entry.pin(context)?.let { entry to it }
        }.toMap()

        @Synchronized fun assign(context: Context, pin: String, entry: ShareEntry?): Boolean {
            if (Computers.all.value.none { it.pin == pin && it.quickEligible }) return false
            val current = bindings(context)
            if (entry != null && current[entry] != null && current[entry] != pin) return false
            val previous = current.entries.firstOrNull { it.value == pin }?.key
            if (previous == entry) return true
            try {
                entry?.setEnabled(context.packageManager, true)
                previous?.setEnabled(context.packageManager, false)
            } catch (e: RuntimeException) {
                Diagnostics.warn(LogEvent.SHORTCUT, e)
                reconcile(context)
                return false
            }
            context.startup.edit {
                if (previous != null) remove(previous.key)
                if (entry != null) putString(entry.key, pin)
            }
            return true
        }

        @Synchronized fun clearRevoked(context: Context) {
            for ((entry, pin) in bindings(context)) {
                if (Computers.all.value.none { it.pin == pin && it.quickEligible })
                    context.startup.edit { remove(entry.key) }
            }
        }

        @Synchronized fun reconcile(context: Context) {
            for (entry in entries) {
                try {
                    entry.setEnabled(context.packageManager, entry.pin(context) != null)
                } catch (e: RuntimeException) {
                    Diagnostics.warn(LogEvent.SHORTCUT, e)
                }
            }
        }
    }
}

@Composable
internal fun rememberShareBindings(): Map<ShareEntry, String> {
    val context = LocalContext.current
    val prefs = context.startup
    var bindings by remember(prefs) { mutableStateOf(ShareEntry.bindings(context)) }
    DisposableEffect(prefs) {
        val listener = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
            if (key == null || ShareEntry.entries.any { it.component.className == key })
                bindings = ShareEntry.bindings(context)
        }
        prefs.registerOnSharedPreferenceChangeListener(listener)
        bindings = ShareEntry.bindings(context)
        onDispose { prefs.unregisterOnSharedPreferenceChangeListener(listener) }
    }
    return bindings
}
