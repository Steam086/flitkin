package com.flitkin.bridge

import android.Manifest
import android.app.*
import android.content.*
import android.content.pm.PackageManager
import android.database.MatrixCursor
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.os.*
import android.provider.OpenableColumns
import android.service.quicksettings.TileService
import android.widget.Toast
import java.io.ByteArrayOutputStream
import java.io.FileNotFoundException
import java.util.UUID

internal const val CLIP_SYNC_CHANNEL = "clip_sync"
private const val NOTICE_ID = 79
internal const val SYSTEM_TEXT_LIMIT = 128 * 1024

abstract class ClipboardTileService : TileService() {
    override fun onClick() {
        super.onClick()
        val pull = Runnable {
            val service = ClipSync.current
            if (service == null) Toast.makeText(this, tr(R.string.quick_off), Toast.LENGTH_SHORT).show()
            else service.probe(true)
        }
        if (isLocked) unlockAndRun(pull) else pull.run()
    }
}

private const val DISMISS_CLIP = "com.flitkin.bridge.DISMISS_CLIP"

class AcceptClipboard : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val token = intent.identifier ?: return
        when (intent.action) {
            DISMISS_CLIP -> ClipSync.current?.dismiss(token)
            null -> ClipSync.current?.accept(token)
        }
    }
}

internal fun Context.cancelClipNotification() {
    runCatching { getSystemService(NotificationManager::class.java).cancel(NOTICE_ID) }
}
internal fun Context.clipNotification(notice: ClipNotice, remaining: Long) {
    if (remaining <= 0 || Build.VERSION.SDK_INT >= 33 &&
        checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
    runCatching {
        fun action(name: String?) = PendingIntent.getBroadcast(this, 0,
            Intent(this, AcceptClipboard::class.java).setAction(name).setIdentifier(notice.token),
            PendingIntent.FLAG_IMMUTABLE)
        val notification = Notification.Builder(this, CLIP_SYNC_CHANNEL)
            .setSmallIcon(R.drawable.ic_clipboard)
            .setVisibility(Notification.VISIBILITY_SECRET)
            .setContentTitle(tr(R.string.clip_sync_ready))
            .setContentText(if (notice.count > 0) notice.label else tr(R.string.clip_sync_tap))
            .setSubText(notice.details)
            .addAction(Notification.Action.Builder(null, notice.dismissLabel, action(DISMISS_CLIP))
                .setAuthenticationRequired(true).build())
            .setWhen(System.currentTimeMillis() + remaining)
            .setUsesChronometer(true).setChronometerCountDown(true)
            .setContentIntent(action(null)).setAutoCancel(true).setOnlyAlertOnce(true)
            .setTimeoutAfter(remaining).build()
        getSystemService(NotificationManager::class.java).notify(NOTICE_ID, notification)
    }
}

internal fun clipboardPng(bytes: ByteArray): ByteArray {
    require(bytes.size in 1..ClipWire.LIMIT)
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    val pixels = bounds.outWidth.toLong() * bounds.outHeight
    require(bounds.outWidth in 1..16384 && bounds.outHeight in 1..16384 && pixels <= 16_000_000 &&
        pixels * 4 < Runtime.getRuntime().maxMemory() / 3)
    val bitmap = checkNotNull(BitmapFactory.decodeByteArray(bytes, 0, bytes.size))
    try {
        val out = object : ByteArrayOutputStream() {
            override fun write(b: ByteArray, off: Int, len: Int) {
                require(len <= ClipWire.LIMIT - count)
                super.write(b, off, len)
            }
        }
        check(bitmap.compress(Bitmap.CompressFormat.PNG, 100, out))
        return out.toByteArray()
    } finally { bitmap.recycle() }
}

internal fun Context.writeSyncedClip(f: ClipFrame) {
    val body = checkNotNull(f.data)
    val manager = getSystemService(ClipboardManager::class.java)
    val label = tr(R.string.clip_sync)
    val text = f.type and 3 == ClipWire.TEXT
    val image = if (!text) clipboardPng(body) else null
    val clip = if (image == null) {
        require(body.size <= SYSTEM_TEXT_LIMIT)
        ClipData.newPlainText(label, body.decodeToString(throwOnInvalidSequence = true))
    } else ClipData(label, arrayOf("image/png"), ClipData.Item(ClipImageProvider.prepare(image)))
    clip.description.extras = PersistableBundle().apply {
        putBoolean("android.content.extra.IS_SENSITIVE", true)
    }
    try {
        check(clipUnlocked())
        manager.setPrimaryClip(clip)
        ClipImageProvider.complete(image != null)
    } catch (e: Exception) {
        ClipImageProvider.discardPending()
        throw e
    }
}

class ClipImageProvider : ContentProvider() {
    companion object {
        private class Entry(val bytes: ByteArray) {
            val uri: Uri = Uri.Builder().scheme("content").authority(BuildConfig.APPLICATION_ID + ".clipimage")
                .appendPath(UUID.randomUUID().toString()).build()
            val until = SystemClock.elapsedRealtime() + ClipWire.RETAIN
        }
        private var current: Entry? = null
        private var pending: Entry? = null
        @Synchronized fun prepare(bytes: ByteArray): Uri {
            val uri = Entry(bytes).also { pending = it }.uri
            Handler(Looper.getMainLooper()).postDelayed({ expire(uri) }, ClipWire.RETAIN)
            return uri
        }
        @Synchronized private fun expire(uri: Uri) {
            if (current?.uri == uri) current = null
            if (pending?.uri == uri) pending = null
        }
        @Synchronized fun complete(image: Boolean) { current = pending.takeIf { image }; pending = null }
        @Synchronized fun discardPending() { pending = null }
        @Synchronized private fun get(uri: Uri): ByteArray =
            listOfNotNull(current, pending).firstOrNull {
                it.uri == uri && SystemClock.elapsedRealtime() < it.until
            }?.bytes ?: throw FileNotFoundException()
    }
    override fun onCreate() = true
    override fun getType(uri: Uri) = "image/png"
    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        if (mode != "r") throw SecurityException()
        return openPipeHelper(uri, "image/png", null, get(uri)) { pipe, _, _, _, bytes ->
            runCatching { ParcelFileDescriptor.AutoCloseOutputStream(pipe).use { it.write(bytes) } }
        }
    }
    override fun query(uri: Uri, projection: Array<out String>?, selection: String?,
                       selectionArgs: Array<out String>?, sortOrder: String?): MatrixCursor? {
        val bytes = try { get(uri) } catch (_: FileNotFoundException) { return null }
        val fields = mapOf(OpenableColumns.DISPLAY_NAME to "Clipboard.png", OpenableColumns.SIZE to bytes.size)
        val keys = projection?.filter { it in fields } ?: fields.keys.toList()
        return MatrixCursor(keys.toTypedArray(), 1).apply { addRow(keys.map { fields[it] }) }
    }
    override fun insert(uri: Uri, values: ContentValues?): Uri = throw UnsupportedOperationException()
    override fun update(uri: Uri, values: ContentValues?, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException()
    override fun delete(uri: Uri, selection: String?, selectionArgs: Array<out String>?): Int =
        throw UnsupportedOperationException()
}
