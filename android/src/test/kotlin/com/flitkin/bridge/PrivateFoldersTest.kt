package com.flitkin.bridge

import android.content.*
import android.content.pm.ProviderInfo
import android.content.res.AssetFileDescriptor
import android.database.MatrixCursor
import android.net.Uri
import android.os.Bundle
import android.os.CancellationSignal
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.OpenableColumns
import androidx.test.core.app.ApplicationProvider
import java.io.File
import java.net.InetAddress
import java.time.Duration
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowContentResolver
import org.robolectric.shadows.ShadowSystemClock

internal class LocalDocuments(private val app: Context) : ContentProvider() {
    private val authority = "com.android.externalstorage.documents"
    fun tree(id: String) = DocumentsContract.buildTreeDocumentUri(authority, id)
    val root = tree("primary:Documents/Sketches")
    val other = tree("card:Reports")
    var name = "Cafe\u0301.txt"
    var bytes = "draft".encodeToByteArray()
    var modified = 42L
    var allowChild = true
    var extraFiles = emptyList<String>()
    var scans = 0
    var thumbnailRequests = 0
    var supportsThumbnail = false
    var opens = 0
    var onThumbnail: ((CancellationSignal?) -> Unit)? = null
    var onScan: ((CancellationSignal?) -> Unit)? = null
    var onFileQuery: ((CancellationSignal?) -> Unit)? = null
    var denied: Uri? = null
    var virtual = false

    init {
        attachInfo(app, ProviderInfo().also { it.authority = authority })
        ShadowContentResolver.registerProviderInternal(authority, this)
    }

