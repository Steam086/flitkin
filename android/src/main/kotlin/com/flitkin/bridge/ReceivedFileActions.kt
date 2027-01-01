package com.flitkin.bridge

import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.MediaStore.MediaColumns
import android.webkit.MimeTypeMap
import android.widget.Toast
import androidx.core.net.toUri
import java.io.IOException
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

internal val missingFile get() = tr(R.string.missing_file)

internal class ReceivedFile(val location: Uri, val name: String)
internal val TransferRecord.receivedFile get() = ReceivedFile(uri.toUri(), name)

internal suspend fun ReceivedFile.availableType(resolver: ContentResolver, expectedSize: Long? = null): String? = withContext(Dispatchers.IO) {
    val tree = DocumentsContract.isTreeUri(location)
    val fields = if (tree) arrayOf(MediaColumns.DISPLAY_NAME, MediaColumns.MIME_TYPE)
        else arrayOf(MediaColumns.DISPLAY_NAME, MediaColumns.MIME_TYPE, MediaColumns.RELATIVE_PATH)
    val columns = if (expectedSize == null) fields else fields + MediaColumns.SIZE
    try {
        resolver.query(location, columns, null, null, null)?.use { cursor ->
            if (!cursor.moveToFirst() || cursor.getString(0) != name || (!tree && cursor.getString(2) != location.receiptDirectory))
                return@use null
            if (expectedSize != null && (cursor.isNull(columns.lastIndex) || cursor.getLong(columns.lastIndex) != expectedSize))
                return@use null
            resolver.openFileDescriptor(location, "r")?.use { cursor.getString(1) ?: "application/octet-stream" }
        }
    } catch (e: IOException) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        null
    } catch (e: SecurityException) {
        Diagnostics.denied(LogEvent.DOCUMENT_DENIED, e)
        null
    } catch (e: android.database.SQLException) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        null
    } catch (e: IllegalArgumentException) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        null
    }
}

internal enum class FileAction { Open, Choose, Share }

internal fun fileMime(name: String, reported: String? = null): String =
    reported?.let(Intent::normalizeMimeType)?.takeUnless { it.isBlank() || it == "application/octet-stream" || it == "*/*" }
        ?: MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
        ?: "application/octet-stream"

internal suspend fun ReceivedFile.openIfAvailable(
    context: Context, picker: FileAppPicker, action: FileAction = FileAction.Open, expectedSize: Long? = null
): Boolean {
    val mime = availableType(context.contentResolver, expectedSize)
    return withContext(Dispatchers.Main.immediate) {
        if (mime == null) {
            Toast.makeText(context, missingFile, Toast.LENGTH_SHORT).show()
            false
        } else {
            context.launchFile(location, name, fileMime(name, mime), action, picker)
            true
        }
    }
}

internal suspend fun TrayItem.openIfAvailable(
    context: Context, picker: FileAppPicker, action: FileAction
): Boolean {
    val location = uri?.toUri() ?: copyUri()
    val resolver = context.contentResolver
    val mime = withContext(Dispatchers.IO) {
        try {
            if (SendSource.Document(location).metadata(resolver) != FileMetadata(name, size)) return@withContext null
            resolver.openFileDescriptor(location, "r")?.use { fileMime(name, resolver.getType(location)) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Diagnostics.warn(LogEvent.FILE_OPEN, e)
            null
        }
    }
    if (mime == null) return false
    context.launchFile(location, name, mime, action, picker)
    return true
}

private fun Context.launchFile(location: Uri, name: String, mime: String, action: FileAction, picker: FileAppPicker) {
    val request = if (action == FileAction.Share) {
        Intent(Intent.ACTION_SEND).apply {
            type = mime
            putExtra(Intent.EXTRA_STREAM, location)
        }
    } else Intent(Intent.ACTION_VIEW).setDataAndType(location, mime)
    request.clipData = ClipData.newRawUri(name, location)
    request.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    fun launch(choice: AppChoice?) {
        try {
            if (action == FileAction.Share) startActivity(Intent.createChooser(request, tr(R.string.share_file)))
            else openInApp(request, choice)
        } catch (e: ActivityNotFoundException) {
            Diagnostics.warn(LogEvent.FILE_OPEN, e)
            Toast.makeText(this, if (action == FileAction.Share) tr(R.string.no_share_apps) else tr(R.string.no_open_apps),
                Toast.LENGTH_SHORT).show()
        } catch (e: SecurityException) {
            Diagnostics.denied(LogEvent.DOCUMENT_DENIED, e)
            Toast.makeText(this, tr(R.string.inaccessible_file), Toast.LENGTH_SHORT).show()
        }
    }
    if (action == FileAction.Share) launch(null)
    else picker.open(request, action == FileAction.Choose, launch = ::launch)
}

internal val TransferRecord.canDeleteFile get() = !sent && !digest.isNullOrEmpty()

internal suspend fun TransferRecord.deleteVerified(resolver: ContentResolver) {
    check(canDeleteFile && receivedFile.availableType(resolver) != null)
    val location = uri.toUri()
    check(MessageDigest.isEqual(Base64.getDecoder().decode(digest), resolver.fileDigest(location)))
    if (DocumentsContract.isTreeUri(location)) check(DocumentsContract.deleteDocument(resolver, location))
    else check(resolver.delete(location, null, null) == 1)
}
