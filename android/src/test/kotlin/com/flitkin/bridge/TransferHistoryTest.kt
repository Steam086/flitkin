package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import androidx.test.core.app.ApplicationProvider
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import java.io.*
import java.time.*
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class TransferHistoryTest {
    @Test fun publicStorageBaselines() {
        val app = ApplicationProvider.getApplicationContext<Context>()
        val history = TransferHistory.get(app).readableDatabase
        val tray = TrayStore.get(app)
        val db = tray.readableDatabase
        assertEquals(8, history.version)
        assertEquals(1, db.version)
        fun columns(database: SQLiteDatabase, table: String) =
            database.rawQuery("SELECT * FROM $table LIMIT 0", null).use { it.columnNames.toList() }
        assertEquals(listOf("id", "uri", "name", "device", "size", "received_at", "sent", "digest", "device_pin",
            "elapsed_ms", "route", "batch_id", "one_shot", "download_key"), columns(history, "received"))
        assertEquals(listOf("queue_id", "attempt", "device_pin", "device", "name", "confirmed", "total",
            "reason", "updated"), columns(history, "incomplete_sends"))
        assertEquals(listOf("id", "name", "size", "uri", "preview", "ready"), columns(db, "tray"))
        assertThrows(android.database.sqlite.SQLiteException::class.java) { tray.onUpgrade(db, 1, 2) }
        assertEquals(1, db.version)
    }

    @Test fun unsupportedHistoryIsNotRewritten() {
        val history = TransferHistory.get(ApplicationProvider.getApplicationContext<Context>())
        SQLiteDatabase.create(null as SQLiteDatabase.CursorFactory?).use { db ->
            db.execSQL("CREATE TABLE received (id INTEGER PRIMARY KEY, device TEXT NOT NULL)")
            db.execSQL("INSERT INTO received VALUES(1,'existing')")
            assertThrows(android.database.sqlite.SQLiteException::class.java) { history.onUpgrade(db, 7, 8) }
            db.rawQuery("SELECT * FROM received", null).use {
                assertArrayEquals(arrayOf("id", "device"), it.columnNames)
                assertTrue(it.moveToFirst())
                assertEquals("existing", it.getString(1))
            }
        }
    }

    @Test fun downloadVersionsAreSpecificToDeviceSharePathAndRemoteRevision() {
        val source = DownloadSource("laptop", "share", "/Photos")
        val item = FolderItem("old", "Ocean.jpg", 1024, 1234)
        val key = checkNotNull(source.key(item))
        assertEquals(key, source.key(item.copy(id = "new")))
        assertNull(source.key(item.copy(modified = 0)))
        assertNull(source.key(item.copy(size = -1)))
        assertNotEquals(key, source.key(item.copy(name = "Ocean 2.jpg")))
        assertNotEquals(key, source.key(item.copy(size = 1025)))
        assertNotEquals(key, source.key(item.copy(modified = 1235)))
        assertNotEquals(key, source.copy(pin = "phone").key(item))
        assertNotEquals(key, source.copy(share = "other").key(item))
        assertNotEquals(key, source.copy(path = "/other").key(item))
    }

    @Test fun oneShotFilterAndRecentBatchesNeverMergeWithNamedPeers() = runBlocking {
        val history = TransferHistory.get(ApplicationProvider.getApplicationContext<Context>())
        assertEquals(8, history.readableDatabase.version)
        val row = TransferRecord("", "a", "same", 10, 100, batchId = "session")
        val shot = row.copy(oneShot = true)
        history.remove(history.files().first().orEmpty())
        try {
            history.recordAll(listOf(row, row.copy(devicePin = "pin"), shot, shot.copy(device = "other"),
                shot.copy(sent = true)))
            val devices = historyDevices(history.devices().first()!!)
            assertEquals("临时传输", devices["oneshot"])
            assertEquals(setOf("oneshot", "name:same", "pin"), devices.keys)
            assertEquals(3, history.page(HistoryQuery(device = "oneshot"), 0).first()!!.range.count)
            assertEquals(1, history.page(HistoryQuery(1, "oneshot"), 0).first()!!.range.count)
            assertEquals(1, history.page(HistoryQuery(device = "name:same"), 0).first()!!.range.count)
            assertEquals(2, history.page(HistoryQuery(batch = shot), 0).first()!!.range.count)
            val recent = history.recent().first()!!.single { it.count > 1 }
            assertEquals(20L, recent.totalSize)
            assertTrue(recent.latest.oneShot)
            assertNull(recent.latest.devicePin)
        } finally { history.remove(history.files().first().orEmpty()) }
    }

    @Test fun listTimesUseLocalCalendarDaysAndKeepTheYearForOlderRecords() {
        val time = ZonedDateTime.parse("2026-12-18T22:47:00+08:00")
        val date = time.toLocalDate()
        assertEquals("22:47", transferTimeLabel(time, date))
        assertEquals("昨天 22:47", transferTimeLabel(time, date.plusDays(1)))
        assertEquals("12-18 22:47", transferTimeLabel(time, date.plusDays(2)))
        assertEquals("2026-12-31 22:47", transferTimeLabel(time.withDayOfMonth(31), LocalDate.of(2027, 1, 1)))
    }

    @Test fun homePreviewKeepsTimeForTodayAndYesterdayAndDatesForOlderFiles() {
        val time = ZonedDateTime.parse("2026-12-18T22:47:00+08:00")
        val date = time.toLocalDate()
        fun preview(days: Long) = transferTimeLabel(time, date.plusDays(days), compact = true)
        assertEquals("22:47", preview(0))
        assertEquals("昨天 22:47", preview(1))
        assertEquals("12-18", preview(2))
        assertEquals("2026-12-18", preview(400))
    }

    @Test fun historyEntryAndTabsKeepDirectionSeparateFromDevice() {
        val received = TransferRecord("content://test/1", "会议纪要.pdf", "电脑", 42, 1, id = 1, devicePin = "a")
        val sent = received.copy(name = "项目素材.mov", sent = true, id = 2)
        val other = received.copy(id = 3, devicePin = "b")
        val files = listOf(received, sent, other)
        assertEquals(listOf(received, other), files.filter { HistoryFilter.Received.matches(it, null) })
        assertEquals(listOf(sent), files.filter { HistoryFilter.Sent.matches(it, "a") })
        assertEquals(listOf(received, sent), files.filter { HistoryFilter.All.matches(it, "a") })
        assertTrue(files.none { HistoryFilter.Sent.matches(it, "b") })
    }

    @Test fun onlyAnAvailableReceiptOpensAndSelectionAlwaysWins() {
        val received = TransferRecord("content://test/1", "会议纪要.pdf", "电脑", 42, 1, id = 1)
        val sent = received.copy(name = "项目素材.mov", sent = true, id = 2)
        assertEquals(HistoryRowAction.Open, received.rowAction(selecting = false, missing = false))
        assertEquals(HistoryRowAction.Details, received.rowAction(selecting = false, missing = true))
        assertEquals(HistoryRowAction.Details, sent.rowAction(selecting = false, missing = false))
        for (row in listOf(received, sent)) for (missing in listOf(true, false)) {
            assertEquals(HistoryRowAction.Select, row.rowAction(selecting = true, missing = missing))
        }
    }

    @Test fun deviceFilterCombinesDirectionWithIdentityAndKeepsLegacyRecordsSeparate() {
        val a = TransferRecord("", "a.txt", "电脑", 20, 30, id = 4, sent = true, devicePin = "a".repeat(64))
        val b = a.copy(id = 3, devicePin = "b".repeat(64))
        val oldName = a.copy(id = 2, device = "原名", sent = false)
        val legacy = a.copy(id = 1, devicePin = null)
        val rows = listOf(a, b, oldName, legacy)
        val devices = historyDevices(rows)
        assertEquals(listOf("电脑 · aaaaaaaa", "电脑 · bbbbbbbb", "电脑 · 旧记录"), devices.values.toList())
        assertEquals(listOf(a, oldName), rows.filter { it.matches(0, a.deviceKey) })
        assertEquals(listOf(oldName), rows.filter { it.matches(2, a.deviceKey) })
        assertEquals(listOf(a, b, legacy), rows.filter { it.matches(1, null) })
        assertEquals(listOf(legacy), rows.filter { it.matches(0, legacy.deviceKey) })
        assertEquals(listOf("电脑"), historyDevices(listOf(legacy, legacy.copy(id = 5))).values.toList())
    }

    @Test fun selectionUsesRowsAndFreezesTheConfirmedBatch() {
        val a = TransferRecord("", "same.txt", "电脑", 10, 42, id = 1, sent = true)
        val b = a.copy(id = 2)
        val incoming = a.copy(id = 3, sent = false, uri = "content://test/3")
        val selection = HistorySelection()
        selection.toggle(b)
        assertTrue(b in selection)
        assertFalse(a in selection)
        selection.toggleAll(listOf(a, b))
        val batch = selection.snapshot()
        selection.refresh(listOf(incoming, b, a))
        assertEquals(2, selection.size)
        assertFalse(incoming in selection)
        selection.toggle(a)
        selection.refresh(listOf(incoming, b.copy(completedAt = 43)))
        assertEquals(0, selection.size)
        assertEquals(setOf(a, b), batch.toSet())
    }

    @Test fun clearingAllAndUncheckingLastExitSelection() {
        val a = TransferRecord("content://test/1", "a.txt", "电脑", 10, 42, id = 1)
        val files = listOf(a, a.copy(id = 2))
        val selection = HistorySelection()
        selection.toggleAll(files)
        selection.toggleAll(files)
        assertEquals(0, selection.size)
        selection.toggle(a)
        selection.toggle(a)
        assertEquals(0, selection.size)
    }

    @Test fun groupingUsesLocalMidnightRatherThanElapsedHours() {
        val zone = ZoneId.of("Asia/Shanghai")
        val today = LocalDate.of(2026, 12, 17)
        val midnight = Instant.parse("2026-12-16T16:00:00Z").toEpochMilli()
        val file = TransferRecord("content://test/1", "test.txt", "电脑", 0, midnight)
        assertTrue(file.completedToday(today, zone))
        assertFalse(file.copy(completedAt = midnight - 1).completedToday(today, zone))
        assertFalse(file.completedToday(today, ZoneOffset.UTC))
        assertFalse(file.completedToday(today.plusDays(1), zone))
    }

    @Test fun systemRenamedFileMatchesReceipt() {
        val bytes = ByteArrayOutputStream()
        val records = mutableListOf<String>()
        confirmDownload(DataOutputStream(bytes), ByteArray(32), "会议.pdf", { "会议 (1).pdf" }, records::add)
        assertEquals(listOf("会议 (1).pdf"), records)
        val receipt = DataInputStream(bytes.toByteArray().inputStream())
        assertEquals(1, receipt.readUnsignedByte())
        receipt.skipBytes(32)
        assertEquals(records.single(), receipt.readNBytes(receipt.readUnsignedShort()).decodeToString())
    }

    @Test fun lostReceiptStillRecordsPublishedFileOnce() {
        val broken = DataOutputStream(object : OutputStream() {
            override fun write(b: Int) = throw IOException("Disconnected")
        })
        val records = mutableListOf<String>()
        assertThrows(IOException::class.java) {
            confirmDownload(broken, ByteArray(32), "a.txt", { "a (1).txt" }, records::add)
        }
        assertEquals(listOf("a (1).txt"), records)
    }

    @Test fun missingPublishedNamePreservesRecordWithoutSendingAnUnverifiedName() {
        val bytes = ByteArrayOutputStream()
        val records = mutableListOf<String>()
        assertThrows(IOException::class.java) {
            confirmDownload(DataOutputStream(bytes), ByteArray(32), "a.txt", { throw IOException() }, records::add)
        }
        assertEquals(listOf("a.txt"), records)
        assertEquals(0, bytes.size())
    }

    @Test fun averageUsesTheWholeTransferAndOmitsShortAndLegacyRecords() {
        val file = TransferRecord("", "large.zip", "电脑", 64L shl 30, 42)
        assertNull(file.averageBytesPerSecond)
        assertNull(file.copy(elapsedMillis = 999).averageBytesPerSecond)
        assertNull(file.copy(size = 0, elapsedMillis = 2000).averageBytesPerSecond)
        assertEquals(32L shl 30, file.copy(elapsedMillis = 2000).averageBytesPerSecond)
        assertEquals(1000000L, file.copy(sent = true, size = 1500000, elapsedMillis = 1500).averageBytesPerSecond)
    }
}
