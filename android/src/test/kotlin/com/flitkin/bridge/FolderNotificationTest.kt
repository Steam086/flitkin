package com.flitkin.bridge

import android.app.Application
import android.content.Intent
import android.os.Looper
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.InetAddress
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FolderNotificationTest {
    @get:Rule val rule = createEmptyComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desktop", "测试电脑")
    private val root = FolderItem("root", "资料目录", -1, 0)
    private val file = FolderItem("report", "report.txt", 7, 1)

    @Before fun start() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.withControls(setOf(peer.pin)) }
    }

    @After fun stop() {
        FolderDownloads.tasks.value.forEach {
            FolderDownloads.stop(it.id)
            FolderDownloads.dismiss(it.id)
        }
        inboxFeedback.notice.value?.let { inboxFeedback.dismiss(it) }
        inboxFeedback.read()
        Bridge.stopped()
        Computers.remove(app, peer.pin)
    }

    private fun channel(reply: ByteArray?, target: Computer = peer, receive: (FolderCall) -> Boolean = { false },
                        interact: () -> Unit) {
        val offered = CountDownLatch(1)
        val closed = CountDownLatch(1)
        val socket = object : BatchSocket(CAP_BATCH or CAP_TREE) {
            override fun getOutputStream() = object : OutputStream() {
                override fun write(b: Int) = error("Expected a complete frame")
                override fun write(b: ByteArray) {
                    assertArrayEquals(byteArrayOf(19, 0, 1, 3), b)
                    offered.countDown()
                }
            }
            override fun close() {
                super.close()
                closed.countDown()
                offered.countDown()
            }
        }
        val response = if (reply == null) ByteArray(0) else byteArrayOf(20, 0, 1, 3) + reply
        val input = object : ByteArrayInputStream(response) {
            override fun read(): Int {
                check(offered.await(15, TimeUnit.SECONDS))
                if (reply == null) check(closed.await(15, TimeUnit.SECONDS))
                return super.read()
            }
        }
        val power = PowerPolicy(app, RunMode.RESIDENT)
        val worker = CompletableFuture.runAsync {
            check(Computers.sessions.attach(socket, target.pin) { true })
            try {
                Outbox.listen(app, socket, target.pin, DataInputStream(input),
                    DataOutputStream(ByteArrayOutputStream()), power, mobile = false, quiet = true, receive = receive)
            } finally { Computers.sessions.detach(socket) }
        }
        try {
            rule.waitUntil(3000) { target.pin in Outbox.ready.value || offered.count == 0L }
            interact()
            rule.waitUntil(5000) { if (reply == null) socket.isClosed else worker.isDone }
        } finally {
            socket.close()
            worker.get(3, TimeUnit.SECONDS)
            power.stop()
        }
    }

    private fun listing(item: FolderItem, target: Computer = peer, open: () -> Unit) {
        val reply = ByteArrayOutputStream()
        DataOutputStream(reply).apply {
            writeByte(2)
            writeByte(1)
            writeByte(0)
            for (value in listOf(item.id, item.name)) {
                val bytes = value.encodeToByteArray()
                writeByte(bytes.size)
                write(bytes)
            }
            writeLong(item.size)
            writeLong(item.modified)
            if (item.directory) writeByte(item.access.code)
        }
        channel(reply.toByteArray(), target) {
            open()
            rule.waitUntil(5000) { rule.onAllNodesWithText(item.name).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(item.name).assertIsDisplayed()
        }
    }

    @Test fun busyFindChildReportsTheTemporaryProblemWithoutInvalidatingTheDirectory() {
        channel(byteArrayOf(RECEIVER_BUSY.toByte())) {
            val error = assertThrows(FolderError::class.java) {
                runBlocking { FolderCall(peer, root.id, find = file.name).run() }
            }
            assertEquals("目录服务正忙", error.message)
            assertFalse(error.invalidated)
        }
    }

    @Test fun filesKeepTheOnlineComputerFirstWhileItsInboxRearmsBetweenTabs() {
        val offline = Computer("offline", "Archive")
        Computers.savePair(app, offline.pin, offline.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.updateSession { it.withControls(emptySet()) }
        fun position(device: Computer) = rule.onNodeWithText(device.name, useUnmergedTree = true)
            .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        try {
            channel(null) {
                Robolectric.buildActivity(Main::class.java).setup().use {
                    assertTrue(position(peer).left < position(offline).left)
                    rule.onNodeWithText(tr(R.string.shared)).performClick()
                    rule.waitUntil(3000) { peer.pin in Outbox.folderPeers.value }
                    val before = position(peer)
                    assertTrue(before.top < position(offline).top)
                    rule.onNodeWithText(tr(R.string.devices)).performClick()
                    rule.waitUntil(3000) { peer.pin !in Outbox.folderPeers.value }
                    assertTrue(peer.pin in Outbox.folderPresence.value)
                    assertFalse(peer.pin in Outbox.ready.value)
                    assertTrue(position(peer).left < position(offline).left)
                    rule.onNodeWithContentDescription(tr(R.string.send_to_named, peer.name)).assertDoesNotExist()
                    rule.onNodeWithText(tr(R.string.shared)).performClick()
                    rule.onNodeWithText(tr(R.string.connected_by, tr(R.string.lan))).assertIsDisplayed()
                    rule.onNodeWithText(tr(R.string.offline_manage)).assertIsDisplayed()
                    assertEquals(before, position(peer))
                    assertTrue(position(peer).top < position(offline).top)
                    shadowOf(Looper.getMainLooper()).idleFor(1_100, TimeUnit.MILLISECONDS)
                    assertFalse(peer.pin in Outbox.folderPresence.value)
                    rule.onAllNodesWithText(tr(R.string.offline_manage)).assertCountEquals(2)
                    rule.onNodeWithText(tr(R.string.devices)).performClick()
                    assertTrue(position(offline).left < position(peer).left)
                }
            }
        } finally {
            Computers.remove(app, offline.pin)
        }
    }

    @Test fun aReservedThumbnailChannelIsNotAnExplicitTransfer() {
        channel(null) {
            runBlocking {
                val batch = ThumbnailBatch(listOf(file.copy(id = "FKT1a", name = "a.jpg")), false) { _, _ -> }
                val job = launch(Dispatchers.IO) { FolderCall(peer, root.id, thumbnails = batch).run() }
                withTimeout(3000) { Outbox.folderPeers.first { peer.pin in it } }
                assertFalse(transferInProgress())
                job.cancelAndJoin()
            }
        }
    }

    @Test fun resumedBatchIncludesSavedBytesAndOffsetsWithoutCountingThemInSpeed() {
        val sample = DownloadState("batch", peer.name, file.copy(size = 8192L), 2, 10240L,
            stage = DownloadStage.RECEIVING, saved = 1, savedBytes = 2048L, progress = 4096L,
            offset = 2048L, speed = 1024L)
        assertEquals(60, sample.percent)
        assertTrue(sample.title.contains(tr(R.string.downloading, 2, 2, file.name)))
        assertTrue(sample.status.contains(tr(R.string.percentage, 60)))
        assertTrue(sample.status.contains(tr(R.string.byte_progress, formatShortSize(6144), formatShortSize(10240))))
        assertTrue(sample.status.contains(tr(R.string.resumed_at, formatSize(2048))))
        assertTrue(sample.status.contains(formatSpeed(1024)))
        val checking = sample.copy(stage = DownloadStage.CHECKING, progress = 2048)
        assertEquals(40, checking.percent)
        assertTrue(checking.status.contains(tr(R.string.checking_resume, formatSize(2048))))
        assertFalse(checking.status.contains(formatSpeed(1024)))
        val saving = sample.copy(stage = DownloadStage.SAVING, progress = 8192)
        assertEquals(100, saving.percent)
        assertTrue(saving.status.contains(tr(R.string.verifying)))
        assertFalse(saving.status.contains(formatSpeed(1024)))
    }

    @Test fun downloadsStayInOrderRecheckAccessAndKeepSeparateResults() {
        shadowOf(app).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
        val manager = app.getSystemService(android.app.NotificationManager::class.java)
        fun request(name: String): FolderDownload {
            val item = file.copy(id = "id$name", name = "$name.txt")
            val window = FolderWindow(FolderPage("LAN", listOf(item)))
            return FolderDownload(peer, root.id, FolderOrder(), DownloadSelection(window, mapOf(0 to item)), true, false)
        }
        val first = request("first")
        val second = request("second")
        val skip = request("skip")
        val started = CountDownLatch(1)
        val finish = CountDownLatch(1)
        channel(byteArrayOf(1), receive = { call ->
            val item = first.files.single()
            assertEquals(DownloadSource(peer.pin, root.id, "").key(item), call.downloadKey)
            call.validate(Manifest(null, 1, 0, listOf(FileMetadata(item.name, item.size))))
            call.progress(3L)
            started.countDown()
            check(finish.await(5, TimeUnit.SECONDS))
            call.progress(item.size)
            call.onDownloaded!!.invoke(TransferRecord("content://test/first", item.name, peer.name, item.size, 0))
            true
        }) {
            try {
                assertTrue(FolderDownloads.submit(app, first))
                assertTrue(started.await(5, TimeUnit.SECONDS))
                assertFalse(FolderDownloads.submit(app, request("first")))
                assertTrue(FolderDownloads.submit(app, second))
                assertTrue(FolderDownloads.submit(app, skip))
                val tasks = FolderDownloads.tasks.value
                assertEquals(listOf(first.id, second.id, skip.id), tasks.map { it.id })
                assertEquals(DownloadStage.QUEUED, tasks[1].stage)
                assertEquals(RECEIVED, manager.activeNotifications.single { it.tag == first.id }.notification.channelId)
                FolderDownloads.stop(skip.id)
                rule.waitUntil(3000) { FolderDownloads.tasks.value.single { it.id == skip.id }.finished }
                assertTrue(transferInProgress())
            } finally { finish.countDown() }
        }
        channel(byteArrayOf(0)) {
            rule.waitUntil(3000) { FolderDownloads.tasks.value.all { it.finished } && !transferInProgress() }
        }
        val results = FolderDownloads.tasks.value.associateBy { it.id }
        assertEquals(3, results.size)
        assertEquals(1, results.getValue(first.id).saved)
        assertEquals(first.files.single().size, results.getValue(first.id).done)
        assertTrue(results.getValue(second.id).status.contains(tr(R.string.share_expired_refresh)))
        assertEquals(0, results.getValue(second.id).saved)
        assertEquals(tr(R.string.cancelled), results.getValue(skip.id).status)
        assertTrue(manager.activeNotifications.all { it.notification.flags and android.app.Notification.FLAG_ONGOING_EVENT == 0 })
    }

    @Test fun interruptedBatchNamesTheUnfinishedFileAndOpensOnlyTheSavedPart() {
        val pending = file.copy(id = "second", name = "notes.txt")
        val window = FolderWindow(FolderPage("LAN", listOf(file, pending)))
        val selection = DownloadSelection(window, mapOf(0 to file, 1 to pending))
        val task = FolderDownload(peer, root.id, FolderOrder(), selection, true, false)
        val history = TransferHistory.get(app)
        val receipt = TransferRecord("content://example/report", file.name, peer.name, file.size, 0,
            devicePin = peer.pin, batchId = task.id)
        try {
            Robolectric.buildActivity(Main::class.java).setup().use {
                channel(byteArrayOf(1, 0), receive = { call ->
                    assertEquals(task.id, call.batchId)
                    history.record(receipt)
                    call.onDownloaded!!.invoke(receipt)
                    true
                }) {
                    assertTrue(FolderDownloads.submit(app, task))
                    rule.waitUntil(5000) { FolderDownloads.tasks.value.single().finished }
                }
                val state = FolderDownloads.tasks.value.single()
                assertEquals(1, state.saved)
                assertEquals(pending, state.item)
                assertTrue(state.status.contains(tr(R.string.share_expired_refresh)))
                rule.onNodeWithText(tr(R.string.detail_pair, peer.name, pending.name)).assertIsDisplayed()
                rule.onNodeWithText(tr(R.string.view_batch)).performClick()
                val saved = hasText(file.name) and hasAnyAncestor(isDialog())
                rule.waitUntil(5000) { rule.onAllNodes(saved).fetchSemanticsNodes().isNotEmpty() }
                rule.onNode(saved).assertIsDisplayed()
                rule.onNode(hasText(pending.name) and hasAnyAncestor(isDialog())).assertDoesNotExist()
            }
        } finally {
            history.remove(runBlocking { history.page(HistoryQuery(batch = receipt), 0).first()!!.rows })
        }
    }

    @Test fun aNetworkFailureShowsTheInterruptedFileAndDoesNotClaimUnsavedBytes() {
        val window = FolderWindow(FolderPage("LAN", listOf(file)))
        val task = FolderDownload(peer, root.id, FolderOrder(), DownloadSelection(window, mapOf(0 to file)), true, false)
        channel(byteArrayOf(1), receive = { call ->
            call.progress(file.size)
            throw java.io.EOFException()
        }) {
            assertTrue(FolderDownloads.submit(app, task))
            rule.waitUntil(3000) { FolderDownloads.tasks.value.single().finished }
        }
        val result = FolderDownloads.tasks.value.single()
        assertEquals(0L, result.done)
        assertTrue(result.status.contains(tr(R.string.interrupted_verify)))
        assertTrue(result.status.contains(tr(R.string.restart_file)))
        assertFalse(result.status.contains(tr(R.string.cancelled)))
    }

    @Test fun stoppingServiceCancelsActiveAndWaitingDownloads() {
        val items = listOf(file, file.copy(id = "two", name = "two.txt"))
        val window = FolderWindow(FolderPage("LAN", items))
        items.forEachIndexed { index, item ->
            val selection = DownloadSelection(window, mapOf(index to item))
            assertTrue(FolderDownloads.submit(app, FolderDownload(peer, root.id, FolderOrder(), selection, true, false)))
        }
        rule.waitUntil(3000) { FolderDownloads.tasks.value.first().stage == DownloadStage.CONNECTING }
        assertTrue(transferInProgress())
        Bridge.stopped()
        rule.waitUntil(3000) { FolderDownloads.tasks.value.all { it.finished } }
        assertEquals(2, FolderDownloads.tasks.value.size)
        assertFalse(transferInProgress())
        assertTrue(FolderDownloads.tasks.value.all { it.saved == 0 })
    }

    @Test @Config(qualifiers = "en-rUS-w320dp-h480dp-mdpi", fontScale = 1.6f)
    fun completedTaskLeavesRoomForMoreFilesAndTheirActionsInAShortWindow() {
        Robolectric.buildActivity(Main::class.java).setup().use {
            val folders = tr(R.string.shared)
            listing(root) { rule.onNode(hasText(folders) or hasContentDescription(folders)).performClick() }
            listing(file) { rule.onNodeWithText(root.name).performScrollTo().performClick() }
            channel(byteArrayOf(1), receive = { call ->
                call.onDownloaded!!.invoke(TransferRecord("content://example/report", file.name, peer.name, file.size, 0))
                true
            }) {
                rule.onNode(isToggleable()).performClick()
                rule.onNodeWithText(tr(R.string.download_selection, 1)).performClick()
                rule.waitUntil(5000) { FolderDownloads.tasks.value.singleOrNull()?.finished == true }
            }
            val list = rule.onNodeWithTag("folder-items").assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue("File viewport $list", list.height >= 64f)
            rule.onNode(isToggleable()).assertIsDisplayed().performClick()
            rule.onNodeWithText(tr(R.string.download_selection, 1)).assertIsDisplayed().assertIsEnabled()
            rule.onNodeWithTag("folder-items").assertIsDisplayed()
        }
    }

    @Test @Config(qualifiers = "zh-rCN-w390dp-h844dp-mdpi", fontScale = 1.3f)
    fun leaveFolderBrowseAnotherPeerAndFinishBothDownloadsWhileTheActivityIsStopped() {
        shadowOf(app).grantPermissions(android.Manifest.permission.POST_NOTIFICATIONS)
        app.createBridgeChannels()
        val manager = app.getSystemService(android.app.NotificationManager::class.java)
        val lock = shadowOf(app.getSystemService(android.app.KeyguardManager::class.java))
        val other = Computer("other-computer", "Office")
        val library = root.copy(id = "library", name = "Library")
        val next = file.copy(id = "next", name = "novel.txt")
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        fun save(call: FolderCall, item: FolderItem): Boolean {
            call.validate(Manifest(null, 1, 0, listOf(FileMetadata(item.name, item.size))))
            call.progress(item.size)
            call.onDownloaded!!.invoke(TransferRecord("content://example/" + item.id, item.name,
                call.peer.name, item.size, 0, devicePin = call.peer.pin, downloadKey = call.downloadKey))
            return true
        }
        fun submit() {
            rule.onNode(isToggleable()).performClick()
            rule.onNodeWithText(tr(R.string.download_selection, 1)).assertIsDisplayed().performClick()
        }
        try {
            Robolectric.buildActivity(Main::class.java).setup().use { host ->
                listing(root) { rule.onNodeWithText(tr(R.string.shared)).performClick() }
                listing(file) { rule.onNodeWithText(root.name).performClick() }
                channel(byteArrayOf(1), receive = { call ->
                    started.countDown()
                    check(release.await(25, TimeUnit.SECONDS))
                    save(call, file)
                }) {
                    try {
                        submit()
                        assertTrue(started.await(5, TimeUnit.SECONDS))
                        val first = FolderDownloads.tasks.value.single().id
                        val tap = shadowOf(manager.activeNotifications.single { it.tag == first }.notification.contentIntent).savedIntent
                        assertEquals(SHOW_DOWNLOAD, tap.action)
                        listing(file) {
                            rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
                            rule.onNodeWithText(tr(R.string.refresh)).performClick()
                        }
                        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
                        rule.onNodeWithText(tr(R.string.stop_download_title)).assertDoesNotExist()
                        rule.onNodeWithText(tr(R.string.devices)).performClick()
                        rule.onNodeWithText(tr(R.string.stop_download)).assertIsDisplayed()
                        Computers.savePair(app, other.pin, other.name, false, InetAddress.getLoopbackAddress(), null, true)
                        Bridge.updateSession { it.withControls(setOf(peer.pin, other.pin)) }
                        listing(root) {
                            listing(library, other) { rule.onNodeWithText(tr(R.string.shared)).performClick() }
                        }
                        listing(next, other) { rule.onNodeWithText(library.name).performClick() }
                        submit()
                        val tasks = FolderDownloads.tasks.value
                        assertEquals(first, tasks.first().id)
                        assertEquals(listOf(peer.name, other.name), tasks.map { it.peer })
                        assertEquals(DownloadStage.QUEUED, tasks.last().stage)
                        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
                        rule.onNodeWithText(tr(R.string.download_queue, 2)).assertIsDisplayed()
                        host.pause().stop()
                        lock.setIsDeviceLocked(true)
                        assertFalse(inboxFeedback.foreground)
                    } finally { release.countDown() }
                }
                channel(byteArrayOf(1), other, receive = { save(it, next) }) {
                    runBlocking { withTimeout(5000) { FolderDownloads.tasks.first { rows -> rows.all { it.finished } } } }
                }
                val results = FolderDownloads.tasks.value
                assertEquals(listOf(next.name, file.name), results.map { it.latest?.name })
                assertEquals(2, results.sumOf { it.saved })
                assertEquals(2, manager.activeNotifications.count { it.tag in results.map { row -> row.id } })
                lock.setIsDeviceLocked(false)
                host.restart().start().resume().visible()
                host.newIntent(Intent(app, Main::class.java).setAction(SHOW_DOWNLOAD))
                rule.onNodeWithText(tr(R.string.download_queue, 2)).performClick()
                for (row in results) {
                    val label = tr(R.string.detail_pair, row.peer, row.item.name)
                    rule.onNode(hasText(label) and hasAnyAncestor(isDialog())).performScrollTo().assertIsDisplayed()
                }
            }
        } finally {
            lock.setIsDeviceLocked(false)
            Computers.remove(app, other.pin)
            manager.cancelAll()
        }
    }

    @Test fun notificationReentryCannotDisposeAnActiveBrowserOrExpireItsHiddenReceipts() {
        Robolectric.buildActivity(Main::class.java).setup().use { host ->
            listing(root) { rule.onNodeWithText(tr(R.string.shared)).performClick() }
            listing(file) { rule.onNodeWithText(root.name).performClick() }
            rule.onNode(isToggleable()).performClick()
            val send = Intent(app, Main::class.java).setAction(SHOW_SEND)
            channel(null) {
                rule.onNodeWithText(tr(R.string.download_selection, 1)).performClick()
                rule.waitUntil(3000) { peer.pin in Outbox.folderPeers.value }
                assertTrue(transferInProgress())
                val resident = shadowOf(app.bridgeNotification().contentIntent).savedIntent
                for (intent in listOf(resident, send, send)) {
                    host.newIntent(intent)
                    rule.onNodeWithText(tr(R.string.stop_download)).assertIsDisplayed()
                    assertTrue(transferInProgress())
                }
                val saved = TransferRecord("content://example/other", "other.txt", "其他电脑", 8, 0)
                val notice = InboxNotice(inboxFeedback.nextId(), saved.device, saved.name, 8, 1,
                    done = 8, saved = 1, samples = listOf(saved), finished = true)
                assertTrue(inboxFeedback.finish(notice))
                rule.mainClock.advanceTimeBy(10_000)
                rule.onNodeWithText(tr(R.string.open_file)).assertDoesNotExist()
                assertSame(notice, inboxFeedback.notice.value)
                rule.onNodeWithContentDescription(tr(R.string.search_files)).assertIsEnabled()
                rule.onNodeWithContentDescription(tr(R.string.folder_actions)).assertIsEnabled()
                rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
                rule.onNodeWithTag("folder-items").assertDoesNotExist()
                rule.onNodeWithText(tr(R.string.stop_download_title)).assertDoesNotExist()
                assertTrue(transferInProgress())
                rule.onNodeWithText(tr(R.string.stop_download)).performClick()
                rule.onNodeWithText(tr(R.string.continue_transfer)).performClick()
                assertTrue(transferInProgress())
                rule.onNodeWithText(tr(R.string.stop_download)).performClick()
                rule.onNodeWithText(tr(R.string.stop_transfer)).performClick()
            }
            rule.waitUntil(3000) { !transferInProgress() }
            rule.mainClock.advanceTimeBy(600)
            rule.onNodeWithText(tr(R.string.open_file)).assertIsDisplayed()
            rule.onNodeWithText("other.txt").assertIsDisplayed()
            rule.onNodeWithContentDescription(tr(R.string.close_incoming)).performClick()
            rule.onNode(hasText(tr(R.string.shared)) and isSelectable()).assertIsSelected()
            host.newIntent(send)
            rule.onNodeWithText(tr(R.string.devices)).assertIsSelected()
        }
    }
}
