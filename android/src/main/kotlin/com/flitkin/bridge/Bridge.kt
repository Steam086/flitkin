package com.flitkin.bridge

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock.elapsedRealtime
import java.io.Closeable
import androidx.core.content.edit
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

internal const val LAN = "android.permission.ACCESS_LOCAL_NETWORK"
internal fun Context.lanAllowed() = Build.VERSION.SDK_INT < 37 ||
    checkSelfPermission(LAN) == PackageManager.PERMISSION_GRANTED

internal val Context.startup get() = getSharedPreferences("startup", Context.MODE_PRIVATE)
internal const val MAINTAIN_PHONES = "maintain_phones"
internal const val WELCOME_DONE = "welcome_done"

internal val Context.preferredMode: RunMode
    get() {
        val prefs = startup
        val old = prefs.getString("mode", null)
        val mode = if (old == RunMode.TEMPORARY.name) RunMode.TEMPORARY else RunMode.RESIDENT
        if (!prefs.contains(MAINTAIN_PHONES)) {
            val boost = getSharedPreferences("power", Context.MODE_PRIVATE).getBoolean("enhanced", false)
            val active = old == "ALWAYS" || old == null && boost
            prefs.edit {
                putString("mode", mode.name)
                putBoolean(MAINTAIN_PHONES, active)
                putBoolean("enhanced", active && boost)
            }
        }
        return mode
    }

internal object Bridge {
    private val current = MutableStateFlow(BridgeState())
    val state = current.asStateFlow()
    @Volatile var stopReason: String? = null
        private set
    var onResumeCheck: (() -> Unit)? = null
    var onRetryInbox: ((String) -> Unit)? = null

    fun updateSession(change: (BridgeState) -> BridgeState) = current.update {
        if (it.enabled) change(it) else it
    }

    private val main by lazy { Handler(Looper.getMainLooper()) }
    private var timer: Runnable? = null
    private var window: IdleWindow? = null
    private val noTimer = Closeable {}

    @Synchronized fun checkIdle() {
        timer?.let { main.removeCallbacks(it); main.post(it) }
    }

    @Synchronized private fun tick(app: Context) {
        val idle = window ?: return
        val now = elapsedRealtime()
        if (idle.expire(now)) stop(app, idle = true)
        else idle.remaining(now)?.let { main.postDelayed(checkNotNull(timer), it) }
    }

    @Synchronized fun beginWork(): Closeable? {
        if (!state.value.enabled) return null
        val idle = window ?: return noTimer
        if (!idle.begin(elapsedRealtime())) {
            checkIdle()
            return null
        }
        return Closeable {
            synchronized(this) {
                if (window === idle) {
                    idle.end(elapsedRealtime())
                    checkIdle()
                }
            }
        }
    }

    private val transfers = mutableSetOf<Job>()
    private val clientBusy = MutableStateFlow(false)
    val clientTransfer = clientBusy.asStateFlow()

    suspend fun <T> withClientTransfer(block: suspend () -> T): T = coroutineScope {
        val job = coroutineContext.job
        val work = synchronized(this@Bridge) {
            val lease = beginWork() ?: throw CancellationException("Bridge stopped")
            transfers += job
            clientBusy.value = true
            lease
        }
        try {
            block()
        } finally {
            synchronized(this@Bridge) {
                transfers -= job
                clientBusy.value = transfers.isNotEmpty()
                work.close()
            }
        }
    }

    private fun endSession(next: BridgeState) {
        val jobs = synchronized(this) {
            current.value = next
            timer?.let { main.removeCallbacks(it) }
            timer = null
            window = null
            clientBusy.value = false
            transfers.toList().also { transfers.clear() }
        }
        jobs.forEach { it.cancel() }
        VideoPlayback.stop()
    }

    fun started(mode: RunMode, maintainPhones: Boolean = false) {
        stopReason = null
        current.value = BridgeState(Phase.WAITING, mode = mode, maintainPhones = mode.maintainPhones(maintainPhones))
    }
    fun stopped(@androidx.annotation.StringRes errorId: Int? = null) {
        endSession(BridgeState(errorId = errorId))
    }

    fun start(context: Context, reason: String? = null, mode: RunMode = context.preferredMode): Boolean {
        if (state.value.phase != Phase.OFF) return state.value.enabled
        if (!context.lanAllowed()) {
            Diagnostics.denied(LogEvent.LAN_DENIED)
            return false
        }
        val temporary = mode == RunMode.TEMPORARY
        Diagnostics.serviceStarting()
        current.value = BridgeState(Phase.STARTING, mode = mode)
        try {
            checkNotNull(context.startForegroundService(Intent(context, Relay::class.java).setAction(reason)))
            context.startup.edit { putBoolean("enabled", !temporary) }
            if (temporary) {
                val app = context.applicationContext
                synchronized(this) {
                    window = IdleWindow(elapsedRealtime(), reason == "send")
                    timer = Runnable { tick(app) }
                    checkIdle()
                }
            }
            return true
        } catch (e: RuntimeException) {
            Diagnostics.error(LogEvent.SERVICE_START, e)
            stopped(R.string.service_start_denied)
            return false
        }
    }

    fun stop(context: Context, idle: Boolean = false) {
        stopReason = if (idle) "idle_timeout" else "user_stop"
        context.startup.edit { putBoolean("enabled", false) }
        endSession(BridgeState(Phase.STOPPING))
        if (!context.stopService(Intent(context, Relay::class.java))) stopped()
    }
}

class Startup : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val reason = when (intent.action) {
            Intent.ACTION_BOOT_COMPLETED -> "boot"
            Intent.ACTION_MY_PACKAGE_REPLACED -> "upgrade"
            CANCEL_UPLOAD -> {
                FolderUploads.cancel(intent.data?.schemeSpecificPart ?: return)
                return
            }
            CANCEL_SEND -> {
                Outbox.cancel(intent.data?.schemeSpecificPart ?: return)
                return
            }
            else -> return
        }
        val prefs = context.startup
        if (shouldRestore(prefs.getBoolean("enabled", false), prefs.getBoolean("auto", true),
                context.lanAllowed()) && context.preferredMode != RunMode.TEMPORARY) Bridge.start(context, reason)
    }
}
