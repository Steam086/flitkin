package com.flitkin.bridge

import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.net.Uri
import android.os.SystemClock
import android.util.JsonReader
import androidx.core.content.edit
import androidx.core.net.toUri
import org.json.JSONArray
import org.json.JSONObject
import java.io.StringReader
import java.net.Socket
import java.util.UUID
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

internal fun folderId() = UUID.randomUUID().toString().replace("-", "")

internal enum class FolderAccess(@param:androidx.annotation.StringRes private val labelId: Int, val code: Int) {
    READ(R.string.read_only, 1), ADD(R.string.allow_add, 2), DROP(R.string.drop_only, 3);

    val label get() = tr(labelId)
    val writable get() = this != READ
}

internal data class FolderGrant(val id: String, val tree: Uri, val name: String, val tail: Boolean, val until: Long,
                               val access: FolderAccess = FolderAccess.READ, val frozen: Boolean = false) {
    fun active(now: Long) = until == 0L || until > now
}

internal enum class FolderMode(@param:androidx.annotation.StringRes private val labelId: Int) {
    FOREGROUND(R.string.foreground_access), RUNNING(R.string.running_access), PAUSED(R.string.pause_sharing);

    val label get() = tr(labelId)
}

internal data class FolderEvent(val time: Long, val route: String, val action: String, val name: String, val denied: Boolean = false)

internal object FolderShares {
    private const val MAX_SHARE_CHARS = 4 shl 20
    private val lock get() = Computers.sessions
    private fun prefs(app: Context) = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
    @android.annotation.SuppressLint("UseKtx")
    private fun persist(app: Context, change: SharedPreferences.Editor.() -> Unit) {
        val edit = prefs(app).edit()
        edit.change()
        check(edit.commit())
    }

    private var expiry: Job? = null
    private val serving = MutableStateFlow(false)
    val serviceEnabled = serving.asStateFlow()
    private val running get() = serving.value
    private class Foreground
    @Volatile private var foreground: Foreground? = null
    private val temporary = mutableMapOf<String, Long>()
    private val indices = FolderIndices()
    private val handles = mutableMapOf<String, LinkedHashMap<String, SharedDocument>>()
    private data class Read(val pin: String, val grant: FolderGrant, val attempt: SendAttempt,
                            val window: Foreground?, val tail: Boolean, val artwork: Boolean) {
        var scanning: DirectoryKey? = null
    }
    private val reads = mutableMapOf<Socket, Read>()
    private val occupied = MutableStateFlow(false)
    val active = occupied.asStateFlow()

    fun service(allow: Boolean) = synchronized(lock) {
        serving.value = allow
        temporary.clear()
        if (!allow) {
            handles.clear()
            indices.invalidate { true }
            reads.values.forEach { it.attempt.abort() }
        }
    }

    fun foreground(active: Boolean) {
        val stopped = synchronized(reads) {
            if (active) {
                if (foreground == null) foreground = Foreground()
                return
            }
            val old = foreground ?: return
            foreground = null
            reads.values.filter { it.window === old }
        }
        stopped.forEach { it.attempt.abort() }
    }

    private fun storedMode(app: Context, pin: String): FolderMode? {
        val p = prefs(app)
        val key = "folderMode.$pin"
        if (!p.contains(key)) return FolderMode.FOREGROUND
        val name = try { p.getString(key, null) } catch (_: ClassCastException) { return null }
        return FolderMode.entries.firstOrNull { it.name == name }
    }

    fun mode(app: Context, pin: String) = storedMode(app, pin) ?: FolderMode.PAUSED

    fun remainingMillis(pin: String) = synchronized(lock) {
        (temporary[pin]?.minus(SystemClock.elapsedRealtime()) ?: 0L).coerceAtLeast(0L)
    }

    fun minutesLeft(pin: String) = (remainingMillis(pin) + 59_999L) / 60_000L

