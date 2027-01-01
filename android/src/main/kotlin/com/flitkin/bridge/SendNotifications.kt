package com.flitkin.bridge

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.SystemClock
import android.view.View
import android.widget.RemoteViews
import android.widget.Toast
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*

internal const val SHOW_SEND = "${BuildConfig.APPLICATION_ID}.SHOW_SEND"
internal const val CANCEL_SEND = "${BuildConfig.APPLICATION_ID}.CANCEL_SEND"
internal const val SENDING = "sending"
private const val SEND_ID = 71
private const val CLIPBOARD_ISSUE_ID = 75
private const val CLIPBOARD_SUCCESS_ID = 76

internal fun Context.canNotifySend(): Boolean {
    val manager = getSystemService(NotificationManager::class.java)
    return manager.areNotificationsEnabled() &&
        manager.getNotificationChannel(SENDING)?.importance != NotificationManager.IMPORTANCE_NONE
}

internal fun Context.clearClipboardNotices() {
    val manager = getSystemService(NotificationManager::class.java)
    try {
        manager.cancel(CLIPBOARD_ISSUE_ID)
        manager.cancel(CLIPBOARD_SUCCESS_ID)
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.NOTIFICATION, e)
    }
}

internal fun Context.clipboardIssue(problem: UiMessage) =
    clipboardNotice(tr(R.string.quick_instant_failed), problem.render())

internal fun Context.clipboardResult(problem: UiMessage?) {
    when (problem) {
        null -> clipboardNotice(tr(R.string.clipboard_updated), success = true)
        ClipboardUnconfirmed -> clipboardNotice(tr(R.string.quick_instant_unconfirmed),
            tr(R.string.quick_instant_check))
        else -> clipboardIssue(problem)
    }
}

private fun Context.clipboardNotice(title: String, detail: String? = null, success: Boolean = false) {
    val manager = getSystemService(NotificationManager::class.java)
    try {
        val channel = if (success) CLIPBOARD_SUCCESS else CLIPBOARD_ISSUES
        if (!manager.areNotificationsEnabled() ||
            manager.getNotificationChannel(channel)?.importance == NotificationManager.IMPORTANCE_NONE ||
            Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED) {
            if (!success) Toast.makeText(this, detail, Toast.LENGTH_LONG).show()
            return
        }
        val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java), PendingIntent.FLAG_IMMUTABLE)
        val notice = Notification.Builder(this, channel)
            .setSmallIcon(if (success) R.drawable.ic_check else R.drawable.ic_upload)
            .setContentTitle(title)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
            .setContentIntent(open).setAutoCancel(true)
        if (success) notice.setTimeoutAfter(2_000L)
        if (detail != null) notice.setContentText(detail).setStyle(Notification.BigTextStyle().bigText(detail))
        manager.notify(if (success) CLIPBOARD_SUCCESS_ID else CLIPBOARD_ISSUE_ID, notice.build())
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.NOTIFICATION, e)
    }
}

internal fun Relay.watchSends() = CoroutineScope(Dispatchers.Main).launch {
    val manager = getSystemService(NotificationManager::class.java)
    try {
        Outbox.state.map { it?.activeBatchId }.distinctUntilChanged().collectLatest { id ->
            if (id == null || Outbox.state.value?.instant == true) manager.cancel(SEND_ID)
            if (id == null) return@collectLatest
            val meter = SendMeter()
            while (true) {
                val now = SystemClock.elapsedRealtime()
                Outbox.checkStalled(now)
                val snapshot = Outbox.state.value ?: break
                if (snapshot.activeBatchId != id) break
                if (snapshot.instant) {
                    delay(1000)
                    continue
                }
                val speed = meter.sample(snapshot, now)
                val task = Outbox.updateSpeed(snapshot, speed) ?: break
                if (task.activeBatchId != id) break
                try {
                    if (Build.VERSION.SDK_INT < 33 || checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                        == PackageManager.PERMISSION_GRANTED) {
                        manager.notify(SEND_ID, sendNotification(task))
                    }
                } catch (e: RuntimeException) {
                    Diagnostics.warn(LogEvent.NOTIFICATION, e)
                }
                delay(1000)
            }
        }
    } finally {
        manager.cancel(SEND_ID)
    }
}

