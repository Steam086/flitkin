package com.flitkin.bridge

import android.app.Application
import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.drawable.ColorDrawable
import android.net.Uri
import android.os.Looper
import android.os.ParcelFileDescriptor
import android.provider.MediaStore.MediaColumns
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.test.core.app.ApplicationProvider
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowContentResolver

internal fun Application.installPlayer(id: String, label: String, mime: String = "video/*",
                                       pkg: String = "test.$id"): ComponentName {
    val pm = shadowOf(packageManager)
    val target = ComponentName(pkg, "$pkg.Playback")
    pm.addOrUpdateActivity(pm.addActivityIfNotPresent(target).apply {
        exported = true
        nonLocalizedLabel = label
    })
    pm.addIntentFilterForActivity(target, IntentFilter(Intent.ACTION_VIEW).apply {
        addCategory(Intent.CATEGORY_DEFAULT)
        addDataScheme("content")
        addDataType(mime)
    })
    return target
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FileAppPickerTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()

    @Test fun pickerLoadsPlayerArtworkAndOnlyShowsPackageNamesForDuplicateLabels() {
        val unique = app.installPlayer("unique", "视频应用")
        val first = app.installPlayer("first", "视频播放器")
        val second = app.installPlayer("second", "视频播放器")
        val pm = shadowOf(app.packageManager)
        val iconId = android.R.drawable.ic_media_play
        pm.addOrUpdateActivity(pm.addActivityIfNotPresent(unique).apply { icon = iconId })
        val renderedOffMain = AtomicBoolean()
        pm.addDrawableResolution(unique.packageName, iconId, object : ColorDrawable(Color.MAGENTA) {
            override fun draw(canvas: Canvas) {
                super.draw(canvas)
                renderedOffMain.set(Looper.myLooper() != Looper.getMainLooper())
            }
        })
        val picker = FileAppPicker(app)
        var choice: AppChoice? = null
        picker.open(Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("content://player.test/1"), "video/mp4"), choose = true) {
            choice = it
        }
        rule.setContent { BridgeTheme { picker.Sheet() } }
        rule.onNodeWithText(tr(R.string.system_default)).assertIsSelected()
        rule.onNodeWithText("视频应用").assertIsDisplayed()
        rule.onNodeWithText(unique.packageName).assertDoesNotExist()
        rule.waitUntil(5000) { renderedOffMain.get() }
        rule.onNodeWithText(first.packageName).assertIsDisplayed()
        rule.onNodeWithText(second.packageName).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.system_default)).assertIsNotSelected()
        assertNull(choice)
        rule.onNodeWithText(tr(R.string.open_once)).performClick()
        assertEquals(AppChoice(second, false), choice)
    }

    private fun received(name: String, mime: String, exists: () -> Boolean = { true }): TransferRecord {
        val file = TransferRecord("content://player.test/1", name, "电脑", 42, 1000L, id = 1L)
        val provider = object : ContentProvider() {
            override fun onCreate() = true
            override fun query(uri: Uri, columns: Array<out String>?, selection: String?,
                               args: Array<out String>?, order: String?) = MatrixCursor(checkNotNull(columns)).apply {
                val fields = mapOf(MediaColumns.DISPLAY_NAME to file.name, MediaColumns.MIME_TYPE to mime,
                    MediaColumns.RELATIVE_PATH to Inbox.directory, MediaColumns.SIZE to file.size)
                if (exists()) addRow(columns.map { fields.getValue(it) })
            }
            override fun getType(uri: Uri) = mime
            override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
                check(mode == "r")
                val (read, write) = ParcelFileDescriptor.createPipe()
                write.close()
                return read
            }
            override fun insert(uri: Uri, values: ContentValues?) = error("no writes")
            override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?) = error("no writes")
            override fun delete(uri: Uri, where: String?, args: Array<out String>?) = error("no writes")
        }
        provider.attachInfo(app, ProviderInfo().apply { authority = "player.test" })
        ShadowContentResolver.registerProviderInternal("player.test", provider)
        return file
    }

    @Test fun folderShowsOnlyVerifiedDownloadsAndOffersOpenOrDownloadAgain() {
        val peer = Computer("peer", "Laptop")
        val root = FolderItem("root", "Travel", -1, 0)
        val item = FolderItem("old", "Ocean.txt", 42, 1725000000000L)
        val kept = AtomicBoolean(true)
        val copy = received("Ocean (1).txt", "text/plain", kept::get).copy(devicePin = peer.pin)
        app.installPlayer("text", "Reader", "text/plain")
        val history = TransferHistory.get(app)
        val key = java.security.MessageDigest.getInstance("SHA-256")
            .digest(listOf(peer.pin, root.id, "", item.name, "42", item.modified.toString()).joinToString("\u0000")
                .encodeToByteArray()).toHexString()
        assertEquals(key, DownloadSource(peer.pin, root.id, "").key(item))
        history.record(copy.copy(downloadKey = key))
        try {
            var listed = item
            rule.setContent {
                BridgeTheme { FolderBrowser(peer, true, root, {}, readPage = { _, _ -> FolderPage("LAN", listOf(listed)) }) {} }
            }
            fun badge() = rule.onAllNodesWithText(tr(R.string.downloaded), substring = true)
            rule.waitUntil(5000) { badge().fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(item.name).performClick()
            rule.onNodeWithText(tr(R.string.download_again)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.open_local)).performClick()
            rule.waitUntil(5000) { rule.runOnIdle { shadowOf(app).peekNextStartedActivity() != null } }
            val opened = shadowOf(app).nextStartedActivity
            assertEquals(Intent.ACTION_VIEW, opened.action)
            assertEquals(copy.uri, opened.dataString)
            assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, opened.flags)
            rule.runOnIdle { listed = item.copy(id = "next", modified = item.modified + 1) }
            rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
            rule.onNodeWithText(tr(R.string.refresh)).performClick()
            rule.mainClock.advanceTimeBy(500)
            rule.onNodeWithText(item.name).assertIsDisplayed()
            badge().assertCountEquals(0)
            rule.onNodeWithContentDescription(tr(R.string.more_actions, item.name)).performClick()
            rule.onNodeWithText(tr(R.string.download_to_phone)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.select_download)).performClick()
            rule.onNodeWithContentDescription(tr(R.string.exit_selection)).performClick()
            rule.runOnIdle { listed = item.copy(id = "renewed") }
            rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
            rule.onNodeWithText(tr(R.string.refresh)).performClick()
            rule.waitUntil(5000) { badge().fetchSemanticsNodes().isNotEmpty() }
            kept.set(false)
            app.contentResolver.notifyChange(copy.receivedFile.location, null)
            rule.waitUntil(5000) { badge().fetchSemanticsNodes().isEmpty() }
            rule.onNodeWithText(item.name).performClick()
            rule.onNodeWithText(tr(R.string.open_local)).assertDoesNotExist()
        } finally {
            history.writableDatabase.delete("received", "uri=?", arrayOf(copy.uri))
        }
    }

    @Test fun downloadedVideoStillPlaysTheSharedItemAndKeepsLocalActions() {
        val peer = Computer("peer", "Laptop")
        val root = FolderItem("root", "Travel", -1, 0)
        val item = FolderItem("video", "Ocean.mp4", 42, 1725000000000L)
        val kept = AtomicBoolean(true)
        val file = received("Ocean (1).mp4", "video/mp4", kept::get)
        app.installPlayer("ocean", "Player")
        val history = TransferHistory.get(app)
        history.record(file.copy(devicePin = peer.pin, downloadKey = DownloadSource(peer.pin, root.id, "").key(item)))
        try {
            FolderDisplay(choosePlayer = true).save(app)
            rule.setContent {
                BridgeTheme { FolderBrowser(peer, true, root, {}, readPage = { _, _ -> FolderPage("LAN", listOf(item)) }) {} }
            }
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.downloaded), substring = true).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(item.name).performClick()
            rule.onNodeWithText(tr(R.string.built_in_player)).assertIsSelected()
            rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.onNodeWithContentDescription(tr(R.string.more_actions, item.name)).performClick()
            rule.onNodeWithText(tr(R.string.local_copy)).performClick()
            rule.onNodeWithText(file.name).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.view_location)).assertIsDisplayed()
            kept.set(false)
            rule.onNodeWithText(tr(R.string.open_local)).performClick()
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.open_local)).fetchSemanticsNodes().isEmpty() }
            assertNull(shadowOf(app).peekNextStartedActivity())
        } finally {
            history.writableDatabase.delete("received", "uri=?", arrayOf(file.uri))
        }
    }

    @Test fun historyOffersBatchCopyOnlyForReceivedMediaAndConfirmsTheFilteredCount() {
        val movie = received("clip.mp4", "video/mp4")
        val rows = ListSnapshot(listOf(movie, movie.copy(id = 2, name = "photo.jpg"),
            movie.copy(id = 3, name = "note.txt"), movie.copy(id = 4, sent = true, name = "sent.png")))
        val checks = ReceiptChecks()
        val scroll = LazyListState()
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme { TransferHistoryScreen(scroll, rows) }
            }
        }
        rule.onNodeWithText("sent.png").performTouchInput { longClick() }
        rule.onNodeWithText(tr(R.string.save_gallery)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.select_all)).performClick()
        rule.onNodeWithText(tr(R.string.save_gallery)).performClick()
        val summary = tr(R.string.gallery_copy, 2, formatSize(84L))
        rule.waitUntil(5000) { rule.onAllNodesWithText(summary).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(tr(R.string.cancel)).performClick()
        rule.onNodeWithText(tr(R.string.save_gallery)).assertIsDisplayed()
    }

    @Test fun receivedVideoDetailsSetDefaultAndOnlyGrantReadAccessToTheChosenPlayer() {
        val target = app.installPlayer("viewer", "测试播放器")
        val movie = received("clip.mp4", "video/mp4")
        val records = ListSnapshot(listOf(movie))
        val scroll = LazyListState()
        val checks = ReceiptChecks()
        rule.setContent {
            CompositionLocalProvider(LocalReceiptChecks provides checks) {
                BridgeTheme { TransferHistoryScreen(scroll, records) }
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.more_for_named, "clip.mp4")).performClick()
        rule.onNodeWithText(tr(R.string.save_gallery)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.view_details)).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithText("测试播放器").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("测试播放器").performClick()
        assertNull(shadowOf(app).peekNextStartedActivity())
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        fun checkPlayer() {
            rule.waitUntil(5000) { rule.runOnIdle { shadowOf(app).peekNextStartedActivity() != null } }
            val view = shadowOf(app).nextStartedActivity
            assertEquals(target, view.component)
            assertEquals(movie.uri, view.dataString)
            assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, view.flags)
        }
        checkPlayer()
        rule.onNodeWithText(tr(R.string.open_file)).performClick()
        checkPlayer()
    }
    @Test fun trayTextUsesTheSameDefaultAsHistoryButShareStillUsesTheSystem() {
        val editor = app.installPlayer("editor", "文本编辑器", "text/plain")
        app.installPlayer("pdf", "PDF 阅读器", "application/pdf")
        val file = received("note.txt", "Text/Plain; charset=utf-8")
        val tray = TrayItem(1, file.name, file.size, uri = file.uri)
        val picker = FileAppPicker(app)
        val caller = object : ContextWrapper(app) {
            val launched = mutableListOf<Intent>()
            override fun startActivity(intent: Intent) { launched += intent }
        }
        FolderDisplay(choosePlayer = true).save(app)
        rule.setContent { BridgeTheme { picker.Sheet() } }
        runBlocking { assertTrue(tray.openIfAvailable(caller, picker, FileAction.Choose)) }
        rule.onNodeWithText(tr(R.string.open_with_title)).assertIsDisplayed()
        rule.onNodeWithText("PDF 阅读器").assertDoesNotExist()
        rule.onNodeWithText("文本编辑器").performClick()
        assertTrue(caller.launched.isEmpty())
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        runBlocking { assertTrue(file.receivedFile.openIfAvailable(caller, picker)) }
        assertEquals(2, caller.launched.size)
        for (view in caller.launched) {
            assertEquals(Intent.ACTION_VIEW, view.action)
            assertEquals(editor, view.component)
            assertEquals("text/plain", view.type)
            assertEquals(file.uri, view.dataString)
            assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, view.flags)
            assertEquals(view.data, view.clipData!!.getItemAt(0).uri)
        }
        assertTrue(app.folderDisplay.getBoolean("choosePlayer", false))
        runBlocking { assertTrue(file.receivedFile.openIfAvailable(caller, picker, FileAction.Share)) }
        val chooser = caller.launched.last()
        assertEquals(Intent.ACTION_CHOOSER, chooser.action)
        val send = checkNotNull(chooser.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java))
        assertEquals(Intent.ACTION_SEND, send.action)
        assertNull(send.component)
        assertEquals(file.uri, send.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java).toString())
    }

    @Test fun notificationHandsTheFileStraightToAndroidWhenThereIsNoDefault() {
        val file = received("image.png", "image/png")
        app.installPlayer("image", "看图", "image/*")
        app.installPlayer("paint", "画图", "image/png")
        shadowOf(app.packageManager).setShouldShowActivityChooser(true)
        val intent = Intent(app, OpenReceivedFile::class.java).setData(file.receivedFile.location)
            .putExtra(Intent.EXTRA_TITLE, file.name)
        Robolectric.buildActivity(OpenReceivedFile::class.java, intent).use { controller ->
            val activity = controller.setup().get()
            rule.waitUntil(3000) { activity.isFinishing }
            val target = checkNotNull(shadowOf(app).nextStartedActivity)
            assertEquals(Intent.ACTION_VIEW, target.action)
            assertNull(target.component)
            assertEquals(file.uri, target.dataString)
            assertNull(shadowOf(app).peekNextStartedActivity())
            rule.onNodeWithText(tr(R.string.open_with_title)).assertDoesNotExist()
        }
    }

    @Test fun anUnresolvedSystemViewerNeverCreatesASecondChoice() {
        val target = app.installPlayer("zip", "Archive", "application/zip")
        app.installPlayer("other", "Files", "application/zip")
        shadowOf(app.packageManager).setShouldShowActivityChooser(true)
        val view = Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("content://file.test/1"), "application/zip")
        val picker = FileAppPicker(app)
        var launches = 0
        picker.open(view, choose = false) { launches++ }
        assertEquals(1, launches)
        assertFalse(picker.showing)
        rule.setContent { BridgeTheme { picker.Sheet() } }
        picker.open(view, choose = true) { assertEquals(target, it?.component); launches++ }
        rule.onNodeWithText(tr(R.string.system_default)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.open_once)).assertIsNotEnabled()
        rule.onNodeWithText("Archive").performClick()
        rule.onNodeWithText(tr(R.string.open_once)).performClick()
        assertEquals(2, launches)
        assertFalse(picker.showing)
    }

    @Test fun cancellingTheExternalOpenerLeavesTheReceiptAndItsLocationAvailable() {
        val file = received("archive.zip", "application/zip")
        val feed = InboxFeedback().apply { foreground = true }
        val receipt = InboxNotice(1, file.device, file.name, file.size, 1, file.size, 1, samples = listOf(file), finished = true)
        feed.finish(receipt)
        rule.setContent { BridgeTheme { InboxOverlay(feed = feed) } }
        val open = rule.onNodeWithText(tr(R.string.open_file))
        repeat(2) {
            open.assertIsDisplayed().performClick()
            rule.waitUntil(3000) { rule.runOnIdle { shadowOf(app).peekNextStartedActivity() != null } }
            assertEquals(file.uri, shadowOf(app).nextStartedActivity.dataString)
            rule.mainClock.advanceTimeBy(9000)
            assertSame(receipt, feed.notice.value)
        }
        rule.onNodeWithText(tr(R.string.view_location)).performClick()
        rule.onNodeWithText(tr(R.string.default_inbox)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.close)).performClick()
        open.assertIsDisplayed()
    }

    @Test fun onlyRememberCompatibleAppsAfterSuccessfulLaunchAndNeverGroupUnknownFiles() {
        val images = app.installPlayer("images", "图片浏览器", "image/*")
        val png = app.installPlayer("png", "PNG 查看器", "image/png")
        val player = app.installPlayer("videos", "播放器")
        val caller = object : ContextWrapper(app) {
            var last: Intent? = null
            override fun startActivity(intent: Intent) {
                if (intent.component == images) throw ActivityNotFoundException()
                last = intent
            }
        }
        fun view(type: String) = Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("content://file.test/1"), type)
        caller.openInApp(view("video/mp4"), AppChoice(player, true))
        caller.openInApp(view("image/png"), AppChoice(png, true))
        assertThrows(ActivityNotFoundException::class.java) {
            caller.openInApp(view("image/png"), AppChoice(images, true))
        }
        caller.openInApp(view("image/jpeg"))
        assertNull(caller.last!!.component)
        caller.openInApp(view("image/png"))
        assertEquals(png, caller.last!!.component)
        caller.openInApp(view("image/png"), AppChoice(null, true))
        caller.openInApp(view("image/png"))
        assertNull(caller.last!!.component)
        caller.openInApp(view("video/mp4"))
        assertEquals(player, caller.last!!.component)
        app.installPlayer("raw", "查看原始数据", "application/octet-stream")
        val picker = FileAppPicker(app)
        picker.open(view("application/octet-stream"), choose = true) { fail() }
        rule.setContent { BridgeTheme { picker.Sheet() } }
        rule.onNodeWithText("查看原始数据").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.set_default_app)).assertDoesNotExist()
    }

    @Test @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun largeTextKeepsBothActionsAndTheListAccessible() {
        repeat(10) { app.installPlayer("viewer$it", "Viewer $it", "application/pdf") }
        val picker = FileAppPicker(app)
        picker.open(Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("content://test/2"), "application/pdf"),
            choose = true) { fail() }
        rule.setContent { BridgeTheme { picker.Sheet() } }
        rule.onNodeWithText(tr(R.string.system_default)).assertIsDisplayed()
        rule.onNode(hasScrollToIndexAction()).performScrollToIndex(10)
        rule.onNodeWithText("Viewer 9").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.open_once)).assertIsDisplayed().assertHasClickAction()
        rule.onNodeWithText(tr(R.string.set_default_app)).assertIsDisplayed().assertHasClickAction()
    }

    @Test fun longListPinsDefaultAndReturningToTopDoesNotMoveTheHeaderOrActions() {
        repeat(20) { app.installPlayer("editor$it", "编辑器 $it", "text/plain") }
        val target = app.installPlayer("last", "首选编辑器", "text/plain")
        val view = Intent(Intent.ACTION_VIEW).setDataAndType(Uri.parse("content://file.test/1"), "text/plain")
        val caller = object : ContextWrapper(app) { override fun startActivity(intent: Intent) {} }
        caller.openInApp(view, AppChoice(target, true))
        val picker = FileAppPicker(app)
        picker.open(view, choose = true) { fail("Scrolling or cancelling should not launch a viewer") }
        rule.setContent { BridgeTheme { picker.Sheet() } }
        fun bounds(label: String) = rule.onNodeWithText(label).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        fun actions() = listOf(bounds(tr(R.string.open_with_title)), bounds(tr(R.string.open_once)), bounds(tr(R.string.set_default_app)))
        val initial = actions()
        assertTrue(initial.first().top > 80f)
        rule.onNodeWithText("首选编辑器").assertIsSelected()
        assertTrue(bounds("首选编辑器").top < bounds(tr(R.string.system_default)).top)
        val list = rule.onNode(hasScrollToIndexAction())
        list.performScrollToIndex(18)
        assertEquals(initial, actions())
        list.performScrollToIndex(1)
        list.performTouchInput { swipeDown() }
        assertEquals(initial, actions())
        rule.onNodeWithText("首选编辑器").assertIsDisplayed().assertIsSelected()
        list.performTouchInput { swipeDown() }
        rule.waitForIdle()
        assertFalse(picker.showing)
    }
}