    private fun trusted(pin: String) = Computers.all.value.firstOrNull { it.pin == pin && it.permanent }

    private fun change(pin: String, block: () -> Unit) =
        lock.withPeerCommit(pin) { synchronized(lock, block) }

    fun setMode(app: Context, pin: String, mode: FolderMode, tenMinutes: Boolean = false) = change(pin) {
        check(trusted(pin) != null)
        check(!tenMinutes || (mode == FolderMode.PAUSED && running && Bridge.state.value.enabled))
        persist(app) { putString("folderMode.$pin", mode.name) }
        invalidate(pin)
        if (tenMinutes) temporary[pin] = SystemClock.elapsedRealtime() + 600000
    }

    fun forget(app: Context, edit: SharedPreferences.Editor, pin: String) {
        // A new pairing with the same fingerprint must never inherit revoked grants.
        opaqueRows(app, pin, edit)
        for (group in groups) edit.remove("$group.$pin")
        edit.remove("folderMode.$pin")
        invalidate(pin)
    }

    private fun invalidate(pin: String, id: String? = null) {
        indices.invalidate { it.pin == pin && (id == null || it.grant == id) }
        if (id == null) {
            temporary.remove(pin)
            handles.remove(pin)
        } else handles[pin]?.values?.removeAll { it.grant == id }
        reads.values.filter { it.pin == pin && (id == null || it.grant.id == id) }.forEach { it.attempt.abort() }
    }

    fun grants(app: Context, pin: String): List<FolderGrant> = synchronized(lock) {
        val now = System.currentTimeMillis()
        stored(app, pin).filter { it.active(now) }
    }

    private val groups = listOf("folders", "deposits", "frozenFolders")

    // Preserve unknown objects verbatim, including numbers outside JSONObject's precision.
    private fun rawObjects(raw: String): List<String> = buildList {
        var depth = 0
        var start = 0
        var quoted = false
        var escaped = false
        for ((i, c) in raw.withIndex()) {
            when {
                escaped -> escaped = false
                quoted && c == '\\' -> escaped = true
                c == '"' -> quoted = !quoted
                !quoted && c == '{' -> if (depth++ == 0) start = i
                !quoted && c == '}' -> if (--depth == 0) add(raw.substring(start, i + 1))
            }
        }
    }

    // Keep frozen and upload-only grants unreadable on downgrade.
    private fun stored(app: Context, pin: String, known: MutableMap<String, JSONObject>? = null,
                       opaque: ((String, String) -> Unit)? = null): List<FolderGrant> = groups.flatMap { group ->
        val orphan = group != "folders" && !prefs(app).contains("folders.$pin")
        val raw = checkNotNull(prefs(app).getString("$group.$pin", "[]"))
        check(raw.length <= MAX_SHARE_CHARS)
        val array = JSONArray(raw)
        check(array.length() <= 64)
        val objects by lazy { rawObjects(raw).also { check(it.size == array.length()) } }
        (0 until array.length()).mapNotNull { i ->
            val g = array.getJSONObject(i)
            val name = if (g.has("access")) g.opt("access") else "READ"
            val access = FolderAccess.entries.firstOrNull { it.name == name }
            if (orphan || access == null) {
                opaque?.invoke(group, objects[i])
                return@mapNotNull null
            }
            val frozen = group == "frozenFolders"
            check(frozen || (group == "deposits") == (access == FolderAccess.DROP))
            check(known?.put(g.getString("id"), g) == null)
            FolderGrant(g.getString("id"), g.getString("tree").toUri(), g.getString("name"),
                g.getBoolean("tail"), g.getLong("until"), access, frozen)
        }
    }

