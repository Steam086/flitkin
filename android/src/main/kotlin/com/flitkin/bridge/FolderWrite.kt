package com.flitkin.bridge

import android.content.Context
import android.net.Uri
import android.os.CancellationSignal
import android.os.SystemClock
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import java.io.*
import java.net.Socket
import java.security.MessageDigest
import kotlinx.coroutines.*

internal val pendingShare = Regex("FlitKin-(?:[0-9a-f]{32}|[0-9a-f-]{36})[.]part(?:[.].+)?")

// Write only to a fresh provider URI. A supplied name may already exist.
internal class FolderTarget(private val app: Context, private val grant: FolderGrant,
    private val doc: SharedDocument?, private val socket: Socket, private val pin: String,
    private val tail: Boolean, private val route: String, private val label: String,
    private val attempt: SendAttempt, private val batch: SharedBatch, private val signal: CancellationSignal) {
    private val resolver = app.contentResolver
    private val parent = doc?.doc ?: DocumentsContract.getTreeDocumentId(grant.tree)
    private val directory = DocumentsContract.buildDocumentUriUsingTree(grant.tree, parent)
    private fun nextName(name: String): String {
        val children = DocumentsContract.buildChildDocumentsUriUsingTree(grant.tree, parent)
        return batch.names.next(resolver, children, name, shared = true)
    }

    private fun <T> commit(action: () -> T) = Computers.sessions.publish(socket, pin) {
        FolderShares.checkRead(app, socket, tail)
        validateTree(resolver, grant.tree, true, signal)
        if (doc != null) {
            check(doc.grant == grant.id && doc.item.directory)
            check(doc.verify(resolver, grant.tree, signal) {
                check(it and Document.FLAG_DIR_SUPPORTS_CREATE != 0)
            } == directory)
        }
        FolderShares.checkWrite(app, socket, tail, grant, attempt)
        action()
    }

    private fun validate(uri: Uri, name: String) {
        check(uri == DocumentsContract.buildDocumentUriUsingTree(grant.tree, "$parent/$name") &&
            DocumentsContract.isChildDocument(resolver, grant.tree.treeDocument(), uri))
    }

    private fun checkPending(uri: Uri, name: String, signal: CancellationSignal? = null) {
        validate(uri, name)
        check(resolver.query(uri, folderColumns, null, null, null, signal)?.use {
            it.moveToFirst() && it.getString(0) == "$parent/$name" && it.getString(1) == name &&
                it.getString(2) != Document.MIME_TYPE_DIR && !it.moveToNext()
        } == true)
    }

    private fun discard(uri: Uri, name: String) {
        try {
            checkPending(uri, name)
            check(DocumentsContract.deleteDocument(resolver, uri))
        } catch (e: Exception) {
            Diagnostics.warn(LogEvent.CLEANUP, e)
        }
    }

    fun mkdir(input: DataInputStream, output: DataOutputStream) {
        check(grant.access == FolderAccess.ADD)
        val name = validFileName(ByteArray(input.readUnsignedByte()).also(input::readFully))
        check(!pendingShare.matches(name))
        check(nextName(name) == name)
        commit {
            val created = checkNotNull(DocumentsContract.createDocument(resolver, directory, Document.MIME_TYPE_DIR, name))
            validate(created, name)
            batch.names.published(name)
            FolderShares.changed(parent)
        }
        FolderShares.note(app, pin, route, HistoryValue.CREATE_FOLDER.stored, "$label/$name")
        output.writeByte(MAKE_DIR)
        output.flush()
    }

    fun receive(input: DataInputStream, output: DataOutputStream, power: PowerPolicy) {
        check(grant.access.writable)
        output.writeByte(PUT_FILE)
        output.flush()
        val kind = input.offerKind()
        if (kind == OFFER_RECEIPT && socket.batchWire()) {
            FolderShares.checkRead(app, socket, tail)
            SavedReceipts.answer(pin, input, output)
            return
        }
        val meta = readManifest(input, output, folderUpload = true, firstKind = kind).files.single()
        val token = if (socket.batchWire()) input.token() else null
        check(!pendingShare.matches(meta.name))
        FolderShares.checkRead(app, socket, tail)
        FolderShares.note(app, pin, route, HistoryValue.UPLOAD.stored, "$label/${meta.name}")
        val start = SystemClock.elapsedRealtime()
        val sender = Computers.all.value.first { it.pin == pin && it.permanent }
        fun progress() {
            attempt.checkRunning()
            attempt.lastProgress = SystemClock.elapsedRealtime()
            power.progress()
        }
        fun publish(digest: ByteArray, copy: (OutputStream) -> Unit) {
            val pendingName = "FlitKin-${folderId()}.part"
            var staged: Uri? = null
            var published = false
            try {
                val temp = commit {
                    val created = checkNotNull(DocumentsContract.createDocument(resolver, directory, "application/octet-stream", pendingName))
                    staged = created
                    checkPending(created, pendingName, signal)
                    created
                }
                attempt.checkRunning()
                copy(checkNotNull(resolver.openOutputStream(temp, "w")))
                if (meta.size <= 16L shl 20) check(MessageDigest.isEqual(digest, resolver.fileDigest(temp)))
                val deposit = grant.access == FolderAccess.DROP
                val name = if (deposit) folderFileName(meta.name, emptySet(), true) else nextName(meta.name)
                val (uri, actual) = commit {
                    checkPending(temp, pendingName, signal)
                    FolderShares.checkWrite(app, socket, tail, grant, attempt)
                    val saved = checkNotNull(DocumentsContract.renameDocument(resolver, temp, name))
                    published = true
                    validate(saved, name)
                    FolderShares.changed(parent)
                    if (!deposit) batch.names.published(name)
                    saved to name
                }
                batch.history.add(TransferRecord(uri.toString(), actual, sender.name, meta.size,
                    System.currentTimeMillis(), devicePin = pin, route = route,
                    digest = android.util.Base64.encodeToString(digest, android.util.Base64.NO_WRAP),
                    elapsedMillis = SystemClock.elapsedRealtime() - start))
                if (token != null) SavedReceipts.remember(pin, Proof(token, digest), actual)
                sendReceipt(output, digest, actual)
            } finally {
                if (!published) staged?.let { discard(it, pendingName) }
            }
        }
        if (meta.size <= DISK_BLOCK) {
            val staged = ByteArrayOutputStream(meta.size.toInt())
            val digest = readPayload(input, output, meta.size, staged, includeOffset = true) { progress() }
            publish(digest) { it.use(staged::writeTo) }
        } else {
            FolderParts.receive(app, socket, input, output, pin, true, grant.id + ":" + parent, meta, { progress() }) { file, digest ->
                publish(digest) { file.copyVerified(it, digest, ::progress) }
            }
        }
    }
}

