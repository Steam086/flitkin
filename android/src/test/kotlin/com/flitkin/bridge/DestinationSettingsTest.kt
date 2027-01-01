package com.flitkin.bridge

import android.app.Activity
import android.app.Application
import android.content.Intent
import android.provider.DocumentsContract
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
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import org.junit.After
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowToast

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w360dp-h740dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class DestinationSettingsTest {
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

    @After fun reset() { prefs.edit { clear() } }

    private fun result(uri: Uri?) = rule.runOnIdle {
        val code = if (uri == null) Activity.RESULT_CANCELED else Activity.RESULT_OK
        assertTrue(owner.activityResultRegistry.dispatchResult(request, code, uri?.let { Intent().setData(it) }))
    }

    private val prefs get() = app.getSharedPreferences("inbox", Application.MODE_PRIVATE)

    private fun show() {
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
    }

    private fun awaitLabel(value: String) {
        rule.waitUntil(5000) {
            rule.onAllNodesWithText(value, useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
    }

    @Test fun inspectingAndOpeningDefaultFolderNeedsNoReauthorization() {
        show()
        awaitLabel(defaultFolder)
        rule.onNodeWithText(tr(R.string.destination_folder)).performClick()
        rule.onNodeWithText(tr(R.string.open_folder)).performScrollTo().assertIsDisplayed().performClick()
        val open = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, open.action)
        assertEquals(DocumentsContract.Document.MIME_TYPE_DIR, open.type)
        assertEquals("primary:" + Inbox.directory.trimEnd('/'), DocumentsContract.getDocumentId(open.data!!))
        assertEquals(0, open.flags and (Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION))
        assertEquals(0, request)
        rule.onNodeWithText(tr(R.string.reset_destination)).performScrollTo().assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.destination_hint)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.change_destination)).performScrollTo().performClick()
        assertEquals(Intent.ACTION_OPEN_DOCUMENT_TREE, intent.action)
        result(null)
        assertNull(Destination.tree(app))
        awaitLabel(defaultFolder)
    }

    @Test fun openingSelectedFolderDoesNotShareItsWriteGrantOrChangeItsSelection() {
        val tree = Uri.parse("content://documents.test/tree/sample")
        prefs.edit { putString("tree", tree.toString()); putString("label", "Samples") }
        show()
        awaitLabel("Samples")
        rule.onNodeWithText(tr(R.string.destination_folder)).performClick()
        rule.onNodeWithText(tr(R.string.open_folder)).performScrollTo().performClick()
        val view = shadowOf(app).nextStartedActivity
        assertEquals(tree.treeDocument(), view.data)
        assertEquals(0, view.flags and (Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION))
        assertEquals(0, request)
        assertEquals(tree, Destination.tree(app))
        rule.onNodeWithText(tr(R.string.reset_destination)).performScrollTo().assertIsEnabled()
    }

    @Test fun corruptedFolderCanBeResetExplicitly() {
        prefs.edit { putBoolean("tree", true) }
        show()
        awaitLabel(tr(R.string.directory_unavailable))
        assertTrue(prefs.contains("tree"))
        rule.onNodeWithText(tr(R.string.destination_folder)).performClick()
        rule.onNodeWithText(tr(R.string.reset_destination)).performClick()
        awaitLabel(defaultFolder)
        assertNull(Destination.tree(app))
    }

    @Test fun cancelledOrInvalidPickerResultKeepsTheConfiguredFolder() {
        val tree = "content://documents.test/tree/example"
        prefs.edit { putString("tree", tree); putString("label", "Example 🗂") }
        show()
        awaitLabel("Example 🗂")
        fun change() {
            rule.onNodeWithText(tr(R.string.destination_folder)).performClick()
            rule.onNodeWithText(tr(R.string.change_destination)).performClick()
            assertEquals(Intent.ACTION_OPEN_DOCUMENT_TREE, intent.action)
        }
        change()
        result(null)
        assertNull(ShadowToast.getTextOfLatestToast())
        change()
        result(Uri.parse("file:///tree/invalid"))
        rule.waitUntil(5_000) {
            rule.runOnIdle { ShadowToast.getTextOfLatestToast() == tr(R.string.destination_denied) }
        }
        awaitLabel("Example 🗂")
        assertEquals(tree, prefs.getString("tree", null))
    }
}
