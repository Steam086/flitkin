package com.flitkin.bridge

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.core.net.toUri
import androidx.lifecycle.lifecycleScope
import java.util.UUID
import kotlinx.coroutines.launch

internal const val BRIDGE_NOTIFICATION_ID = 70
private const val STATUS = "bridge"
internal const val RECEIVED = "received"
private const val LOCATION = "location"
private const val BATCH = "batch"
private const val PEER = "peer"

internal const val CLIPBOARD_SUCCESS = "clipboard_success"
internal const val CLIPBOARD_ISSUES = "clipboard_alerts"

private fun clipboardChannel(id: String, name: String, importance: Int) =
    NotificationChannel(id, name, importance).apply {
        setSound(null, null)
        enableVibration(false)
    }

internal fun Context.createBridgeChannels() {
    val manager = getSystemService(NotificationManager::class.java)
    manager.createNotificationChannels(listOf(
        NotificationChannel(STATUS, tr(R.string.connection_status), NotificationManager.IMPORTANCE_LOW),
        NotificationChannel(SENDING, tr(R.string.sending_channel), NotificationManager.IMPORTANCE_LOW),
        clipboardChannel(CLIP_SYNC_CHANNEL, tr(R.string.clip_sync), NotificationManager.IMPORTANCE_LOW),
        clipboardChannel(CLIPBOARD_SUCCESS, tr(R.string.quick_success_channel), NotificationManager.IMPORTANCE_LOW)
            .apply { setShowBadge(false) },
        clipboardChannel(CLIPBOARD_ISSUES, tr(R.string.quick_issue_channel), NotificationManager.IMPORTANCE_HIGH),
        NotificationChannel(RECEIVED, tr(R.string.receiving_channel), NotificationManager.IMPORTANCE_DEFAULT)
    ))
}

internal fun Context.refreshNotificationLanguage() {
    val manager = getSystemService(NotificationManager::class.java)
    if (Bridge.state.value.enabled && manager.areNotificationsEnabled()) {
        manager.notify(BRIDGE_NOTIFICATION_ID, bridgeNotification())
    } else if (manager.getNotificationChannel(STATUS) != null) createBridgeChannels()
    for ((id, title) in listOf("tray" to R.string.tray_import, "receive_requests" to R.string.receive_confirmation)) {
        manager.getNotificationChannel(id)?.let { channel ->
            channel.name = tr(title)
            manager.createNotificationChannel(channel)
        }
    }
    Incoming.request.value?.let { request ->
        if (manager.activeNotifications.any { it.id == REQUEST_NOTIFICATION_ID }) notifyRequest(request)
    }
}

internal fun Context.bridgeNotification(mode: RunMode = Bridge.state.value.mode): Notification {
    createBridgeChannels()
    val title = tr(R.string.mode_notification, mode.label)
    val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java),
        PendingIntent.FLAG_IMMUTABLE)
    fun quick(action: String, label: String): Notification.Action {
        val target = Intent(this, NotificationSend::class.java).setAction(action)
        if (action == QUICK_PASTE) target.addFlags(Intent.FLAG_ACTIVITY_NO_ANIMATION)
        val intent = PendingIntent.getActivity(this, 2, target, PendingIntent.FLAG_IMMUTABLE)
        return Notification.Action.Builder(null, label, intent).setAuthenticationRequired(true).build()
    }
    return Notification.Builder(this, STATUS)
        .setSmallIcon(R.drawable.ic_tile_bridge)
        .setContentTitle(title)
        .setContentIntent(open)
        .addAction(quick(QUICK_PASTE, tr(R.string.quick_paste)))
        .addAction(quick(QUICK_PHOTO, tr(R.string.quick_photo)))
        .setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        .setOngoing(true).setShowWhen(false).build()
}

private fun Context.canNotifyIncoming(): Boolean {
    if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
        != PackageManager.PERMISSION_GRANTED) return false
    val manager = getSystemService(NotificationManager::class.java)
    return manager.areNotificationsEnabled() &&
        manager.getNotificationChannel(RECEIVED)?.importance != NotificationManager.IMPORTANCE_NONE
}

