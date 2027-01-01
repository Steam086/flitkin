package com.flitkin.bridge

import android.content.ContentProvider
import android.content.ContentValues
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.OpenableColumns
import java.io.File
import java.io.FileNotFoundException

internal const val trayAuthority = "${BuildConfig.APPLICATION_ID}.tray"

internal fun TrayItem.copyUri(): Uri = Uri.Builder().scheme("content").authority(trayAuthority)
    .appendPath(id.toString()).appendPath(name).build()

class TrayCopyProvider : ContentProvider() {
    override fun onCreate() = true

    override fun getType(uri: Uri) = fileMime(uri.lastPathSegment.orEmpty())

    private fun entry(uri: Uri): Pair<TrayItem, File> {
        val id = uri.pathSegments.firstOrNull()?.toLongOrNull() ?: throw FileNotFoundException()
        val entry = TrayStore.get(requireContext()).localCopy(id) ?: throw FileNotFoundException()
        if (entry.first.copyUri() != uri) throw FileNotFoundException()
        return entry
    }

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        if (mode != "r") throw SecurityException("Read only")
        return ParcelFileDescriptor.open(entry(uri).second, ParcelFileDescriptor.MODE_READ_ONLY)
    }

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                       selectionArgs: Array<out String>?, sortOrder: String?): Cursor? {
        val item = try { entry(uri).first } catch (_: FileNotFoundException) { return null }
        val fields = mapOf(OpenableColumns.DISPLAY_NAME to item.name, OpenableColumns.SIZE to item.size)
        val columns = projection?.filter { it in fields } ?: fields.keys.toList()
        return MatrixCursor(columns.toTypedArray(), 1).apply { addRow(columns.map { fields[it] }) }
    }

    override fun insert(uri: Uri, values: ContentValues?): Uri = throw UnsupportedOperationException()
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException()
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException()
}
