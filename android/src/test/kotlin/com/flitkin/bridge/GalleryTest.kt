package com.flitkin.bridge

import android.app.Application
import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.net.Uri
import android.os.Environment
import android.os.ParcelFileDescriptor
import android.provider.MediaStore
import android.provider.MediaStore.MediaColumns
import androidx.test.core.app.ApplicationProvider
import java.io.*
import java.net.Socket
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.runBlocking
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowContentResolver

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35])
class GalleryTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val resolver = app.contentResolver
    private val body = ByteArray(2 * DISK_BLOCK + 17) { it.toByte() }
    private val digest = MessageDigest.getInstance("SHA-256").digest(body)
    private val files = mutableMapOf<Uri, File>()
    private val metadata = mutableMapOf<Uri, ContentValues>()
    private val provider = object : ContentProvider() {
        override fun onCreate() = true
        override fun getType(uri: Uri) = metadata.getValue(uri).getAsString(MediaColumns.MIME_TYPE)
        override fun insert(uri: Uri, values: ContentValues?): Uri {
            val file = ContentUris.withAppendedId(uri, files.size + 1L)
            metadata[file] = ContentValues(checkNotNull(values))
            files[file] = File.createTempFile("media", ".tmp", app.cacheDir)
            return file
        }
        override fun openFile(uri: Uri, mode: String) =
            ParcelFileDescriptor.open(files.getValue(uri), ParcelFileDescriptor.parseMode(mode))
        override fun query(uri: Uri, columns: Array<out String>?, where: String?, args: Array<out String>?, order: String?) =
            MatrixCursor(checkNotNull(columns)).apply {
                metadata[uri]?.let { values -> addRow(columns.map { values[it] }) }
            }
        override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?): Int {
            val row = metadata.getValue(uri)
            assertEquals(1, row.getAsInteger(MediaColumns.IS_PENDING))
            assertArrayEquals(body, files.getValue(uri).readBytes())
            row.putAll(values)
            return 1
        }
        override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int {
            assertEquals(1, metadata.remove(uri)!!.getAsInteger(MediaColumns.IS_PENDING))
            files.remove(uri)!!.delete()
            return 1
        }
    }

    @Before fun setup() {
        shadowOf(app).grantPermissions("${app.packageName}.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION")
        Environment.getExternalStorageDirectory().mkdirs()
        provider.attachInfo(app, ProviderInfo().also { it.authority = MediaStore.AUTHORITY })
        ShadowContentResolver.registerProviderInternal(MediaStore.AUTHORITY, provider)
    }

    private fun receive(name: String, gallery: Boolean): TransferRecord {
        val peer = Computer("peer", "Desktop")
        val meta = FileMetadata(name, body.size.toLong())
        val wire = Manifest(null, 1, 0, listOf(meta)).header() + body + digest
        val pull = FolderCall(peer, file = FolderItem("id", name, meta.size, 1), gallery = gallery)
        val power = PowerPolicy(app, RunMode.RESIDENT)
        lateinit var record: TransferRecord
        Socket().use { socket ->
            check(Computers.sessions.attach(socket, peer.pin) { true })
            try {
                Inbox.receive(app, socket, peer, DataInputStream(wire.inputStream()), DataOutputStream(ByteArrayOutputStream()),
                    power, pull, onSaved = { uri, actual, size, hash, _, _ ->
                        record = TransferRecord(uri, actual, peer.name, size, 42, digest = Base64.getEncoder().encodeToString(hash))
                    }) { it() }
            } finally {
                Computers.sessions.detach(socket)
                power.stop()
            }
        }
        return record
    }

    @Test fun directSaveBypassesCustomFolderAndKeepsGalleryReceiptUsable() = runBlocking {
        app.getSharedPreferences("inbox", Context.MODE_PRIVATE).edit()
            .putString("tree", "content://example.test/tree/root").commit()
        try {
            val movie = receive("movie.MOV", true)
            val uri = movie.receivedFile.location
            assertEquals(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, ContentUris.removeId(uri))
            assertEquals("Movies/FlitKin/", metadata.getValue(uri).getAsString(MediaColumns.RELATIVE_PATH))
            assertEquals("video/quicktime", movie.receivedFile.availableType(resolver))
            assertFalse(movie.canSaveToGallery)
            assertEquals(1, files.size)
            metadata.getValue(uri).put(MediaColumns.RELATIVE_PATH, Inbox.directory)
            assertNull(movie.receivedFile.availableType(resolver))
        } finally { Destination.select(app, null) }
    }

    @Test fun copyPreservesDownloadAndPublishesOriginalOnlyAfterVerification() = runBlocking {
        val photo = receive("camera.HEIC", false)
        assertTrue(photo.canSaveToGallery)
        assertFalse(photo.copy(sent = true).canSaveToGallery)
        assertFalse(photo.copy(name = "note.txt").canSaveToGallery)
        val original = photo.receivedFile.location
        assertEquals(MediaStore.Downloads.EXTERNAL_CONTENT_URI, ContentUris.removeId(original))
        Inbox.copyToGallery(resolver, photo)
        val copy = files.keys.single { it != original }
        assertEquals(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, ContentUris.removeId(copy))
        val values = metadata.getValue(copy)
        assertEquals("Pictures/FlitKin/", values.getAsString(MediaColumns.RELATIVE_PATH))
        assertEquals("image/heic", values.getAsString(MediaColumns.MIME_TYPE))
        assertEquals("camera.HEIC", values.getAsString(MediaColumns.DISPLAY_NAME))
        assertEquals(0, values.getAsInteger(MediaColumns.IS_PENDING))
        assertArrayEquals(body, files.getValue(original).readBytes())
        assertArrayEquals(body, files.getValue(copy).readBytes())
        files.getValue(original).writeBytes(ByteArray(body.size))
        assertTrue(runCatching { Inbox.copyToGallery(resolver, photo) }.isFailure)
        assertEquals(setOf(original, copy), files.keys)
    }
}