    fun retainInbox(app: Context, tree: Uri) {
        prefs(app).edit { remove("folderWrite.$tree") }
    }
    fun reconcile(app: Context): Unit = synchronized(lock) {
        val now = System.currentTimeMillis()
        val active = PrivateFolders.trees(app).toMutableSet()
        val writable = mutableSetOf<Uri>()
        var deadline = Long.MAX_VALUE
        val keys = prefs(app).all.keys
        var opaque = keys.any { it.startsWith("opaqueFolders.") }
        val pins = keys.filter { it.substringBefore('.') in groups }.map { it.substringAfter('.') }.distinct()
        for (pin in pins) {
            val (keep, expired) = stored(app, pin) { _, _ -> opaque = true }.partition { it.active(now) }
            if (expired.isNotEmpty()) {
                expired.forEach { invalidate(pin, it.id) }
                store(app, pin, keep)
            }
            keep.forEach {
                active.add(it.tree)
                if (it.access.writable) writable.add(it.tree)
                if (it.until > 0) deadline = minOf(it.until, deadline)
            }
        }
        val resolver = app.contentResolver
        val permissions = if (opaque) emptyList() else runCatching { resolver.persistedUriPermissions.toList() }
            .onFailure { Diagnostics.warn(LogEvent.DOCUMENT_DENIED, it) }.getOrDefault(emptyList())
        for (permission in permissions) {
            val tree = permission.uri
            if (!safeTree(tree)) continue
            val owned = prefs(app).getBoolean("folderWrite.$tree", false)
            if (permission.isWritePermission && !owned) continue
            var flags = 0
            if (tree !in writable && permission.isWritePermission) flags = Intent.FLAG_GRANT_WRITE_URI_PERMISSION
            if (tree !in active && permission.isReadPermission) flags = flags or Intent.FLAG_GRANT_READ_URI_PERMISSION
            if (flags != 0) runCatching {
                resolver.releasePersistableUriPermission(tree, flags)
                if (owned) retainInbox(app, tree)
            }.onFailure { Diagnostics.warn(LogEvent.DOCUMENT_DENIED, it) }
        }
        expiry?.cancel()
        val application = app.applicationContext
        expiry = if (deadline == Long.MAX_VALUE) null else CoroutineScope(Dispatchers.IO).launch {
            delay((deadline - System.currentTimeMillis()).coerceAtLeast(1L))
            runCatching { reconcile(application) }.onFailure { Diagnostics.warn(LogEvent.SHARE_LOAD, it) }
        }
    }

    private fun opaqueRows(app: Context, pin: String, detach: SharedPreferences.Editor?,
                           known: MutableMap<String, JSONObject>? = null): Map<String, MutableList<String>> {
        val rows = groups.associateWith { mutableListOf<String>() }
        stored(app, pin, known) { group, raw -> rows.getValue(group).add(raw) }
        if (detach != null) {
            for ((group, objects) in rows) {
                if (objects.isNotEmpty()) detach.putString("opaqueFolders.$group." + folderId(), encode(objects))
                objects.clear()
            }
        }
        return rows
    }

    private fun encode(entries: List<String>): String {
        check(entries.size <= 64)
        return entries.joinToString(",", "[", "]").also { check(it.length <= MAX_SHARE_CHARS) }
    }

    private fun store(app: Context, pin: String, grants: List<FolderGrant>) = persist(app) {
        val orphan = !prefs(app).contains("folders.$pin")
        val known = mutableMapOf<String, JSONObject>()
        val rows = opaqueRows(app, pin, if (orphan) this else null, known)
        grants.forEach { g ->
            val group = when {
                g.frozen -> "frozenFolders"
                g.access == FolderAccess.DROP -> "deposits"
                else -> "folders"
            }
            rows.getValue(group).add((known[g.id] ?: JSONObject()).put("access", g.access.name).put("id", g.id)
                .put("tree", g.tree.toString()).put("name", g.name).put("tail", g.tail).put("until", g.until).toString())
        }
        for ((group, objects) in rows) putString("$group.$pin", encode(objects))
    }

