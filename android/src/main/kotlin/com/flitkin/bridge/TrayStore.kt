package com.flitkin.bridge

import android.content.ContentResolver
import android.content.ContentValues
import android.content.Context
import android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteException
import android.database.sqlite.SQLiteOpenHelper
import android.graphics.ImageDecoder
import android.net.Uri
import android.os.StatFs
import android.provider.DocumentsContract
import androidx.core.database.sqlite.transaction
import androidx.core.net.toUri
import java.io.File
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.*

internal class TraySource(val item: TrayItem, private val copy: File) : SendSource() {
    private val document = item.uri?.let { SendSource.Document(it.toUri()) }

    override fun metadata(resolver: ContentResolver): FileMetadata? {
        val expected = FileMetadata(item.name, item.size)
        if (document != null) return expected.takeIf { document.metadata(resolver) == expected }
        return expected.takeIf { copy.isFile && copy.length() == item.size }
    }

    override fun open(resolver: ContentResolver) =
        if (document != null) document.open(resolver) else copy.inputStream()
}

// Invisible rows journal interrupted imports until every copy is synced.
internal class TrayStore private constructor(app: Context) : SQLiteOpenHelper(app, "tray.db", null, 1) {
    companion object {
        private var instance: TrayStore? = null
        @Synchronized fun get(context: Context) =
            instance ?: TrayStore(context.applicationContext).also { instance = it }
    }

    private val directory by lazy { File(app.noBackupFilesDir, "tray") }
    private val resolver = app.contentResolver
    private val revision = MutableStateFlow(0L)
    private fun copy(id: Long) = File(directory, id.toString())

    fun localCopy(id: Long): Pair<TrayItem, File>? = readableDatabase.rawQuery(
        "SELECT name,size FROM tray WHERE id=? AND ready=1 AND uri IS NULL", arrayOf(id.toString())
    ).use { cursor ->
        if (!cursor.moveToFirst()) return@use null
        val item = TrayItem(id, cursor.getString(0), cursor.getLong(1))
        val file = copy(id)
        if (file.isFile && file.length() == item.size) item to file else null
    }

