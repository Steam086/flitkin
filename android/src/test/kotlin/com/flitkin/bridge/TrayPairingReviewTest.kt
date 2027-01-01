package com.flitkin.bridge

import android.app.Activity
import android.app.Application
import android.content.*
import android.content.pm.ProviderInfo
import android.database.MatrixCursor
import android.net.Uri
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.collectAsState
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.app.ActivityOptionsCompat
import androidx.test.core.app.ApplicationProvider
import java.io.File
import java.net.InetAddress
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.ExternalResource
import org.junit.rules.RuleChain
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowContentResolver
import org.robolectric.shadows.ShadowStatFs

// Robolectric changes the app data directory between tests, but may reuse the singleton.
internal class IsolatedTrayStore(private val app: Context) : ExternalResource() {
    private val slot = TrayStore::class.java.getDeclaredField("instance").apply { isAccessible = true }
    private var previous: TrayStore? = null
    override fun before() {
        previous = slot.get(null) as TrayStore?
        slot.set(null, null)
    }
    override fun after() {
        val isolated = slot.get(null) as TrayStore?
        slot.set(null, previous)
        isolated?.close()
        ShadowStatFs.unregisterStats(File(app.noBackupFilesDir, "tray"))
    }
}

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w360dp-h800dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class TrayPairingReviewTest {
    private val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()

    @get:Rule val resources: RuleChain = RuleChain.outerRule(IsolatedTrayStore(app)).around(rule)

    private val uri = Uri.parse("content://review.test/film.mp4")
    private val size = 120L shl 20
    private val pin = "ab".repeat(32)

    @After fun reset() {
        for (job in TrayImports.jobs.value) TrayImports.finish(job, ImportResult.INTERRUPTED)
        TrayImports.error.value = null
        if (Computers.all.value.any { it.pin == pin }) Computers.remove(app, pin)
        Bridge.stopped()
    }

    private fun openDraftAndPick() {
        val provider = object : ContentProvider() {
            override fun onCreate() = true
            override fun query(uri: Uri, columns: Array<out String>?, selection: String?, args: Array<out String>?,
                               order: String?) = MatrixCursor(checkNotNull(columns)).apply {
                addRow(arrayOf<Any?>(uri.lastPathSegment, size))
            }
            override fun getType(uri: Uri) = "video/mp4"
            override fun insert(uri: Uri, values: ContentValues?) = error("unexpected write")
            override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?) = error("unexpected write")
            override fun delete(uri: Uri, where: String?, args: Array<out String>?) = error("unexpected write")
        }
        provider.attachInfo(app, ProviderInfo().apply { authority = uri.authority })
        ShadowContentResolver.registerProviderInternal(uri.authority, provider)
        shadowOf(app.contentResolver).registerInputStreamSupplier(uri) {
            object : java.io.InputStream() {
                private var left = size
                override fun read() = if (left-- > 0) 0 else -1
                override fun read(b: ByteArray, off: Int, len: Int): Int {
                    if (left <= 0) return -1
                    val n = minOf(left, len.toLong()).toInt()
                    b.fill(0, off, off + n)
                    left -= n
                    return n
                }
            }
        }
        ShadowStatFs.registerStats(File(app.noBackupFilesDir, "tray"), 200000, 190000, 190000)
        val picker = object : ActivityResultRegistryOwner {
            override val activityResultRegistry = object : ActivityResultRegistry() {
                override fun <I, O> onLaunch(requestCode: Int, contract: ActivityResultContract<I, O>, input: I,
                                             options: ActivityOptionsCompat?) {
                    dispatchResult(requestCode, Activity.RESULT_OK, Intent().setData(uri))
                }
            }
        }
        Bridge.started(RunMode.RESIDENT)
        Bridge.updateSession { it.copy(phase = Phase.LISTENING, ip4 = "192.0.2.1") }
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides picker) {
                BridgeScreen(Bridge.state.collectAsState().value, false, false, true, true, true, 0, RunMode.RESIDENT,
                    {}, {}, {}, {}, {}, {}, {})
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.send)).performClick()
        rule.onNodeWithText(tr(R.string.files_kind)).performClick()
        rule.onNode(hasText(tr(R.string.files)) and hasAnyAncestor(isDialog())).performClick()
        waitForFile()
        rule.onNodeWithText(tr(R.string.add_to_tray)).performScrollTo().performClick()
    }

    private fun waitForFile() = rule.waitUntil(5000) {
        rule.onAllNodesWithText("film.mp4").fetchSemanticsNodes().isNotEmpty()
    }

    @Test fun pairingExposesHomeThenReturnsToTheSameImportWithoutSendingOrDiscardingTheDraft() {
        openDraftAndPick()
        val intent = shadowOf(app).nextStartedService
        assertEquals(TrayImportService::class.java.name, intent.component?.className)
        assertEquals(uri, intent.clipData!!.getItemAt(0).uri)
        assertTrue(intent.flags and Intent.FLAG_GRANT_READ_URI_PERMISSION != 0)
        val request = TrayImports.jobs.value.single()
        assertTrue(request.fromDraft)
        val service = Robolectric.buildService(TrayImportService::class.java).create()
        try {
            assertEquals(android.app.Service.START_REDELIVER_INTENT, service.get().onStartCommand(intent, 0, 1))
            rule.waitUntil(5000) {
                rule.waitForIdle()
                request.progress.value.review != null || request.result.value != null
            }
            val plan = checkNotNull(request.progress.value.review)
            assertEquals(size, plan.bytes)
            rule.onNodeWithText(tr(R.string.send_direct)).performClick()
            rule.onNodeWithText(tr(R.string.go_pair)).performClick()
            rule.onNodeWithText(tr(R.string.direct_batch)).assertDoesNotExist()
            rule.onNodeWithText(tr(R.string.local_copy_required)).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.add_device)).performClick()
            rule.onNodeWithText(tr(R.string.enter_code)).assertIsDisplayed()
            rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
            rule.onNodeWithText(tr(R.string.return_to_send)).performClick()
            rule.onNodeWithText(tr(R.string.direct_batch)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.go_pair)).performClick()
            assertSame(request, TrayImports.jobs.value.single())
            assertSame(plan, request.progress.value.review)
            assertNull(request.result.value)
            assertNull(shadowOf(app).peekNextStartedService())

            rule.runOnIdle { Computers.savePair(app, pin, "Tablet", false, InetAddress.getByName("192.0.2.2"), ByteArray(32), true) }
            rule.onNodeWithText(tr(R.string.direct_batch)).assertIsDisplayed()
            rule.onNode(hasText("Tablet") and isToggleable()).assertIsOff().performClick()
            assertNull(Outbox.state.value)
            val send = tr(R.string.send_to_device, "Tablet")
            rule.onNodeWithText(send).performClick()
            val handoff = shadowOf(app).nextStartedService
            assertEquals(ShareReadAccess::class.java.name, handoff.component?.className)
            assertEquals(uri, handoff.clipData!!.getItemAt(0).uri)
            assertEquals(request.id, handoff.getStringExtra("batch"))
            assertSame(plan, request.progress.value.review)
            assertNull(request.result.value)
            rule.runOnIdle { request.cancel() }
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.tray_canceled)).fetchSemanticsNodes().isNotEmpty() }
            assertEquals(ImportResult.CANCELLED, request.result.value)
            waitForFile()
            rule.onNodeWithText(tr(R.string.add_to_tray)).assertIsEnabled()
            rule.onNodeWithText(tr(R.string.tray_canceled)).assertExists()
            assertTrue(TrayImports.jobs.value.isEmpty())
        } finally {
            service.destroy()
        }
    }

    @Test fun pairingCannotApproveCopyOrSendOrExtendTheOriginalDeadline() = runBlocking {
        val request = TrayImport("review", listOf(SendSource.Document(uri)))
        val plan = copyPlan(listOf(TrayItem(1, "film.mp4", size)), 2 * size)
        val decision = async(start = CoroutineStart.UNDISPATCHED) { request.awaitDecision(plan, timeoutMillis = 50) }
        assertTrue(request.moveReview(ReviewStep.Copy, ReviewStep.Recipients))
        assertTrue(request.moveReview(ReviewStep.Recipients, ReviewStep.Pairing))
        request.confirmCopy()
        assertFalse(request.sendInstead { error("suspended") })
        assertNull(decision.await())
        request.resumeReview()
        assertNull(request.progress.value.review)
        assertFalse(request.sendInstead { error("expired") })
    }
}
