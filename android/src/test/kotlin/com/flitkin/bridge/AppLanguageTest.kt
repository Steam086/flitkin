package com.flitkin.bridge

import android.app.Application
import android.app.Notification
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.rememberScrollState
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.time.ZonedDateTime
import java.util.Locale
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h740dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class AppLanguageTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()

    @After fun reset() {
        AppText.select(app, AppLanguage.SYSTEM)
    }

    @Test fun unknownLanguagesFallBackToEnglishWithoutChangingTheSystem() {
        for (tag in listOf("fr-FR", "ja", "zh-TW", "zh-Hant-HK", "und", "ar")) {
            assertEquals(Locale.ENGLISH, AppLanguage.SYSTEM.resolve(Locale.forLanguageTag(tag)))
        }
        for (tag in listOf("zh", "zh-Hans", "zh-SG", "zh-CN")) {
            assertEquals(Locale.SIMPLIFIED_CHINESE, AppLanguage.SYSTEM.resolve(Locale.forLanguageTag(tag)))
        }
        assertEquals(Locale.ENGLISH, AppLanguage.ENGLISH.resolve(Locale.CHINA))
        assertEquals(Locale.CHINA, AppLanguage.CHINESE.resolve(Locale.ENGLISH))
    }

    @Test fun englishPluralsAndPositionalArgumentsKeepNamesIntact() {
        assertEquals("Received 0 files", qty(R.plurals.received_count, 0))
        assertEquals("Received 1 file", qty(R.plurals.received_count, 1))
        assertEquals("Received 2 files", qty(R.plurals.received_count, 2))
        assertEquals("Recipient received 1 file", qty(R.plurals.delivery_count, 1, tr(R.string.recipient)))
        val name = "局域网 100% 📁 %2\$s"
        assertEquals("Sending to $name over LAN", tr(R.string.sending_via, HistoryValue.LAN.stored.historyLabel(), name))
        assertEquals("Adding to tray · 78%", tr(R.string.adding_progress, 78))
        assertEquals("A\n\nB\n2 files · 1 MB total\nExisting files won’t be overwritten. Check transfer history before retrying.",
            qty(R.plurals.upload_details, 2, "A", "B", "1 MB"))
        val item = TrayItem(1, "Screenshot_2026-12-17-18-49-24.jpg", 123L)
        assertEquals("Screenshot · Dec 17, 2026, 18:49", item.imageTitle())
        assertEquals("Screenshot · 18:49\nDec 17, 2026", item.imageTitle(compact = true))
        val time = ZonedDateTime.parse("2026-12-18T22:47:00+08:00")
        assertEquals("Yesterday 22:47", transferTimeLabel(time, time.toLocalDate().plusDays(1)))
        assertEquals("Dec 18, 22:47", transferTimeLabel(time, time.toLocalDate().plusDays(2)))
        assertEquals("Dec 18, 2026", transferTimeLabel(time, time.toLocalDate().plusYears(1), true))
    }

    @Test fun quickActionsAndImageErrorsFollowTheAppLanguage() {
        val failure = ClipboardFailure(R.string.clipboard_image_denied)
        fun actions() = app.bridgeNotification().actions.map { it.title }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE, AppLanguage.ENGLISH)) {
            AppText.select(app, language)
            val zh = language == AppLanguage.CHINESE
            val expected = if (zh) listOf("发送剪贴板", "发送图片")
                else listOf("Send clipboard", "Send image")
            assertEquals(expected, actions())
            assertEquals(expected, QuickDevices.homeActions.values.toList())
            assertEquals(if (zh) "发送到 Linux" else "Send to Linux", tr(ShareEntry.LINUX.label))
            assertTrue(failure.message.contains(if (zh) "图片" else "images"))
        }
    }

    @Test fun launcherShareSheetAndOpenWithUseOneProductNameInBothLanguages() {
        val pkg = app.packageManager
        val share = pkg.getActivityInfo(android.content.ComponentName(app, ShareActivity::class.java), 0)
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            AppText.select(app, language)
            assertEquals("FlitKin", tr(R.string.app_name))
            assertTrue(tr(R.string.welcome_title).contains("FlitKin"))
            assertTrue(tr(R.string.file_app_scope).contains("FlitKin"))
            assertTrue(tr(R.string.app_version, "1").startsWith("FlitKin"))
            assertEquals("FlitKin", pkg.getApplicationLabel(app.applicationInfo))
            assertEquals("FlitKin", share.loadLabel(pkg))
        }
    }

    @Test fun incompleteHistoryUsesTheReadersLanguage() = runBlocking {
        val peer = Computer("abc", "临时传输")
        val batch = SendBatch(peer, listOf(SendSource.Text("first"), SendSource.Text("second")))
        val queue = SendQueue(batch, listOf(peer))
        queue.finish(batch, msg(R.string.source_changed), true, false)
        val db = TransferHistory.get(app)
        AppText.select(app, AppLanguage.CHINESE)
        db.updateIncomplete(batch.id, queue.incomplete("test"))
        try {
            val saved = db.incomplete().first()!!.single { it.queueId == batch.id }
            assertEquals("""["confirmed_count",0,2,["source_changed"]]""", saved.storedReason)
            assertEquals(tr(R.string.confirmed_count, 0, 2, tr(R.string.source_changed)), saved.reason)
            AppText.select(app, AppLanguage.ENGLISH)
            assertEquals(tr(R.string.confirmed_count, 0, 2, tr(R.string.source_changed)), saved.reason)
            assertEquals(peer.name, saved.device)
        } finally {
            db.updateIncomplete(batch.id, emptyList())
        }
    }

    @Test fun historyStoresCodesNotLabelsOrPlaceholderNames() {
        assertEquals("lan", BridgeState().localRoute)
        assertEquals("download", HistoryValue.DOWNLOAD.stored)
        val codes = HistoryValue.entries.map { it.stored }
        assertTrue(codes.all { it.matches(Regex("[a-z_]+")) })
        assertEquals(codes.size, codes.distinct().size)
        val row = TransferRecord("", "a.txt", "临时传输", 1, 1, oneShot = true)
        assertTrue(row.historyPeer.contains(row.device))
        assertEquals(tr(R.string.shot_history), row.copy(device = "").historyPeer)
        assertEquals("临时传输", row.copy(oneShot = false).historyPeer)
        val incomplete = IncompleteSend("q", "a", "pin", "Office", "a.txt", 1, 3, "[\"unknown\"]", 1L)
        assertEquals(tr(R.string.confirmed_count, 1, 3, tr(R.string.delivery_unconfirmed)), incomplete.reason)
    }

    @Test fun switchRefreshesLabelsNotificationsAndHistoryButNotRouteIdentity() {
        val route = BridgeState().localRoute
        fun title() = app.bridgeNotification(RunMode.TEMPORARY).extras.getString(Notification.EXTRA_TITLE)
        assertEquals("FlitKin · Temporary", title())
        assertEquals("Devices", BridgePage.Home.label)
        assertEquals("LAN", route.historyLabel())
        AppText.select(app, AppLanguage.CHINESE)
        assertEquals("设备", BridgePage.Home.label)
        assertEquals("FlitKin · 临时运行", title())
        assertEquals("局域网", route.historyLabel())
        assertEquals(route, BridgeState().localRoute)
        assertEquals("已收到 1 个文件", qty(R.plurals.received_count, 1))
        AppText.reload(app)
        assertEquals(AppLanguage.CHINESE, AppText.preference)
        AppText.select(app, AppLanguage.SYSTEM)
        assertEquals("Devices", BridgePage.Home.label)
        assertEquals("LAN", route.historyLabel())
        assertEquals("FlitKin · Temporary", title())
    }

    @Test fun retainedFailuresUseTheCurrentLanguage() {
        val state = BridgeState(errorId = R.string.service_failed, ipv6Failure =
            Ipv6Failure.Unavailable(1, WifiRoute(reason = R.string.permissions_limited), ""))
        val notice = InboxNotice(1, "Test", "report.pdf", 0, 1, problemId = R.string.storage_low)
        val refused = OfferDeclined(TIMED_OUT)
        val connection = TailConnectionFailure(R.string.no_network)
        fun labels() = listOf(state.error, state.ipv6Status, notice.problem, refused.message, connection.message)
        val previous = labels()
        AppText.select(app, AppLanguage.CHINESE)
        assertTrue(previous.zip(labels()).all { (en, zh) -> en != zh })
        assertEquals("未连接网络", connection.message)
        AppText.select(app, AppLanguage.ENGLISH)
        assertEquals(previous, labels())
    }

    @Test fun finishedTransfersAndErrorsRetainTheirValuesWhenSwitching() {
        val original = "报告%1\$s 📎.txt"
        val computer = Computer("peer", "设备")
        val file = SendSource.Text("draft")
        val batch = SendBatch(computer, listOf(file))
        batch.historyIncomplete = true
        val result = batch.summary(msg(R.string.received_named, original), false)
        val state = SendState(computer.name, batchId = batch.id, outcome = result)
        val done = Delivery("peer", computer.name, 1, 1, result)
        val error = FolderError(msg(R.string.resume_mismatch))
        val oldError = error.message
        assertEquals("Received by the other device · $original (history incomplete)", state.result)
        AppText.select(app, AppLanguage.CHINESE)
        assertEquals("对方已接收 · $original（记录未完整保存）", state.result)
        assertEquals(state.result, done.message)
        assertNull(state.activeBatchId)
        assertEquals("设备", state.peer)
        assertNotEquals(oldError, error.message)
        assertEquals("draft", file.preview)
    }

    @Test fun interruptedImportCannotReplaceAnAlreadyReportedResult() {
        val request = TrayImport("fixture", listOf(SendSource.Text("draft")), fromDraft = true)
        TrayImports.finish(request, ImportResult.CANCELLED)
        val original = request.result.value?.error
        assertEquals(tr(R.string.tray_canceled), original)
        AppText.select(app, AppLanguage.CHINESE)
        TrayImports.finish(request, ImportResult.INTERRUPTED)
        assertEquals("已取消本批暂存。", request.result.value?.error)
        assertEquals(ImportResult.CANCELLED, request.result.value)
    }

    @Test fun changingLanguageFromSettingsRefreshesVisibleContent() {
        rule.setContent {
            BridgeTheme {
                Column(Modifier.fillMaxSize()) {
                    SettingsScreen(BridgeState(), rememberScrollState(), true, true,
                        RunMode.RESIDENT, true, false, {}, {}, {}, {}, {})
                }
            }
        }
        rule.onNodeWithText("Language").performScrollTo().performClick()
        rule.onNodeWithText("简体中文").performClick()
        rule.onNodeWithText("设置").assertIsDisplayed()
        rule.onNodeWithText("Settings").assertDoesNotExist()
        rule.onNodeWithText("语言").performScrollTo().performClick()
        rule.onNodeWithText("English").performClick()
        rule.onNodeWithText("Settings").assertIsDisplayed()
        rule.onNodeWithText("设置").assertDoesNotExist()
        rule.onNodeWithText("Language").performScrollTo().assertIsDisplayed()
    }
}