internal fun Context.sendNotification(task: SendState): Notification {
    require(task.activeBatchId != null)
    val cancel = PendingIntent.getBroadcast(this, 0, Intent(this, Startup::class.java)
        .setAction(CANCEL_SEND).setData(Uri.fromParts("batch", task.batchId, null)), PendingIntent.FLAG_IMMUTABLE)
    val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java).setAction(SHOW_SEND),
        PendingIntent.FLAG_IMMUTABLE)
    val index = if (task.fileCount > 1) "${task.fileNumber}/${task.fileCount} · " else ""
    val device = if (task.multi) "${task.deviceNumber}/${task.deliveries.size} · " else ""
    val title = device + when (task.route) {
        HistoryValue.LAN.stored, HistoryValue.HOTSPOT.stored, "Tailscale" ->
            tr(R.string.detail_pair, tr(task.stage.label), task.route.historyLabel())
        else -> tr(task.stage.label)
    }
    val percent = task.percent
    val status = task.progressText(formatSpeed = ::formatSpeed)
    val cancelLabel = tr(if (task.multi) R.string.stop_all else R.string.cancel_send)
    fun content(expanded: Boolean) = RemoteViews(packageName, R.layout.notification_send).apply {
        setTextViewText(R.id.status, index + status)
        setProgressBar(R.id.progress, 100, percent ?: 0, percent == null)
        if (expanded) setViewVisibility(R.id.stop, View.GONE)
        else {
            setTextViewText(R.id.stop, cancelLabel)
            setOnClickPendingIntent(R.id.stop, cancel)
        }
    }
    return Notification.Builder(this, SENDING)
        .setSmallIcon(R.drawable.ic_upload)
        .setContentTitle(title)
        .setContentText(index + status)
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .setContentIntent(open)
        .setStyle(Notification.DecoratedCustomViewStyle())
        .setCustomContentView(content(expanded = false))
        .setCustomBigContentView(content(expanded = true))
        .setSubText(title)
        .setGroup(SENDING)
        .addAction(Notification.Action.Builder(null, cancelLabel, cancel).build())
        .setOnlyAlertOnce(true).setOngoing(true).setShowWhen(false).build()
}

internal const val CANCEL_UPLOAD = "${BuildConfig.APPLICATION_ID}.CANCEL_UPLOAD"

internal fun Context.notifyUpload(task: FolderUploadTask) {
    val manager = getSystemService(NotificationManager::class.java)
    val state = task.state.value
    try {
        if (!canNotifySend() || Build.VERSION.SDK_INT >= 33 &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            if (state.finished) manager.cancel(task.id, 1)
            return
        }
        val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java).setAction(SHOW_SEND),
            PendingIntent.FLAG_IMMUTABLE)
        val notice = Notification.Builder(this, SENDING)
            .setSmallIcon(R.drawable.ic_upload)
            .setContentTitle(tr(R.string.detail_pair, tr(R.string.upload_files), task.peer))
            .setContentText(state.label.render())
            .setContentIntent(open).setVisibility(Notification.VISIBILITY_PRIVATE)
            .setOnlyAlertOnce(true).setShowWhen(false)
        if (state.finished) {
            notice.setAutoCancel(true).setStyle(Notification.BigTextStyle().bigText(state.label.render()))
        } else {
            val stop = PendingIntent.getBroadcast(this, 0, Intent(this, Startup::class.java)
                .setAction(CANCEL_UPLOAD).setData(Uri.fromParts("upload", task.id, null)), PendingIntent.FLAG_IMMUTABLE)
            val percent = state.fraction?.let { (it * 100).toInt().coerceIn(0, 99) }
            notice.setCategory(Notification.CATEGORY_PROGRESS).setOngoing(true)
                .setProgress(100, percent ?: 0, percent == null)
                .setTimeoutAfter(FINALIZE_TIMEOUT.toLong() + 60_000)
                .addAction(Notification.Action.Builder(null, tr(R.string.stop_upload), stop).build())
        }
        manager.notify(task.id, 1, notice.build())
    } catch (e: RuntimeException) {
        Diagnostics.warn(LogEvent.NOTIFICATION, e)
    }
}
