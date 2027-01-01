package com.flitkin.bridge

import android.app.KeyguardManager
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.compose.setContent
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel

class NotificationSend : QuickInput()

internal class QuickContent : ViewModel() {
    var files: List<SendSource>? = null
}

abstract class QuickInput : ShareHost() {
    private val content by viewModels<QuickContent>()
    private var pasteOnFocus = false
    private val pick = registerForActivityResult(ActivityResultContracts.PickVisualMedia()) { uri ->
        val documents = uri?.let { listOf(it).pickedDocuments() }
        if (documents == null) finish() else {
            content.files = documents
            display(documents)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (intent.action == QUICK_PASTE) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        content.files?.let { display(it); return }
        when (intent.action) {
            QUICK_PHOTO -> if (savedInstanceState == null) {
                runCatching { pick.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly)) }
                    .onFailure {
                        Diagnostics.warn(LogEvent.FILE_PICKER, it)
                        toast(tr(R.string.quick_picker_failed))
                        finish()
                    }
            } else if (savedInstanceState.getBoolean("selected")) finish()
            QUICK_PASTE -> if (this is NotificationSend && savedInstanceState == null) {
                pasteOnFocus = true
            } else setContent {
                BridgeTheme {
                    BridgeSheet(onDismiss = ::finish, secure = true) {
                        Column(Modifier.padding(horizontal = 22.dp).padding(bottom = 28.dp)) {
                            TaskSheetHeader(tr(R.string.quick_paste), ::finish)
                            Button({ paste(false) }, Modifier.fillMaxWidth()) { Text(tr(R.string.quick_preview)) }
                        }
                    }
                }
            }
            else -> finish()
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean("selected", content.files != null)
        super.onSaveInstanceState(outState)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus && pasteOnFocus) {
            pasteOnFocus = false
            paste(true)
        }
    }

    private fun paste(fromNotification: Boolean) {
        if (getSystemService(KeyguardManager::class.java).isDeviceLocked) return finish()
        val pin = if (fromNotification) instantClipboardPin() else null
        fun reject(@androidx.annotation.StringRes reason: Int) {
            finish()
            if (pin == null) toast(tr(reason))
            else applicationContext.clipboardIssue(msg(reason))
        }
        val clip = try {
            clipboardSnapshot()
        } catch (e: InlineTextTooLong) {
            return reject(R.string.inline_text_limit)
        }
        if (clip == null || clip.text.isBlank()) return reject(R.string.clipboard_empty)
        if (pin != null && !clip.sensitive) {
            finish()
            return InstantClipboard.send(applicationContext, pin, clip.text)
        }
        val files = listOf(SendSource.Text(clip.text, sensitive = clip.sensitive))
        content.files = files
        display(files)
    }
}
