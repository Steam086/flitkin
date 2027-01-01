package com.flitkin.bridge

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.CancellationSignal
import android.os.SystemClock
import android.provider.DocumentsContract
import androidx.core.net.toUri
import java.text.Normalizer
import kotlinx.coroutines.*

internal fun Uri.overlapsTree(other: Uri): Boolean {
    if (!safeTree(this) || !safeTree(other)) return false
    val a = DocumentsContract.getTreeDocumentId(this) + "/"
    val b = DocumentsContract.getTreeDocumentId(other) + "/"
    return a.startsWith(b, ignoreCase = true) || b.startsWith(a, ignoreCase = true)
}

internal object PrivateFolders {
    private const val KEY = "trees"
    private const val LIMIT = 64
    private fun prefs(app: Context) = app.getSharedPreferences("private-folders", Context.MODE_PRIVATE)

    fun trees(app: Context): List<Uri> = synchronized(Computers.sessions) {
        prefs(app).getStringSet(KEY, emptySet()).orEmpty().sorted().map { it.toUri() }.filter(::safeTree)
    }

    @android.annotation.SuppressLint("UseKtx")
    private fun store(app: Context, before: List<Uri>, after: List<Uri>) {
        fun write(rows: List<Uri>) = prefs(app).edit().putStringSet(KEY, rows.mapTo(mutableSetOf()) { it.toString() }).commit()
        if (!write(after)) {
            write(before)
            throw FolderError(msg(R.string.local_save_failed))
        }
    }

    fun add(app: Context, tree: Uri, allowOverlap: Boolean = false): Boolean {
        require(safeTree(tree) && tree.query == null && tree.fragment == null)
        val resolver = app.contentResolver
        validateTree(resolver, tree)
        synchronized(Computers.sessions) {
            // Restoring a revoked SAF permission can also make an existing share readable again.
            if (!allowOverlap && Computers.all.value.any { peer ->
                peer.permanent && FolderShares.grants(app, peer.pin).any { tree.overlapsTree(it.tree) }
            }) return false
            val before = trees(app)
            if (before.size >= LIMIT && tree !in before) throw FolderError(msg(R.string.local_folder_limit, LIMIT))
            val read = Intent.FLAG_GRANT_READ_URI_PERMISSION
            val held = resolver.persistedUriPermissions.any { it.uri == tree && it.isReadPermission }
            if (!held) resolver.takePersistableUriPermission(tree, read)
            if (tree !in before) try {
                store(app, before, before + tree)
            } catch (e: Exception) {
                if (!held) runCatching { resolver.releasePersistableUriPermission(tree, read) }
                    .onFailure { Diagnostics.warn(LogEvent.DOCUMENT_DENIED, it) }
                throw e
            }
        }
        return true
    }

    fun forget(app: Context, tree: Uri) = synchronized(Computers.sessions) {
        val before = trees(app)
        if (tree in before) {
            store(app, before, before - tree)
            FolderShares.reconcile(app)
        }
    }

    fun checkAccess(app: Context, tree: Uri, signal: CancellationSignal? = null, modified: (Long) -> Unit = {}) {
        val resolver = app.contentResolver
        synchronized(Computers.sessions) {
            check(tree.toString() in prefs(app).getStringSet(KEY, emptySet()).orEmpty())
        }
        check(resolver.persistedUriPermissions.any { it.uri == tree && it.isReadPermission })
        validateTree(resolver, tree, signal = signal, modified = modified)
    }
}

// Match in NFC but retain the exact provider spelling for document IDs.
internal data class LocalDocument(val tree: Uri, val row: SearchName) {
    fun verify(app: Context, signal: CancellationSignal? = null, metadata: (Int, Long) -> Unit = { _, _ -> }): Uri {
        PrivateFolders.checkAccess(app, tree, signal)
        val parts = row.path.removePrefix("/").split('/')
        require(row.path.startsWith('/') && parts.size <= TREE_DEPTH + 1 && parts.last() == row.name)
        require(row.directory == (row.size == -1L))
        val root = DocumentsContract.getTreeDocumentId(tree)
        var doc = root
        var uri = tree.treeDocument()
        for ((index, name) in parts.withIndex()) {
            signal?.throwIfCanceled()
            val normalized = validFileName(Normalizer.normalize(name, Normalizer.Form.NFC).encodeToByteArray())
            doc += "/$name"
            require(doc.length <= DOCUMENT_ID_CHARS)
            val item = if (index == parts.lastIndex) row.displayItem().copy(name = normalized)
                else FolderItem("", normalized, -1, 0)
            uri = verifyTreeItem(app.contentResolver, tree, doc, item, signal) { flags, modified ->
                if (index == parts.lastIndex) metadata(flags, modified)
            }
        }
        return uri
    }