    fun imageSource(item: TrayItem): ImageDecoder.Source {
        val file = copy(item.id)
        if (TraySource(item, file).metadata(resolver) == null) throw IOException("Tray item changed")
        return if (item.uri == null) ImageDecoder.createSource(file)
            else ImageDecoder.createSource(resolver, item.uri.toUri())
    }

    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL("""CREATE TABLE tray (
            id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, size INTEGER NOT NULL,
            uri TEXT, preview TEXT, ready INTEGER NOT NULL DEFAULT 0
        )""")
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
        throw SQLiteException("Unsupported tray version: $oldVersion")
    }

    override fun onOpen(db: SQLiteDatabase) {
        rows(db, false).forEach { discard(db, it) }
    }

    private fun rows(db: SQLiteDatabase, ready: Boolean) = db.rawQuery(
        "SELECT id,name,size,uri,preview FROM tray WHERE ready=? ORDER BY id",
        arrayOf(if (ready) "1" else "0")
    ).use { cursor ->
        buildList {
            while (cursor.moveToNext()) add(TrayItem(cursor.getLong(0), cursor.getString(1),
                cursor.getLong(2), cursor.getString(3), cursor.getString(4)))
        }
    }

    fun items(): Flow<List<TrayItem>?> = revision.map {
        try { rows(writableDatabase, true) }
        catch (e: Exception) {
            Diagnostics.error(LogEvent.TRAY_READ, e)
            null
        }
    }.flowOn(Dispatchers.IO)

    private fun owns(db: SQLiteDatabase, uri: String, except: Long = -1) =
        db.rawQuery("SELECT 1 FROM tray WHERE uri=? AND id!=? LIMIT 1",
            arrayOf(uri, except.toString())).use { it.moveToFirst() }

    @Synchronized private fun reserve(source: SendSource, meta: FileMetadata): TrayItem {
        meta.normalized()
        val db = writableDatabase
        val uri = (source as? SendSource.Document)?.takeIf { it.persistable }?.uri?.takeIf {
            !DocumentsContract.isTreeUri(it) && canOwn(db, it)
        }
        val preview = (source as? SendSource.Text)?.preview
        val values = ContentValues().apply {
            put("name", meta.name)
            put("size", meta.size)
            put("preview", preview)
            put("uri", uri?.toString())
        }
        val id = db.insertOrThrow("tray", null, values)
        val item = TrayItem(id, meta.name, meta.size, uri?.toString(), preview)
        if (uri == null) return item
        try {
            resolver.takePersistableUriPermission(uri, FLAG_GRANT_READ_URI_PERMISSION)
            return item
        } catch (e: SecurityException) {
            Diagnostics.denied(LogEvent.DOCUMENT_DENIED, e)
            db.execSQL("UPDATE tray SET uri=NULL WHERE id=?", arrayOf(id))
            return item.copy(uri = null)
        }
    }

    private fun canOwn(db: SQLiteDatabase, uri: Uri): Boolean {
        if (owns(db, uri.toString())) return true
        val grants = resolver.persistedUriPermissions
        return grants.size < 100 && grants.none { it.uri == uri }
    }

    suspend fun add(files: List<SendSource>, review: suspend (CopyPlan) -> Unit,
                    progress: (Long, Long) -> Unit) {
        require(files.isNotEmpty())
        val pending = mutableListOf<TrayItem>()
        try {
            for (file in files) {
                progress(0, 0)
                val meta = checkNotNull(file.metadata(resolver))
                pending += reserve(file, meta)
            }
            check(directory.isDirectory || directory.mkdirs())
            val plan = copyPlan(pending, StatFs(directory.path).availableBytes)
            if (plan.needsReview) {
                review(plan)
                if (!plan.fits || !hasCopySpace(plan.bytes, StatFs(directory.path).availableBytes)) throw TraySpaceError()
            }
            val total = plan.bytes
            var done = 0L
            pending.forEachIndexed { index, item ->
                progress(done, total)
                if (item.uri != null) {
                    checkNotNull(files[index].open(resolver)).close()
                } else {
                    checkNotNull(files[index].open(resolver)).use { input ->
                        copy(item.id).outputStream().use { output ->
                            copyExact(input, output, item.size) { progress(done + it, total) }
                            output.fd.sync()
                        }
                    }
                    done += item.size
                }
            }
            progress(done, total)
            writableDatabase.transaction {
                pending.forEach { execSQL("UPDATE tray SET ready=1 WHERE id=?", arrayOf(it.id)) }
            }
        } catch (e: Exception) {
            synchronized(this) { pending.forEach { discard(writableDatabase, it) } }
            throw e
        }
        revision.update { it + 1 }
    }

    private fun discard(db: SQLiteDatabase, item: TrayItem) {
        try {
            if (item.uri == null) {
                val file = copy(item.id)
                if (file.exists() && !file.delete()) throw IOException("Cannot delete tray copy")
            } else if (!owns(db, item.uri, item.id)) {
                val uri = item.uri.toUri()
                if (resolver.persistedUriPermissions.any { it.uri == uri && it.isReadPermission })
                    resolver.releasePersistableUriPermission(uri, FLAG_GRANT_READ_URI_PERMISSION)
            }
            db.delete("tray", "id=?", arrayOf(item.id.toString()))
        } catch (e: Exception) {
            Diagnostics.warn(LogEvent.TRAY_CLEAN, e)
        }
    }

    fun sources(items: List<TrayItem>) = items.map { TraySource(it, copy(it.id)) }

    @Synchronized fun current(sources: List<TraySource>): Boolean {
        val ids = sources.mapTo(mutableSetOf()) { it.item.id }
        return ids.isNotEmpty() && rows(writableDatabase, true).selection(ids) == sources.map { it.item }
    }

    @Synchronized fun send(targets: List<Computer>, sources: List<TraySource>): Boolean =
        current(sources) && Outbox.start(SendBatch(targets.first(), sources), targets)

    @Synchronized fun remove(ids: Set<Long>) {
        val selected = rows(writableDatabase, true).selection(ids)
        check(selected.size == ids.size)
        Outbox.beforeTrayRemoval(ids)
        retire(selected)
    }

    @Synchronized fun confirmed(item: TrayItem) = retire(listOf(item))

    @Synchronized fun confirmed(items: List<TrayItem>) = retire(items)

    private fun retire(items: List<TrayItem>) {
        val db = writableDatabase
        db.transaction {
            for (item in items) execSQL("UPDATE tray SET ready=0 WHERE id=?", arrayOf(item.id))
        }
        revision.update { it + 1 }
        items.forEach { discard(db, it) }
    }
}
