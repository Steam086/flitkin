package com.flitkin.bridge

import android.content.ContentResolver
import android.database.Cursor
import android.os.CancellationSignal
import android.os.SystemClock
import android.provider.DocumentsContract
import java.io.ByteArrayOutputStream
import java.io.DataOutputStream
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*

internal data class DirectoryKey(val pin: String, val grant: String, val parent: String, val tail: Boolean)

internal class FolderIndex(val key: DirectoryKey, val rows: List<SortRow>, val bytes: Int,
                           val ordinary: Boolean = false) {
    val token = folderId()
    private val orders = mutableMapOf<FolderOrder, IntArray>()

    fun page(order: FolderOrder, offset: Int, check: () -> Unit): List<SharedDocument> {
        if (offset != 0 && offset >= rows.size) throw DirectoryUnavailable(SORT_EXPIRED)
        val indices = synchronized(orders) { orders[order] } ?: run {
            var comparisons = 0
            val sorted = rows.indices.sortedWith { a, b ->
                if (++comparisons % 512 == 0) check()
                rows[a].compare(rows[b], order)
            }.toIntArray()
            check()
            synchronized(orders) { orders.getOrPut(order) { sorted } }
        }
        return documents(offset, indices)
    }

    fun documents(offset: Int, indices: IntArray? = null): List<SharedDocument> {
        val limit = if (ordinary) FOLDER_PAGE_SIZE + 1 else FOLDER_PAGE_SIZE
        return List(minOf(limit, rows.size - offset)) { i ->
            val at = offset + i
            val row = rows[indices?.get(at) ?: at]
            val id = if (row.item.directory) folderId() else THUMBNAIL_PREFIX + folderId()
            SharedDocument(key.grant, key.parent + "/" + row.source, row.item.copy(id = id))
        }
    }

    fun response(items: List<SharedDocument>, offset: Int): ByteArray {
        val bytes = ByteArrayOutputStream()
        val output = DataOutputStream(bytes)
        output.writeByte(SORTED_LIST)
        output.writeByte(0)
        output.writeByte(token.length)
        output.writeBytes(token)
        output.writeInt(rows.size)
        writePage(output, items.map { it.item }, offset + items.size < rows.size)
        return bytes.toByteArray()
    }
}

// Query SAF and sort outside the session lock.
internal class FolderIndices {
    private val entries = linkedMapOf<String, FolderIndex>()
    private var expiry: Job? = null
    private val deadlines = mutableMapOf<String, Long>()

    fun invalidate(matches: (DirectoryKey) -> Boolean) {
        entries.values.removeAll { matches(it.key) }
        deadlines.keys.retainAll(entries.keys)
        schedule()
    }

    fun lookup(token: String, key: DirectoryKey): FolderIndex {
        val index = entries[token]
        if (index?.key != key || index.ordinary || deadlines.getValue(token) <= SystemClock.elapsedRealtime())
            throw DirectoryUnavailable(SORT_EXPIRED)
        return index
    }

    fun ordinary(key: DirectoryKey, offset: Int): FolderIndex? {
        val index = entries.values.lastOrNull { it.ordinary && it.key == key } ?: return null
        if (offset > 0 && offset < index.rows.size && deadlines.getValue(index.token) > SystemClock.elapsedRealtime())
            return index
        entries.remove(index.token)
        deadlines.remove(index.token)
        return null
    }

    fun retain(index: FolderIndex) {
        if (index.ordinary) ordinary(index.key, 0)
        entries.remove(index.token)
        entries[index.token] = index
        deadlines[index.token] = SystemClock.elapsedRealtime() + if (index.ordinary) 15_000L else 180_000L
        while (entries.size > 8 || entries.values.sumOf { it.bytes } > (16 shl 20)) {
            val oldest = entries.keys.first()
            entries.remove(oldest)
            deadlines.remove(oldest)
        }
        schedule()
    }

    private fun schedule() {
        expiry?.cancel()
        val next = deadlines.values.minOrNull() ?: return
        expiry = CoroutineScope(Dispatchers.IO).launch {
            delay((next - SystemClock.elapsedRealtime()).coerceAtLeast(1))
            synchronized(Computers.sessions) {
                if (!isActive) return@synchronized
                val now = SystemClock.elapsedRealtime()
                entries.keys.removeAll { deadlines.getValue(it) <= now }
                deadlines.keys.retainAll(entries.keys)
                schedule()
            }
        }
    }
}

internal val indexScanner = Semaphore(1, true)

internal fun Cursor.scanIndex(key: DirectoryKey, ordinary: Boolean, check: () -> Unit): FolderIndex {
    val rows = mutableListOf<SortRow>()
    var bytes = 16 * 1024
    while (moveToNext()) {
        check()
        val item = entry(key.parent, "") ?: continue
        val source = getString(0).substringAfterLast('/')
        bytes += 320 + 2 * (source.length + item.name.length)
        if (rows.size == DIRECTORY_LIMIT || bytes > (8 shl 20)) throw DirectoryUnavailable(SORT_LIMIT)
        rows.add(SortRow(item, source))
    }
    if (extras.getBoolean(DocumentsContract.EXTRA_LOADING) || extras.getString(DocumentsContract.EXTRA_ERROR) != null)
        throw DirectoryUnavailable(SORT_LIMIT)
    return FolderIndex(key, rows, bytes, ordinary)
}

internal fun scanFolder(resolver: ContentResolver, grant: FolderGrant, key: DirectoryKey,
                        signal: CancellationSignal, check: () -> Unit): FolderIndex {
    if (!indexScanner.tryAcquire(1, TimeUnit.SECONDS)) throw java.io.IOException(tr(R.string.folder_busy))
    try {
        check()
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(grant.tree, key.parent)
        val cursor = resolver.query(children, folderColumns, null, null, null, signal) ?: error(tr(R.string.list_folder_failed))
        return cursor.use { it.scanIndex(key, false, check) }
    } finally {
        indexScanner.release()
    }
}
