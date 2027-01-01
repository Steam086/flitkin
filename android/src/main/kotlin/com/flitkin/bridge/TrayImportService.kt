package com.flitkin.bridge

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.IBinder
import android.os.SystemClock
import android.widget.Toast
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine

internal enum class ReviewStep { Copy, Recipients, Pairing }

internal data class ImportProgress(val copied: Long, val total: Long, val review: CopyPlan? = null,
                                   val step: ReviewStep = ReviewStep.Copy) {
    val percent get() = if (total > 0) scaledBytes(copied.coerceAtMost(total), 100, total).toInt() else null
    val label get() = when {
        step == ReviewStep.Pairing -> tr(R.string.waiting_for_pairing)
        review != null -> tr(R.string.confirm_local_copy)
        else -> percent?.let { tr(R.string.adding_progress, it) } ?: tr(R.string.preparing_tray)
    }
}

private class ImportCancelled : Exception()
private class ImportRedirected : Exception()
private class ReviewExpired : Exception()
internal enum class CopyDecision { Copy, Cancel, Send }

internal enum class ImportResult(@param:androidx.annotation.StringRes private val errorId: Int? = null) {
    SUCCESS,
    BUSY(R.string.tray_busy),
    CANCELLED(R.string.tray_canceled),
    NOT_CONFIRMED(R.string.copy_not_confirmed),
    START_FAILED(R.string.tray_start_failed),
    SHARE_FAILED(R.string.share_tray_failed),
    BACKGROUND_DENIED(R.string.tray_background_denied),
    STORAGE(R.string.tray_storage),
    FAILED(R.string.tray_failed),
    INTERRUPTED(R.string.tray_interrupted);

    val error get() = errorId?.let { tr(it) }
}

internal class TrayImport(val id: String, val files: List<SendSource>, val fromDraft: Boolean = false) {
    val cancelled = MutableStateFlow(false)
    val progress = MutableStateFlow(ImportProgress(0, 0))
    val result = MutableStateFlow<ImportResult?>(null)
    private val answer = CompletableDeferred<CopyDecision>()

    suspend fun awaitDecision(plan: CopyPlan, timeoutMillis: Long = 120_000): CopyDecision? {
        if (cancelled.value) return CopyDecision.Cancel
        progress.value = ImportProgress(0, 0, plan)
        return try {
            withTimeoutOrNull(timeoutMillis) { answer.await() }
        } finally {
            progress.value = ImportProgress(0, 0)
        }
    }

    fun moveReview(from: ReviewStep, to: ReviewStep): Boolean {
        val current = progress.value
        if (current.review == null || current.step != from || answer.isCompleted || result.value != null) return false
        progress.value = current.copy(step = to)
        return true
    }

    fun resumeReview() { moveReview(ReviewStep.Pairing, ReviewStep.Recipients) }

    fun confirmCopy() {
        val current = progress.value
        if (current.step == ReviewStep.Copy && current.review?.fits == true) answer.complete(CopyDecision.Copy)
    }

    fun cancel() {
        if (progress.value.review != null) answer.complete(CopyDecision.Cancel) else cancelled.value = true
    }

    fun sendInstead(start: () -> Boolean): Boolean {
        val current = progress.value
        if (current.review == null || current.step == ReviewStep.Pairing || answer.isCompleted ||
            result.value != null || !start()) return false
        return answer.complete(CopyDecision.Send)
    }
}

private const val MAX_PENDING_IMPORTS = 8

internal object TrayImports {
    private val active = MutableStateFlow<List<TrayImport>>(emptyList())
    val jobs = active.asStateFlow()
    val error = MutableStateFlow<ImportResult?>(null)

    @Synchronized
    fun start(context: Context, request: TrayImport, denied: ImportResult = ImportResult.START_FAILED): ImportResult? {
        val pending = active.value
        if (request.result.value != null || pending.any { it.id == request.id } ||
            pending.size >= MAX_PENDING_IMPORTS || request.files.size !in 1..(MAX_BATCH_FILES - pending.sumOf { it.files.size })) {
            return ImportResult.BUSY
        }
        active.value += request
        return try {
            launch(context, request)
            error.value = null
            null
        } catch (e: RuntimeException) {
            active.value -= request
            Diagnostics.error(LogEvent.TRAY_IMPORT, e)
            denied
        }
    }

    private fun launch(context: Context, request: TrayImport) {
        val intent = Intent(context, TrayImportService::class.java)
            .putExtra("id", request.id).grantShareRead(request.files)
        if (request.files.all { it is SendSource.Document && it.persistable }) {
            intent.addFlags(Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION)
        }
        checkNotNull(context.startForegroundService(intent))
    }

    @Synchronized
    fun finish(request: TrayImport, result: ImportResult) {
        if (!request.result.compareAndSet(null, result)) return
        if (result != ImportResult.SUCCESS && !request.fromDraft) error.value = result
        active.value -= request
    }
}

class TrayImportService : Service() {
    private val scope = CoroutineScope(Dispatchers.Main + SupervisorJob())
    private val queue = Channel<Pair<Int, TrayImport>>(MAX_PENDING_IMPORTS)
    private var lastStartId = 0
    private val owned = mutableSetOf<TrayImport>()
    private val channel = "tray"
    private val notificationId = 72

