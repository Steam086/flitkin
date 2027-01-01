package com.flitkin.bridge

import android.content.*
import android.os.PowerManager
import android.os.SystemClock.elapsedRealtime
import androidx.core.content.ContextCompat
import java.io.IOException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

internal fun inboxState(flags: Int, passive: Boolean, interactive: Boolean): Int =
    if (!passive) flags else (flags and STATE_ASLEEP.inv()) or STATE_PASSIVE or (if (interactive) 0 else STATE_ASLEEP)

internal val PowerManager.conserveFolderWork: Boolean
    get() = !isInteractive || isPowerSaveMode || currentThermalStatus >= PowerManager.THERMAL_STATUS_MODERATE

internal class PowerPolicy(private val app: Context, private val mode: RunMode,
                           private val screenChanged: ((Boolean) -> Unit)? = null) : SharedPreferences.OnSharedPreferenceChangeListener {
    private val power = app.getSystemService(PowerManager::class.java)
    private val budget = WakeBudget()
    private val prefs = app.startup
    val enhanced get() = mode == RunMode.RESIDENT && prefs.getBoolean("enhanced", false)
    val interactive get() = power.isInteractive
    val conserveFolders get() = power.conserveFolderWork
    val passive get() = !enhanced
    private val idleState = MutableStateFlow(false)
    val idle = idleState.asStateFlow()
    private val unlockedState = MutableStateFlow(false)
    val unlocked = unlockedState.asStateFlow()
    @Volatile private var stopped = false
    private var last = WakeBudget.Plan()
    private val linked = wakeLock("paired")
    private val transfer = wakeLock("transfer")
    private val screen = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            if (stopped) return
            if (intent.action == Intent.ACTION_SCREEN_ON) Bridge.checkIdle()
            val interactive = refresh()
            if (!stopped && (intent.action == Intent.ACTION_SCREEN_ON || intent.action == Intent.ACTION_SCREEN_OFF)) {
                screenChanged?.invoke(interactive)
            }
        }
    }

    init {
        ContextCompat.registerReceiver(app, screen, IntentFilter(Intent.ACTION_SCREEN_ON).apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_USER_PRESENT)
        }, ContextCompat.RECEIVER_NOT_EXPORTED)
        try {
            prefs.registerOnSharedPreferenceChangeListener(this)
            refresh()
        } catch (failure: RuntimeException) {
            stop()
            throw failure
        }
    }

    private fun wakeLock(name: String) =
        power.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "com.flitkin.bridge:$name")
            .apply { setReferenceCounted(false) }

    private fun PowerManager.WakeLock.sync(until: Long, previous: Long, now: Long) {
        if (until > now) {
            if (until != previous || !isHeld) acquire(until - now)
        } else if (isHeld) release()
    }

    @Synchronized
    private fun refresh(): Boolean {
        val interactive = power.isInteractive
        if (stopped) return interactive
        val now = elapsedRealtime()
        val boosted = enhanced
        idleState.value = !interactive && !boosted
        unlockedState.value = interactive && runCatching { app.clipUnlocked() }.getOrDefault(interactive)
        val plan = budget.plan(now, interactive, boosted)
        linked.sync(plan.pairedUntil, last.pairedUntil, now)
        transfer.sync(plan.transferUntil, last.transferUntil, now)
        last = plan
        return interactive
    }

    override fun onSharedPreferenceChanged(prefs: SharedPreferences, key: String?) {
        if (stopped) return
        if (key == null || key == "enhanced") {
            refresh()
            if (enhanced) Outbox.retireStandby(this)
        }
    }

    @Synchronized fun renew(peer: Any, report: Boolean = false): Int {
        if (stopped || mode != RunMode.RESIDENT) return 0
        budget.renew(peer, elapsedRealtime())
        if (!report && !enhanced && last.pairedUntil == 0L) return 0
        val interactive = refresh()
        if (!report) return 0
        return (if (enhanced) 1 else 0) or
            (if (power.isIgnoringBatteryOptimizations(app.packageName)) 2 else 0) or
            (if (!interactive) STATE_ASLEEP else 0) or (if (linked.isHeld) 8 else 0)
    }

    @Synchronized fun disconnect(peer: Any) { budget.disconnect(peer); refresh() }
    @Synchronized fun held() = linked.isHeld || transfer.isHeld

    @Synchronized fun progress() {
        if (!stopped && budget.progress(elapsedRealtime())) refresh()
    }

    fun duringTransfer(action: () -> Unit) {
        synchronized(this) {
            if (stopped) throw IOException("Transfer session closed")
            budget.begin(elapsedRealtime())
            refresh()
        }
        try { action() }
        finally { synchronized(this) { budget.end(); refresh() } }
    }

    @Synchronized fun stop() {
        if (stopped) return
        stopped = true
        try {
            if (linked.isHeld) linked.release()
            if (transfer.isHeld) transfer.release()
        } finally {
            try { prefs.unregisterOnSharedPreferenceChangeListener(this) }
            finally { app.unregisterReceiver(screen) }
        }
    }
}
