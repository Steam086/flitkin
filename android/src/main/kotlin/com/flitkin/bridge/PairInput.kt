package com.flitkin.bridge

import android.content.ClipboardManager
import android.content.ContentResolver
import android.graphics.ImageDecoder
import android.net.Uri
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.multi.qrcode.QRCodeMultiReader

internal enum class PairInputError(@param:androidx.annotation.StringRes private val messageId: Int) {
    ADDRESS(R.string.lan_ip_hint),
    PORT(R.string.port_range),
    CODE(R.string.enter_six_digits);

    val message get() = tr(messageId)
}

internal fun pairInputError(address: String?, port: String, code: String, done: Boolean): PairInputError? {
    if (address != null && (done || port.isNotEmpty() || code.isNotEmpty())) {
        if (runCatching { pairAddress(address) }.isFailure) return PairInputError.ADDRESS
        if (!port.matches(Regex("[0-9]{1,5}")) || port.toInt() !in 1..65535) return PairInputError.PORT
    }
    if (code.length > 6 || code.any { it !in '0'..'9' } || done && code.length != 6) return PairInputError.CODE
    return null
}

@Composable
internal fun PairInput(enabled: Boolean, dismiss: () -> Unit, endpoint: LocalEndpoint? = null, connect: (ManualJoin) -> Unit) {
    SendPanel(onDismiss = dismiss) {
        PairInputBody(enabled, dismiss, endpoint, onBack = null, connect = connect)
    }
}

