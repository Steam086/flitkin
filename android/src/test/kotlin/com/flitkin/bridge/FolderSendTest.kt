package com.flitkin.bridge

import android.Manifest
import android.app.Application
import android.app.Notification
import android.app.NotificationManager
import android.graphics.Bitmap
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.view.drawToBitmap
import androidx.compose.foundation.layout.Column
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.input.TextFieldValue
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.net.Socket
import java.security.MessageDigest
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog
import org.robolectric.shadows.ShadowStatFs

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h800dp-mdpi", fontScale = 1f)
class FolderSendTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    @get:Rule val isolated: org.junit.rules.TestRule = IsolatedTrayStore(app)
    private lateinit var peer: Computer
    private val root = FolderItem("root", "Studio", -1, 0, FolderAccess.ADD)
    private val drop = FolderItem("drop", "Mailbox", -1, 0, FolderAccess.DROP)
    private val readOnly = FolderItem("locked", "Archive", -1, 0, FolderAccess.READ)
    private val child = FolderItem("sub", "Design", -1, 40)
    private val file = FolderItem("notes", "Notes.txt", 10, 42)
    private val body = "Draft for Friday"
    private val calls = CopyOnWriteArrayList<Pair<Int, String>>()
    @Volatile private var roots = listOf(root, drop, readOnly)
    private val sent = CountDownLatch(1)
    private val receipt = CountDownLatch(1)
    @Volatile private var holdReceipt = false
    private val sender = object : TailSender {
        override fun send(peer: Computer, plain: Socket) = error("Unexpected inbox transfer")
        override fun browse(call: FolderCall, plain: Socket) {
            val request = ByteArrayOutputStream()
            call.sendRequest(DataOutputStream(request))
            val input = DataInputStream(request.toByteArray().inputStream())
            val op = input.readUnsignedByte()
            val id = ByteArray(input.readUnsignedByte()).also(input::readFully).decodeToString()
            calls.add(op to id)
            val reply = ByteArrayOutputStream()
            var receiptOffset = -1
            DataOutputStream(reply).use { output ->
                if (op == PUT_FILE) {
                    output.writeByte(PUT_FILE)
                    output.writeByte(1)
                    output.writeLong(0)
                    receiptOffset = reply.size()
                    sendReceipt(output, MessageDigest.getInstance("SHA-256").digest(body.encodeToByteArray()), "Saved.txt")
                } else writePage(output, when (id) {
                    "" -> roots
                    root.id -> listOf(child, file)
                    child.id -> listOf(file)
                    else -> error("Unexpected listing")
                }, false, roots = id.isEmpty())
            }
            BatchSocket().use { socket ->
                check(Computers.sessions.attach(socket, peer.pin) { true })
                try {
                    val stream = object : ByteArrayInputStream(reply.toByteArray()) {
                        override fun read(): Int {
                            if (holdReceipt && pos == receiptOffset) {
                                sent.countDown()
                                check(receipt.await(10, TimeUnit.SECONDS))
                            }
                            return super.read()
                        }
                    }
                    call.exchange(socket, "Tailscale", DataInputStream(stream),
                        DataOutputStream(ByteArrayOutputStream())) { false }
                } finally { Computers.sessions.detach(socket) }
            }
        }
    }

    @Before fun setup() {
        Computers.savePair(app, "studio", "Workshop", false, InetAddress.getLoopbackAddress(), null, true)
        Computers.configure(app, "studio", "Workshop", TailRoute("100.64.0.8", RouteMode.TAIL), true)
        peer = Computers.all.value.single { it.pin == "studio" }
        Bridge.started(RunMode.RESIDENT)
        Outbox.attach(sender)
    }

    @After fun cleanup() {
        FolderUploads.results.value.forEach { FolderUploads.dismiss(it.id) }
        Outbox.detach(sender)
        Bridge.stopped()
        Computers.remove(app, peer.pin)
        val history = TransferHistory.get(app)
        history.clearIncomplete(runBlocking { history.incomplete().first().orEmpty().map { it.queueId } })
    }

    private fun waitFor(text: String) {
        rule.waitUntil(5000) { rule.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty() }
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Config(qualifiers = "en-rUS-w360dp-h800dp-mdpi", fontScale = 1.6f)
    fun returningToFilesKeepsLocalHeadingStillUntilFavoritesAreVerified() {
        checkNotNull(FolderPlaces.open(app, peer, root)).add(FolderPlace(root.id, "/Design"))
        val session = FolderSession(app)
        val state = Bridge.state.value
        val devices = state.pairedStatuses(listOf(peer), emptySet())
        val visible = mutableStateOf(true)
        val gate = CompletableDeferred<Unit>()
        var loaded = false
        lateinit var view: android.view.View
        rule.setContent {
            view = LocalView.current
            BridgeTheme {
                if (visible.value) Column {
                    FolderWorkspace(state, devices, session, {}, {}, read = {
                        if (loaded) gate.await()
                        loaded = true
                        FolderPage("Tailscale", roots)
                    })
                }
            }
        }
        waitFor(child.name)
        val heading = rule.onNodeWithText(tr(R.string.local_folders))
        val top = heading.fetchSemanticsNode().boundsInRoot.top
        val title = rule.onNodeWithText(tr(R.string.folder_favorites))
        val titleBounds = title.fetchSemanticsNode().boundsInRoot
        rule.runOnIdle { visible.value = false }
        heading.assertDoesNotExist()
        rule.runOnIdle { visible.value = true }
        val checking = rule.onNodeWithContentDescription(tr(R.string.rechecking_access))
        fun placeholderPixels(): IntArray {
            rule.onNodeWithText(child.name, useUnmergedTree = true).assertDoesNotExist()
            assertEquals(titleBounds, title.fetchSemanticsNode().boundsInRoot)
            assertEquals(top, heading.fetchSemanticsNode().boundsInRoot.top)
            val bounds = checking.assertIsDisplayed().assert(!hasClickAction()).fetchSemanticsNode().boundsInRoot
            return rule.runOnIdle {
                val width = bounds.width.toInt()
                val height = bounds.height.toInt()
                IntArray(width * height).also {
                    view.drawToBitmap().getPixels(it, 0, width, bounds.left.toInt(), bounds.top.toInt(), width, height)
                }
            }
        }
        val first = placeholderPixels()
        assertTrue(first.any { it != first[0] })
        rule.mainClock.advanceTimeBy(500)
        assertArrayEquals(first, placeholderPixels())
        rule.runOnIdle { gate.complete(Unit) }
        waitFor(child.name)
        checking.assertDoesNotExist()
        rule.onNodeWithText(child.name).assertHasClickAction()
        assertEquals(top, heading.fetchSemanticsNode().boundsInRoot.top)
    }

    @Test fun pairingAgainExplainsBothTrustChoices() {
        rule.setContent { BridgeTheme { TrustChoice(false, paired = true) {} } }
        rule.onNodeWithText(tr(R.string.pair_again_places)).assertIsDisplayed()
        rule.onNodeWithText("Keeps existing folder", substring = true).assertExists()
        rule.onNodeWithText("Revokes existing folder", substring = true).assertExists()
    }

    @Test fun deviceCleanupWorksWithOnlyHiddenFavorites() {
        val saved = checkNotNull(FolderPlaces.open(app, peer, root))
        repeat(MAX_FOLDER_FAVORITES) { saved.add(FolderPlace(root.id, "/Private $it")) }
        saved.visit("/Album")
        val replacement = root.copy(id = "replacement")
        val current = checkNotNull(FolderPlaces.open(app, peer, replacement))
        val place = FolderPlace(replacement.id, "/New")
        current.clear(false)
        assertThrows(FolderError::class.java) { current.add(place) }
        rule.setContent { BridgeTheme {
            DeviceManageSheet(PeerStatus(peer, false, false), peer, BridgeState(), emptySet(), null, {}, {}, {})
        } }
        val clear = rule.onNodeWithText(tr(R.string.clear_device_favorites))
        clear.performScrollTo().performClick()
        rule.onNodeWithText("Private", substring = true).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.cancel)).performClick()
        assertThrows(FolderError::class.java) { current.add(place) }
        clear.performClick()
        rule.onNodeWithText(tr(R.string.clear)).performClick()
        rule.waitForIdle()
        current.add(place)
        assertEquals(listOf(place), current.favorites)
        assertEquals("/Album", saved.recents.single().path)
    }

    @Test fun recreatedDraftWaitsForReceiptAndRetiresConfirmedText() {
        shadowOf(app).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val draft = SendDraft(peer)
        draft.switchTo(SendKind.Text, copy = false)
        draft.edit(TextFieldValue(body))
        val visible = mutableStateOf(true)
        holdReceipt = true
        var done = false
        rule.setContent { if (visible.value) BridgeTheme { SendSheet(draft, {}, { done = true }, {}) } }
        rule.onNodeWithText(tr(R.string.send_to_folder)).performScrollTo().performClick()
        waitFor(root.name)
        rule.onNodeWithText(root.name).performClick()
        waitFor(child.name)
        rule.onNodeWithText(child.name).performClick()
        waitFor(tr(R.string.no_subfolders))
        rule.onNodeWithText(tr(R.string.send_folder_here)).performClick()
        try {
            waitFor(tr(R.string.waiting_confirmation))
            rule.runOnIdle { visible.value = false }
            rule.runOnIdle { visible.value = true }
            rule.onNodeWithText(tr(R.string.waiting_confirmation)).assertIsDisplayed()
        } finally {
            receipt.countDown()
            rule.waitUntil(5000) { rule.runOnIdle { FolderUploads.active.value.isEmpty() } }
        }
        waitFor(tr(R.string.saved_as, "Saved.txt"))
        rule.runOnIdle { assertFalse(draft.canSend) }
        rule.onNodeWithText(tr(R.string.done)).performClick()
        rule.runOnIdle {
            assertTrue(done)
            assertFalse(draft.canSend)
        }
        assertEquals(1, calls.count { it.first == PUT_FILE })
    }

    @Test fun completedUploadCanBeReviewedWithoutNotifications() {
        shadowOf(app).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val text = SendSource.Text(body)
        val task = rule.runOnIdle {
            FolderUploads.start(peer, drop.id, listOf(FolderUpload(app, text, text.metadata))) {
                throw FolderError(msg(R.string.refresh_share_route))
            }
        }
        rule.waitUntil(5000) { rule.runOnIdle { task.state.value.finished } }
        rule.setContent { BridgeTheme { Column { UploadPanel() } } }
        val result = rule.onNodeWithText(tr(R.string.confirmed_count, 0, 1, tr(R.string.refresh_share_route)))
        result.assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        result.assertDoesNotExist()
    }

    @Test fun textDraftOnlyOffersSharedUploadForOneTrustedFileRecipientAndUsesSelectedChild() {
        val draft = SendDraft(peer)
        draft.switchTo(SendKind.Text, copy = true)
        draft.edit(TextFieldValue(body))
        var done = false
        rule.setContent { BridgeTheme { SendSheet(draft, {}, { done = true }, {}) } }
        val action = rule.onNodeWithText(tr(R.string.send_to_folder))
        action.assertDoesNotExist()
        rule.runOnIdle {
            draft.switchTo(SendKind.Text, copy = false)
            draft.recipients.value = listOf(peer.pin, "second")
        }
        action.assertDoesNotExist()
        rule.runOnIdle { draft.recipients.value = listOf(peer.pin) }
        action.performScrollTo().performClick()
        waitFor(root.name)
        rule.onNodeWithText(readOnly.name).assertDoesNotExist()
        rule.onNodeWithText(root.name).performClick()
        waitFor(child.name)
        rule.onNodeWithText(file.name).assertDoesNotExist()
        rule.onNodeWithText(child.name).performClick()
        waitFor(tr(R.string.no_subfolders))
        assertFalse(calls.any { it.first == PUT_FILE })
        rule.onNodeWithText(tr(R.string.send_folder_here)).assertIsDisplayed().performClick()
        waitFor(tr(R.string.saved_as, "Saved.txt"))
        assertEquals(listOf(0 to "", 0 to root.id, 0 to child.id, 0 to "", PUT_FILE to child.id), calls.toList())
        rule.onNodeWithText(tr(R.string.done)).performClick()
        rule.runOnIdle { assertTrue(done) }
    }

    @Test @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi", fontScale = 1.5f)
    fun dropDoesNotListAndRevocationBeforeConfirmationBlocksUpload() {
        val text = SendSource.Text(body)
        val send = FolderSend(peer, listOf(text), listOf(text.metadata))
        var confirmed = -1
        rule.setContent { BridgeTheme { FolderSendDialog(send) { confirmed = it } } }
        waitFor(drop.name)
        rule.onNodeWithText(drop.name).performClick()
        rule.onNodeWithText(tr(R.string.drop_only_notice)).performScrollTo().assertIsDisplayed()
        assertEquals(listOf(0 to ""), calls.toList())
        roots = listOf(drop.copy(access = FolderAccess.READ))
        rule.onNodeWithText(tr(R.string.drop_files)).assertIsDisplayed().performClick()
        waitFor(tr(R.string.confirmed_count, 0, 1, tr(R.string.refresh_share_route)))
        rule.onNodeWithText(tr(R.string.done)).assertIsDisplayed().performClick()
        assertEquals(listOf(0 to "", 0 to ""), calls.toList())
        assertEquals(0, confirmed)
    }

    @Test fun interruptedBatchRetiresOnlyTheConfirmedTrayItem() {
        val store = TrayStore.get(app)
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 100000, 90000, 90000)
        val items = runBlocking {
            store.add(List(2) { SendSource.Text(body) }, {}) { _, _ -> }
            checkNotNull(store.items().first())
        }
        val sources = store.sources(items)
        val send = FolderSend(peer, sources, sources.map { it.review(app.contentResolver) })
        val visible = mutableStateOf(true)
        var confirmed = -1
        rule.setContent { if (visible.value) BridgeTheme { FolderSendDialog(send) { confirmed = it } } }
        waitFor(drop.name)
        rule.onNodeWithText(drop.name).performClick()
        rule.onNodeWithText(tr(R.string.drop_files)).performClick()
        waitFor(tr(R.string.done))
        val result = FolderUploads.results.value.single()
        rule.runOnIdle { visible.value = false }
        rule.runOnIdle { visible.value = true }
        rule.onNodeWithText(result.label.render()).assertIsDisplayed()
        assertEquals(1, send.transfer?.state?.value?.confirmed)
        rule.onNodeWithText(tr(R.string.done)).performClick()
        assertTrue(FolderUploads.results.value.isEmpty())
        assertEquals(1, confirmed)
        assertEquals(items.drop(1), runBlocking { store.items().first() })
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun navigatingKeepsTheUploadButtonStableButBlocksStaleTargets() {
        val text = SendSource.Text(body)
        val send = FolderSend(peer, listOf(text), listOf(text.metadata))
        val pending = CompletableDeferred<FolderPage>()
        rule.setContent {
            BridgeTheme {
                FolderSendDialog(send, read = { id, _, _ ->
                    when (id) {
                        "" -> FolderPage("LAN", listOf(root))
                        root.id -> FolderPage("LAN", listOf(child))
                        else -> pending.await()
                    }
                }) {}
            }
        }
        rule.onNodeWithText(root.name).performClick()
        val action = rule.onNodeWithText(tr(R.string.send_folder_here))
        val bounds = action.assertIsEnabled().fetchSemanticsNode().boundsInRoot
        fun button(): Bitmap {
            assertEquals(bounds, action.fetchSemanticsNode().boundsInRoot)
            val image = rule.runOnIdle {
                ShadowDialog.getShownDialogs().last { it.isShowing }.window!!.decorView.drawToBitmap()
            }
            return Bitmap.createBitmap(image, bounds.left.toInt(), bounds.top.toInt(), bounds.width.toInt(), bounds.height.toInt())
        }
        val before = button()
        rule.mainClock.autoAdvance = false
        rule.onNodeWithText(child.name).performClick()
        repeat(5) {
            rule.mainClock.advanceTimeByFrame()
            assertTrue("upload button flashed at frame $it", before.sameAs(button()))
        }
        rule.mainClock.autoAdvance = true
        rule.mainClock.advanceTimeBy(350)
        action.assertIsNotEnabled().performTouchInput { click() }
        assertTrue(before.sameAs(button()))
        rule.runOnIdle { pending.completeExceptionally(FolderError(msg(R.string.shared_read_failed))) }
        rule.onNodeWithText(tr(R.string.retry)).assertExists()
        action.assertIsNotEnabled()
        assertFalse(before.sameAs(button()))
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        action.assertIsEnabled()
        assertTrue(before.sameAs(button()))
        assertTrue(calls.isEmpty())
    }

    @Test fun leavingUploadScreenKeepsTheTransferAndProgressUntilReceipt() {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
        val manager = app.getSystemService(NotificationManager::class.java)
        fun notice() = manager.activeNotifications.singleOrNull { it.notification.channelId == SENDING }?.notification
        val visible = mutableStateOf(true)
        val gate = CompletableDeferred<Unit>()
        val text = SendSource.Text(body)
        val send = FolderSend(peer, listOf(text), listOf(text.metadata))
        var reads = 0
        rule.setContent {
            if (visible.value) BridgeTheme {
                FolderSendDialog(send, read = { _, _, _ ->
                    if (++reads > 1) gate.await()
                    FolderPage("Tailscale", listOf(drop))
                }) {}
            }
        }
        rule.onNodeWithText(drop.name).performClick()
        rule.onNodeWithText(tr(R.string.drop_files)).performClick()
        rule.onNodeWithText(tr(R.string.stop_upload)).assertExists()
        rule.runOnIdle { visible.value = false }
        rule.waitForIdle()
        try {
            assertTrue(notice()?.extras?.getBoolean(Notification.EXTRA_PROGRESS_INDETERMINATE) == true)
        } finally { rule.runOnIdle { gate.complete(Unit) } }
        rule.waitUntil(5000) { rule.runOnIdle { FolderUploads.active.value.isEmpty() } }
        assertEquals(tr(R.string.saved_as, "Saved.txt"), notice()?.extras?.getCharSequence(Notification.EXTRA_TEXT)?.toString())
        assertEquals(listOf(PUT_FILE to drop.id), calls.toList())
        assertEquals(0, notice()!!.flags and Notification.FLAG_ONGOING_EVENT)
    }

    @Test fun progressReportsBytesAndWaitsForTheRemoteReceipt() {
        rule.setContent { BridgeTheme { UploadPanel() } }
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
        val manager = app.getSystemService(NotificationManager::class.java)
        val text = SendSource.Text(body)
        holdReceipt = true
        val task = rule.runOnIdle { FolderUploads.start(peer, drop.id, listOf(FolderUpload(app, text, text.metadata))) }
        try {
            rule.waitUntil(5000) { sent.count == 0L }
            shadowOf(android.os.Looper.getMainLooper()).idleFor(1100, TimeUnit.MILLISECONDS)
            val notice = manager.activeNotifications.single { it.tag == task.id }.notification
            assertEquals(100, notice.extras.getInt(Notification.EXTRA_PROGRESS_MAX))
            assertEquals(99, notice.extras.getInt(Notification.EXTRA_PROGRESS))
            assertEquals(tr(R.string.waiting_confirmation), notice.extras.getCharSequence(Notification.EXTRA_TEXT).toString())
            assertEquals(0, task.state.value.confirmed)
            assertFalse(task.state.value.finished)
        } finally {
            receipt.countDown()
            rule.waitUntil(5000) { rule.runOnIdle { task.state.value.finished } }
        }
        assertEquals(1, task.state.value.confirmed)
    }

    @Test fun documentAccessOutlastsShorterUploadsWithoutNotificationAccess() {
        rule.setContent { BridgeTheme { UploadPanel() } }
        shadowOf(app).denyPermissions(Manifest.permission.POST_NOTIFICATIONS)
        val source = SendSource.Document(android.net.Uri.parse("content://example.documents/report"))
        val batch = listOf(FolderUpload(app, source, FileMetadata("Report.txt", 12)))
        val service = org.robolectric.Robolectric.buildService(ShareReadAccess::class.java).create()
        fun start(index: Int) = rule.runOnIdle {
            val task = FolderUploads.start(peer, drop.id, batch) { awaitCancellation() }
            val request = shadowOf(app).nextStartedService
            assertEquals(ShareReadAccess::class.java.name, request.component?.className)
            assertEquals(source.uri, request.clipData!!.getItemAt(0).uri)
            assertEquals(task.id, request.getStringExtra("batch"))
            service.get().onStartCommand(request, 0, index)
            task
        }
        try {
            val first = start(1)
            val second = start(2)
            rule.runOnIdle { second.cancel() }
            rule.waitForIdle()
            assertFalse(shadowOf(service.get()).isStoppedBySelf)
            assertFalse(first.state.value.finished)
            rule.onNodeWithText(tr(R.string.stop_upload)).assertIsDisplayed()
            assertFalse(app.getSystemService(NotificationManager::class.java).activeNotifications.any { it.tag == first.id })
            rule.runOnIdle { first.cancel() }
            rule.waitForIdle()
            assertTrue(shadowOf(service.get()).isStoppedBySelf)
        } finally { service.destroy() }
    }

    @Test fun notificationStopTargetsOnlyItsOwnUploadAndServiceStopCancelsTheRest() {
        rule.setContent { BridgeTheme { UploadPanel() } }
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
        val manager = app.getSystemService(NotificationManager::class.java)
        val text = SendSource.Text(body)
        val batch = listOf(FolderUpload(app, text, text.metadata))
        fun start() = rule.runOnIdle { FolderUploads.start(peer, drop.id, batch) { awaitCancellation() } }
        val first = start()
        val second = start()
        val notice = manager.activeNotifications.single { it.tag == first.id }.notification
        val stop = notice.actions.single().actionIntent
        rule.runOnIdle { Startup().onReceive(app, shadowOf(stop).savedIntent) }
        rule.waitForIdle()
        assertTrue(first.state.value.finished)
        assertFalse(second.state.value.finished)
        assertEquals(listOf(second), FolderUploads.active.value)
        rule.runOnIdle { Bridge.stopped() }
        rule.waitForIdle()
        assertTrue(second.state.value.finished)
        assertTrue(FolderUploads.active.value.isEmpty())
        assertTrue(calls.isEmpty())
    }

    @Test fun cancellationDuringPermissionCheckReturnsToDraftWithoutUploading() {
        val text = SendSource.Text(body)
        val send = FolderSend(peer, listOf(text), listOf(text.metadata))
        var confirmed = -1
        var reads = 0
        rule.setContent {
            BridgeTheme {
                FolderSendDialog(send, read = { _, _, _ ->
                    if (++reads > 1) awaitCancellation()
                    FolderPage("LAN", listOf(drop))
                }) { confirmed = it }
            }
        }
        rule.onNodeWithText(drop.name).performClick()
        rule.onNodeWithText(tr(R.string.drop_files)).performClick()
        rule.onNodeWithText(tr(R.string.stop_upload)).performClick()
        rule.onNodeWithText(tr(R.string.stop_transfer)).performClick()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        assertEquals(0, confirmed)
        assertTrue(calls.isEmpty())
    }

    @Test @Config(qualifiers = "en-rUS-w360dp-h620dp-mdpi")
    fun returningFromRemoteFolderRestoresHomeScrollWithFavorites() {
        val places = checkNotNull(FolderPlaces.open(app, peer, root))
        repeat(3) { places.add(FolderPlace(root.id, "/Album $it")) }
        val session = FolderSession(app)
        val state = Bridge.state.value
        val devices = state.pairedStatuses(listOf(peer), emptySet())
        rule.setContent { BridgeTheme { Column { FolderWorkspace(state, devices, session, {}, {}) } } }
        waitFor("Album 2")
        val row = rule.onNodeWithText(root.name)
        rule.runOnIdle { session.scroll.requestScrollToItem(0, 140) }
        waitFor(root.name)
        row.performScrollTo()
        val top = row.assertIsDisplayed().fetchSemanticsNode().boundsInRoot.top
        assertTrue(session.scroll.firstVisibleItemScrollOffset > 0)
        row.performClick()
        waitFor(file.name)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        waitFor("Album 2")
        assertEquals(top, row.fetchSemanticsNode().boundsInRoot.top)
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun favoritesStayHiddenUntilVerifiedAndDisappearOnRevocationEvenInTheFullList() {
        val places = checkNotNull(FolderPlaces.open(app, peer, root))
        repeat(4) { places.add(FolderPlace(root.id, "/Album $it")) }
        val session = FolderSession(app)
        val state = Bridge.state.value
        val devices = state.pairedStatuses(listOf(peer), emptySet())
        val firstRead = kotlinx.coroutines.CompletableDeferred<Unit>()
        rule.setContent {
            BridgeTheme {
                Column {
                    FolderWorkspace(state, devices, session, {}, {}, read = {
                        firstRead.await()
                        FolderPage("Tailscale", roots)
                    })
                }
            }
        }
        rule.onNodeWithText("Album 3").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.all_favorites)).assertDoesNotExist()
        val checking = rule.onNodeWithContentDescription(tr(R.string.rechecking_access))
        checking.assertIsDisplayed()
        val local = rule.onNodeWithText(tr(R.string.local_folders))
        val top = local.fetchSemanticsNode().boundsInRoot.top
        rule.runOnIdle { firstRead.complete(Unit) }
        rule.onNodeWithText("Album 3").assertIsDisplayed()
        checking.assertDoesNotExist()
        assertEquals(top, local.fetchSemanticsNode().boundsInRoot.top)
        rule.onNodeWithText("Album 0").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.all_favorites)).performClick()
        rule.onNodeWithText("Album 0").assertIsDisplayed()
        roots = listOf(root.copy(id = "newgrant"))
        rule.mainClock.advanceTimeBy(FOLDER_ACCESS_CHECK_MS + 100)
        rule.onNodeWithText("Album 0").assertDoesNotExist()
        rule.onNodeWithText("Album 3").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.all_favorites)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.folder_favorites)).assertDoesNotExist()
        checking.assertDoesNotExist()
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Config(qualifiers = "zh-rCN-w360dp-h800dp-night-mdpi", fontScale = 1f)
    fun verifiedFavoriteStaysUsableWhileAnotherDeviceIsStillBeingChecked() {
        Computers.savePair(app, "desk", "Desk", false, InetAddress.getLoopbackAddress(), null, true)
        try {
            val desk = Computers.all.value.single { it.pin == "desk" }
            checkNotNull(FolderPlaces.open(app, peer, root)).add(FolderPlace(root.id, "/Design"))
            checkNotNull(FolderPlaces.open(app, desk, root)).add(FolderPlace(root.id, "/Notes.txt", 10, 42))
            val state = Bridge.state.value
            val devices = state.pairedStatuses(listOf(peer, desk), setOf(desk.pin))
            val session = FolderSession(app)
            val gate = CompletableDeferred<Unit>()
            rule.setContent { BridgeTheme { Column {
                FolderWorkspace(state, devices, session, {}, {}, read = {
                    if (it == desk) gate.await()
                    FolderPage(if (it == desk) "LAN" else "Tailscale", listOf(root))
                })
            } } }
            val checking = rule.onNodeWithContentDescription(tr(R.string.rechecking_access))
            val first = rule.onNodeWithText(child.name).assertHasClickAction().fetchSemanticsNode().boundsInRoot
            val pending = checking.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val local = rule.onNodeWithText(tr(R.string.local_folders))
            val top = local.fetchSemanticsNode().boundsInRoot.top
            assertTrue(first.bottom <= pending.top && pending.bottom <= top)
            rule.onNodeWithText(file.name).assertDoesNotExist()
            rule.runOnIdle { gate.complete(Unit) }
            checking.assertDoesNotExist()
            rule.onNodeWithText(file.name).assertHasClickAction()
            assertEquals(first, rule.onNodeWithText(child.name).fetchSemanticsNode().boundsInRoot)
            assertEquals(top, local.fetchSemanticsNode().boundsInRoot.top)
        } finally { Computers.remove(app, "desk") }
    }

    @Test fun favoritesShowOnlyPermittedEntriesAboveLocalFoldersAndReopenWithFreshHandles() {
        val places = checkNotNull(FolderPlaces.open(app, peer, root))
        places.add(FolderPlace(root.id, "/Design"))
        val session = FolderSession(app)
        val state = Bridge.state.value
        val devices = state.pairedStatuses(listOf(peer), emptySet())
        rule.setContent { BridgeTheme { Column { FolderWorkspace(state, devices, session, {}, {}) } } }
        waitFor(child.name)
        val row = rule.onNode(hasText(child.name) and hasText(tr(R.string.detail_pair, peer.name, root.name)))
        assertTrue(row.fetchSemanticsNode().boundsInRoot.bottom <=
            rule.onNodeWithText(tr(R.string.local_folders)).fetchSemanticsNode().boundsInRoot.top)
        row.performTouchInput { longClick() }
        rule.onNodeWithText(tr(R.string.folder_details)).assertIsDisplayed()
        assertFalse(calls.contains(0 to child.id))
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        row.performClick()
        waitFor(file.name)
        assertTrue(calls.contains(0 to child.id))
        roots = listOf(root.copy(access = FolderAccess.DROP))
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.exit_shared_folder)).performClick()
        waitFor(tr(R.string.drop_only))
        rule.onNodeWithText(tr(R.string.folder_favorites)).assertDoesNotExist()
        rule.onNodeWithText(child.name).assertDoesNotExist()
    }

    @Test fun stoppedFolderUploadRecordsIncompleteSendInHistory() {
        val history = TransferHistory.get(app)
        val text = SendSource.Text(body)
        val batch = listOf(FolderUpload(app, text, FileMetadata("UploadReport.txt", text.metadata.size)))
        val task = rule.runOnIdle { FolderUploads.start(peer, drop.id, batch) { awaitCancellation() } }
        try {
            rule.runOnIdle { task.cancel() }
            rule.waitUntil(5000) { rule.runOnIdle { task.state.value.finished } }
            rule.waitUntil(5000) {
                kotlinx.coroutines.runBlocking {
                    history.incomplete().first().orEmpty().any { it.queueId == task.id }
                }
            }
            val saved = kotlinx.coroutines.runBlocking {
                history.incomplete().first().orEmpty().single { it.queueId == task.id }
            }
            assertEquals(peer.pin, saved.pin)
            assertEquals(peer.name, saved.device)
            assertEquals("UploadReport.txt", saved.name)
            assertEquals(0, saved.confirmed)
            assertEquals(1, saved.total)
            assertTrue(saved.reason.contains(tr(R.string.stopped_verify)))
        } finally {
            FolderUploads.dismiss(task.id)
            history.clearIncomplete(listOf(task.id))
        }
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    fun favoritesFoldPersistentlyAndCanBeRemovedFromCardAndFullSheet() {
        val places = checkNotNull(FolderPlaces.open(app, peer, root))
        repeat(4) { places.add(FolderPlace(root.id, "/Album $it")) }
        var session by mutableStateOf(FolderSession(app))
        var visible by mutableStateOf(true)
        val state = Bridge.state.value
        val devices = state.pairedStatuses(listOf(peer), emptySet())
        rule.setContent {
            BridgeTheme {
                if (visible) Column { FolderWorkspace(state, devices, session, {}, {}) }
            }
        }
        waitFor("Album 3")
        val rowBottom = rule.onNodeWithText("Album 1").assertIsDisplayed().fetchSemanticsNode().boundsInRoot.bottom
        val footerBounds = rule.onNodeWithText(tr(R.string.all_favorites)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val localTop = rule.onNodeWithText(tr(R.string.local_folders)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot.top
        assertTrue("footer $footerBounds should sit between row bottom $rowBottom and local top $localTop",
            rowBottom <= footerBounds.top && footerBounds.bottom <= localTop)

        rule.onNodeWithText(tr(R.string.folder_favorites)).performClick()
        rule.onNodeWithText("Album 3").assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.all_favorites)).assertDoesNotExist()
        val collapsedLocalTop = rule.onNodeWithText(tr(R.string.local_folders)).fetchSemanticsNode().boundsInRoot.top
        assertTrue(collapsedLocalTop < localTop)

        rule.runOnIdle {
            visible = false
            session = FolderSession(app)
        }
        rule.waitForIdle()
        assertFalse(session.favoritesExpanded)
        rule.runOnIdle { visible = true }
        rule.onNodeWithText(tr(R.string.folder_favorites)).assertIsDisplayed()
        rule.onNodeWithText("Album 3").assertDoesNotExist()
        assertEquals(collapsedLocalTop, rule.onNodeWithText(tr(R.string.local_folders)).fetchSemanticsNode().boundsInRoot.top)

        rule.onNodeWithText(tr(R.string.folder_favorites)).performClick()
        waitFor("Album 3")
        assertTrue(session.favoritesExpanded)

        rule.onNodeWithContentDescription(tr(R.string.more_actions, "Album 3")).performClick()
        rule.onNodeWithText(tr(R.string.folder_details)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.remove_folder_favorite)).performClick()
        rule.onNodeWithText("Album 3").assertDoesNotExist()
        rule.onNodeWithText("Album 0").assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.all_favorites)).assertDoesNotExist()
        assertEquals(listOf("/Album 2", "/Album 1", "/Album 0"),
            checkNotNull(FolderPlaces.open(app, peer, root)).favorites.map { it.path })

        rule.runOnIdle { checkNotNull(FolderPlaces.open(app, peer, root)).add(FolderPlace(root.id, "/Album 4")) }
        waitFor("Album 4")
        rule.onNodeWithText(tr(R.string.all_favorites)).assertIsDisplayed().performClick()
        val sheet = hasAnyAncestor(isDialog())
        rule.onNode(sheet and hasText("Album 0")).assertIsDisplayed()
        rule.onNode(sheet and hasContentDescription(tr(R.string.remove_named, "Album 4"))).performClick()
        rule.onNodeWithText("Album 4").assertDoesNotExist()
        rule.onNode(sheet and hasText("Album 0")).assertIsDisplayed()
        for (name in listOf("Album 2", "Album 1", "Album 0")) {
            rule.onNode(sheet and hasContentDescription(tr(R.string.remove_named, name))).performClick()
        }
        rule.onNodeWithText(tr(R.string.folder_favorites)).assertDoesNotExist()
        assertTrue(checkNotNull(FolderPlaces.open(app, peer, root)).favorites.isEmpty())
    }

    @Test @GraphicsMode(GraphicsMode.Mode.NATIVE)
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.3f)
    fun favoritesHeaderFooterAndMoreActionFitNarrowScreensInBothLocales() {
        val places = checkNotNull(FolderPlaces.open(app, peer, root))
        repeat(4) { places.add(FolderPlace(root.id, "/Quarterly Project Notes $it")) }
        val session = FolderSession(app)
        val state = Bridge.state.value
        val devices = state.pairedStatuses(listOf(peer), emptySet())
        rule.setContent { BridgeTheme { Column { FolderWorkspace(state, devices, session, {}, {}) } } }
        waitFor("Quarterly Project Notes 3")
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.select(app, language) }
            val header = rule.onNodeWithText(tr(R.string.folder_favorites), useUnmergedTree = true)
            val headerLayout = mutableListOf<TextLayoutResult>()
            header.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(headerLayout) }
            val text = headerLayout.single()
            val headerSize = header.fetchSemanticsNode().size
            assertEquals("$language header lines", 1, text.lineCount)
            assertFalse("$language header ellipsized", text.isLineEllipsized(0))
            assertTrue("$language header width", text.multiParagraph.intrinsics.maxIntrinsicWidth <= headerSize.width + 1.5f)
            assertTrue("$language header height", text.getLineBottom(0) <= headerSize.height + 1.5f)
            val more = rule.onNodeWithContentDescription(tr(R.string.more_actions, "Quarterly Project Notes 3"))
                .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val label = rule.onNodeWithText("Quarterly Project Notes 3", useUnmergedTree = true)
                .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue("$language more target $more", more.width >= 48 && more.height >= 48 && more.right <= 320)
            assertTrue("$language label $label overlaps $more", label.right <= more.left)
            val footer = rule.onNodeWithText(tr(R.string.all_favorites)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val local = rule.onNodeWithText(tr(R.string.local_folders)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue("$language footer $footer", footer.left >= 0 && footer.right <= 320 && footer.height >= 48)
            assertTrue("$language footer $footer should sit above local $local", footer.bottom <= local.top)
        }
    }
}
