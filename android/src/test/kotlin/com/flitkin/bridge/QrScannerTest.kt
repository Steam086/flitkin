package com.flitkin.bridge

import android.Manifest.permission.CAMERA
import android.app.Activity
import android.app.Application
import android.content.Intent
import android.provider.Settings
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.activity.result.contract.ActivityResultContracts.RequestMultiplePermissions
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.core.app.ActivityOptionsCompat
import androidx.test.core.app.ApplicationProvider
import com.google.zxing.client.android.Intents.Scan
import java.net.Inet4Address
import java.net.InetAddress
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class QrScannerTest : ActivityResultRegistryOwner {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val hotspot = Hotspot("ap0", InetAddress.getByName("192.168.43.1") as Inet4Address, 24)
    private val state = BridgeState(Phase.LISTENING, ip4 = "192.168.43.1", hotspot = hotspot)
    private val launches = mutableListOf<Intent>()
    private var request = 0
    override val activityResultRegistry = object : ActivityResultRegistry() {
        override fun <I, O> onLaunch(requestCode: Int, contract: ActivityResultContract<I, O>, input: I,
                                     options: ActivityOptionsCompat?) {
            request = requestCode
            launches += contract.createIntent(app, input)
        }
    }

    private fun tap(id: Int) = rule.onNodeWithText(tr(id)).performClick()

    private fun receive() {
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides this) {
                BridgeTheme { OneShotSheet(state, ShotEntry(), {}, {}) }
            }
        }
        tap(R.string.receive)
        assertTrue(launches.isEmpty())
        tap(R.string.shot_scan_qr)
    }

    @Test fun cameraFailureUsesAppGuidanceInsteadOfLibraryRestartAdvice() {
        for (locale in listOf(java.util.Locale.ENGLISH, java.util.Locale.SIMPLIFIED_CHINESE)) {
            val config = android.content.res.Configuration().apply { setLocale(locale) }
            val localized = app.createConfigurationContext(config)
            assertEquals(localized.getString(R.string.camera_unavailable),
                localized.getString(com.google.zxing.client.android.R.string.zxing_app_name))
            assertEquals(localized.getString(R.string.camera_busy),
                localized.getString(com.google.zxing.client.android.R.string.zxing_msg_camera_framework_bug))
        }
    }

    @Test fun receivingAsksBeforeOpeningScannerAndKeepsManualEntryAfterDenial() {
        shadowOf(app).denyPermissions(CAMERA)
        shadowOf(app.packageManager).setShouldShowRequestPermissionRationale(CAMERA, true)
        receive()
        val intent = launches.single()
        assertEquals(RequestMultiplePermissions.ACTION_REQUEST_PERMISSIONS, intent.action)
        assertArrayEquals(arrayOf(CAMERA), intent.getStringArrayExtra(RequestMultiplePermissions.EXTRA_PERMISSIONS))
        rule.runOnIdle { assertTrue(activityResultRegistry.dispatchResult(request, false)) }
        rule.onNodeWithText(tr(R.string.allow_camera)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.camera_settings)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.shot_manual_entry)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.shot_pickup)).performScrollTo().assertIsDisplayed()
        assertEquals(1, launches.size)
    }

    @Test fun grantOpensScannerAndBackingOutDoesNotReportDenial() {
        shadowOf(app).denyPermissions(CAMERA)
        receive()
        rule.runOnIdle {
            shadowOf(app).grantPermissions(CAMERA)
            assertTrue(activityResultRegistry.dispatchResult(request, true))
        }
        assertEquals(2, launches.size)
        val scan = launches.last()
        assertEquals(Scan.ACTION, scan.action)
        assertEquals(tr(R.string.shot_scan_prompt), scan.getStringExtra(Scan.PROMPT_MESSAGE))
        assertFalse(scan.getBooleanExtra(Scan.SHOW_MISSING_CAMERA_PERMISSION_DIALOG, true))
        rule.runOnIdle { assertTrue(activityResultRegistry.dispatchResult(request, Activity.RESULT_CANCELED, null)) }
        rule.onNodeWithText(tr(R.string.allow_camera)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.shot_scan_qr)).assertIsEnabled()
    }

    @Test fun blockedCameraResumesOnlyAfterGrantInAppSettings() {
        shadowOf(app).denyPermissions(CAMERA)
        receive()
        rule.runOnIdle { assertTrue(activityResultRegistry.dispatchResult(request, false)) }
        assertEquals(1, launches.size)
        tap(R.string.camera_settings)
        assertEquals(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, launches.last().action)
        assertEquals("package:${app.packageName}", launches.last().dataString)
        rule.runOnIdle { assertTrue(activityResultRegistry.dispatchResult(request, Activity.RESULT_CANCELED, null)) }
        assertEquals(2, launches.size)
        tap(R.string.camera_settings)
        rule.runOnIdle {
            shadowOf(app).grantPermissions(CAMERA)
            assertTrue(activityResultRegistry.dispatchResult(request, Activity.RESULT_CANCELED, null))
        }
        assertEquals(4, launches.size)
        assertEquals(Scan.ACTION, launches.last().action)
        rule.onNodeWithText(tr(R.string.allow_camera)).assertDoesNotExist()
    }

    @Test fun pairingSuppressesLibraryDialogEvenIfPermissionIsLostDuringLaunch() {
        shadowOf(app).grantPermissions(CAMERA)
        rule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides this) {
                BridgeTheme {
                    Column { PairingPanel(state, rememberLazyListState(), true, {}, true, {}, {}, {}, {}, emptyList(), {}) {} }
                }
            }
        }
        tap(R.string.more_pairing_methods)
        tap(R.string.scan)
        val intent = launches.single()
        assertEquals(Scan.ACTION, intent.action)
        assertFalse(intent.getBooleanExtra(Scan.SHOW_MISSING_CAMERA_PERMISSION_DIALOG, true))
        shadowOf(app).denyPermissions(CAMERA)
        rule.runOnIdle {
            assertTrue(activityResultRegistry.dispatchResult(request, Activity.RESULT_CANCELED,
                Intent().putExtra(Scan.MISSING_CAMERA_PERMISSION, true)))
        }
        rule.onNodeWithText(tr(R.string.pair_allow_camera)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.scan_photo)).performScrollTo().assertIsDisplayed().performClick()
        assertEquals(2, launches.size)
        assertEquals("image/*", launches.last().type)
    }
}
