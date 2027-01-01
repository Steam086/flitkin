package com.flitkin.bridge

import android.content.ContentResolver
import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.webkit.MimeTypeMap
import java.io.FileNotFoundException
import java.io.IOException
import java.util.UUID
import java.util.concurrent.CancellationException

internal class SafInboxError(cause: Exception, val publishing: Boolean) : IOException("Cannot publish inbox document", cause)

private inline fun <T> safOperation(publishing: Boolean = false, block: () -> T): T = try {
    block()
} catch (e: Exception) {
    if (e is CancellationException || (!publishing && e is SecurityException)) throw e
    throw SafInboxError(e, publishing)
}

internal fun inboxMime(name: String) =
    MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.').lowercase())
        ?: "application/octet-stream"

private fun ContentResolver.inboxName(uri: Uri): String? =
    query(uri, arrayOf(Document.COLUMN_DISPLAY_NAME), null, null, null)?.use {
        if (it.moveToFirst()) it.getString(0) else null
    }

// SAF may return the same URI after a rename or a no-op. Verify the private name.
internal class SafInbox private constructor(private val resolver: ContentResolver, val uri: Uri,
                                            private val temporaryName: String) {
    companion object {
        private fun temporaryName() = "FlitKin-${UUID.randomUUID()}.part"

        private fun child(tree: Uri, uri: Uri?): Uri {
            if (uri == null) throw IOException("Missing inbox document")
            val id = DocumentsContract.getDocumentId(uri)
            if (id.isBlank() || id == DocumentsContract.getTreeDocumentId(tree) ||
                uri != DocumentsContract.buildDocumentUriUsingTree(tree, id))
                throw IOException("Invalid inbox document")
            return uri
        }

        fun stage(resolver: ContentResolver, tree: Uri, mime: String): SafInbox = safOperation {
            val first = temporaryName()
            val created = child(tree, DocumentsContract.createDocument(resolver, tree.treeDocument(), mime, first))
            val pending = SafInbox(resolver, created, first)
            var staged: SafInbox? = null
            try {
                pending.verify()
                val next = temporaryName()
                val moved = child(tree, DocumentsContract.renameDocument(resolver, created, next))
                staged = SafInbox(resolver, moved, next)
                staged.verify()
                if (moved != created) pending.verifyMoved()
                staged
            } catch (e: Exception) {
                staged?.discard()
                pending.discard()
                throw e
            }
        }

        fun probe(resolver: ContentResolver, tree: Uri, mime: String = "application/octet-stream") {
            val probe = stage(resolver, tree, mime)
            try {
                probe.open().close()
                probe.verify()
                if (!DocumentsContract.deleteDocument(resolver, probe.uri)) throw IOException("Cannot delete inbox probe")
                probe.verifyGone()
            } catch (e: Exception) {
                probe.discard()
                throw e
            }
        }
    }

    private fun owns(name: String?) = name == temporaryName || name?.startsWith("$temporaryName.") == true

    private fun verify() {
        if (!owns(resolver.inboxName(uri))) throw IOException("Unexpected staging document")
    }

    private fun verifyMoved() {
        val previous = try { resolver.inboxName(uri) }
        catch (_: FileNotFoundException) { return }
        catch (_: IllegalArgumentException) { verifyGone(); return }
        catch (_: SecurityException) { verifyGone(); return }
        if (owns(previous)) throw IOException("Staging document still present")
    }

    private fun verifyGone(saved: Uri? = null): String? {
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(uri, DocumentsContract.getTreeDocumentId(uri))
        val id = saved?.let(DocumentsContract::getDocumentId)
        val columns = if (id == null) arrayOf(Document.COLUMN_DISPLAY_NAME)
            else arrayOf(Document.COLUMN_DISPLAY_NAME, Document.COLUMN_DOCUMENT_ID)
        var actual: String? = null
        resolver.query(children, columns, null, null, null)?.use {
            while (it.moveToNext()) {
                val name = it.getString(0)
                if (owns(name)) throw IOException("Staging document still present")
                if (id != null && it.getString(1) == id) actual = name
            }
        } ?: throw IOException("Cannot list inbox")
        return actual
    }

    fun open() = safOperation {
        resolver.openOutputStream(uri, "w") ?: throw IOException("Cannot open inbox document")
    }

    fun publish(display: String): Pair<Uri, String> = safOperation(publishing = true) {
        val saved = child(uri, DocumentsContract.renameDocument(resolver, uri, display))
        val queried = try { resolver.inboxName(saved) } catch (e: Exception) {
            if (e is CancellationException || e is SecurityException) throw e
            null
        }
        val actual = queried ?: verifyGone(saved) ?: throw IOException("Missing published filename")
        if (owns(actual) || actual.isBlank()) throw IOException("Inbox rename failed")
        if (actual != display && pendingShare.matches(actual)) throw IOException("Unexpected pending document")
        if (queried != null && saved != uri) verifyMoved()
        saved to actual
    }

    fun discard() {
        // A failed rename may have committed. Delete only the original private document.
        runCatching {
            if (owns(resolver.inboxName(uri))) check(DocumentsContract.deleteDocument(resolver, uri))
        }.onFailure { Diagnostics.warn(LogEvent.CLEANUP, it) }
    }
}
