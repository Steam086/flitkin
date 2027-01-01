package com.flitkin.bridge

import android.app.Application
import android.app.LocaleManager
import android.app.NotificationManager
import android.net.Uri
import android.os.Build
import android.os.LocaleList
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import java.util.Locale
import org.junit.After
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 32, 35], qualifiers = "en-rUS")
class LanguageCompatibilityTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()

    @After fun reset() {
        AppText.select(app, AppLanguage.SYSTEM)
    }

    @Test fun malformedLanguagePreferenceDoesNotBreakStartupOrOtherChoices() {
        app.startup.edit { putInt("language", 0); putBoolean("fixture", true) }
        AppText.reload(app)
        assertEquals(AppLanguage.SYSTEM, AppText.preference)
        assertEquals("Settings", tr(R.string.settings))
        assertFalse(app.startup.contains("language"))
        assertTrue(app.startup.getBoolean("fixture", false))
    }

    @Test fun aStoredChoiceAndSystemResetSurviveReload() {
        assertTrue(AppText.select(app, AppLanguage.CHINESE))
        AppText.reload(app)
        assertEquals(AppLanguage.CHINESE, AppText.preference)
        assertEquals(Locale.SIMPLIFIED_CHINESE, AppText.locale)
        assertEquals("设置", tr(R.string.settings))
        if (Build.VERSION.SDK_INT < 33) assertEquals("zh-CN", app.startup.getString("language", null))
        else assertEquals("zh-CN", app.getSystemService(LocaleManager::class.java).applicationLocales.toLanguageTags())
        assertTrue(AppText.select(app, AppLanguage.SYSTEM))
        AppText.reload(app)
        assertEquals(AppLanguage.SYSTEM, AppText.preference)
        assertEquals("Settings", tr(R.string.settings))
    }

    @Config(sdk = [33, 35])
    @Test fun android13MigratesTheLegacyOverrideOnlyOnce() {
        val manager = app.getSystemService(LocaleManager::class.java)
        app.startup.edit { putString("language", "zh-CN") }
        AppText.reload(app)
        assertEquals("zh-CN", manager.applicationLocales.toLanguageTags())
        assertFalse(app.startup.contains("language"))
        manager.applicationLocales = LocaleList.getEmptyLocaleList()
        AppText.reload(app)
        assertEquals(AppLanguage.SYSTEM, AppText.preference)
        app.startup.edit { putString("language", "zh-CN") }
        manager.applicationLocales = LocaleList.forLanguageTags("en-US")
        AppText.reload(app)
        assertEquals(AppLanguage.ENGLISH, AppText.preference)
        assertFalse(app.startup.contains("language"))
    }

    @Test fun damagedDestinationNeedsAnExplicitReset() {
        val inbox = app.getSharedPreferences("inbox", Application.MODE_PRIVATE)
        inbox.edit { putInt("tree", 7) }
        assertThrows(ClassCastException::class.java) { Destination.selection(app) }
        assertThrows(ClassCastException::class.java) { Destination.tree(app) }
        for (uri in listOf("file:///tree/private", "content://documents.test/document/file", "")) {
            inbox.edit { putString("tree", uri) }
            assertThrows(IllegalArgumentException::class.java) { Destination.selection(app) }
            assertThrows(IllegalArgumentException::class.java) { Destination.tree(app) }
        }
        Destination.select(app, null)
        assertNull(Destination.tree(app))
        assertEquals(defaultFolder, Destination.selection(app).label)
    }

    @Test fun oldDestinationAndNotificationsRefreshWithoutRenamingUserContent() {
        val manager = app.getSystemService(NotificationManager::class.java)
        app.createBridgeChannels()
        val tree = Uri.Builder().scheme("content").authority("com.android.externalstorage.documents")
            .appendPath("tree").appendPath("primary:Download/系统语言").build()
        app.getSharedPreferences("inbox", Application.MODE_PRIVATE).edit {
            putString("tree", tree.toString())
            putString("label", "内部存储 / Download / 系统语言")
        }
        val current = Destination.selection(app)
        assertEquals("Internal storage / Download / 系统语言", current.label)
        AppText.select(app, AppLanguage.CHINESE)
        assertEquals("内部存储 / Download / 系统语言", current.label)
        assertEquals(tr(R.string.receiving_channel), manager.getNotificationChannel(RECEIVED).name.toString())
        assertEquals(tr(R.string.quick_success_channel), manager.getNotificationChannel(CLIPBOARD_SUCCESS).name.toString())
        assertEquals(tr(R.string.quick_issue_channel), manager.getNotificationChannel(CLIPBOARD_ISSUES).name.toString())
        assertEquals(tree, Destination.tree(app))
    }
}
