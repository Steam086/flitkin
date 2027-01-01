package com.flitkin.bridge

import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.net.Uri
import androidx.activity.result.contract.ActivityResultContract
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowToast

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35])
class PickerClipboardTest {
    private val app get() = ApplicationProvider.getApplicationContext<Context>()

    @Test fun explicitCopiesMarkPrivateMetadataWithoutChangingTheText() {
        val contents = "record 📎.txt"
        assertTrue(app.copyPrivateText("label", contents))
        val clip = checkNotNull(app.getSystemService(ClipboardManager::class.java).primaryClip)
        assertTrue(checkNotNull(clip.description.extras).getBoolean("android.content.extra.IS_SENSITIVE"))
        assertEquals(contents, app.clipboardText())
    }

    @Test fun quickPasteChecksSensitivityAndBoundsTheFullSelection() {
        assertTrue(app.copyPrivateText("private", "sample"))
        assertTrue(checkNotNull(app.clipboardSnapshot()).sensitive)
        val full = "a".repeat(MAX_INLINE_TEXT_UNITS)
        val clip = ClipData.newPlainText("test", full)
        clip.addItem(ClipData.Item("b"))
        app.getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
        assertThrows(InlineTextTooLong::class.java) { app.clipboardSnapshot() }
        val selection = Intent(Intent.ACTION_PROCESS_TEXT).putExtra(Intent.EXTRA_PROCESS_TEXT, full + "x")
        assertThrows(InlineTextTooLong::class.java) { selection.sharedFiles() }
    }

    @Test fun clipboardDenialDoesNotAnnounceSuccessOrCrash() {
        val denied = object : ContextWrapper(app) {
            override fun getSystemService(name: String): Any? {
                if (name == CLIPBOARD_SERVICE) throw SecurityException()
                return super.getSystemService(name)
            }
        }
        assertFalse(denied.copyPrivateText("label", "example"))
        assertEquals(tr(R.string.local_copy_failed), ShadowToast.getTextOfLatestToast())
        assertNull(denied.clipboardText())
    }

    @Test fun pickerRejectsBadResultsAndDoesNotTreatCancelAsAnError() {
        val uri = Uri.parse("content://example.invalid/fixture")
        val provider = object : ActivityResultContract<Unit, List<Uri>>() {
            override fun createIntent(context: Context, input: Unit) = Intent()
            override fun parseResult(resultCode: Int, intent: Intent?): List<Uri> = when (intent?.action) {
                "bad" -> throw IllegalArgumentException()
                "excess" -> List(MAX_BATCH_FILES + 1) { uri }
                else -> listOf(uri)
            }
        }
        val picker = GrantAwarePicker(provider)
        assertNull(picker.parseResult(Activity.RESULT_CANCELED, Intent("bad")))
        for (action in listOf("bad", "excess")) {
            assertEquals(TraySelection(emptyList(), false), picker.parseResult(Activity.RESULT_OK, Intent(action)))
        }
        val granted = Intent().addFlags(Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION)
        assertEquals(TraySelection(listOf(uri), true), picker.parseResult(Activity.RESULT_OK, granted))
    }
}