    private fun expiration(minutes: Int): Long {
        require(minutes in listOf(0, 10, 60, 1440))
        return if (minutes == 0) 0 else System.currentTimeMillis() + minutes * 60000L
    }

    fun add(app: Context, peer: Computer, tree: Uri, alias: String, tail: Boolean, minutes: Int,
            access: FolderAccess = FolderAccess.READ) {
        val name = try {
            validFileName(alias.trim().encodeToByteArray())
        } catch (_: java.io.IOException) {
            throw FolderError(msg(R.string.invalid_share_name))
        }
        validateTree(app.contentResolver, tree, access.writable)
        val until = expiration(minutes)
        save(app, peer, null, FolderGrant(folderId(), tree, name, tail, until, access))
    }

    fun hasWritePermission(app: Context, tree: Uri) =
        app.contentResolver.persistedUriPermissions.any { it.uri == tree && it.isWritePermission }

    fun update(app: Context, peer: Computer, before: FolderGrant, access: FolderAccess = before.access,
               tail: Boolean = before.tail, frozen: Boolean = before.frozen, selected: Uri? = null,
               minutes: Int? = null) {
        if (!before.access.writable && access.writable) {
            require(selected == null || selected == before.tree)
            validateTree(app.contentResolver, before.tree, true)
        }
        val until = minutes?.let(::expiration) ?: before.until
        save(app, peer, before, before.copy(tail = tail, access = access, frozen = frozen, until = until), selected)
    }

    private fun save(app: Context, peer: Computer, before: FolderGrant?, grant: FolderGrant,
                     selected: Uri? = null) = change(peer.pin) {
        val current = checkNotNull(trusted(peer.pin))
        check(current.mobile == peer.mobile)
        val all = grants(app, peer.pin)
        if (before == null) {
            if (all.any { it.tree == grant.tree }) throw FolderError(msg(R.string.share_duplicate_folder))
            if (all.any { it.name == grant.name }) throw FolderError(msg(R.string.share_duplicate_name))
            if (all.size >= 64) throw FolderError(msg(R.string.share_limit))
        } else check(before in all)
        val checkAccess = !grant.frozen || before?.access != grant.access || before.tail != grant.tail || before.until != grant.until
        if (checkAccess) {
            if (!current.lanAllowed && !grant.tail) throw FolderError(msg(R.string.change_remote_access))
            if (grant.tail && (current.mobile || current.route?.run { enabled && receive } != true))
                throw FolderError(msg(R.string.enable_remote_first))
            val path = android.provider.DocumentsContract.getTreeDocumentId(grant.tree) + "/"
            if (all.any {
                val other = android.provider.DocumentsContract.getTreeDocumentId(it.tree) + "/"
                it.id != grant.id && (grant.access == FolderAccess.DROP) != (it.access == FolderAccess.DROP) &&
                    (path.startsWith(other, ignoreCase = true) || other.startsWith(path, ignoreCase = true))
            }) throw FolderError(msg(R.string.share_overlap))
        }
        val tree = grant.tree
        if (before != null && checkAccess && selected == null) {
            val held = app.contentResolver.persistedUriPermissions.any {
                it.uri == tree && it.isReadPermission && (!grant.access.writable || !before.access.writable || it.isWritePermission)
            }
            if (!held) throw FolderError(msg(R.string.share_permission_lost))
        }
        val acquireWrite = grant.access.writable && before?.access?.writable != true && !hasWritePermission(app, tree)
        if (acquireWrite) {
            check(before == null || selected == tree)
            prefs(app).edit(commit = true) { putBoolean("folderWrite.$tree", true) }
        }
        try {
            if (before == null || acquireWrite) {
                var flags = Intent.FLAG_GRANT_READ_URI_PERMISSION
                if (grant.access.writable) flags = flags or Intent.FLAG_GRANT_WRITE_URI_PERMISSION
                app.contentResolver.takePersistableUriPermission(tree, flags)
            }
            if (before != null) invalidate(peer.pin, before.id)
            store(app, peer.pin, if (before == null) all + grant else all.map { if (it == before) grant else it })
        } finally {
            reconcile(app.applicationContext)
        }
    }

