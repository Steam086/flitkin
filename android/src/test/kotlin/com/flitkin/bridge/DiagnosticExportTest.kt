package com.flitkin.bridge

import android.app.Activity
import android.app.Application
import android.content.Intent
import android.net.Uri
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.app.ActivityOptionsCompat
import androidx.test.core.app.ApplicationProvider
import java.io.ByteArrayOutputStream
import java.io.IOException
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h740dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DiagnosticExportTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private var request = 0
    private lateinit var intent: Intent
    private val owner = object : ActivityResultRegistryOwner {
        override val activityResultRegistry = object : ActivityResultRegistry() {
            override fun <I, O> onLaunch(requestCode: Int, contract: ActivityResultContract<I, O>, input: I,
                                         options: ActivityOptionsCompat?) {
                request = requestCode
                intent = contract.createIntent(app, input)
            }
        }
    }

    @After fun reset() { AppText.select(app, AppLanguage.SYSTEM) }

    private fun result(uri: Uri?) = rule.runOnIdle {
        val code = if (uri == null) Activity.RESULT_CANCELED else Activity.RESULT_OK
        assertTrue(owner.activityResultRegistry.dispatchResult(request, code, uri?.let { Intent().setData(it) }))
    }

    @Test
    @Config(qualifiers = "en-rUS-w280dp-h620dp-mdpi", fontScale = 1.3f)
    fun privacyNoticeGetsFullRowWidthOnSmallDisplays() {
        rule.setContent {
            BridgeTheme {
                Column(Modifier.fillMaxSize()) {
                    SettingsScreen(BridgeState(), rememberScrollState(), true, true,
                        RunMode.RESIDENT, true, false, {}, {}, {}, {}, {})
                }
            }
        }
        val hint = rule.onNodeWithText(tr(R.string.diagnostics_hint), useUnmergedTree = true)
        hint.performScrollTo().assertIsDisplayed()
        assertTrue(hint.fetchSemanticsNode().size.width >= 220)
        rule.onNodeWithText(tr(R.string.diagnostics_export)).assertHasClickAction()
    }

    @Test fun cancelAndRejectLocalDestinationsThenSaveInTheCurrentLanguage() {
        val marker = "private-fixture"
        val file = Uri.parse("content://documents.test/$marker")
        val output = ByteArrayOutputStream()
        shadowOf(app.contentResolver).registerOutputStream(file, output)
        Diagnostics.warn(LogEvent.NOTIFICATION, IOException(marker))
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides owner) {
                BridgeTheme {
                    Column(Modifier.fillMaxSize()) {
                        SettingsScreen(BridgeState(), rememberScrollState(), true, true,
                            RunMode.RESIDENT, true, false, {}, {}, {}, {}, {})
                    }
                }
            }
        }
        rule.onNodeWithText(tr(R.string.diagnostics_export)).performScrollTo().performClick()
        assertEquals(Intent.ACTION_CREATE_DOCUMENT, intent.action)
        assertEquals("application/x-ndjson", intent.type)
        assertEquals("FlitKin-diagnostics.jsonl", intent.getStringExtra(Intent.EXTRA_TITLE))
        result(null)
        rule.onNodeWithText(tr(R.string.diagnostics_export)).performScrollTo().performClick()
        result(Uri.parse("file:///data/$marker"))
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.diagnostics_failed)).fetchSemanticsNodes().isNotEmpty() }
        assertEquals(0, output.size())
        rule.runOnIdle { AppText.select(app, AppLanguage.CHINESE) }
        rule.onNodeWithText(tr(R.string.diagnostics_export)).performScrollTo().performClick()
        assertEquals("FlitKin-诊断日志.jsonl", intent.getStringExtra(Intent.EXTRA_TITLE))
        result(file)
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.diagnostics_saved)).fetchSemanticsNodes().isNotEmpty() }
        val data = output.toString("UTF-8")
        assertFalse(data.contains(marker))
        val events = data.lines().filter(String::isNotEmpty).map { JSONObject(it).getString("Event") }
        assertTrue("os.notification" in events)
        assertTrue("diagnostics.export" in events)
        val logs = java.io.File(app.noBackupFilesDir, DiagnosticStore.DIRECTORY)
        java.io.File(logs, "android-0.jsonl").appendText("invalid-$marker\n")
        output.reset()
        rule.onNodeWithText(tr(R.string.diagnostics_export)).performScrollTo().performClick()
        result(file)
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.diagnostics_partial)).fetchSemanticsNodes().isNotEmpty() }
        val partial = output.toString("UTF-8")
        assertFalse(partial.contains(marker))
        assertTrue(partial.contains("os.notification"))
        assertEquals("partial", JSONObject(partial.trim().lines().last()).getString("Status"))
    }
}