@Composable
internal fun PairInputContent(
    enabled: Boolean, dismiss: () -> Unit, endpoint: LocalEndpoint? = null,
    onBack: (() -> Unit)? = null, connect: (ManualJoin) -> Unit
) {
    Column(
        Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(horizontal = 22.dp).padding(bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        PairInputBody(enabled, dismiss, endpoint, onBack, connect)
    }
}

@Composable
private fun PairInputBody(
    enabled: Boolean, dismiss: () -> Unit, endpoint: LocalEndpoint?,
    onBack: (() -> Unit)?, connect: (ManualJoin) -> Unit
) {
    val context = LocalContext.current
    val colors = MaterialTheme.colorScheme
    var address by remember { mutableStateOf("") }
    var port by remember { mutableStateOf("") }
    var code by remember { mutableStateOf("") }
    var pasteFailed by remember { mutableStateOf(false) }
    var done by remember { mutableStateOf(false) }
    fun paste(text: String): Boolean {
        val fields = splitPairText(text) ?: return false
        address = fields.first
        port = fields.second
        code = fields.third
        done = false
        return true
    }
    val join = remember(address, port, code, endpoint) {
        runCatching {
            if (endpoint != null) ManualJoin.nearby(endpoint, code) else ManualJoin.parse(address, port, code)
        }.getOrNull()
    }
    val fieldError = remember(address, port, code, endpoint, done) {
        if (join == null) pairInputError(if (endpoint == null) address else null, port, code, done) else null
    }
    val error = when {
        pasteFailed -> tr(R.string.invalid_pair_info)
        fieldError != null -> fieldError.message
        !enabled -> tr(R.string.check_wifi_bridge)
        else -> null
    }
    val focus = LocalFocusManager.current
    val codeFocus = remember { FocusRequester() }
    TaskSheetHeader(tr(R.string.enter_code), dismiss, onBack = onBack)
    val fieldShape = RoundedCornerShape(14.dp)
    if (endpoint == null) {
        FilledTonalButton(
            onClick = {
                val text = try {
                    val clip = context.getSystemService(ClipboardManager::class.java)?.primaryClip
                    clip?.takeIf { it.itemCount == 1 }?.getItemAt(0)?.text
                } catch (e: RuntimeException) {
                    Diagnostics.warn(LogEvent.CLIPBOARD, e)
                    null
                }
                pasteFailed = text == null || text.length > 128 || !paste(text.toString())
                if (!pasteFailed) {
                    if (code.isEmpty()) codeFocus.requestFocus() else focus.clearFocus()
                }
            },
            modifier = Modifier.fillMaxWidth().heightIn(min = 50.dp),
            shape = RoundedCornerShape(16.dp),
            colors = ButtonDefaults.filledTonalButtonColors(
                containerColor = colors.primaryContainer,
                contentColor = colors.onPrimaryContainer
            )
        ) {
            Icon(painterResource(R.drawable.ic_clipboard), null, Modifier.size(20.dp))
            Spacer(Modifier.width(8.dp))
            Text(tr(R.string.paste_pairing), fontWeight = FontWeight.Medium)
        }
        Text(tr(R.string.copy_pairing_hint), style = MaterialTheme.typography.bodySmall,
            color = colors.onSurfaceVariant)
        OutlinedTextField(address, {
            pasteFailed = false
            if (!paste(it)) address = it.trim().take(128)
        }, Modifier.fillMaxWidth(), label = { Text(tr(R.string.ip_address)) }, singleLine = true,
            shape = fieldShape, isError = fieldError == PairInputError.ADDRESS,
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Next))
    } else {
        Surface(Modifier.fillMaxWidth(), shape = RoundedCornerShape(18.dp), color = colors.surfaceContainer) {
            Row(Modifier.padding(14.dp), verticalAlignment = Alignment.CenterVertically) {
                if (showRowIcons) LeadingBadge(R.drawable.ic_computer, colors.primary, deviceIconSize, container = colors.surface)
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(endpoint.label, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
                    Text(tr(R.string.enter_computer_code), style = MaterialTheme.typography.bodySmall,
                        color = colors.onSurfaceVariant)
                }
            }
        }
    }
    val scale = LocalDensity.current.fontScale.coerceAtLeast(1f)
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val together = endpoint == null && maxWidth >= 308.dp * scale
        val portWidth = if (together) 104.dp * scale else maxWidth
        val codeWidth = if (together) maxWidth - portWidth - 12.dp else maxWidth
        FlowRow(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            if (endpoint == null) OutlinedTextField(port, { pasteFailed = false; port = it.trim() },
                Modifier.width(portWidth), label = { Text(tr(R.string.port)) }, singleLine = true,
                shape = fieldShape, isError = fieldError == PairInputError.PORT,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, imeAction = ImeAction.Next))
            OutlinedTextField(code, { pasteFailed = false; code = it.trim() },
                Modifier.width(codeWidth).focusRequester(codeFocus),
                label = { Text(tr(R.string.pairing_code)) }, singleLine = true,
                shape = fieldShape, isError = fieldError == PairInputError.CODE,
                textStyle = MaterialTheme.typography.titleLarge.copy(fontFamily = FontFamily.Monospace,
                    fontSize = 20.sp, lineHeight = 24.sp, letterSpacing = 3.sp, textAlign = TextAlign.Center),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { done = true; focus.clearFocus() }))
        }
    }
    val hint = if (code.length in 1..5) qty(R.plurals.remaining_digits, 6 - code.length) else tr(R.string.verify_after_connect)
    if (error != null) {
        BridgeSheetNotice(error, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, error = true)
    } else {
        Text(hint, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
    }
    Button(
        onClick = { join?.let(connect) },
        enabled = enabled && join != null && !pasteFailed,
        shape = RoundedCornerShape(16.dp),
        modifier = Modifier.fillMaxWidth().heightIn(min = 52.dp)
    ) { Text(tr(R.string.connect)) }
}

internal fun readPairImage(resolver: ContentResolver, uri: Uri): String? {
    val bitmap = ImageDecoder.decodeBitmap(ImageDecoder.createSource(resolver, uri)) { decoder, info, _ ->
        decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
        val longest = maxOf(info.size.width, info.size.height)
        if (longest > 2048) decoder.setTargetSampleSize((longest + 2047) / 2048)
    }
    try {
        val w = bitmap.width
        val h = bitmap.height
        require(w in 1..2048 && h in 1..2048)
        val pixels = IntArray(w * h)
        bitmap.getPixels(pixels, 0, w, 0, 0, w, h)
        return decodePairImage(w, h, pixels)
    } finally {
        bitmap.recycle()
    }
}

internal fun decodePairImage(w: Int, h: Int, pixels: IntArray): String? {
    val image = BinaryBitmap(HybridBinarizer(RGBLuminanceSource(w, h, pixels)))
    return QRCodeMultiReader().decodeMultiple(image, mapOf(DecodeHintType.TRY_HARDER to true)).singleOrNull()?.text
}