internal fun Context.clearReceiving(notice: InboxNotice) {
    try {
        getSystemService(NotificationManager::class.java).cancel(notice.notificationTag, 1)
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.NOTIFICATION, e)
    }
}

internal fun Context.notifyReceiving(notice: InboxNotice) {
    if (!canNotifyIncoming()) return
    val percent = scaledBytes(notice.done, 100, notice.total).coerceIn(0, 100).toInt()
    val status = if (notice.done == notice.total) tr(R.string.verifying) else
        tr(R.string.detail_pair, tr(R.string.percentage, percent),
            tr(R.string.byte_progress, formatShortSize(notice.done), formatShortSize(notice.total)))
    notifyTransfer(notice.notificationTag, notice.title, notice.peer, status, percent, notice.total <= 0)
}

private fun Context.notifyTransfer(tag: String, title: String, peer: String, status: String, percent: Int,
                                   indeterminate: Boolean, download: Boolean = false) {
    val target = Intent(this, Main::class.java)
    if (download) target.action = SHOW_DOWNLOAD
    val open = PendingIntent.getActivity(this, 0, target, PendingIntent.FLAG_IMMUTABLE)
    fun progress(label: String) = androidx.core.app.NotificationCompat.Builder(this, RECEIVED)
        .setSmallIcon(R.drawable.ic_download)
        .setContentTitle(label).setContentText(status).setContentIntent(open)
        .setCategory(Notification.CATEGORY_PROGRESS).setProgress(100, percent, indeterminate)
        .setVisibility(androidx.core.app.NotificationCompat.VISIBILITY_PRIVATE)
        .setSilent(true).setOnlyAlertOnce(true).setOngoing(true).setShowWhen(false)
        .setTimeoutAfter(FINALIZE_TIMEOUT.toLong() + 60_000)
    val notification = progress(tr(R.string.detail_pair, title, peer))
        .setPublicVersion(progress(title).build()).build()
    getSystemService(NotificationManager::class.java).notify(tag, 1, notification)
}

internal const val SHOW_DOWNLOAD = "${BuildConfig.APPLICATION_ID}.SHOW_DOWNLOAD"

internal fun Context.notifyDownload(task: DownloadState) {
    val manager = getSystemService(NotificationManager::class.java)
    try {
        if (!canNotifyIncoming()) {
            if (task.finished) manager.cancel(task.id, 1)
            return
        }
        val latest = task.latest
        when {
            !task.finished -> notifyTransfer(task.id, tr(R.string.download_index, minOf(task.saved + 1, task.count), task.count),
                task.peer, task.status, task.percent, task.total <= 0, download = true)
            latest != null && task.saved == task.count -> notifyReceived(latest, task.saved, task.savedBytes, token = task.id)
            else -> {
                val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java).setAction(SHOW_DOWNLOAD),
                    PendingIntent.FLAG_IMMUTABLE)
                manager.notify(task.id, 1, Notification.Builder(this, RECEIVED)
                    .setSmallIcon(R.drawable.ic_download).setContentTitle(tr(R.string.download))
                    .setContentText(task.status).setStyle(Notification.BigTextStyle().bigText(task.status))
                    .setVisibility(Notification.VISIBILITY_PRIVATE).setContentIntent(open).setAutoCancel(true).build())
            }
        }
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.NOTIFICATION, e)
    }
}

