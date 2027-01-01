package com.flitkin.bridge

import android.app.Activity
import android.app.Application
import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.graphics.Bitmap
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.provider.MediaStore
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.unit.dp
import androidx.core.app.ActivityOptionsCompat
import androidx.core.graphics.createBitmap
import androidx.test.core.app.ApplicationProvider
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.File
import java.io.OutputStream
import java.net.InetAddress
import java.security.MessageDigest
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlin.concurrent.thread
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.Before
import org.junit.Assert.*
import org.junit.Rule
import org.junit.rules.RuleChain
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.Shadows.shadowOf
import org.robolectric.shadows.ShadowContentResolver
import org.robolectric.shadows.ShadowDialog
import org.robolectric.shadows.ShadowMediaMetadataRetriever
import org.robolectric.shadows.util.DataSource
import org.robolectric.shadows.ShadowStatFs

internal fun registerPickerFiles(context: Context, vararg files: Uri, contents: File? = null, onQuery: () -> Unit = {}) {
    val resolver = shadowOf(context.contentResolver)
    val png = ByteArrayOutputStream().apply {
        createBitmap(40, 80).compress(Bitmap.CompressFormat.PNG, 100, this)
    }.toByteArray()
    val provider = object : ContentProvider() {
        override fun onCreate() = true
        override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                           args: Array<out String>?, order: String?) = MatrixCursor(checkNotNull(projection)).apply {
            onQuery()
            addRow(arrayOf<Any?>(uri.lastPathSegment, contents?.length() ?: png.size))
        }
        override fun getType(uri: Uri) = fileMime(uri.lastPathSegment.orEmpty())
        override fun insert(uri: Uri, values: ContentValues?) = error("no writes")
        override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?) = error("no writes")
        override fun delete(uri: Uri, where: String?, args: Array<out String>?) = error("no writes")
    }
    provider.attachInfo(context, ProviderInfo().apply { authority = "picker.test" })
    ShadowContentResolver.registerProviderInternal("picker.test", provider)
    for (uri in files) resolver.registerInputStreamSupplier(uri) { contents?.inputStream() ?: png.inputStream() }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w360dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FilePickerTest {
    private val rule = createComposeRule()
    private val context = ApplicationProvider.getApplicationContext<Context>()
    @get:Rule val resources: RuleChain = RuleChain.outerRule(IsolatedTrayStore(context)).around(rule)
    private val draft = SendDraft().apply { kind = SendKind.File }
    private lateinit var launched: Intent
    private var request = 0
    private val owner = object : ActivityResultRegistryOwner {
        override val activityResultRegistry = object : ActivityResultRegistry() {
            override fun <I, O> onLaunch(requestCode: Int, contract: ActivityResultContract<I, O>, input: I,
                                         options: ActivityOptionsCompat?) {
                request = requestCode
                launched = contract.createIntent(context, input)
            }
        }
    }

    private fun show() {
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                BridgeTheme { SendSheet(draft, {}, {}, {}, trayCount = 1) }
            }
        }
    }

    private fun result(vararg uris: Uri, persistable: Boolean = false) = rule.runOnIdle {
        val intent = when (uris.size) {
            0 -> null
            1 -> Intent().setData(uris.single())
            else -> Intent().apply {
                clipData = ClipData.newRawUri(null, uris.first()).apply {
                    uris.drop(1).forEach { addItem(ClipData.Item(it)) }
                }
            }
        }
        if (persistable) intent?.addFlags(Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION)
        val code = if (intent == null) Activity.RESULT_CANCELED else Activity.RESULT_OK
        assertTrue(owner.activityResultRegistry.dispatchResult(request, code, intent))
    }

    private fun waitForFile(name: String) = rule.waitUntil(5000) {
        rule.onAllNodesWithText(name).fetchSemanticsNodes().isNotEmpty()
    }

    private val photo = Uri.parse("content://picker.test/screen.png")
    private val video = Uri.parse("content://picker.test/clip.mp4")
    private val document = Uri.parse("content://picker.test/report.pdf")

    private val queries = AtomicInteger()

    @Before fun registerFiles() {
        registerPickerFiles(context, photo, video, document) { queries.incrementAndGet() }
    }

    @Test fun swipeCannotDismissAndBackAndCloseProtectFilesEvenAcrossTabs() {
        var closed = false
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                BridgeTheme { SendSheet(draft, {}, {}, { closed = true }) }
            }
        }
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result(document)
        waitForFile("report.pdf")
        rule.onNode(isDialog()).performTouchInput { swipeDown() }
        rule.onNodeWithText("report.pdf").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.discard_files_title)).assertDoesNotExist()
        assertFalse(closed)

        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        rule.runOnIdle {
            (ShadowDialog.getLatestDialog() as androidx.activity.ComponentDialog).onBackPressedDispatcher.onBackPressed()
        }
        rule.onNodeWithText(tr(R.string.discard_files_title)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.keep_editing)).performClick()
        rule.onNodeWithText("report.pdf").assertIsDisplayed()
        assertFalse(closed)
        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("还有一段话")
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.discard_both_title)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.keep_editing)).performClick()
        rule.onNode(hasSetTextAction()).assertTextEquals("还有一段话")
        assertEquals(document, draft.documents.single().uri)
        assertFalse(closed)
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.discard_draft)).performClick()
        assertTrue(closed)
    }

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h640dp-mdpi")
    fun previewAndCompactPickersPrecedeRecipientsAndPreserveSelections() {
        val phones = listOf("Laptop", "Tablet")
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            phones.forEach { name ->
                Computers.savePair(context, name, name, false, InetAddress.getLoopbackAddress(), ByteArray(32), true)
            }
            show()
            val media = rule.onNodeWithText(tr(R.string.photos_videos))
            val files = rule.onNodeWithText(tr(R.string.files))
            fun bounds(node: SemanticsNodeInteraction) = node.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val initial = bounds(files)
            assertTrue(initial.height >= 80f)
            assertEquals(initial.height, bounds(media).height)
            rule.onNodeWithText(tr(R.string.shot_title)).assertDoesNotExist()
            phones.reversed().forEach { rule.onNodeWithText(it).performClick().assertIsOn() }
            files.performClick()
            result(document)
            waitForFile("report.pdf")
            val addMedia = rule.onNodeWithText(tr(R.string.more_photos_videos))
            assertTrue(bounds(files).height in 48f..<initial.height)
            assertEquals(bounds(files).height, bounds(addMedia).height)
            assertTrue(bounds(rule.onNodeWithText("report.pdf")).bottom <= bounds(addMedia).top)
            assertTrue(bounds(files).bottom <= bounds(rule.onNodeWithText(phones.first())).top)
            addMedia.performClick()
            assertEquals(MediaStore.ACTION_PICK_IMAGES, launched.action)
            result(photo, video)
            waitForFile("clip.mp4")
            val selected = listOf(document, photo, video)
            assertEquals(selected, draft.documents.map { it.uri })
            assertEquals(phones.reversed(), draft.recipients.value)
            assertTrue(bounds(rule.onNodeWithContentDescription("screen.png")).bottom <= bounds(files).top)
            rule.onNodeWithText(tr(R.string.add_to_tray)).performScrollTo().assertIsDisplayed()
            for ((picker, action) in listOf(files to Intent.ACTION_OPEN_DOCUMENT, addMedia to MediaStore.ACTION_PICK_IMAGES)) {
                picker.assertIsDisplayed().assertIsEnabled().performClick()
                assertEquals(action, launched.action)
                result()
                picker.assertIsEnabled()
                assertEquals(selected, draft.documents.map { it.uri })
                assertEquals(phones.reversed(), draft.recipients.value)
            }
            phones.forEach { rule.onNodeWithText(it).assertIsOn() }
            rule.onNodeWithContentDescription(tr(R.string.transfer_options)).performClick()
            rule.onNodeWithText(tr(R.string.shot_title)).assertIsDisplayed()
            assertEquals(3, draft.documents.size)
        } finally {
            Bridge.stopped()
            phones.forEach { Computers.remove(context, it) }
        }
    }

    @Test
    @Config(qualifiers = "zh-rCN-w640dp-h320dp-land-night-mdpi", fontScale = 1.6f)
    fun bothAddActionsStayReachableInAShortWindow() {
        show()
        val files = rule.onNodeWithText(tr(R.string.files))
        val media = rule.onNodeWithText(tr(R.string.more_photos_videos))
        files.performClick()
        result(document)
        waitForFile("report.pdf")
        media.assertIsDisplayed().performClick()
        result(photo)
        val remove = tr(R.string.remove_named, "screen.png")
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(remove).fetchSemanticsNodes().isNotEmpty() }
        files.assertIsDisplayed().assertIsEnabled()
        media.assertIsDisplayed().assertIsEnabled()
        rule.onNodeWithContentDescription(remove).performScrollTo().performClick()
        assertEquals(listOf(document), draft.documents.map { it.uri })
        files.assertIsDisplayed().assertIsEnabled()
        media.assertIsDisplayed().assertIsEnabled()
    }

    @Test fun closingOneShotReturnsToTheSameFileAndTextDraft() {
        draft.kind = SendKind.Text
        show()
        rule.onNode(hasSetTextAction()).performTextInput("保留这条草稿")
        rule.onNodeWithText(tr(R.string.files_kind)).performClick()
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result(document)
        waitForFile("report.pdf")
        rule.onNodeWithContentDescription(tr(R.string.transfer_options)).performClick()
        rule.onNode(hasText(tr(R.string.shot_title)) and hasAnyAncestor(isPopup())).performClick()
        val hint = hasText(tr(R.string.enable_and_connect))
        rule.onNode(hint).assertIsDisplayed()
        rule.onNode(hasContentDescription(tr(R.string.close)) and hasAnyAncestor(hasAnyDescendant(hint))).performClick()
        rule.onNode(hint).assertDoesNotExist()
        rule.onNodeWithText("report.pdf").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.text_kind)).performClick()
        rule.onNode(hasSetTextAction()).assertTextEquals("保留这条草稿")
    }

    @Test fun sendTabsStayAnchoredFromEmptyToMultipleFilesAndLongText() {
        show()
        val files = rule.onNodeWithText(tr(R.string.files_kind))
        val text = rule.onNodeWithText(tr(R.string.text_kind))
        fun tabs() = listOf(files, text).map { it.assertIsDisplayed().fetchSemanticsNode().boundsInRoot }
        val initial = tabs()
        rule.mainClock.autoAdvance = false
        try {
            text.performClick()
            repeat(12) {
                rule.mainClock.advanceTimeByFrame()
                assertEquals(initial, tabs())
            }
        } finally {
            rule.mainClock.autoAdvance = true
        }
        assertEquals(initial, tabs())
        val message = "一行很长的草稿\n".repeat(30)
        rule.onNode(hasSetTextAction()).performTextInput(message)
        assertEquals(initial, tabs())
        files.performClick()
        assertEquals(initial, tabs())
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result(video, document, persistable = true)
        waitForFile("report.pdf")
        assertEquals(initial, tabs())
        repeat(2) {
            text.performClick()
            rule.onNode(hasSetTextAction()).assertTextEquals(message).assertIsNotFocused()
            assertEquals(initial, tabs())
            files.performClick()
            waitForFile("report.pdf")
            assertEquals(initial, tabs())
            assertEquals(listOf(video, document), draft.documents.map { it.uri })
            assertTrue(draft.documents.all { it.persistable })
        }
    }

    @Test fun mixedFilesCanBeReviewedAndRemovedInSubmissionOrder() {
        val music = Uri.parse("content://picker.test/music.mp3")
        val apk = Uri.parse("content://picker.test/app.apk")
        val mixed = listOf(photo, video, music, apk)
        registerPickerFiles(context, *mixed.toTypedArray())
        show()
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result(*mixed.toTypedArray())
        waitForFile("clip.mp4")
        val bytes = draft.documents.sumOf { it.checkedMetadata(context.contentResolver).size }
        rule.onNodeWithText(tr(R.string.review_batch, 4)).assertIsDisplayed().performClick()
        val names = mixed.map { it.lastPathSegment!! }
        val positions = names.map { name ->
            rule.onAllNodesWithText(name).onLast().assertIsDisplayed().fetchSemanticsNode().boundsInRoot.top
        }
        assertEquals(positions.sorted(), positions)
        rule.onAllNodesWithContentDescription(tr(R.string.remove_named, "music.mp3")).onLast().performClick()
        assertEquals(mixed - music, draft.documents.map { it.uri })
        val left = draft.documents.sumOf { it.checkedMetadata(context.contentResolver).size }
        assertTrue(left < bytes)
        rule.onNodeWithText(tr(R.string.done)).performClick()
        rule.onNodeWithText(tr(R.string.detail_pair, qty(R.plurals.files_count, 3), formatSize(left))).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.review_batch, 3)).assertIsDisplayed()
    }

    @Test fun photoPickerAndDocumentsAppendToOneReviewableBatch() {
        show()
        rule.onNodeWithText(tr(R.string.send_from_tray, 1)).assertExists()
        rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
        assertEquals(MediaStore.ACTION_PICK_IMAGES, launched.action)
        assertNull(launched.type)
        assertTrue(launched.getIntExtra(MediaStore.EXTRA_PICK_IMAGES_MAX, 0) > 1)
        result(photo, video)
        waitForFile("clip.mp4")
        rule.onNodeWithText(tr(R.string.send_from_tray, 1)).assertDoesNotExist()
        rule.onNodeWithContentDescription("screen.png").performTouchInput { click(center) }
        rule.onNodeWithText(tr(R.string.image_preview)).assertIsDisplayed()
        val preview = hasContentDescription("screen.png") and hasAnyAncestor(isDialog()) and !hasClickAction()
        rule.waitUntil(5000) { rule.onAllNodes(preview).fetchSemanticsNodes().isNotEmpty() }
        rule.onNode(preview).performTouchInput { click() }
        rule.mainClock.advanceTimeBy(650)
        rule.onNodeWithText(tr(R.string.image_preview)).assertDoesNotExist()
        rule.onNode(preview).performTouchInput { click() }
        rule.mainClock.advanceTimeBy(650)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        rule.onNodeWithText(tr(R.string.files)).performClick()
        assertEquals(Intent.ACTION_OPEN_DOCUMENT, launched.action)
        assertTrue(launched.getBooleanExtra(Intent.EXTRA_ALLOW_MULTIPLE, false))
        assertArrayEquals(arrayOf("*/*"), launched.getStringArrayExtra(Intent.EXTRA_MIME_TYPES))
        result(document, photo, persistable = true)
        waitForFile("report.pdf")
        assertEquals(listOf(true, false, true), draft.documents.map { it.persistable })
        assertEquals(listOf(photo, video, document), draft.documents.map { it.uri })
        rule.onNodeWithText(tr(R.string.more_photos_videos)).performClick()
        result()
        rule.onNodeWithContentDescription(tr(R.string.remove_named, "clip.mp4")).performClick()
        waitForFile("report.pdf")
        assertEquals(listOf(photo, document), draft.documents.map { it.uri })
        rule.onNodeWithContentDescription(tr(R.string.remove_named, "screen.png")).performClick()
        waitForFile("report.pdf")
        rule.onNodeWithContentDescription(tr(R.string.remove_named, "report.pdf")).performClick()
        rule.onNodeWithText(tr(R.string.send_from_tray, 1)).assertExists()
        for (label in listOf(tr(R.string.photos_videos), tr(R.string.files))) {
            rule.onNodeWithText(label).assertIsDisplayed().assertHeightIsAtLeast(80.dp)
        }
        assertTrue(draft.documents.isEmpty())
    }

    @Test fun trayPicksMediaAndFilesWithoutStartingASend() {
        val open = mutableStateOf(true)
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                BridgeTheme { if (open.value) TrayAddSheet { open.value = false } }
            }
        }
        val app = shadowOf(context as Application)
        try {
            rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
            assertEquals(MediaStore.ACTION_PICK_IMAGES, launched.action)
            result()
            rule.onNodeWithText(tr(R.string.files)).performClick()
            assertEquals(Intent.ACTION_OPEN_DOCUMENT, launched.action)
            result(Uri.parse("file:///private.png"))
            assertTrue(TrayImports.jobs.value.isEmpty())
            rule.onNodeWithText(tr(R.string.files)).performClick()
            result(document, persistable = true)
            rule.onNodeWithText(tr(R.string.add_tray_title)).assertDoesNotExist()
            val first = TrayImports.jobs.value.single()
            assertTrue(app.nextStartedService.flags and Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION != 0)
            rule.runOnIdle { TrayImports.finish(first, ImportResult.SUCCESS); open.value = true }
            rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
            result(photo, video)
            val second = TrayImports.jobs.value.single()
            assertEquals(listOf(photo, video), second.files.map { (it as SendSource.Document).uri })
            assertFalse(second.fromDraft)
            assertEquals(0, app.nextStartedService.flags and Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION)
            rule.onNodeWithText(tr(R.string.add_tray_title)).assertDoesNotExist()
            assertNull(Outbox.state.value)
        } finally {
            for (job in TrayImports.jobs.value) TrayImports.finish(job, ImportResult.SUCCESS)
        }
    }

    private fun numberedVideos(): List<Uri> {
        val clips = (1..3).map { Uri.parse("content://picker.test/$it.mp4") }
        registerPickerFiles(context, *clips.toTypedArray())
        clips.forEachIndexed { index, uri ->
            val data = DataSource.toDataSource(context, uri)
            val duration = (index + 1) * 7000L
            ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_DURATION, duration.toString())
            ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH, "32")
            ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT, "24")
            val image = createBitmap(32, 24).apply { eraseColor(android.graphics.Color.rgb(40, 80, 60 * index)) }
            ShadowMediaMetadataRetriever.addScaledFrame(data, duration * 100, 32, 24, image)
        }
        return clips
    }

    @Test fun trayVideoIsPresentOnTheFirstFrameBackAndRechecked() {
        val clip = numberedVideos().first()
        val data = DataSource.toDataSource(context, clip)
        val store = TrayStore.get(context)
        val meta = checkNotNull(SendSource.Document(clip).metadata(context.contentResolver))
        store.writableDatabase.execSQL("INSERT INTO tray(name,size,uri,ready) VALUES(?,?,?,1)",
            arrayOf<Any>(meta.name, meta.size, clip.toString()))
        rule.setContent {
            BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                {}, {}, {}, {}, {}, {}, {})
        }
        val title = tr(R.string.tray) + qty(R.plurals.tray_file_count, 1)
        waitForFile(title)
        rule.onNodeWithText(title).performClick()
        waitForFile("00:07")
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        waitForFile(title)
        ShadowMediaMetadataRetriever.addMetadata(data, MediaMetadataRetriever.METADATA_KEY_DURATION, "14000")
        rule.mainClock.autoAdvance = false
        rule.onNodeWithText(title).performClick()
        rule.mainClock.advanceTimeUntil(1000) { rule.onAllNodesWithText(meta.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(meta.name).assertIsDisplayed()
        rule.onNodeWithText("00:07").assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, meta.name)).assertIsDisplayed()
        rule.mainClock.autoAdvance = true
        waitForFile("00:14")
    }

    @Test fun returningFromTheTrayRecipientSheetDrawsHomeBeforeDroppingTheSheet() {
        ShadowStatFs.registerStats(File(context.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        val store = TrayStore.get(context)
        runBlocking { store.add(listOf(SendSource.Text("one")), {}, { _, _ -> }) }
        val peer = Computer("desk", "Desk")
        val release = CountDownLatch(1)
        val sender = TailSender { _, _ -> release.await(5, TimeUnit.SECONDS) }
        Computers.savePair(context, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(context, peer.pin, peer.name, TailRoute("100.64.0.9", RouteMode.TAIL), true)
        Outbox.attach(sender)
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            val state = Bridge.state.value
            rule.setContent {
                BridgeScreen(state, false, false, true, true, true, 0, RunMode.RESIDENT,
                    {}, {}, {}, {}, {}, {}, {})
            }
            val title = tr(R.string.tray) + qty(R.plurals.tray_file_count, 1)
            waitForFile(title)
            rule.onNodeWithText(title).performClick()
            rule.onNodeWithText(tr(R.string.send_all_count, 1)).performClick()
            rule.onNodeWithText(peer.name).performClick()
            val label = tr(R.string.send_to_device, peer.name)
            val send = rule.onNodeWithText(label)
            rule.waitUntil(5000) { rule.onAllNodes(hasText(label) and isEnabled()).fetchSemanticsNodes().isNotEmpty() }
            val before = send.fetchSemanticsNode().boundsInRoot
            rule.mainClock.autoAdvance = false
            send.performClick()
            rule.waitUntil(5000) {
                rule.mainClock.advanceTimeByFrame()
                rule.onAllNodesWithText(title).fetchSemanticsNodes().isNotEmpty()
            }
            rule.onNodeWithText(title).assertIsDisplayed()
            assertEquals(before, send.fetchSemanticsNode().boundsInRoot)
            send.assertIsNotEnabled()
            rule.mainClock.autoAdvance = true
            send.assertDoesNotExist()
        } finally {
            rule.mainClock.autoAdvance = true
            Outbox.cancel()
            release.countDown()
            Outbox.dismiss()
            Outbox.detach(sender)
            Bridge.stopped()
            Computers.remove(context, peer.pin)
        }
    }

    @Test fun trayAddActionStaysInPlaceWhenDeleteAppears() {
        val checked = mutableStateOf(emptySet<Long>())
        val file = TrayItem(1, "Report.pdf", 100)
        rule.setContent {
            BridgeTheme {
                TrayPanel(TrayStore.get(context), listOf(file), androidx.compose.foundation.lazy.rememberLazyListState(),
                    checked.value, { checked.value = it }, {}, {}, {})
            }
        }
        val add = rule.onNodeWithContentDescription(tr(R.string.add_photos_files))
        val position = add.fetchSemanticsNode().boundsInRoot
        rule.onNodeWithText(file.name).performClick()
        val remove = rule.onNodeWithContentDescription(tr(R.string.remove_selected)).assertIsDisplayed()
        assertEquals(position, add.fetchSemanticsNode().boundsInRoot)
        assertFalse(position.overlaps(remove.fetchSemanticsNode().boundsInRoot))
    }

    @Test fun trayShowsDifferentVideoCoversDurationsAndAnUnreadableFallback() {
        val clips = numberedVideos()
        val files = clips.mapIndexed { index, uri ->
            TrayItem(index + 1L, checkNotNull(uri.lastPathSegment),
                checkNotNull(SendSource.Document(uri).metadata(context.contentResolver)).size, uri.toString())
        } + TrayItem(4, "4.mp4", 12345, "content://picker.test/missing")
        rule.setContent {
            BridgeTheme {
                TrayPanel(TrayStore.get(context), files, androidx.compose.foundation.lazy.rememberLazyListState(),
                    emptySet(), {}, {}, {}, {})
            }
        }
        for ((index, time) in listOf("00:07", "00:14", "00:21").withIndex()) {
            waitForFile(time)
            rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, files[index].name)).assertIsDisplayed()
            rule.onNodeWithText(files[index].name).assertIsDisplayed()
        }
        rule.onNodeWithText("4.mp4").assertIsDisplayed()
        rule.onNodeWithText(formatSize(12345), substring = true).assertIsDisplayed()
    }

    @Test fun newTransferAndTrayUseTheSameVideoPreview() {
        val clips = numberedVideos()
        show()
        rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
        result(*clips.toTypedArray())
        waitForFile("1.mp4")
        rule.waitUntil(3000) { rule.onAllNodesWithText("00:07").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, "1.mp4")).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.remove_named, "1.mp4")).performClick()
        waitForFile("00:14")
        assertEquals(clips.drop(1), draft.documents.map { it.uri })
    }

    @Test fun openingTheRecipientSheetClearsTheLastAdditionAndKeepsTheWholeTrayCount() {
        ShadowStatFs.registerStats(File(context.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        val store = TrayStore.get(context)
        runBlocking { store.add(listOf(SendSource.Text("one")), {}, { _, _ -> }) }
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                    {}, {}, {}, {}, {}, {}, {})
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.send)).performClick()
        rule.onNode(hasText(tr(R.string.files)) and hasAnyAncestor(isDialog())).performClick()
        result(document, persistable = true)
        waitForFile("report.pdf")
        rule.onNodeWithText(tr(R.string.add_to_tray)).performClick()
        val pending = TrayImports.jobs.value.single()
        try {
            runBlocking { store.add(pending.files, {}, { _, _ -> }) }
            rule.runOnIdle { TrayImports.finish(pending, ImportResult.SUCCESS) }
            val added = qty(R.plurals.tray_added, 1)
            waitForFile(added)
            rule.onNodeWithText(tr(R.string.send_all)).performClick()
            val rows = runBlocking { store.items().first()!! }
            val pendingLabel = qty(R.plurals.pending_files, 2, formatSize(rows.sumOf { it.size }))
            waitForFile(pendingLabel)
            rule.mainClock.advanceTimeBy(350)
            rule.onNodeWithText(added).assertDoesNotExist()
            rule.onNodeWithText(pendingLabel).assertIsDisplayed()
        } finally {
            if (pending.result.value == null) TrayImports.finish(pending, ImportResult.CANCELLED)
            val ids = runBlocking { store.items().first().orEmpty().map { it.id }.toSet() }
            if (ids.isNotEmpty()) store.remove(ids)
        }
    }

    @Test fun mixedBatchStagesWithoutARecipientAndViewOpensTheTray() {
        ShadowStatFs.registerStats(File(context.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                    {}, {}, {}, {}, {}, {}, {})
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.send)).performClick()
        rule.onNodeWithText(tr(R.string.files_kind)).assertIsSelected()
        rule.onNode(hasSetTextAction()).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.add_to_tray)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
        result(photo)
        val remove = tr(R.string.remove_named, "screen.png")
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(remove).fetchSemanticsNodes().isNotEmpty() }
        rule.onNode(hasText(tr(R.string.files)) and hasAnyAncestor(isDialog())).performClick()
        result(document, persistable = true)
        waitForFile("report.pdf")
        rule.onNodeWithText(tr(R.string.add_to_tray)).performClick()
        val intent = shadowOf(context as Application).nextStartedService
        assertEquals(TrayImportService::class.java.name, intent.component?.className)
        assertEquals(2, intent.clipData!!.itemCount)
        assertEquals(0, intent.flags and Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION)
        assertTrue(intent.flags and Intent.FLAG_GRANT_READ_URI_PERMISSION != 0)
        val store = TrayStore.get(context)
        val pending = TrayImports.jobs.value.single()
        try {
            runBlocking { store.add(pending.files, { error("unexpected large copy") }) { _, _ -> } }
            rule.runOnIdle { TrayImports.finish(pending, ImportResult.SUCCESS) }
            waitForFile(qty(R.plurals.tray_added, 2))
            rule.onNodeWithText(tr(R.string.photos_videos)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.view)).performClick()
            waitForFile("report.pdf")
            rule.onNodeWithText(tr(R.string.select_all)).assertExists()
            rule.onNodeWithText("report.pdf").performClick()
            rule.onNodeWithContentDescription(tr(R.string.add_photos_files)).performClick()
            rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
            result()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.onNodeWithText("report.pdf").assertIsOn()
            val rows = runBlocking { store.items().first()!! }
            assertEquals(listOf(null, document.toString()), rows.map { it.uri })
            assertTrue(store.localCopy(rows.first().id)!!.second.isFile)
            assertNull(Outbox.state.value)
        } finally {
            if (pending.result.value == null) TrayImports.finish(pending, ImportResult.CANCELLED)
            val ids = runBlocking { store.items().first().orEmpty().map { it.id }.toSet() }
            if (ids.isNotEmpty()) store.remove(ids)
        }
    }

    @Test fun previewBindsTheContentsBeforeTheUserConfirms() {
        show()
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result(document)
        waitForFile("report.pdf")
        val selected = rule.runOnIdle { draft.documents.single() }
        val resolver = context.contentResolver
        val meta = checkNotNull(selected.metadata(resolver))
        shadowOf(resolver).registerInputStreamSupplier(document) { ByteArray(meta.size.toInt()).inputStream() }
        assertThrows(SourceChanged::class.java) { selected.openVerified(resolver, meta).use { it.read() } }
    }

    @Test fun cancellingImportRestoresTheSelectionAndAllowsRetry() {
        show()
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result(document)
        waitForFile("report.pdf")
        rule.onNodeWithText(tr(R.string.add_to_tray)).performClick()
        val pending = TrayImports.jobs.value.single()
        rule.onNodeWithText(tr(R.string.add_to_tray)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.cancel_tray)).performClick()
        assertTrue(pending.cancelled.value)
        rule.runOnIdle { TrayImports.finish(pending, ImportResult.CANCELLED) }
        waitForFile("report.pdf")
        rule.onNodeWithText(tr(R.string.add_to_tray)).assertIsEnabled()
        assertEquals(document, draft.documents.single().uri)
        assertNull(draft.staging)
    }

    @Test fun cancelledAndUnsafeResultsDoNotAddFilesOrLeavePickerBusy() {
        show()
        rule.onNodeWithText(tr(R.string.files)).performClick()
        result()
        rule.onNodeWithText(tr(R.string.photos_videos)).performClick()
        result(Uri.parse("file:///private.png"))
        rule.onNodeWithText(tr(R.string.photos_videos)).assertIsEnabled()
        assertTrue(draft.documents.isEmpty())
        rule.onNodeWithText(tr(R.string.files)).assertIsEnabled()
    }

    @Test fun clipboardSendWithPickedFilesOnlySendsTextAndReturnsToTheSelection() {
        val pin = "5b".repeat(32)
        val text = "只发送文本"
        val power = PowerPolicy(context, RunMode.RESIDENT)
        val sender = TailSender { _, _ -> error("unexpected remote connection") }
        val offered = CountDownLatch(1)
        val socket = object : BatchSocket() {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) { offered.countDown() }
            }
        }
        val reply = byteArrayOf(20, 0, 1, 1, 1, 1) + MessageDigest.getInstance("SHA-256").digest(text.encodeToByteArray())
        Computers.savePair(context, pin, "Mac", false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        try {
            show()
            rule.onNodeWithText(tr(R.string.files)).performClick()
            result(document)
            waitForFile("report.pdf")
            rule.onNodeWithText(tr(R.string.text_kind)).performClick()
            rule.onNode(hasSetTextAction()).performTextInput(text)
            Computers.sessions.attach(socket, pin) { true }
            val input = object : ByteArrayInputStream(reply) {
                override fun read(): Int = if (offered.await(5, TimeUnit.SECONDS)) super.read() else -1
            }
            val worker = thread {
                Outbox.listen(context, socket, pin, DataInputStream(input), DataOutputStream(ByteArrayOutputStream()),
                    power, false, true)
            }
            waitForFile("Mac")
            rule.onNodeWithText("Mac").performClick()
            val send = rule.onNodeWithText(tr(R.string.write_to_clipboard, "Mac"))
            send.performClick()
            rule.onNodeWithText(tr(R.string.discard_files_title)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.send_start_failed)).assertExists()
            rule.onNode(hasSetTextAction()).assertTextEquals(text)
            assertEquals(document, draft.documents.single().uri)

            Outbox.attach(sender)
            send.performClick()
            rule.onNodeWithText(tr(R.string.discard_files_title)).assertDoesNotExist()
            worker.join(5000)
            assertFalse(worker.isAlive)
            val sent = checkNotNull(Outbox.state.value)
            assertTrue(sent.clipboard)
            assertEquals(1, sent.total)
            assertEquals(tr(R.string.clipboard_updated), sent.result)
            waitForFile("report.pdf")
            rule.onNodeWithText(tr(R.string.files_kind)).assertIsSelected()
            assertEquals("", draft.input.text)
            assertEquals(document, draft.documents.single().uri)
            assertTrue(TrayImports.jobs.value.isEmpty())
        } finally {
            offered.countDown()
            Computers.sessions.detach(socket)
            socket.close()
            Outbox.cancel()
            Outbox.dismiss()
            Outbox.detach(sender)
            Computers.remove(context, pin)
            power.stop()
            Bridge.stopped()
        }
    }

    @Test fun removingFromLongSelectionKeepsPreviewAndPinnedSendButtonReady() {
        val many = List(12) { i -> Uri.parse("content://picker.test/doc-$i.pdf") }
        registerPickerFiles(context, *many.toTypedArray()) { queries.incrementAndGet() }
        val peer = Computer("pin-mac-1", "MacBook")
        val preselected = SendDraft(peer)
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.168.1.2") }
        try {
            Computers.savePair(context, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), ByteArray(32), true)
            rule.setContent {
                CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                    BridgeTheme { SendSheet(preselected, {}, {}, {}) }
                }
            }
            val tabs = rule.onNodeWithText(tr(R.string.files_kind))
            val initialTabs = tabs.assertIsSelected().assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val send = rule.onNodeWithText(tr(R.string.send_to_device, peer.name))
            send.assertIsDisplayed().assertIsNotEnabled()

            rule.onNodeWithText(tr(R.string.files)).performClick()
            result(*many.toTypedArray(), persistable = true)
            waitForFile("doc-0.pdf")

            send.assertIsDisplayed().assertIsEnabled()
            assertEquals(initialTabs, tabs.fetchSemanticsNode().boundsInRoot)
            val button = send.fetchSemanticsNode().boundsInRoot
            assertTrue(button.bottom <= 800f)

            val reads = queries.get()
            rule.mainClock.autoAdvance = false
            try {
                rule.onNodeWithContentDescription(tr(R.string.remove_named, "doc-0.pdf")).performClick()
                repeat(5) {
                    rule.mainClock.advanceTimeByFrame()
                    rule.onNodeWithText("doc-1.pdf").assertIsDisplayed()
                    rule.onNodeWithText(tr(R.string.reading), substring = true).assertDoesNotExist()
                    rule.onNodeWithText(tr(R.string.add_to_tray)).assertExists()
                    assertEquals(button, send.assertIsEnabled().fetchSemanticsNode().boundsInRoot)
                }
            } finally {
                rule.mainClock.autoAdvance = true
            }
            rule.onNodeWithText("doc-0.pdf").assertDoesNotExist()
            assertEquals(many.drop(1), preselected.documents.map { it.uri })
            assertEquals(reads, queries.get())
        } finally {
            Bridge.stopped()
            Computers.remove(context, peer.pin)
        }
    }
}
