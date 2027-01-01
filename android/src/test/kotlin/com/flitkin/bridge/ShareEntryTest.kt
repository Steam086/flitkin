package com.flitkin.bridge

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.view.drawToBitmap
import androidx.test.core.app.ApplicationProvider
import java.io.File
import java.net.InetAddress
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ShareEntryTest {
    @get:Rule val rule = createComposeRule()
    private val context = ApplicationProvider.getApplicationContext<Context>()
    private val pm = context.packageManager
    private val mac = Computer("01234567", "MacBook Air")
    private val pc = Computer("89abcdef", "Linux")
    private val address = InetAddress.getLoopbackAddress()

    @Before fun pair() {
        for (peer in listOf(mac, pc))
            Computers.savePair(context, peer.pin, peer.name, false, address, null, true)
    }

    @After fun reset() {
        Bridge.onRetryInbox = null
        Bridge.stopped()
        for (peer in Computers.all.value) Computers.remove(context, peer.pin)
        context.startup.edit().remove(QUICK_PUBLISH).remove(QUICK_DEFAULT).remove(QUICK_INSTANT).apply()
    }

    private fun targets(action: String, type: String) = pm.queryIntentActivities(
        Intent(action).setType(type).setPackage(context.packageName), PackageManager.MATCH_DEFAULT_ONLY
    ).map { it.activityInfo.name }.toSet()

    @Test fun onlyEnabledAliasesResolveAlongsideRegularShare() {
        assertEquals("${context.packageName}.ShareToLinux", ShareEntry.LINUX.component.className)
        val regular = setOf(ShareActivity::class.java.name)
        assertEquals(regular, targets(Intent.ACTION_SEND, "image/png"))
        context.startup.edit().putBoolean(QUICK_PUBLISH, false).apply()
        for (entry in ShareEntry.entries) {
            assertTrue(ShareEntry.assign(context, mac.pin, entry))
            val info = pm.getActivityInfo(entry.component, 0)
            assertTrue(info.exported)
            assertEquals(ShareActivity::class.java.name, info.targetActivity)
            assertEquals(context.getString(entry.label), info.loadLabel(pm))
            assertEquals(entry.icon, info.icon)
            val expected = regular + entry.component.className
            assertEquals(expected, targets(Intent.ACTION_SEND, "image/png"))
            assertEquals(expected, targets(Intent.ACTION_SEND, "text/plain"))
            assertEquals(expected, targets(Intent.ACTION_SEND_MULTIPLE, "application/pdf"))
            assertEquals(regular, targets(Intent.ACTION_PROCESS_TEXT, "text/plain"))
        }
        assertTrue(ShareEntry.assign(context, pc.pin, ShareEntry.MAC))
        assertEquals(regular + ShareEntry.TWO.component.className + ShareEntry.MAC.component.className,
            targets(Intent.ACTION_SEND, "image/png"))
        assertTrue(ShareEntry.assign(context, mac.pin, null))
        assertEquals(regular + ShareEntry.MAC.component.className, targets(Intent.ACTION_SEND, "image/png"))
    }

    @Test fun bindingsFollowTrustAndNeverTransferByNameOrDefault() {
        Computers.savePair(context, "phone", "mobile", false, address, ByteArray(32), true)
        Computers.savePair(context, "guest", "guest", false, address, null, false)
        for (pin in listOf("phone", "guest", "missing")) assertFalse(ShareEntry.assign(context, pin, ShareEntry.MAC))
        assertTrue(ShareEntry.assign(context, mac.pin, ShareEntry.MAC))
        assertFalse(ShareEntry.assign(context, pc.pin, ShareEntry.MAC))
        context.startup.edit().putString(QUICK_DEFAULT, pc.pin).apply()
        Computers.configure(context, mac.pin, pc.name, null, true)
        assertEquals(mac.pin, ShareEntry.MAC.pin(context))
        Computers.configure(context, mac.pin, pc.name, null, false)
        assertNull(ShareEntry.MAC.pin(context))
        rule.waitUntil(3000) {
            targets(Intent.ACTION_SEND, "image/png") == setOf(ShareActivity::class.java.name)
        }
        assertTrue(ShareEntry.assign(context, pc.pin, ShareEntry.LINUX))
        Computers.remove(context, pc.pin)
        Computers.savePair(context, pc.pin, pc.name, false, address, null, true)
        assertTrue(ShareEntry.bindings(context).isEmpty())
        rule.waitUntil(3000) {
            targets(Intent.ACTION_SEND, "text/plain") == setOf(ShareActivity::class.java.name)
        }
    }

    @Test fun cachedUnboundEntryCannotFallBackToDefaultOrShortcut() {
        context.startup.edit().putString(QUICK_DEFAULT, pc.pin).putBoolean(QUICK_INSTANT, true).apply()
        var closed = false
        var started = false
        rule.setContent {
            BridgeTheme {
                QuickPanel(listOf(SendSource.Text("分享内容")), pc.shortcutId(),
                    { started = true }, { closed = true }, {}, false, {}, ShareEntry.MAC)
            }
        }
        rule.waitForIdle()
        assertTrue(closed)
        assertFalse(started)
        rule.onNodeWithText(pc.name).assertDoesNotExist()
        assertNull(Outbox.state.value)
    }

    @Test fun chooserPreventsReusingAnotherComputersEntry() {
        assertTrue(ShareEntry.assign(context, pc.pin, ShareEntry.LINUX))
        rule.setContent { BridgeTheme { ShareEntrySettings(listOf(mac, pc)) } }
        rule.onNodeWithText(mac.name).performClick()
        rule.onNodeWithText(tr(R.string.share_linux)).assertIsNotEnabled()
        System.getenv("FLITKIN_UI_OUTPUT")?.let { dir ->
            val bitmap = rule.runOnIdle { ShadowDialog.getLatestDialog().window!!.decorView.drawToBitmap() }
            File(dir, "entries.png").outputStream().use { bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it) }
        }
        rule.onNodeWithText(tr(R.string.share_mac)).performClick()
        rule.waitUntil(3000) { ShareEntry.MAC.pin(context) == mac.pin }
        rule.onNodeWithText(tr(R.string.fingerprint_suffix, tr(R.string.share_mac), mac.pin)).assertIsDisplayed()
        rule.onNodeWithText(mac.name).performClick()
        rule.onNodeWithText(tr(R.string.share_entry_off)).performClick()
        rule.waitUntil(3000) { ShareEntry.MAC.pin(context) == null }
        assertEquals(mapOf(ShareEntry.LINUX to pc.pin), ShareEntry.bindings(context))
    }

    @Test fun explicitEntryIgnoresShortcutExtrasAndCancelsWhenReassigned() {
        Bridge.started(RunMode.RESIDENT)
        val retries = mutableListOf<String>()
        Bridge.onRetryInbox = { retries += it }
        assertTrue(ShareEntry.assign(context, mac.pin, ShareEntry.MAC))
        val incoming = Intent(Intent.ACTION_SEND).setType("text/plain").setComponent(ShareEntry.MAC.component)
            .putExtra(Intent.EXTRA_TEXT, "分享内容").putExtra(Intent.EXTRA_SHORTCUT_ID, pc.shortcutId())
        var closed = false
        rule.setContent {
            BridgeTheme {
                QuickPanel(incoming.sharedFiles(), incoming.getStringExtra(Intent.EXTRA_SHORTCUT_ID),
                    {}, { closed = true }, {}, true, {}, ShareEntry.from(incoming))
            }
        }
        rule.onNodeWithText(tr(R.string.share_mac)).assertIsDisplayed()
        rule.onNodeWithText(pc.name).assertDoesNotExist()
        rule.onNodeWithText("分享内容").assertIsDisplayed()
        assertTrue(retries.isEmpty())
        rule.onNodeWithText(mac.name).performClick()
        rule.onNodeWithText(tr(R.string.cancel_send)).assertIsDisplayed()
        assertEquals(listOf(mac.pin), retries)
        rule.runOnIdle {
            assertTrue(ShareEntry.assign(context, mac.pin, null))
            assertTrue(ShareEntry.assign(context, pc.pin, ShareEntry.MAC))
        }
        rule.waitForIdle()
        assertTrue(closed)
        rule.onNodeWithText(pc.name).assertDoesNotExist()
        assertNull(Outbox.state.value)
    }
}
