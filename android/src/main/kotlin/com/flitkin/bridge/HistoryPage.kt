package com.flitkin.bridge

import android.database.sqlite.SQLiteDatabase

internal const val HISTORY_PAGE_SIZE = 128

internal data class HistoryQuery(val direction: Int = 0, val device: String? = null,
                                val batch: TransferRecord? = null, val search: String = "") {
    private val constraints = buildList<Pair<String, String?>> {
        if (direction != 0) add("sent=?" to if (direction == 1) "1" else "0")
        if (device == "oneshot") add("one_shot=1" to null)
        else if (device != null) add("one_shot=0 AND coalesce(device_pin,'name:' || device)=?" to device)
        if (search.isNotEmpty()) add("instr(lower(name),lower(?)) > 0" to search)
        if (batch != null) {
            add("batch_id=?" to requireNotNull(batch.batchId))
            if (batch.oneShot) add("one_shot=1" to null)
            else add("one_shot=0 AND device_pin=?" to requireNotNull(batch.devicePin))
            add("sent=?" to if (batch.sent) "1" else "0")
        }
    }
    val where = constraints.joinToString(" AND ") { it.first }.ifEmpty { "1" }
    val args = constraints.mapNotNull { it.second }.toTypedArray()
}

// SQLite can reuse deleted row IDs. Check the generation inside the transaction.
internal data class HistoryRange(val query: HistoryQuery, val count: Int, val lastId: Long, val generation: Long)
internal data class HistoryPage(val range: HistoryRange, val index: Int, val rows: List<TransferRecord>) {
    val lastIndex get() = (range.count - 1).coerceAtLeast(0) / HISTORY_PAGE_SIZE
}

internal data class HistoryBatch(val rows: List<TransferRecord>, val range: HistoryRange? = null,
                                    val excluded: Set<Long> = emptySet()) {
    val count get() = rows.size + (range?.count ?: 0) - excluded.size
}

internal fun SQLiteDatabase.removeRange(range: HistoryRange, excluded: Set<Long>) {
    val filter = range.query.where + " AND id<=?"
    val args = range.query.args + range.lastId.toString()
    if (excluded.isEmpty()) {
        check(delete("received", filter, args) == range.count)
        return
    }

    var after = Long.MIN_VALUE
    var removed = 0
    while (true) {
        val previous = after
        val ids = rawQuery("SELECT id FROM received WHERE $filter AND id>? ORDER BY id LIMIT $HISTORY_PAGE_SIZE",
            args + after.toString()).use { cursor ->
            buildList {
                while (cursor.moveToNext()) {
                    after = cursor.getLong(0)
                    if (after !in excluded) add(after.toString())
                }
            }
        }
        if (ids.isNotEmpty()) {
            val placeholders = ids.joinToString(",") { "?" }
            removed += delete("received", "id IN ($placeholders)", ids.toTypedArray())
        }
        if (after >= range.lastId || after == previous) break
    }
    check(removed == range.count - excluded.size)
}
