package com.flitkin.bridge

import android.app.DownloadManager
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.widget.Toast
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val EXTERNAL_STORAGE = "com.android.externalstorage.documents"

internal fun Context.openDirectory(tree: Uri?, directory: String = Inbox.directory) {
    try {
        val folder = if (tree == null) DocumentsContract.buildDocumentUri(EXTERNAL_STORAGE,
            "primary:" + directory.trimEnd('/')) else tree.treeDocument()
        // A file manager must use its own access. Never delegate the receiving tree grant.
        val request = Intent(Intent.ACTION_VIEW).setDataAndType(folder, Document.MIME_TYPE_DIR)
        try {
            startActivity(request)
        } catch (e: ActivityNotFoundException) {
            if (tree != null || directory != Inbox.directory) throw e
            startActivity(Intent(DownloadManager.ACTION_VIEW_DOWNLOADS))
        }
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.FILE_OPEN, e)
        Toast.makeText(this, tr(R.string.directory_unavailable), Toast.LENGTH_LONG).show()
    }
}

@Composable
internal fun ReceiptLocation(file: TransferRecord, dismiss: () -> Unit) {
    val context = LocalContext.current
    val uri = file.receivedFile.location
    val tree = uri.takeIf(DocumentsContract::isTreeUri)
    val label = when {
        tree == null -> if (uri.receiptDirectory == Inbox.directory) defaultFolder
            else uri.receiptDirectory.trimEnd('/').replace("/", " / ")
        tree.authority == EXTERNAL_STORAGE -> Destination.storageLabel(tree)
        else -> produceState<String?>(null, tree) {
            value = withContext(Dispatchers.IO) {
                try {
                    context.contentResolver.query(tree.treeDocument(), arrayOf(Document.COLUMN_DISPLAY_NAME),
                        null, null, null)?.use { if (it.moveToFirst()) it.getString(0) else null }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    Diagnostics.warn(LogEvent.DESTINATION, e)
                    null
                }
            } ?: tr(R.string.directory_unavailable)
        }.value ?: tr(R.string.destination_loading)
    }
    BridgeConfirmDialog(dismiss, tr(R.string.view_location), tr(R.string.open_folder),
        onConfirm = { context.openDirectory(tree, uri.receiptDirectory) }, dismissLabel = tr(R.string.close)) {
        Text(label)
        Text(file.name)
    }
}
