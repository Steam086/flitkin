package com.flitkin.bridge

import android.Manifest.permission.CAMERA
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager.PERMISSION_GRANTED
import android.provider.Settings
import android.widget.Toast
import androidx.activity.compose.LocalActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
import androidx.activity.result.contract.ActivityResultContracts.StartActivityForResult
import androidx.annotation.StringRes
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.core.net.toUri
import com.google.zxing.client.android.Intents.Scan
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions

private fun Context.cameraAllowed() = checkSelfPermission(CAMERA) == PERMISSION_GRANTED

internal class QrScanner(val scanning: Boolean, val launch: () -> Unit)

@Composable
internal fun rememberQrScanner(@StringRes prompt: Int, onDenied: () -> Unit, onCode: (String) -> Unit): QrScanner {
    val context = LocalContext.current
    var scanning by rememberSaveable { mutableStateOf(false) }
    fun denied() {
        scanning = false
        Diagnostics.denied(LogEvent.CAMERA_DENIED)
        onDenied()
    }
    val scan = rememberLauncherForActivityResult(ScanContract()) { result ->
        scanning = false
        if (result.originalIntent?.getBooleanExtra(Scan.MISSING_CAMERA_PERMISSION, false) == true) denied()
        else result.contents?.let(onCode)
    }
    fun openCamera() {
        scan.launch(ScanOptions().setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            .setBeepEnabled(false).setOrientationLocked(false).setPrompt(tr(prompt))
            // ZXing otherwise suggests restarting the device if access is revoked during launch.
            .addExtra(Scan.SHOW_MISSING_CAMERA_PERMISSION_DIALOG, false))
    }
    val permission = rememberLauncherForActivityResult(RequestPermission()) { granted ->
        if (granted && context.cameraAllowed()) openCamera() else denied()
    }
    return QrScanner(scanning) {
        if (!scanning) {
            scanning = true
            if (context.cameraAllowed()) openCamera() else permission.launch(CAMERA)
        }
    }
}

@Composable
internal fun CameraPermissionNotice(@StringRes message: Int, onGranted: () -> Unit) {
    BridgeSheetNotice(tr(message), Modifier.semantics { liveRegion = LiveRegionMode.Polite })
    if (LocalActivity.current?.shouldShowRequestPermissionRationale(CAMERA) == true) return
    val context = LocalContext.current
    val settings = rememberLauncherForActivityResult(StartActivityForResult()) {
        if (context.cameraAllowed()) onGranted()
    }
    TextButton(onClick = {
        val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, "package:${context.packageName}".toUri())
        runCatching { settings.launch(intent) }.onFailure {
            Diagnostics.warn(LogEvent.INITIALIZE, it)
            Toast.makeText(context, tr(R.string.open_app_info), Toast.LENGTH_LONG).show()
        }
    }) { Text(tr(R.string.camera_settings)) }
}
