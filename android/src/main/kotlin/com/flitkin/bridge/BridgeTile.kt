package com.flitkin.bridge

import android.app.PendingIntent
import android.app.StatusBarManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.graphics.drawable.Icon
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import androidx.annotation.RequiresApi
import androidx.core.content.edit
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChangedBy

internal const val TILE_ADDED = "tile"

@RequiresApi(33)
internal fun Context.requestBridgeTile(showSteps: () -> Unit) {
    runCatching {
        getSystemService(StatusBarManager::class.java).requestAddTileService(
            ComponentName(this, BridgeTile::class.java), tr(R.string.app_name),
            Icon.createWithResource(this, R.drawable.ic_tile_bridge), mainExecutor
        ) { result ->
            when (result) {
                StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ADDED,
                StatusBarManager.TILE_ADD_REQUEST_RESULT_TILE_ALREADY_ADDED ->
                    startup.edit { putBoolean(TILE_ADDED, true) }
                else -> showSteps()
            }
        }
    }.onFailure {
        Diagnostics.warn(LogEvent.TILE, it)
        showSteps()
    }
}

abstract class BridgeTileService : TileService() {
    private var listening: Job? = null

    override fun onTileAdded() { startup.edit { putBoolean(TILE_ADDED, true) } }
    override fun onTileRemoved() { startup.edit { putBoolean(TILE_ADDED, false) } }

    override fun onStartListening() {
        super.onStartListening()
        listening?.cancel()
        listening = CoroutineScope(Dispatchers.Main.immediate).launch {
            Bridge.state.distinctUntilChangedBy { Triple(it.title, it.mode, it.phase) }
                .combine(AppText.changes) { state, _ -> state }.collect { state ->
                    qsTile?.apply {
                        this.state = if (state.enabled) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
                        label = tr(R.string.app_name)
                        subtitle = when {
                            !state.enabled && !lanAllowed() -> tr(R.string.permission_needed)
                            state.receiving > 0 -> state.title
                            state.phase == Phase.WAITING && state.tailOnline.isEmpty() -> tr(R.string.waiting_wifi)
                            state.mode == RunMode.TEMPORARY && state.phase == Phase.LISTENING -> tr(R.string.temporary_status, tr(R.string.waiting_device))
                            state.mode == RunMode.TEMPORARY && state.enabled -> tr(R.string.temporary_status, state.title)
                            else -> state.title
                        }
                        contentDescription = tr(R.string.title_and_subtitle, label, subtitle)
                        updateTile()
                    }
                }
        }
    }

    override fun onStopListening() {
        listening?.cancel()
        super.onStopListening()
    }

    override fun onDestroy() {
        listening?.cancel()
        super.onDestroy()
    }

    override fun onClick() {
        super.onClick()
        val before = Bridge.state.value
        if (before.busy) return
        val toggle = Runnable {
            val now = Bridge.state.value
            if (now.busy || before.enabled != now.enabled) return@Runnable
            when {
                now.enabled -> requestBridgeStop { showApp(StopActivity::class.java) }
                !Bridge.start(this, "tile") -> showApp(Main::class.java)
            }
        }
        if (isLocked && isSecure) unlockAndRun(toggle) else toggle.run()
    }

    @android.annotation.SuppressLint("StartActivityAndCollapseDeprecated")
    @Suppress("DEPRECATION")
    private fun showApp(screen: Class<*>) {
        val intent = Intent(this, screen).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (Build.VERSION.SDK_INT >= 34) {
            startActivityAndCollapse(PendingIntent.getActivity(this, 0, intent, PendingIntent.FLAG_IMMUTABLE))
        } else startActivityAndCollapse(intent)
    }
}