    fun remove(app: Context, pin: String, handle: String) = change(pin) {
        val id = handle.removePrefix(SORT_PREFIX)
        store(app, pin, grants(app, pin).filterNot { it.id == id })
        invalidate(pin, id)
        reconcile(app.applicationContext)
    }

    private fun canServe(app: Context, pin: String, tail: Boolean): Boolean {
        val peer = trusted(pin) ?: return false
        if (!running || !Bridge.state.value.enabled) return false
        if (tail && (peer.mobile || peer.route?.run { enabled && receive } != true)) return false
        if (!tail && !peer.lanAllowed) return false
        return when (storedMode(app, pin)) {
            null -> false
            FolderMode.PAUSED -> minutesLeft(pin) > 0L
            FolderMode.FOREGROUND -> foreground != null
            FolderMode.RUNNING -> true
        }
    }

    private fun open(app: Context, pin: String, tail: Boolean) =
        if (canServe(app, pin, tail)) grants(app, pin).filter { !it.frozen && (!tail || it.tail) } else emptyList()

    private fun <T> opening(socket: Socket, pin: String, block: (Foreground?) -> T): T {
        val window = foreground
        return lock.authorizedPeer(socket, pin) { block(window) }
    }

    fun roots(app: Context, socket: Socket, pin: String, tail: Boolean) = opening(socket, pin) { window ->
        val items = open(app, pin, tail).map { FolderItem(SORT_PREFIX + it.id, it.name, -1, 0, it.access) }
        if (items.isNotEmpty() && (window == null || window !== foreground) && mode(app, pin) == FolderMode.FOREGROUND)
            emptyList() else items
    }

    fun begin(app: Context, socket: Socket, pin: String, tail: Boolean, id: String, attempt: SendAttempt,
              artwork: Boolean = false) =
        opening(socket, pin) { window ->
            val child = handles[pin]?.get(id)
            val grant = open(app, pin, tail).firstOrNull { it.id == (child?.grant ?: id.removePrefix(SORT_PREFIX)) }
                ?: throw FolderError(msg(R.string.unauthorized))
            check(socket !in reads)
            val foregroundOnly = mode(app, pin) == FolderMode.FOREGROUND
            synchronized(reads) {
                if (foregroundOnly && (window == null || window !== foreground))
                    throw FolderError(msg(R.string.unauthorized))
                reads[socket] = Read(pin, grant, attempt, if (foregroundOnly) window else null, tail, artwork)
            }
            if (!artwork) occupied.value = true
            Triple(grant, child, temporary[pin])
        }

    fun finish(socket: Socket) = synchronized(lock) {
        val read = synchronized(reads) { reads.remove(socket) }
        if (read?.artwork == false) occupied.value = reads.values.any { !it.artwork }
        Unit
    }

    fun checkRead(app: Context, socket: Socket, tail: Boolean, docs: List<SharedDocument> = emptyList()) =
        lock.authorized(socket) {
            val read = checkNotNull(reads[socket])
            check(lock.belongsTo(socket, read.pin))
            read.attempt.checkRunning()
            check(tail == read.tail && canServe(app, read.pin, tail) && read.grant.active(System.currentTimeMillis()))
            check(read.window == null || read.window === foreground)
            if (docs.isNotEmpty()) {
                check(docs.all { it.grant == read.grant.id })
                val cache = handles.getOrPut(read.pin) { LinkedHashMap(128, 0.75f, true) }
                docs.forEach { cache[it.item.id] = it }
                while (cache.size > 4096) cache.remove(cache.keys.first())
            }
        }