    suspend fun sendSource(app: Context): SendSource.Document = withContext(Dispatchers.IO) {
        require(!row.directory)
        val uri = verify(app)
        val source = SendSource.Document(uri)
        val meta = source.review(app.contentResolver) { ensureActive() }
        check(meta == FileMetadata(row.name, row.size).normalized() && verify(app) == uri)
        source
    }
}

internal const val LOCAL_SCAN_MS = 15_000L
private const val LOCAL_NAME_LIMIT = 50_000

internal class LocalScanBudget {
    private var remaining = minOf(16L shl 20, Runtime.getRuntime().maxMemory() / 8)
    private var rows = LOCAL_NAME_LIMIT
    private val deadline = SystemClock.elapsedRealtime() + LOCAL_SCAN_MS
    val remainingMillis get() = deadline - SystemClock.elapsedRealtime()

    fun check() {
        if (remaining < 0 || rows < 0 || remainingMillis <= 0) throw IncompleteTree()
    }

    fun accept(name: String, indexed: SearchName? = null) {
        rows--
        remaining -= 192 + name.length * 2
        if (indexed != null) remaining -= indexed.codes.size * 4 + if (indexed.directory) indexed.path.length * 2 else 0
        check()
    }
}

internal suspend fun <T> localQuery(read: suspend CoroutineScope.(CancellationSignal) -> T): T = withContext(Dispatchers.IO) {
    val signal = CancellationSignal()
    val cancel = launch(start = CoroutineStart.UNDISPATCHED) {
        try { awaitCancellation() } finally { signal.cancel() }
    }
    try { read(signal) }
    catch (e: Exception) {
        ensureActive()
        throw e
    } finally { cancel.cancel() }
}

internal fun checkLocalDirectory(app: Context, tree: Uri, directory: SearchName?, signal: CancellationSignal): Long {
    var modified = 0L
    if (directory == null) PrivateFolders.checkAccess(app, tree, signal) { modified = it }
    else {
        require(directory.directory)
        LocalDocument(tree, directory).verify(app, signal) { _, time -> modified = time }
    }
    return modified
}

internal fun CoroutineScope.readLocalChildren(app: Context, tree: Uri, path: String, signal: CancellationSignal,
                                              budget: LocalScanBudget, nextId: () -> String = { "" },
                                              accept: (FolderItem) -> Unit): Boolean {
    val resolver = app.contentResolver
    val root = tree.treeDocument()
    val parent = DocumentsContract.getTreeDocumentId(tree) + path
    val children = DocumentsContract.buildChildDocumentsUriUsingTree(tree, parent)
    return resolver.query(children, folderColumns, null, null, null, signal)?.use { cursor ->
        while (cursor.moveToNext()) {
            ensureActive()
            budget.check()
            val item = cursor.entry(parent, nextId(), exactName = true) ?: continue
            if (item.directory) {
                val uri = DocumentsContract.buildDocumentUriUsingTree(tree, cursor.getString(0))
                check(DocumentsContract.isChildDocument(resolver, root, uri))
            }
            accept(item)
        }
        !cursor.extras.getBoolean(DocumentsContract.EXTRA_LOADING) && cursor.extras.getString(DocumentsContract.EXTRA_ERROR) == null
    } ?: error(tr(R.string.read_directory_failed))
}

internal suspend fun scanLocalFolder(app: Context, tree: Uri, directory: SearchName?,
                                     budget: LocalScanBudget, append: TreeSink): Boolean =
    withTimeoutOrNull(budget.remainingMillis) {
        localQuery { signal ->
            checkLocalDirectory(app, tree, directory, signal)
            val pending = ArrayDeque<String>()
            pending.add(directory?.path.orEmpty())
            var batch = ArrayList<SearchName>(SEARCH_BATCH_SIZE)
            fun flush() {
                if (batch.isEmpty()) return
                val ready = batch
                batch = ArrayList(SEARCH_BATCH_SIZE)
                append(ready)
            }
            var complete = true
            try {
                while (pending.isNotEmpty()) {
                    ensureActive()
                    budget.check()
                    val path = pending.removeFirst()
                    val depth = path.count { it == '/' }
                    val read = readLocalChildren(app, tree, path, signal, budget) { item ->
                        val row = SearchName(path, item.name, item.directory, item.size, item.modified)
                        budget.accept(item.name, row)
                        if (item.directory) {
                            if (depth >= TREE_DEPTH) complete = false else pending.add(row.path)
                        }
                        batch.add(row)
                        if (batch.size == SEARCH_BATCH_SIZE) flush()
                    }
                    if (!read) complete = false
                    flush()
                }
            } catch (_: IncompleteTree) { complete = false }
            flush()
            PrivateFolders.checkAccess(app, tree, signal)
            complete
        }
    } ?: false