internal fun Context.notifyReceived(file: TransferRecord, count: Int = 1, bytes: Long = file.size,
                                    notice: InboxNotice? = null,
                                    token: String = notice?.notificationTag ?: UUID.randomUUID().toString()) {
    if (!canNotifyIncoming()) {
        notice?.let { clearReceiving(it) }
        return
    }
    val manager = getSystemService(NotificationManager::class.java)

    // A document URI can expose filenames through notification metadata.
    val view = Intent(this, OpenReceivedFile::class.java).setIdentifier(token)
    val multiple = count > 1 && file.batchId != null && file.devicePin != null
    if (multiple) view.putExtra(BATCH, file.batchId).putExtra(PEER, file.devicePin)
    else view.putExtra(LOCATION, file.uri).putExtra(Intent.EXTRA_TITLE, file.name)
    val open = PendingIntent.getActivity(this, 0, view, PendingIntent.FLAG_IMMUTABLE)
    val title = if (notice?.problem != null) notice.title else qty(R.plurals.received_count, count)
    val size = formatSize(bytes)
    fun result(label: String, detail: String) = Notification.Builder(this, RECEIVED)
        .setSmallIcon(R.drawable.ic_download)
        .setContentTitle(label)
        .setContentText(detail)
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .addAction(Notification.Action.Builder(null, if (multiple) tr(R.string.view_batch) else tr(R.string.open_file), open).build())
        .setContentIntent(open)
        .setAutoCancel(true)
    val detail = if (count == 1) tr(R.string.detail_pair, file.name, size) else size
    val notification = result(tr(R.string.detail_pair, title, file.historyPeer), detail)
        .setPublicVersion(result(title, size).build()).build()
    manager.notify(token, 1, notification)
}

internal fun Context.notifyReceiveFailure(notice: InboxNotice) {
    val manager = getSystemService(NotificationManager::class.java)
    if (!canNotifyIncoming()) return clearReceiving(notice)
    val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java), PendingIntent.FLAG_IMMUTABLE)
    manager.notify(notice.notificationTag, 1, Notification.Builder(this, RECEIVED)
        .setSmallIcon(R.drawable.ic_download).setContentTitle(tr(R.string.receive_failed))
        .setContentText(notice.problem).setVisibility(Notification.VISIBILITY_PRIVATE)
        .setContentIntent(open).setAutoCancel(true).build())
}

class OpenReceivedFile : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val batch = intent.getStringExtra(BATCH)
        val peer = intent.getStringExtra(PEER)
        if (batch != null && peer != null) {
            inboxFeedback.read()
            val file = TransferRecord("", "", "", 0, 0, devicePin = peer, batchId = batch)
            setContent {
                BridgeTheme {
                    CompositionLocalProvider(LocalReceiptChecks provides remember { ReceiptChecks() }) {
                        ReceivedBatch(file) { finish() }
                    }
                }
            }
            return
        }
        val uri = intent.getStringExtra(LOCATION)?.toUri() ?: intent.data ?: return finish()
        val name = intent.getStringExtra(Intent.EXTRA_TITLE) ?: return finish()
        inboxFeedback.read()
        lifecycleScope.launch {
            val picker = FileAppPicker(this@OpenReceivedFile)
            ReceivedFile(uri, name).openIfAvailable(this@OpenReceivedFile, picker)
            finish()
        }
    }
}

internal const val REQUEST_NOTIFICATION_ID = 74

internal fun Context.notifyRequest(req: ReceiveRequest) {
    if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
        != PackageManager.PERMISSION_GRANTED) return
    val manager = getSystemService(NotificationManager::class.java)
    val remaining = req.until - android.os.SystemClock.elapsedRealtime()
    if (remaining <= 0) return
    val channel = "receive_requests"
    manager.createNotificationChannel(NotificationChannel(channel, tr(R.string.receive_confirmation), NotificationManager.IMPORTANCE_HIGH))
    val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java)
        .setAction("${BuildConfig.APPLICATION_ID}.RECEIVE").addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE)
    manager.notify(REQUEST_NOTIFICATION_ID, Notification.Builder(this, channel)
        .setSmallIcon(R.drawable.ic_download)
        .setContentTitle(qty(R.plurals.temporary_files, req.files.size))
        .setContentText(tr(R.string.tap_receive, formatSize(req.size)))
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .setContentIntent(open).setOnlyAlertOnce(true).setTimeoutAfter(minOf(60_000L, remaining)).setAutoCancel(true).build())
}