    override fun onCreate() = true
    override fun getType(uri: Uri) = "text/plain"
    override fun insert(uri: Uri, values: ContentValues?): Uri = error("Unexpected write")
    override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?): Int = error("Unexpected write")
    override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int = error("Unexpected delete")
    override fun call(method: String, arg: String?, extras: Bundle?) = Bundle().apply {
        check(method == "android:isChildDocument")
        putBoolean("result", allowChild)
    }
    override fun openTypedAssetFile(uri: Uri, mimeTypeFilter: String, opts: Bundle?,
                                    signal: CancellationSignal?): AssetFileDescriptor? {
        if (opts?.containsKey(ContentResolver.EXTRA_SIZE) == true) {
            thumbnailRequests++
            onThumbnail?.invoke(signal)
            throw java.io.FileNotFoundException()
        }
        return super.openTypedAssetFile(uri, mimeTypeFilter, opts, signal)
    }
    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        check(mode == "r" && DocumentsContract.getDocumentId(uri).endsWith("/$name"))
        opens++
        val file = File(app.cacheDir, "test-source").apply { writeBytes(bytes) }
        return ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)
    }
    override fun query(uri: Uri, projection: Array<out String>?, selection: String?, args: Array<out String>?, order: String?) =
        query(uri, projection, selection, args, order, null)

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                       args: Array<out String>?, order: String?, signal: CancellationSignal?): MatrixCursor {
        val id = DocumentsContract.getDocumentId(uri)
        if (id.endsWith("/$name")) onFileQuery?.invoke(signal)
        if (denied?.let { DocumentsContract.getTreeDocumentId(it) == id } == true) throw SecurityException()
        val result = MatrixCursor(checkNotNull(projection))
        fun add(doc: String, dir: Boolean, flags: Int = 0, label: String = doc.substringAfterLast('/').substringAfter(':')) {
            val values = mapOf(Document.COLUMN_DOCUMENT_ID to doc, OpenableColumns.DISPLAY_NAME to label,
                Document.COLUMN_MIME_TYPE to if (dir) Document.MIME_TYPE_DIR else "text/plain",
                OpenableColumns.SIZE to if (dir) null else bytes.size, Document.COLUMN_LAST_MODIFIED to modified,
                Document.COLUMN_FLAGS to if (dir) Document.FLAG_DIR_SUPPORTS_CREATE else flags)
            result.addRow(projection.map { values[it] })
        }
        if (uri.lastPathSegment == "children") {
            scans++
            onScan?.invoke(signal)
            if (id.endsWith("/Notes")) {
                add("$id/$name", false)
                for (extra in extraFiles) add("$id/$extra", false)
            } else {
                add("$id/Notes", true)
                add("$id/.private", false)
                add("$id/../escape", false, label = "escape")
                add("$id/virtual", false, Document.FLAG_VIRTUAL_DOCUMENT)
                add("$id/missing", false, Document.FLAG_PARTIAL)
                add("$id/FlitKin-${"0".repeat(32)}.part", false)
            }
        } else add(id, !id.endsWith("/$name") && id.substringAfterLast('/') !in extraFiles, when {
            virtual -> Document.FLAG_VIRTUAL_DOCUMENT
            supportsThumbnail -> Document.FLAG_SUPPORTS_THUMBNAIL
            else -> 0
        })
        return result
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PrivateFoldersTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val docs = LocalDocuments(app)
    private val root = docs.root
    private val other = docs.other
    private val resolver = app.contentResolver
    private val read = Intent.FLAG_GRANT_READ_URI_PERMISSION
    private val write = Intent.FLAG_GRANT_WRITE_URI_PERMISSION
    private val peer = Computer("trusted", "Design laptop")
    private fun held(tree: Uri) = resolver.persistedUriPermissions.singleOrNull { it.uri == tree }

    @Test fun unknownAccessSurvivesEditsAndSuspendsPermissionCleanup() {
        val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        val key = "folders.${peer.pin}"
        val opaque = """{"access":"FUTURE", "extra":{"bytes":[1,2345678990123456789012],"nested":"}{"},"until":1}"""
        try {
            FolderShares.add(app, peer, root, "Drawings", false, 0, FolderAccess.ADD)
            val id = FolderShares.grants(app, peer.pin).single().id
            val known = prefs.getString(key, null)!!.dropLast(1)
            val extra = """{"future":{"nested":[1,true]},"""
            prefs.edit().putString(key, known.replaceFirst("{", extra) + ",$opaque]").commit()
            FolderShares.update(app, peer, FolderShares.grants(app, peer.pin).single(), minutes = 10)
            val updated = org.json.JSONArray(prefs.getString(key, null))
            val row = (0 until updated.length()).map(updated::getJSONObject).single { it.optString("id") == id }
            assertTrue(row.getLong("until") > 0)
            assertTrue(row.getJSONObject("future").getJSONArray("nested").getBoolean(1))
            assertEquals(id, FolderShares.grants(app, peer.pin).single().id)
            FolderShares.remove(app, peer.pin, id)
            assertEquals("[$opaque]", prefs.getString(key, null))
            assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
            assertTrue(held(root)!!.isWritePermission && held(root)!!.isReadPermission)
            prefs.edit().remove(key).putString("deposits.other", "[$opaque]").commit()
            FolderShares.reconcile(app)
            assertTrue(held(root)!!.isWritePermission)
            prefs.edit().remove("deposits.other").commit()
            FolderShares.reconcile(app)
            assertNull(held(root))
        } finally {
            prefs.edit().remove(key).remove("deposits.other").commit()
            Computers.remove(app, peer.pin)
        }
    }

    @Test fun revokedOpaqueGrantsStayDetachedAndProtectPermissions() {
        val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
        val opaque = """{"access":"FUTURE", "tree":"$root"}"""
        fun pair() = Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        pair()
        FolderShares.add(app, peer, root, "Drawings", false, 0, FolderAccess.ADD)
        val key = "folders." + peer.pin
        val rows = prefs.getString(key, null)!!.dropLast(1)
        prefs.edit().putString(key, "$rows,$opaque]").commit()
        Computers.remove(app, peer.pin)
        assertTrue(prefs.all.values.any { it == "[$opaque]" })
        assertTrue(held(root)!!.isWritePermission)
        pair()
        try {
            assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
            assertFalse(prefs.contains(key))
        } finally {
            Computers.remove(app, peer.pin)
        }
    }

    @Test fun unknownModesCannotOpenRoutesOrForegroundShares() {
        val prefs = app.getSharedPreferences("computers", Context.MODE_PRIVATE)
        val pin = "future"
        prefs.edit().putString("peer.$pin", "Future").putString("tail.$pin", "100.64.0.8")
            .putString("mode.$pin", "FUTURE").putString("folderMode.$pin", "FUTURE")
            .putString("peer.default", "Default").putString("tail.default", "100.64.0.9").commit()
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            assertEquals(RouteMode.AUTO, Computers.all.value.single { it.pin == "default" }.route?.mode)
            assertFalse(Computers.trusted(pin))
            assertNull(Computers.keys[pin])
            val source = InetAddress.getLoopbackAddress()
            Computers.probing(pin, source, Long.MAX_VALUE) {
                assertFalse(Computers.trusted(pin))
                assertFalse(Computers.allowed(pin, TAIL_PROBE, 0, source))
            }
            assertFalse(Computers.all.value.any { it.pin == pin && it.route?.enabled == true })
            assertEquals(FolderMode.PAUSED, FolderShares.mode(app, pin))
            assertThrows(IllegalStateException::class.java) {
                Computers.savePair(app, pin, "Replacement", false, InetAddress.getLoopbackAddress(), null, true)
            }
            assertEquals("FUTURE", prefs.getString("mode.$pin", null))
            assertEquals("FUTURE", prefs.getString("folderMode.$pin", null))
        } finally {
            prefs.edit().remove("mode.$pin").commit()
            Computers.remove(app, pin)
            Computers.remove(app, "default")
            Computers.remove(app, peer.pin)
        }
    }

    @Test fun independentReadReferencesSurviveReconciliationAndNeverCreateShares() {
        PrivateFolders.add(app, root)
        PrivateFolders.add(app, root)
        PrivateFolders.add(app, other)
        FolderShares.reconcile(app)
        assertEquals(setOf(root, other), PrivateFolders.trees(app).toSet())
        assertTrue(Computers.all.value.isEmpty())
        assertTrue(FolderShares.grants(app, peer.pin).isEmpty())
        assertTrue(resolver.persistedUriPermissions.all { it.isReadPermission && !it.isWritePermission })
        PrivateFolders.forget(app, root)
        assertNull(held(root))
        assertTrue(held(other)!!.isReadPermission)
        resolver.releasePersistableUriPermission(other, read)
        assertThrows(Exception::class.java) { PrivateFolders.checkAccess(app, other) }
        PrivateFolders.add(app, other)
        PrivateFolders.checkAccess(app, other)
    }

    @Test fun sharesAndInboxRetainTheirOwnPermissionsInEitherRemovalOrder() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        try {
            PrivateFolders.add(app, root)
            FolderShares.add(app, peer, root, "Drawings", false, 0, FolderAccess.ADD)
            assertTrue(held(root)!!.isWritePermission)
            FolderShares.remove(app, peer.pin, FolderShares.grants(app, peer.pin).single().id)
            assertTrue(held(root)!!.isReadPermission)
            assertFalse(held(root)!!.isWritePermission)
            FolderShares.add(app, peer, root, "Drawings", false, 0, FolderAccess.READ)
            PrivateFolders.forget(app, root)
            assertTrue(held(root)!!.isReadPermission)
            assertThrows(Exception::class.java) { PrivateFolders.checkAccess(app, root) }
            assertEquals(root, FolderShares.grants(app, peer.pin).single().tree)
            assertFalse(PrivateFolders.add(app, root))
            assertTrue(PrivateFolders.trees(app).isEmpty())
            assertTrue(PrivateFolders.add(app, root, allowOverlap = true))
            PrivateFolders.forget(app, root)
            resolver.takePersistableUriPermission(other, read or write)
            FolderShares.retainInbox(app, other)
            PrivateFolders.add(app, other)
            PrivateFolders.forget(app, other)
            assertTrue(held(other)!!.isReadPermission && held(other)!!.isWritePermission)
        } finally { Computers.remove(app, peer.pin) }
        assertNull(held(root))
    }

    @Test fun onlyOrdinarySubtreesQualifyAndOverlapIsSegmentBased() {
        for (path in listOf("primary:", "primary:Android/data/private", "primary:Drawings/.hidden", "primary:Pictures/../Movies")) {
            assertThrows(Exception::class.java) { PrivateFolders.add(app, docs.tree(path)) }
        }
        assertThrows(Exception::class.java) { PrivateFolders.add(app, DocumentsContract.buildTreeDocumentUri("cloud", "drive:Docs")) }
        assertTrue(PrivateFolders.trees(app).isEmpty())
        assertTrue(resolver.persistedUriPermissions.isEmpty())
        assertTrue(root.overlapsTree(root))
        assertTrue(root.overlapsTree(docs.tree("primary:documents")))
        assertTrue(root.overlapsTree(docs.tree("primary:Documents/Sketches/Drafts")))
        assertFalse(root.overlapsTree(docs.tree("primary:Documents/Sketches-old")))
        assertFalse(root.overlapsTree(docs.tree("card:Documents/Sketches")))
    }

    @Test fun boundedIndexReusesNamesAndRejectsStaleReadsWithoutAReceiver() = runBlocking {
        PrivateFolders.add(app, root)
        PrivateFolders.add(app, other)
        docs.denied = other
        val index = LocalFileIndex(PrivateFolders.trees(app))
        index.build(app)
        assertNull(index.sources.getValue(other).value)
        val names = checkNotNull(index.sources.getValue(root).value)
        assertEquals(2, names.state.value.scanned)
        assertEquals("Notes", names.completed("nts").results.rows.single().name)
        val hit = names.completed("CAFÉ").results.rows.single()
        assertEquals("/Notes/${docs.name}", hit.path)
        assertEquals(2, docs.scans)
        val file = LocalDocument(root, hit)
        val source = file.sendSource(app)
        assertEquals("primary:Documents/Sketches${hit.path}", DocumentsContract.getDocumentId(source.uri))
        val meta = FileMetadata("Café.txt", 5)
        docs.bytes = "other".encodeToByteArray()
        assertThrows(SourceChanged::class.java) { source.openVerified(resolver, meta).use { it.read() } }
        docs.modified++
        assertThrows(Exception::class.java) { file.verify(app) }
        docs.modified--
        docs.virtual = true
        assertThrows(Exception::class.java) { file.verify(app) }
        docs.virtual = false
        docs.allowChild = false
        assertThrows(Exception::class.java) { file.verify(app) }
        docs.allowChild = true
        PrivateFolders.forget(app, root)
        index.validate(app)
        assertNull(index.sources.getValue(root).value)
        assertThrows(Exception::class.java) { file.verify(app) }
        Unit
    }

    @Test fun directoryReordersWithoutReadingChildrenAndRefreshesOnlyChangedRows() = runBlocking {
        PrivateFolders.add(app, root)
        val folder = LocalDirectory(root, SearchName("/Notes", true))
        val cache = LocalDirectoryCache(root)
        docs.extraFiles = listOf("drawing10.pdf", "drawing2.pdf")
        val published = mutableListOf<LocalSnapshot>()
        val order = FolderOrder(descending = true)
        cache.load(app, folder, FolderOrder(), null, published::add)
        assertEquals(listOf(docs.name, "drawing2.pdf", "drawing10.pdf"), published.single().items.map { it.name })
        cache.load(app, folder, order, published.single(), published::add)
        assertEquals(listOf("drawing10.pdf", "drawing2.pdf", docs.name), published.last().items.map { it.name })
        assertEquals(1, docs.scans)
        val saved = published.last()
        published.clear()
        ShadowSystemClock.advanceBy(Duration.ofSeconds(16))
        cache.load(app, folder, order, null, published::add)
        assertSame(saved, published.single())
        assertEquals(2, docs.scans)
        published.clear()
        docs.name = "Updated.txt"
        ShadowSystemClock.advanceBy(Duration.ofSeconds(16))
        cache.load(app, folder, order, null, published::add)
        assertEquals(2, published.size)
        assertEquals(docs.name, published.last().items.first().name)
        docs.modified++
        docs.name = "Newest.txt"
        published.clear()
        cache.load(app, folder, order, null, published::add)
        assertEquals(docs.name, published.single().items.first().name)
        assertEquals(4, docs.scans)
        resolver.releasePersistableUriPermission(root, read)
        published.clear()
        assertTrue(runCatching { cache.load(app, folder, order, null, published::add) }.isFailure)
        assertTrue(published.isEmpty())
        assertEquals(4, docs.scans)
    }

    @Test fun directoryCacheIsBoundedAndNeverReusesPartialScans() = runBlocking {
        PrivateFolders.add(app, root)
        val folder = LocalDirectory(root)
        val cache = LocalDirectoryCache(root, 600)
        suspend fun load(dir: LocalDirectory) {
            cache.load(app, dir, FolderOrder(), null) { assertEquals(listOf("Notes"), it.items.map { row -> row.name }) }
        }
        load(folder)
        load(folder)
        assertEquals(1, docs.scans)
        load(LocalDirectory(root, SearchName("/Design", true)))
        load(folder)
        assertEquals(3, docs.scans)
        cache.clear()
        docs.onScan = { ShadowSystemClock.advanceBy(Duration.ofSeconds(16)) }
        cache.load(app, folder, FolderOrder(), null) { assertFalse(it.complete) }
        docs.onScan = null
        load(folder)
        assertEquals(5, docs.scans)
        assertTrue(runCatching { load(LocalDirectory(other)) }.isFailure)
        val many = LocalDirectoryCache(root)
        repeat(17) { many.load(app, LocalDirectory(root, SearchName("/D$it", true)), FolderOrder(), null) {} }
        many.load(app, LocalDirectory(root, SearchName("/D0", true)), FolderOrder(), null) {}
        assertEquals(23, docs.scans)
    }

    @Test fun localGridAndViewerCanJumpAcrossPagesWithoutRequests() {
        val items = List(8 * FOLDER_PAGE_SIZE) { FolderItem("local:$it", "Page$it.jpg", 42, 100) }
        val window = LocalListing(app, root, "", LocalSnapshot(items), 193).window
        assertTrue(window.loadedIds(items.lastIndex).size <= 3 * FOLDER_PAGE_SIZE)
        for (index in listOf(0, 128, 390, items.lastIndex, 7)) {
            assertEquals(items[index], window.row(index)?.display)
            assertEquals(items[index], window[index])
            assertNull(window.missing(index, index))
            assertEquals(items[index], window.batch(batchStart(index))?.get(index % FOLDER_PAGE_SIZE))
            assertEquals(items[index], MediaNavigator(window).initial(index).let { it.first[it.second] })
        }
    }

    @Test fun localPhotosTryProviderBeforeFallbackAndRecheckAfterDecoding() = runBlocking {
        PrivateFolders.add(app, root)
        docs.name = "Page.jpg"
        docs.supportsThumbnail = true
        docs.onThumbnail = { docs.modified++ }
        val row = SearchName("/Notes", docs.name, false, docs.bytes.size.toLong(), docs.modified)
        var status: MediaStatus? = null
        localMediaLoader(app) { LocalDocument(root, row) }(listOf(row.localItem(0)), MediaVariant.THUMB) { _, header, image ->
            status = header.status
            assertNull(image)
        }
        assertEquals(1, docs.thumbnailRequests)
        assertEquals(MediaStatus.STALE, status)
    }

    @Test fun leavingLocalGridCancelsProviderThumbnail() = runBlocking {
        PrivateFolders.add(app, root)
        docs.name = "Page.jpg"
        docs.supportsThumbnail = true
        val started = CompletableDeferred<Unit>()
        val cancelled = CountDownLatch(1)
        docs.onThumbnail = { signal ->
            signal?.setOnCancelListener { cancelled.countDown() }
            started.complete(Unit)
            cancelled.await(4, TimeUnit.SECONDS)
        }
        val row = SearchName("/Notes", docs.name, false, docs.bytes.size.toLong(), docs.modified)
        val job = launch {
            localMediaLoader(app) { LocalDocument(root, row) }(listOf(row.localItem(0)), MediaVariant.THUMB) { _, _, _ -> fail() }
        }
        withTimeout(5000) { started.await() }
        job.cancelAndJoin()
        assertEquals(0L, cancelled.count)
    }

    @Test fun traversalTimeLimitIsPartialAndCancellationReachesProvider() = runBlocking {
        PrivateFolders.add(app, root)
        docs.onScan = { ShadowSystemClock.advanceBy(Duration.ofMinutes(1)) }
        val budget = LocalScanBudget()
        assertFalse(scanLocalFolder(app, root, null, budget) { fail("over budget") })
        val started = CompletableDeferred<Unit>()
        val cancelled = CountDownLatch(1)
        docs.onScan = { signal ->
            signal?.setOnCancelListener { cancelled.countDown() }
            started.complete(Unit)
            cancelled.await(4, TimeUnit.SECONDS)
        }
        val job = launch { scanLocalFolder(app, root, null, LocalScanBudget()) { fail("cancelled") } }
        withTimeout(5000) { started.await() }
        job.cancelAndJoin()
        assertEquals(0L, cancelled.count)
    }

    @Test fun deviceSearchSkipsDropBoxesAndReresolvesUnderOriginalGrantAndRoute() = runBlocking {
        val share = FolderItem("root", "Drafts", -1, 0, FolderAccess.READ)
        val drop = share.copy(id = "drop", access = FolderAccess.DROP)
        val list = FolderPage("LAN", listOf(share, drop))
        val hit = SearchName("/Notes", "Annual.pdf", false, 42, 56)
        var authorized = true
        var current = hit.displayItem().copy(id = "file")
        var route = "LAN"
        val calls = mutableListOf<String>()
        fun search(root: FolderItem): FolderSearch = FolderSearch(root.id, list.route,
            verify = { check(authorized) }, provider = {
                calls.add(root.id)
                ProviderMatches(it.text, ScanState(done = true), SearchResults(listOf(hit), 1, it.text.searchPattern()))
            }) { parent, _ ->
                FolderPage(route, listOf(if (parent == root.id) FolderItem("notes", "Notes", -1, 0) else current))
            }
        val result = searchDevice(peer, "ann", list, ::search).folders.single()
        assertEquals(listOf(share.id), calls)
        val resolved = result.resolve(hit, FolderOrder())
        assertEquals(listOf("root", "notes"), resolved.path.map { it.id })
        assertEquals(current, resolved.page?.items?.single())
        current = current.copy(modified = 57)
        assertTrue(runCatching { result.resolve(hit, FolderOrder()) }.isFailure)
        current = current.copy(modified = 56)
        route = "Tailscale"
        assertTrue(runCatching { result.resolve(hit, FolderOrder()) }.isFailure)
        route = "LAN"
        authorized = false
        assertTrue(runCatching { result.resolve(hit, FolderOrder()) }.isFailure)
        assertTrue(runCatching { searchDevice(peer.copy(expires = Long.MAX_VALUE), "ann", list, ::search) }.isFailure)
        assertTrue(runCatching { searchDevice(peer, " ", list, ::search) }.isFailure)
        assertEquals(1, calls.size)
    }
}
