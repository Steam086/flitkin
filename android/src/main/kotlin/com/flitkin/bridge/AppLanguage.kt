package com.flitkin.bridge

import android.app.Application
import android.app.LocaleManager
import android.content.ComponentCallbacks2
import android.content.Context
import android.content.res.Configuration
import android.content.res.Resources
import android.os.Build
import android.os.LocaleList
import androidx.annotation.PluralsRes
import androidx.annotation.StringRes
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import java.util.Locale

internal enum class AppLanguage(val tag: String, @param:StringRes val title: Int) {
    SYSTEM("", R.string.language_system),
    CHINESE("zh-CN", R.string.language_zh),
    ENGLISH("en", R.string.language_en);

    fun resolve(system: Locale): Locale {
        if (this != SYSTEM) return Locale.forLanguageTag(tag)
        val simplified = system.language == "zh" && (system.script == "Hans" ||
            system.script.isEmpty() && system.country in setOf("", "CN", "SG"))
        return if (simplified) Locale.SIMPLIFIED_CHINESE else Locale.ENGLISH
    }
}

class FlitKinApp : Application() {
    override fun onCreate() {
        super.onCreate()
        Diagnostics.install(this)
        AppText.reload(this)
        Diagnostics.ready(this)
    }

    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    override fun onTrimMemory(level: Int) {
        super.onTrimMemory(level)
        if (level >= ComponentCallbacks2.TRIM_MEMORY_RUNNING_LOW &&
            level != ComponentCallbacks2.TRIM_MEMORY_UI_HIDDEN) VideoPlayback.trimMemory()
    }

    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    override fun onLowMemory() {
        super.onLowMemory()
        VideoPlayback.trimMemory()
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        AppText.reload(this)
    }
}

internal object AppText {
    private const val PREF = "language"
    private data class Catalog(val preference: AppLanguage, val locale: Locale, val context: Context)
    private var active by mutableStateOf<Catalog?>(null)
    private val currentLocale = MutableStateFlow(Locale.ENGLISH)
    val changes = currentLocale.asStateFlow()
    val preference get() = checkNotNull(active).preference
    val locale get() = checkNotNull(active).locale
    val context get() = checkNotNull(active).context
    val resources: Resources get() = context.resources

    private fun saved(app: Context): AppLanguage {
        val prefs = app.startup
        val tag = try {
            prefs.getString(PREF, null)
        } catch (e: ClassCastException) {
            Diagnostics.warn(LogEvent.LANGUAGE, e)
            prefs.edit { remove(PREF) }
            null
        }
        val legacy = AppLanguage.entries.firstOrNull { it.tag == tag } ?: AppLanguage.SYSTEM
        if (Build.VERSION.SDK_INT < 33) return legacy
        val manager = app.getSystemService(LocaleManager::class.java)
        val selected = try {
            manager.applicationLocales[0]
        } catch (e: SecurityException) {
            Diagnostics.warn(LogEvent.LANGUAGE, e)
            return legacy
        }
        if (tag != null) {
            if (selected == null && legacy != AppLanguage.SYSTEM) {
                try {
                    manager.applicationLocales = LocaleList.forLanguageTags(legacy.tag)
                } catch (e: SecurityException) {
                    Diagnostics.warn(LogEvent.LANGUAGE, e)
                    return legacy
                }
            }
            prefs.edit { remove(PREF) }
            if (selected == null) return legacy
        }
        return when (selected?.language) {
            "zh" -> if (AppLanguage.SYSTEM.resolve(selected) == Locale.SIMPLIFIED_CHINESE)
                AppLanguage.CHINESE else AppLanguage.ENGLISH
            null -> AppLanguage.SYSTEM
            else -> AppLanguage.ENGLISH
        }
    }

    fun select(context: Context, choice: AppLanguage): Boolean {
        val app = context.applicationContext
        if (choice == preference) return true
        if (Build.VERSION.SDK_INT >= 33) {
            try {
                app.getSystemService(LocaleManager::class.java).applicationLocales = LocaleList.forLanguageTags(choice.tag)
            } catch (e: SecurityException) {
                Diagnostics.warn(LogEvent.LANGUAGE, e)
                return false
            }
            if (app.startup.contains(PREF)) app.startup.edit { remove(PREF) }
        } else app.startup.edit { putString(PREF, choice.tag) }
        reload(app, choice)
        return true
    }

    fun reload(app: Context, choice: AppLanguage = saved(app)) {
        val system = if (choice == AppLanguage.SYSTEM && Build.VERSION.SDK_INT >= 33) try {
            app.getSystemService(LocaleManager::class.java).systemLocales[0]
        } catch (e: SecurityException) {
            Diagnostics.warn(LogEvent.LANGUAGE, e)
            null
        } else null
        val locale = choice.resolve(system ?: app.resources.configuration.locales[0] ?: Locale.ENGLISH)
        val previous = active
        if (previous?.preference == choice && previous.locale == locale &&
            previous.context.applicationContext === app) return
        val config = Configuration().apply { setLocale(locale) }
        active = Catalog(choice, locale, app.createConfigurationContext(config))
        currentLocale.value = locale
        if (previous?.locale != locale) QuickDevices.refreshLanguage(app.applicationContext)
        if (previous != null && previous.locale != locale) {
            Diagnostics.language()
            try {
                app.refreshNotificationLanguage()
            } catch (e: RuntimeException) {
                Diagnostics.warn(LogEvent.NOTIFICATION, e)
            }
        }
    }
}

internal fun tr(@StringRes id: Int): String = AppText.resources.getString(id)
internal fun tr(@StringRes id: Int, vararg args: Any?): String = AppText.resources.getString(id, *args)
internal fun qty(@PluralsRes id: Int, count: Number, vararg args: Any?): String =
    AppText.resources.getQuantityString(id, count.toLong().coerceIn(0, Int.MAX_VALUE.toLong()).toInt(), count, *args)
