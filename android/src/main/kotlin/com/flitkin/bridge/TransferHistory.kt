package com.flitkin.bridge

import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteException
import android.database.sqlite.SQLiteOpenHelper
import androidx.core.database.sqlite.transaction
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.*

internal data class TransferRecord(
    val uri: String, val name: String, val device: String, val size: Long, val completedAt: Long,
    val id: Long = 0, val sent: Boolean = false, val digest: String? = null, val devicePin: String? = null,
    val elapsedMillis: Long = 0, val route: String? = null, val batchId: String? = null,
    val oneShot: Boolean = false, val downloadKey: String? = null
) {
    val averageBytesPerSecond: Long?
        get() = if (elapsedMillis >= 1000 && size > 0) scaledBytes(size, 1000, elapsedMillis).takeIf { it > 0 } else null

    val deviceKey get() = if (oneShot) "oneshot" else devicePin ?: "name:$device"
    val historyPeer get() = when {
        !oneShot -> device
        device.isBlank() || sent -> tr(R.string.shot_history)
        else -> tr(R.string.detail_pair, tr(R.string.shot_history), device)
    }

    fun matches(direction: Int, key: String?) =
        (key == null || key == deviceKey) && (direction == 0 || sent == (direction == 1))

    fun completedToday(today: LocalDate, zone: ZoneId) =
        Instant.ofEpochMilli(completedAt).atZone(zone).toLocalDate() == today
}

internal fun historyDevices(rows: List<TransferRecord>): Map<String, String> {
    val devices = rows.distinctBy { it.deviceKey }
    val counts = devices.filterNot { it.oneShot }.groupingBy { it.device }.eachCount()
    return devices.associate { row ->
        val label = if (row.oneShot) tr(R.string.shot_history)
            else if (counts[row.device] == 1 && row.device != tr(R.string.all_devices) &&
                row.device != tr(R.string.shot_history)) row.device
            else tr(R.string.detail_pair, row.device, row.devicePin?.take(8) ?: tr(R.string.legacy_record))
        row.deviceKey to label
    }
}

internal data class RecentTransfer(val latest: TransferRecord, val count: Int, val totalSize: Long)

private const val columns = "r.uri,r.name,r.device,r.size,r.received_at,r.id,r.sent,r.digest,r.device_pin,r.elapsed_ms,r.route,r.batch_id,r.one_shot,r.download_key"
private const val newest = "r.received_at DESC, r.id DESC"
private const val sameBatch = "b.batch_id=r.batch_id AND b.device_pin IS r.device_pin AND b.sent=r.sent AND b.one_shot=r.one_shot AND (r.device_pin IS NOT NULL OR r.one_shot=1)"
private const val batchIndex = """CREATE INDEX batch_members ON received
    (batch_id, device_pin, sent, received_at DESC, id DESC) WHERE batch_id IS NOT NULL"""

private const val recentQuery = """
    WITH latest AS (
        SELECT r.id FROM received r
        WHERE r.batch_id IS NULL OR (r.device_pin IS NULL AND r.one_shot=0) OR r.id = (
            SELECT b.id FROM received b WHERE $sameBatch ORDER BY b.received_at DESC, b.id DESC LIMIT 1
        ) ORDER BY $newest LIMIT 3
    )
    SELECT $columns, COUNT(b.id), SUM(b.size)
    FROM latest JOIN received r ON r.id=latest.id
    LEFT JOIN received b ON $sameBatch
    GROUP BY r.id ORDER BY $newest
"""

private fun Cursor.record() = TransferRecord(getString(0), getString(1), getString(2), getLong(3), getLong(4),
    getLong(5), getInt(6) == 1, getString(7), getString(8), getLong(9), getString(10), getString(11), getInt(12) == 1, getString(13))

internal class HistoryBuffer(private val app: Context) {
    private val pending = ArrayList<TransferRecord>(16)
    private var last = System.nanoTime()
    var failed = false
        private set

    fun add(row: TransferRecord) {
        pending.add(row)
        if (row.batchId == null || pending.size >= 16 || System.nanoTime() - last >= 200_000_000L) flush()
    }

    fun flush() {
        if (pending.isEmpty()) return
        try {
            TransferHistory.get(app).recordAll(pending)
        } catch (e: Exception) {
            failed = true
            Diagnostics.error(LogEvent.HISTORY_WRITE, e)
        }
        pending.clear()
        last = System.nanoTime()
    }
}