    override fun onBind(intent: Intent): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        scope.launch {
            // stopSelf(startId) releases earlier grants too. Finish in order.
            for ((startId, request) in queue) {
                importFiles(request)
                owned.remove(request)
                stopSelf(if (owned.isEmpty()) lastStartId else startId)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        lastStartId = startId
        val id = intent?.getStringExtra("id")
        val request = TrayImports.jobs.value.firstOrNull { it.id == id }
        if (request == null || !owned.add(request)) {
            if (owned.isEmpty()) stopSelf(startId)
            return START_NOT_STICKY
        }
        val failure = try {
            getSystemService(NotificationManager::class.java).createNotificationChannel(
                NotificationChannel(channel, tr(R.string.tray_import), NotificationManager.IMPORTANCE_LOW))
            startForeground(notificationId, notification(TrayImports.jobs.value.firstOrNull()?.progress?.value))
            if (queue.trySend(startId to request).isSuccess) return START_REDELIVER_INTENT
            ImportResult.BUSY
        } catch (e: RuntimeException) {
            Diagnostics.error(LogEvent.TRAY_IMPORT, e)
            ImportResult.BACKGROUND_DENIED
        }
        owned.remove(request)
        TrayImports.finish(request, failure)
        if (owned.isEmpty()) stopSelf(startId)
        return START_NOT_STICKY
    }

    private suspend fun importFiles(request: TrayImport) {
        val updates = scope.launch {
            request.progress.combine(AppText.changes) { progress, _ -> progress }.collect { progress ->
                if (Build.VERSION.SDK_INT < 33 || checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                    == PackageManager.PERMISSION_GRANTED) {
                    runCatching { getSystemService(NotificationManager::class.java).notify(notificationId, notification(progress)) }
                        .onFailure { Diagnostics.warn(LogEvent.NOTIFICATION, it) }
                }
            }
        }
        val task = Diagnostics.begin(LogEvent.TRAY_IMPORT, request.files.size)
        val result = try {
            withContext(Dispatchers.IO) {
                var last = 0L
                val store = TrayStore.get(this@TrayImportService)
                store.add(request.files, review = { plan ->
                    when (withContext(Dispatchers.Main) { request.awaitDecision(plan) }) {
                        CopyDecision.Copy -> check(plan.fits)
                        CopyDecision.Cancel -> throw ImportCancelled()
                        CopyDecision.Send -> throw ImportRedirected()
                        null -> throw ReviewExpired()
                    }
                }) { done, total ->
                    ensureActive()
                    if (request.cancelled.value) throw ImportCancelled()
                    val now = SystemClock.elapsedRealtime()
                    if (now - last >= 500 || done == total) {
                        request.progress.value = ImportProgress(done, total)
                        last = now
                    }
                }
            }
            task?.finish(count = request.files.size, bytes = request.progress.value.copied)
            ImportResult.SUCCESS
        } catch (e: CancellationException) {
            task?.finish(cancelled = true)
            throw e
        } catch (_: ImportRedirected) {
            task?.finish(cancelled = true)
            TrayImports.finish(request, ImportResult.SUCCESS)
            return
        } catch (_: ReviewExpired) {
            task?.finish(cancelled = true)
            ImportResult.NOT_CONFIRMED
        } catch (_: ImportCancelled) {
            task?.finish(cancelled = true)
            ImportResult.CANCELLED
        } catch (e: TraySpaceError) {
            task?.finish(e)
            ImportResult.STORAGE
        } catch (e: Exception) {
            task?.finish(e)
            ImportResult.FAILED
        } finally {
            updates.cancel()
        }
        TrayImports.finish(request, result)
        if (!request.fromDraft) Toast.makeText(this, result.error ?: qty(R.plurals.tray_success, request.files.size),
            Toast.LENGTH_SHORT).show()
    }

    private fun notification(progress: ImportProgress?): Notification {
        val open = PendingIntent.getActivity(this, 0, Intent(this, Main::class.java).setAction(SHOW_SEND),
            PendingIntent.FLAG_IMMUTABLE)
        return Notification.Builder(this, channel)
            .setSmallIcon(R.drawable.ic_folder)
            .setContentTitle(progress?.label ?: tr(R.string.preparing_tray))
            .setContentText(if (progress?.review != null && progress.step != ReviewStep.Pairing)
                tr(R.string.review_or_send) else tr(R.string.progress_home))
            .setContentIntent(open)
            .setProgress(100, progress?.percent ?: 0, progress?.percent == null)
            .setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
            .setOngoing(true).setOnlyAlertOnce(true).setShowWhen(false).build()
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        Diagnostics.warn(LogEvent.TRAY_IMPORT, java.util.concurrent.TimeoutException())
        stopSelf()
    }

    override fun onDestroy() {
        scope.cancel()
        queue.close()
        for (request in owned) {
            TrayImports.finish(request, ImportResult.INTERRUPTED)
        }
        super.onDestroy()
    }
}