    fun checkWrite(app: Context, socket: Socket, tail: Boolean, grant: FolderGrant, attempt: SendAttempt) =
        synchronized(lock) {
            checkRead(app, socket, tail)
            val read = reads.getValue(socket)
            check(read.attempt === attempt && read.grant == grant && grant.access.writable)
            check(grant in open(app, read.pin, tail))
        }

    fun beginListing(app: Context, socket: Socket, key: DirectoryKey, offset: Int) = synchronized(lock) {
        checkRead(app, socket, key.tail)
        reads.getValue(socket).scanning = key
        indices.ordinary(key, offset)
    }

    fun publishListing(app: Context, socket: Socket, key: DirectoryKey, docs: List<SharedDocument>,
                       snapshot: FolderIndex?) = synchronized(lock) {
        check(reads.getValue(socket).scanning == key)
        checkRead(app, socket, key.tail, docs)
        if (snapshot != null) indices.retain(snapshot)
    }

    fun beginIndex(app: Context, socket: Socket, key: DirectoryKey, token: String) = synchronized(lock) {
        checkRead(app, socket, key.tail)
        if (token.isNotEmpty()) indices.lookup(token, key) else {
            reads.getValue(socket).scanning = key
            null
        }
    }

    fun publish(app: Context, socket: Socket, index: FolderIndex, query: SortedQuery, docs: List<SharedDocument>) =
        synchronized(lock) {
            val key = index.key
            checkRead(app, socket, key.tail)
            if (query.token.isNotEmpty()) indices.lookup(query.token, key)
            else if (reads.getValue(socket).scanning != key) throw DirectoryUnavailable(SORT_EXPIRED)
            checkRead(app, socket, key.tail, docs)
            indices.retain(index)
        }

    fun changed(parent: String) = synchronized(lock) {
        reads.values.forEach { if (it.scanning?.parent == parent) it.scanning = null }
        indices.invalidate { it.parent == parent }
    }

    fun thumbnailDocuments(app: Context, socket: Socket, tail: Boolean, parent: String, ids: List<String>) =
        synchronized(lock) {
            checkRead(app, socket, tail)
            val read = checkNotNull(reads[socket])
            check(read.artwork && read.grant.access != FolderAccess.DROP)
            val known = checkNotNull(handles[read.pin])
            ids.map { id ->
                val doc = checkNotNull(known[id])
                check(doc.grant == read.grant.id && doc.doc.substringBeforeLast('/') == parent &&
                    doc.item.hasThumbnail)
                doc
            }
        }

    @Synchronized fun activity(app: Context, pin: String, clear: Boolean = false): List<FolderEvent> {
        val p = app.getSharedPreferences("folder-access", Context.MODE_PRIVATE)
        if (clear) p.edit { remove(pin) }
        val raw = checkNotNull(p.getString(pin, "[]"))
        check(raw.length <= MAX_SHARE_CHARS)
        return JsonReader(StringReader(raw)).use { reader ->
            reader.beginArray()
            buildList {
                while (size < 100 && reader.hasNext()) {
                    reader.beginArray()
                    add(FolderEvent(reader.nextLong(), reader.nextString(), reader.nextString(), reader.nextString(),
                        reader.peek() == android.util.JsonToken.BOOLEAN && reader.nextBoolean()))
                    while (reader.hasNext()) reader.skipValue()
                    reader.endArray()
                }
            }
        }
    }

    @Synchronized fun note(app: Context, pin: String, route: String, action: String, name: String, denied: Boolean = false) {
        val previous = activity(app, pin)
        val rows = listOf(FolderEvent(System.currentTimeMillis(), route, action, name, denied)) + previous.take(99)
        val out = JSONArray()
        rows.forEach { out.put(JSONArray().put(it.time).put(it.route).put(it.action).put(it.name).put(it.denied)) }
        val raw = out.toString()
        check(raw.length <= MAX_SHARE_CHARS)
        app.getSharedPreferences("folder-access", Context.MODE_PRIVATE).edit { putString(pin, raw) }
    }
}