internal data class IncompleteSend(
    val queueId: String, val attempt: String, val pin: String, val device: String, val name: String,
    val confirmed: Int, val total: Int, val storedReason: String, val time: Long
) {
    val reason get() = displaySendReason(this)
}

private const val downloadIndex = "CREATE INDEX downloads ON received(download_key) WHERE download_key IS NOT NULL"
private const val incompleteTable = """CREATE TABLE incomplete_sends (
    queue_id TEXT NOT NULL, attempt TEXT NOT NULL, device_pin TEXT NOT NULL,
    device TEXT NOT NULL, name TEXT NOT NULL, confirmed INTEGER NOT NULL, total INTEGER NOT NULL,
    reason TEXT NOT NULL, updated INTEGER NOT NULL, PRIMARY KEY(queue_id,device_pin)
)"""

internal class TransferHistory private constructor(context: Context) :
    SQLiteOpenHelper(context, "received.db", null, 8) {
    companion object {
        private var instance: TransferHistory? = null

        @Synchronized fun get(context: Context) =
            instance ?: TransferHistory(context.applicationContext).also { instance = it }
    }

    private val revision = MutableStateFlow(0L)
    private val deletionGeneration = AtomicLong()

    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL("""CREATE TABLE received (
            id INTEGER PRIMARY KEY, uri TEXT NOT NULL, name TEXT NOT NULL,
            device TEXT NOT NULL, size INTEGER NOT NULL, received_at INTEGER NOT NULL,
            sent INTEGER NOT NULL DEFAULT 0, digest TEXT, device_pin TEXT,
            elapsed_ms INTEGER NOT NULL DEFAULT 0, route TEXT, batch_id TEXT,
            one_shot INTEGER NOT NULL DEFAULT 0, download_key TEXT
        )""")
        db.execSQL("CREATE INDEX newest ON received(received_at DESC, id DESC)")
        db.execSQL(batchIndex)
        db.execSQL(incompleteTable)
        db.execSQL(downloadIndex)
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
        throw SQLiteException("Unsupported transfer history version: $oldVersion")
    }

    fun incomplete(): Flow<List<IncompleteSend>?> = query("""
        SELECT queue_id,attempt,device_pin,device,name,confirmed,total,reason,updated
        FROM incomplete_sends ORDER BY updated DESC,rowid DESC
    """, null) {
        IncompleteSend(getString(0), getString(1), getString(2), getString(3), getString(4),
            getInt(5), getInt(6), getString(7), getLong(8))
    }

    fun updateIncomplete(queueId: String, rows: List<IncompleteSend>) {
        writableDatabase.transaction {
            delete("incomplete_sends", "queue_id=?", arrayOf(queueId))
            for (row in rows) insertOrThrow("incomplete_sends", null, ContentValues().apply {
                put("queue_id", queueId)
                put("attempt", row.attempt)
                put("device_pin", row.pin)
                put("device", row.device)
                put("name", row.name)
                put("confirmed", row.confirmed)
                put("total", row.total)
                put("reason", row.storedReason)
                put("updated", row.time)
            })
        }
        revision.update { it + 1 }
    }

    fun clearIncomplete(queueIds: Collection<String>) {
        val ids = queueIds.distinct()
        if (ids.isEmpty()) return
        writableDatabase.transaction {
            for (id in ids) delete("incomplete_sends", "queue_id=?", arrayOf(id))
        }
        revision.update { it + 1 }
    }

    fun galleryRows(selection: HistoryBatch) = receivedRows(selection) { it.canSaveToGallery }

    fun receivedRows(selection: HistoryBatch, include: (TransferRecord) -> Boolean = { true }): List<TransferRecord> = buildList {
        selection.rows.filterTo(this) { !it.sent && include(it) }
        val range = selection.range ?: return@buildList
        check(deletionGeneration.get() == range.generation)
        readableDatabase.rawQuery("""SELECT $columns FROM received r WHERE ${range.query.where}
            AND sent=0 AND id<=? ORDER BY $newest""", range.query.args + range.lastId.toString()).use { cursor ->
            while (cursor.moveToNext()) {
                val file = cursor.record()
                if (file.id !in selection.excluded && include(file)) add(file)
            }
        }
        check(deletionGeneration.get() == range.generation)
    }

    fun remove(files: List<TransferRecord>) = remove(HistoryBatch(files))

    fun remove(selection: HistoryBatch) {
        writableDatabase.transaction {
            selection.range?.let { range ->
                check(deletionGeneration.get() == range.generation)
                removeRange(range, selection.excluded)
            }
            for (file in selection.rows) {
                check(delete("received", "id=? AND received_at=? AND uri=?",
                    arrayOf(file.id.toString(), file.completedAt.toString(), file.uri)) == 1)
            }
            deletionGeneration.incrementAndGet()
        }
        revision.update { it + 1 }
    }

    fun record(file: TransferRecord) {
        insert(file)
        revision.update { it + 1 }
    }

    fun recordAll(files: List<TransferRecord>) {
        if (files.size == 1) return record(files.single())
        writableDatabase.transaction { files.forEach(::insert) }
        revision.update { it + 1 }
    }

    private fun insert(file: TransferRecord) {
        val values = ContentValues().apply {
            put("uri", file.uri)
            put("sent", file.sent)
            put("digest", file.digest)
            put("name", file.name)
            put("device", file.device)
            put("device_pin", file.devicePin.takeUnless { file.oneShot })
            put("one_shot", file.oneShot)
            put("download_key", file.downloadKey)
            put("size", file.size)
            put("elapsed_ms", file.elapsedMillis)
            put("route", file.route)
            put("batch_id", file.batchId)
            put("received_at", file.completedAt)
        }
        writableDatabase.insertOrThrow("received", null, values)
    }

    fun page(query: HistoryQuery, requested: Int): Flow<HistoryPage?> =
        readPages(query, requested, continuous = false, previous = null)

    fun timeline(query: HistoryQuery, through: Int, previous: HistoryPage? = null): Flow<HistoryPage?> =
        readPages(query, through, continuous = true, previous = previous)

    private fun readPages(query: HistoryQuery, requested: Int, continuous: Boolean,
                          previous: HistoryPage?): Flow<HistoryPage?> = observe {
        val generation = deletionGeneration.get()
        val range = rawQuery("SELECT count(*),max(id) FROM received WHERE ${query.where}", query.args).use {
            check(it.moveToFirst())
            HistoryRange(query, it.getInt(0), it.getLong(1), generation)
        }
        val index = requested.coerceIn(0, (range.count - 1).coerceAtLeast(0) / HISTORY_PAGE_SIZE)
        val prefix = previous?.takeIf { it.range == range && it.index + 1 == index }?.rows.orEmpty()
        val offset = if (continuous) prefix.size else index * HISTORY_PAGE_SIZE
        val limit = (index + 1) * HISTORY_PAGE_SIZE - offset
        val rows = rawQuery("""SELECT $columns FROM received r WHERE ${query.where} AND id<=?
            ORDER BY $newest LIMIT ? OFFSET ?""",
            query.args + arrayOf(range.lastId.toString(), limit.toString(), offset.toString())).use { cursor ->
            buildList {
                addAll(prefix)
                while (cursor.moveToNext()) add(cursor.record())
            }
        }
        HistoryPage(range, index, rows)
    }

    fun downloads(keys: Set<String>): Flow<List<TransferRecord>?> {
        if (keys.isEmpty()) return flowOf(emptyList())
        val args = keys.joinToString(",") { "?" }
        return query("SELECT $columns FROM received r WHERE sent=0 AND download_key IN ($args) ORDER BY $newest",
            keys.toTypedArray()) { record() }
    }

    fun devices(): Flow<List<TransferRecord>?> = query("""
        SELECT $columns FROM received r JOIN (
            SELECT r.id, row_number() OVER (
                PARTITION BY CASE WHEN r.one_shot=1 THEN 'oneshot'
                    ELSE coalesce(r.device_pin,'name:' || r.device) END ORDER BY $newest
            ) AS ranking FROM received r
        ) labels ON r.id=labels.id WHERE labels.ranking=1 ORDER BY $newest
    """, null) { record() }

    fun recent(): Flow<List<RecentTransfer>?> = query(recentQuery, null) {
        val file = record()
        val count = getInt(14)
        RecentTransfer(file, count.coerceAtLeast(1), if (count == 0) file.size else getLong(15))
    }

    private fun <T> query(sql: String, args: Array<String>?, read: Cursor.() -> T): Flow<List<T>?> = observe {
        rawQuery(sql, args).use { cursor ->
            buildList<T> { while (cursor.moveToNext()) add(cursor.read()) }
        }
    }

    private fun <T> observe(read: SQLiteDatabase.() -> T): Flow<T?> = revision.map {
        try {
            readableDatabase.read()
        } catch (e: android.database.SQLException) {
            Diagnostics.error(LogEvent.HISTORY_READ, e)
            null
        }
    }.conflate().flowOn(Dispatchers.IO)
}