internal data class FolderUpload(val app: Context, val source: SendSource, val meta: FileMetadata) {
    fun send(socket: Socket, input: DataInputStream, output: DataOutputStream, peer: Computer,
             via: String, batch: String?, progress: (Long) -> Unit): String {
        val resolver = app.contentResolver
        if (source.checkedMetadata(resolver) != meta) throw SourceChanged()
        val started = SystemClock.elapsedRealtime()
        val attempt = SendAttempt(socket).apply { lastProgress = started }
        val watchdog = CoroutineScope(Dispatchers.IO).launch {
            while (isActive && !attempt.digestStarted) {
                val now = SystemClock.elapsedRealtime()
                if (attempt.stalled(now)) {
                    attempt.abort()
                    break
                }
                delay(folderCheckDelay(now, 0, attempt.lastProgress, attempt.finalizing, null, 0))
            }
        }
        val actual = try {
            source.openVerified(resolver, meta, attempt).use {
                sendDocument(input, output, it, meta.name, meta.size, attempt, resume = true, extended = socket.batchWire(), socket = socket) { done ->
                    Computers.sessions.requireActive(socket)
                    attempt.lastProgress = SystemClock.elapsedRealtime()
                    progress(done)
                }
            }
        } finally { watchdog.cancel() }
        record(peer, via, batch, actual, SystemClock.elapsedRealtime() - started)
        return actual
    }

    fun record(peer: Computer, via: String, batch: String?, actual: String, elapsed: Long) {
        runCatching {
            TransferHistory.get(app).record(TransferRecord("", actual, peer.name, meta.size, System.currentTimeMillis(),
                sent = true, devicePin = peer.pin, route = via, batchId = batch, elapsedMillis = elapsed))
        }.onFailure { Diagnostics.warn(LogEvent.HISTORY_WRITE, it) }
    }
}
