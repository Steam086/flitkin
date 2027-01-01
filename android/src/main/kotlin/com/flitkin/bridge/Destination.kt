package com.flitkin.bridge

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import androidx.core.net.toUri

internal val defaultFolder get() = tr(R.string.default_inbox)

internal fun Uri.treeDocument(): Uri =
    DocumentsContract.buildDocumentUriUsingTree(this, DocumentsContract.getTreeDocumentId(this))

internal object Destination {
    private fun prefs(app: Context) = app.getSharedPreferences("inbox", Context.MODE_PRIVATE)
    private fun validate(tree: Uri): Uri {
        require(tree.scheme == "content" && !tree.authority.isNullOrBlank() &&
            DocumentsContract.isTreeUri(tree) && DocumentsContract.getTreeDocumentId(tree).isNotBlank())
        return tree
    }

    fun tree(app: Context) = prefs(app).getString("tree", null)?.toUri()?.let(::validate)

    data class Selection(val tree: Uri?, private val providerName: String?) {
        val label: String get() = when {
            tree == null -> defaultFolder
            tree.authority == "com.android.externalstorage.documents" -> storageLabel(tree)
            else -> providerName?.takeIf { it.isNotBlank() } ?: tr(R.string.directory_unavailable)
        }
    }

    fun selection(app: Context): Selection {
        val saved = prefs(app).all
        val tree = (saved["tree"] as String?)?.toUri()?.let(::validate)
        return Selection(tree, saved["label"] as? String)
    }

    internal fun storageLabel(tree: Uri): String = storageLabel(DocumentsContract.getTreeDocumentId(tree))

    internal fun storageParentLabel(tree: Uri): String {
        val id = DocumentsContract.getTreeDocumentId(tree)
        if ('/' in id) return storageLabel(id.substringBeforeLast('/'))
        return if (id.startsWith("primary:")) tr(R.string.internal_storage) else id.substringBefore(':')
    }

    private fun storageLabel(id: String): String {
        val path = id.replace("/", " / ")
        return if (path.startsWith("primary:")) tr(R.string.internal_storage) + " / " + path.removePrefix("primary:")
        else path
    }

    fun select(app: Context, tree: Uri?) {
        val settings = prefs(app)
        if (tree == null) {
            check(settings.edit().clear().commit())
            return
        }
        validate(tree)
        val resolver = app.contentResolver
        val cols = arrayOf(Document.COLUMN_DISPLAY_NAME, Document.COLUMN_FLAGS)
        val name = resolver.query(tree.treeDocument(), cols, null, null, null)?.use {
            check(it.moveToFirst() && it.getInt(1) and Document.FLAG_DIR_SUPPORTS_CREATE != 0)
            it.getString(0)
        }
        check(!name.isNullOrBlank())
        SafInbox.probe(resolver, tree)
        val label = if (tree.authority == "com.android.externalstorage.documents") storageLabel(tree) else name
        val read = Intent.FLAG_GRANT_READ_URI_PERMISSION
        val write = Intent.FLAG_GRANT_WRITE_URI_PERMISSION
        synchronized(Computers.sessions) {
            val held = resolver.persistedUriPermissions.firstOrNull { it.uri == tree }
            val added = (if (held?.isReadPermission == true) 0 else read) or
                (if (held?.isWritePermission == true) 0 else write)
            val previous = settings.all
            resolver.takePersistableUriPermission(tree, read or write)
            try {
                check(settings.edit().putString("tree", tree.toString()).putString("label", label).commit())
                FolderShares.retainInbox(app, tree)
            } catch (e: Exception) {
                runCatching { settings.edit().putString("tree", previous["tree"] as? String)
                    .putString("label", previous["label"] as? String).commit() }
                if (added != 0) runCatching { resolver.releasePersistableUriPermission(tree, added) }
                    .onFailure { Diagnostics.warn(LogEvent.DOCUMENT_DENIED, it) }
                throw e
            }
        }
    }
}
