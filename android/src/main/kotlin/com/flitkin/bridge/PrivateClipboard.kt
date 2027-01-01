package com.flitkin.bridge

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.os.Build
import android.os.PersistableBundle
import android.widget.Toast

private val sensitiveKey get() = if (Build.VERSION.SDK_INT >= 33) ClipDescription.EXTRA_IS_SENSITIVE
    else "android.content.extra.IS_SENSITIVE"

internal fun Context.copyPrivateText(label: String, value: String): Boolean = try {
    val clip = ClipData.newPlainText(label, value)
    clip.description.extras = PersistableBundle().apply {
        putBoolean(sensitiveKey, true)
    }
    getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
    true
} catch (e: RuntimeException) {
    Diagnostics.warn(LogEvent.CLIPBOARD, e)
    Toast.makeText(this, tr(R.string.local_copy_failed), Toast.LENGTH_SHORT).show()
    false
}

internal class ClipboardSnapshot(val text: String, val sensitive: Boolean)

internal fun Context.clipboardText() = clipboardSnapshot()?.text

internal fun Context.clipboardSnapshot(): ClipboardSnapshot? = try {
    getSystemService(ClipboardManager::class.java)?.primaryClip?.let { clip ->
        if (clip.itemCount > MAX_BATCH_FILES) throw InlineTextTooLong()
        val text = buildString {
            var first = true
            for (index in 0 until clip.itemCount) {
                val item = clip.getItemAt(index).text ?: continue
                if (!first) append('\n')
                if (item.length > MAX_INLINE_TEXT_UNITS - length) throw InlineTextTooLong()
                append(item)
                first = false
            }
        }
        ClipboardSnapshot(text, clip.description.extras?.getBoolean(sensitiveKey) == true)
    }
} catch (e: InlineTextTooLong) {
    throw e
} catch (e: RuntimeException) {
    Diagnostics.warn(LogEvent.CLIPBOARD, e)
    null
}
