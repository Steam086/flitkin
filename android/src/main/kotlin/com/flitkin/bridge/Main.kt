package com.flitkin.bridge

import android.Manifest
import android.app.NotificationManager
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.*
import androidx.core.content.edit
import androidx.core.net.toUri
import androidx.lifecycle.compose.collectAsStateWithLifecycle

abstract class RelayActivity : ComponentActivity() {
    protected var permitted by mutableStateOf(false)
    protected var notifications by mutableStateOf(true)
    private var sending = false
    private var denied by mutableStateOf(false)
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        sending = savedInstanceState?.getBoolean("openingForSend") == true
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean("openingForSend", sending)
        super.onSaveInstanceState(outState)
    }

    private val notificationRequest = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        if (!it) Diagnostics.denied(LogEvent.NOTIFY_DENIED)
        refreshPermissions()
    }
    private val lanRequest = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        refreshPermissions()
        denied = !permitted
        if (denied) Diagnostics.denied(LogEvent.LAN_DENIED)
        if (permitted) startRelay() else toast(tr(R.string.nearby_wifi))
    }

    protected fun enableForSend() = enableRelay(true)

    protected fun enableRelay(forSend: Boolean = false) {
        sending = forSend
        when {
            permitted -> startRelay()
            denied && !shouldShowRequestPermissionRationale(LAN) -> appSettings()
            else -> lanRequest.launch(LAN)
        }
    }

    override fun onResume() {
        super.onResume()
        Bridge.checkIdle()
        Bridge.onResumeCheck?.invoke()
        refreshPermissions()
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus) Bridge.onResumeCheck?.invoke()
    }

    private fun refreshPermissions() {
        permitted = lanAllowed()
        if (permitted) denied = false
        val manager = getSystemService(NotificationManager::class.java)
        val allowed = manager.areNotificationsEnabled()
        if (!notifications && allowed && Bridge.state.value.enabled) {
            try {
                manager.notify(BRIDGE_NOTIFICATION_ID, bridgeNotification())
            } catch (e: RuntimeException) {
                Diagnostics.warn(LogEvent.NOTIFICATION, e)
            }
        }
        notifications = allowed
    }

    private fun startRelay() {
        if (sending) {
            if (!Bridge.start(this, "send", RunMode.TEMPORARY)) return
        } else if (!Bridge.start(this)) return
        val prefs = getSharedPreferences("Main", MODE_PRIVATE)
        if (Build.VERSION.SDK_INT >= 33 && !notifications && !prefs.getBoolean("asked", false)) {
            prefs.edit { putBoolean("asked", true) }
            notificationRequest.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }

    protected fun appSettings() {
        runCatching { startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, "package:$packageName".toUri())) }
            .onFailure { Diagnostics.warn(LogEvent.INITIALIZE, it); toast(tr(R.string.open_app_info)) }
    }

    protected fun toast(text: String) = Toast.makeText(this, text, Toast.LENGTH_LONG).show()
}

abstract class HomeActivity : RelayActivity() {
    override fun onPause() {
        inboxFeedback.foreground = false
        super.onPause()
    }

    override fun onStart() {
        super.onStart()
        FolderShares.foreground(true)
    }

    override fun onStop() {
        FolderShares.foreground(false)
        super.onStop()
    }

    private var unrestricted by mutableStateOf(false)
    private var transferRequests by mutableIntStateOf(0)

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        if (intent.action == SHOW_SEND || intent.action == SHOW_DOWNLOAD) transferRequests++
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent {
            val state by Bridge.state.collectAsStateWithLifecycle()
            var mode by remember { mutableStateOf(preferredMode) }
            var auto by remember { mutableStateOf(startup.getBoolean("auto", true)) }
            var enhanced by remember { mutableStateOf(startup.getBoolean("enhanced", false)) }
            BridgeScreen(
                state, auto, enhanced, permitted, unrestricted, notifications, transferRequests,
                onToggle = {
                    if (!state.enabled) enableRelay()
                    else requestBridgeStop { startActivity(Intent(this, StopActivity::class.java)) }
                },
                mode = mode,
                onMode = {
                    mode = it
                    startup.edit { putString("mode", it.name) }
                },
                onSendStart = ::enableForSend,
                onAuto = { auto = it; startup.edit { putBoolean("auto", it) } },
                onEnhanced = {
                    enhanced = it
                    startup.edit { putBoolean("enhanced", it) }
                },
                onBattery = ::batterySettings,
                onNotifications = {
                    runCatching { startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                        .putExtra(Settings.EXTRA_APP_PACKAGE, packageName)) }.onFailure {
                            Diagnostics.warn(LogEvent.NOTIFICATION, it)
                            appSettings()
                        }
                }
            )
        }
    }

    override fun onResume() {
        super.onResume()
        inboxFeedback.foreground = true
        VideoPlayback.returnedToApp()
        unrestricted = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName)
    }

    private fun batterySettings() {
        if (unrestricted) return appSettings()
        runCatching { startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)) }
            .onFailure { Diagnostics.warn(LogEvent.POWER, it); appSettings() }
    }
}
