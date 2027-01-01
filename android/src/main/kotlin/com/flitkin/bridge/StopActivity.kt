package com.flitkin.bridge

import android.content.Context
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.material3.*
import androidx.compose.runtime.getValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle

internal fun hasTransfer(state: BridgeState, send: SendState?) =
    state.receiving > 0 || send?.activeBatchId != null

internal fun transferInProgress(
    state: BridgeState = Bridge.state.value, send: SendState? = Outbox.state.value,
    sharing: Boolean = FolderShares.active.value, streaming: Boolean = VideoPlayback.active.value != null,
    client: Boolean = Bridge.clientTransfer.value
) = hasTransfer(state, send) || sharing || streaming || client

internal fun Context.requestBridgeStop(confirm: () -> Unit) {
    if (transferInProgress()) confirm() else Bridge.stop(this)
}

class StopActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (!Bridge.state.value.enabled) return finish()
        if (savedInstanceState == null && !transferInProgress()) {
            Bridge.stop(this)
            return finish()
        }
        setContent {
            val state by Bridge.state.collectAsStateWithLifecycle()
            val task by Outbox.state.collectAsStateWithLifecycle()
            val stream by VideoPlayback.active.collectAsStateWithLifecycle()
            val sharing by FolderShares.active.collectAsStateWithLifecycle()
            val client by Bridge.clientTransfer.collectAsStateWithLifecycle()
            if (!state.enabled) {
                androidx.compose.runtime.LaunchedEffect(Unit) { finish() }
            } else BridgeTheme {
                val active = transferInProgress(state, task, sharing, stream != null, client)
                BridgeConfirmDialog(
                    onDismiss = ::finish,
                    title = tr(R.string.stop_bridge_title),
                    confirmLabel = if (active) tr(R.string.stop_and_close) else tr(R.string.turn_off_bridge),
                    onConfirm = {
                        Bridge.stop(this@StopActivity)
                        finish()
                    },
                    dismissLabel = if (active) tr(R.string.continue_transfer) else tr(R.string.keep_on),
                    destructive = true
                ) {
                    Text(if (stream != null) tr(R.string.close_stream)
                        else if (active) tr(R.string.close_transfer)
                        else tr(R.string.close_after_transfer))
                }
            }
        }
    }
}
