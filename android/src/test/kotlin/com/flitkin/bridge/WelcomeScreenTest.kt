package com.flitkin.bridge

import android.content.Context
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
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

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class WelcomeScreenTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()

    @Before fun resetState() {
        app.startup.edit { remove(WELCOME_DONE) }
        for (peer in Computers.all.value) Computers.remove(app, peer.pin)
        AppText.reload(app, AppLanguage.SYSTEM)
    }

    @After fun cleanUp() {
        app.startup.edit { remove(WELCOME_DONE) }
        for (peer in Computers.all.value) Computers.remove(app, peer.pin)
        app.setAppearance(Appearance.SYSTEM)
        AppText.reload(app, AppLanguage.SYSTEM)
    }

    @Test fun eligibilityRequiresFreshIdleHomeWithoutDevices() {
        assertTrue(shouldShowWelcome(
            welcomeDone = false, identityReady = true, hasDevices = false,
            bridgeEnabled = false, transferRequests = 0, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = true, identityReady = true, hasDevices = false,
            bridgeEnabled = false, transferRequests = 0, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = false, identityReady = null, hasDevices = false,
            bridgeEnabled = false, transferRequests = 0, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = false, identityReady = false, hasDevices = false,
            bridgeEnabled = false, transferRequests = 0, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = false, identityReady = true, hasDevices = true,
            bridgeEnabled = false, transferRequests = 0, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = false, identityReady = true, hasDevices = false,
            bridgeEnabled = true, transferRequests = 0, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = false, identityReady = true, hasDevices = false,
            bridgeEnabled = false, transferRequests = 1, hasActiveOverlay = false
        ))
        assertFalse(shouldShowWelcome(
            welcomeDone = false, identityReady = true, hasDevices = false,
            bridgeEnabled = false, transferRequests = 0, hasActiveOverlay = true
        ))
    }

    @Test fun firstLaunchWelcomeEnablesBridgeAndPersistsCompletion() {
        var toggled = 0
        rule.setContent {
            BridgeScreen(
                BridgeState(), auto = true, enhanced = false, permitted = true,
                unrestricted = true, notifications = true, transferRequests = 0,
                mode = RunMode.RESIDENT, onMode = {}, onSendStart = {},
                onToggle = { toggled++ }, onAuto = {}, onEnhanced = {},
                onBattery = {}, onNotifications = {},
                prepareIdentity = { true }
            )
        }
        rule.waitUntil(5000) {
            rule.onAllNodesWithText(tr(R.string.welcome_title)).fetchSemanticsNodes().isNotEmpty()
        }
        rule.onNodeWithText(tr(R.string.welcome_title)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_tip_battery_title)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_explore)).assertIsDisplayed()
        rule.onAllNodesWithText(tr(R.string.enable_bridge)).onLast().performClick()
        rule.waitForIdle()
        assertEquals(1, toggled)
        assertTrue(app.startup.getBoolean(WELCOME_DONE, false))
        rule.onNodeWithText(tr(R.string.welcome_title)).assertDoesNotExist()
    }

    @Test fun firstRunCanChooseOneShotWithoutStartingDiscovery() {
        var starts = 0
        rule.setContent {
            BridgeScreen(BridgeState(), false, false, true, true, true, 0, RunMode.RESIDENT,
                {}, { starts++ }, { starts++ }, {}, {}, {}, {}, prepareIdentity = { true })
        }
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.welcome_title)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(tr(R.string.welcome_tip_send_title)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_help)).assertDoesNotExist()
        rule.onAllNodesWithText(tr(R.string.shot_title)).onLast().assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.enable_and_connect)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_title)).assertDoesNotExist()
        assertEquals(0, starts)
        assertTrue(app.startup.getBoolean(WELCOME_DONE, false))
    }

    @Test fun batterySettingsDoNotEnableOrCompleteWelcomeAndRefreshOnReturn() {
        var unrestricted by mutableStateOf(false)
        var opened = 0
        var starts = 0
        rule.setContent {
            BridgeScreen(
                BridgeState(), auto = true, enhanced = false, permitted = true,
                unrestricted = unrestricted, notifications = true, transferRequests = 0,
                mode = RunMode.RESIDENT, onMode = {}, onSendStart = { starts++ },
                onToggle = { starts++ }, onAuto = {}, onEnhanced = {},
                onBattery = { opened++ }, onNotifications = {}, prepareIdentity = { true }
            )
        }
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.welcome_title)).fetchSemanticsNodes().isNotEmpty() }
        assertEquals(0, opened)
        rule.onNodeWithText(tr(R.string.welcome_battery_action)).performScrollTo().assertIsDisplayed().performClick()
        rule.runOnIdle { unrestricted = true }
        rule.onNodeWithText(tr(R.string.welcome_battery_action)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_tip_battery_title)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_tip_trust_body)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_tip_send_title)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_explore)).assertIsDisplayed()
        assertEquals(1, opened)
        assertEquals(0, starts)
        assertFalse(app.startup.getBoolean(WELCOME_DONE, false))
    }

    @Test fun exploreFirstDismissesWithoutEnablingBridge() {
        var toggled = 0
        rule.setContent {
            BridgeScreen(
                BridgeState(), auto = true, enhanced = false, permitted = true,
                unrestricted = true, notifications = true, transferRequests = 0,
                mode = RunMode.RESIDENT, onMode = {}, onSendStart = {},
                onToggle = { toggled++ }, onAuto = {}, onEnhanced = {},
                onBattery = {}, onNotifications = {},
                prepareIdentity = { true }
            )
        }
        rule.waitUntil(5000) {
            rule.onAllNodesWithText(tr(R.string.welcome_title)).fetchSemanticsNodes().isNotEmpty()
        }
        rule.onNodeWithText(tr(R.string.welcome_explore)).performClick()
        rule.waitForIdle()
        assertEquals(0, toggled)
        assertTrue(app.startup.getBoolean(WELCOME_DONE, false))
        rule.onNodeWithText(tr(R.string.welcome_title)).assertDoesNotExist()
    }

    @Test fun welcomeStaysHiddenWhenAlreadyCompletedOrDevicesExist() {
        val pin = "11".repeat(32)
        Computers.savePair(app, pin, "Desk", false, InetAddress.getLoopbackAddress(), null, true)
        rule.setContent {
            BridgeScreen(
                BridgeState(), auto = true, enhanced = false, permitted = true,
                unrestricted = true, notifications = true, transferRequests = 0,
                mode = RunMode.RESIDENT, onMode = {}, onSendStart = {},
                onToggle = {}, onAuto = {}, onEnhanced = {},
                onBattery = {}, onNotifications = {},
                prepareIdentity = { true }
            )
        }
        rule.waitForIdle()
        rule.waitUntil(5000) { app.startup.getBoolean(WELCOME_DONE, false) }
        rule.onNodeWithText(tr(R.string.welcome_title)).assertDoesNotExist()
    }

    @Test fun welcomeStaysHiddenForExternalTransferLaunchWithoutMarkingDone() {
        rule.setContent {
            BridgeScreen(
                BridgeState(), auto = true, enhanced = false, permitted = true,
                unrestricted = true, notifications = true, transferRequests = 1,
                mode = RunMode.RESIDENT, onMode = {}, onSendStart = {},
                onToggle = {}, onAuto = {}, onEnhanced = {},
                onBattery = {}, onNotifications = {},
                prepareIdentity = { true }
            )
        }
        rule.waitForIdle()
        rule.onNodeWithText(tr(R.string.welcome_title)).assertDoesNotExist()
        assertFalse(app.startup.getBoolean(WELCOME_DONE, false))
    }

    @Test fun welcomeRequestsLocalNetworkLabelWhenPermissionMissing() {
        rule.setContent {
            BridgeTheme {
                WelcomeContent(
                    firstRun = true, bridgeEnabled = false, bridgeBusy = false,
                    permitted = false, unrestricted = false, onBattery = {}, onEnable = {}, onDismiss = {}
                )
            }
        }
        rule.onNodeWithText(tr(R.string.welcome_lan_hint)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_enable_hint)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.allow_lan)).assertIsDisplayed().assertHasClickAction()
        rule.onNodeWithText(tr(R.string.welcome_explore)).assertIsDisplayed().assertHasClickAction()
    }

    @Test fun settingsReopensWelcomeInOverviewMode() {
        var unrestricted by mutableStateOf(false)
        rule.setContent {
            BridgeTheme {
                Column(Modifier.fillMaxSize()) {
                    SettingsScreen(
                        BridgeState(), rememberScrollState(), notifications = true, unrestricted = unrestricted,
                        mode = RunMode.RESIDENT, auto = true, enhanced = false,
                        onNotifications = {}, onBattery = { unrestricted = true }, onMode = {},
                        onAuto = {}, onEnhanced = {}
                    )
                }
            }
        }
        rule.onNodeWithText(tr(R.string.welcome_guide)).performScrollTo().assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.welcome_title)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_tip_battery_body)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_battery_action)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.welcome_tip_battery_body)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_battery_action)).assertDoesNotExist()
        rule.onNode(hasText(tr(R.string.battery_unrestricted)) and hasAnyAncestor(isDialog()))
            .performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.welcome_help)).performScrollTo().assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.help_missing_network)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.help_missing_network)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.welcome_help)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.got_it)).assertIsDisplayed().assertHasClickAction()
        rule.onNodeWithText(tr(R.string.welcome_explore)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.got_it)).performClick()
        rule.onNodeWithText(tr(R.string.welcome_title)).assertDoesNotExist()
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi")
    fun layoutFitsBothLocalesAcrossNarrowScreenAndLargeText() {
        var scale by mutableFloatStateOf(1f)
        rule.setContent {
            CompositionLocalProvider(LocalDensity provides Density(1f, scale)) {
                BridgeTheme {
                    WelcomeContent(
                        firstRun = true, bridgeEnabled = false, bridgeBusy = false,
                        permitted = true, unrestricted = false, onBattery = {},
                        onEnable = {}, onDismiss = {}, onOneShot = {}
                    )
                }
            }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.reload(app, language) }
            for (fontScale in listOf(1f, 1.3f, 1.8f)) {
                rule.runOnIdle { scale = fontScale }
                rule.waitForIdle()
                val primary = rule.onNodeWithText(tr(R.string.enable_bridge)).assertIsDisplayed().assertHasClickAction()
                val secondary = rule.onNodeWithText(tr(R.string.welcome_explore)).assertIsDisplayed().assertHasClickAction()
                val hint = rule.onNodeWithText(tr(R.string.welcome_enable_hint)).assertIsDisplayed()
                val primaryBounds = primary.fetchSemanticsNode().boundsInRoot
                val hintBounds = hint.fetchSemanticsNode().boundsInRoot
                assertTrue(hintBounds.bottom <= primaryBounds.top)
                assertNotEllipsized(tr(R.string.welcome_enable_hint))
                val secondaryBounds = secondary.fetchSemanticsNode().boundsInRoot
                assertTrue("primary above secondary ($language, $fontScale)", primaryBounds.bottom <= secondaryBounds.top)
                assertNotEllipsized(tr(R.string.enable_bridge))
                assertNotEllipsized(tr(R.string.welcome_explore))
                val shot = rule.onNodeWithText(tr(R.string.shot_title)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
                assertTrue(primaryBounds.bottom <= shot.top && shot.height >= 48 && shot.bottom <= secondaryBounds.top)
                assertNotEllipsized(tr(R.string.shot_title))
                for (id in listOf(
                    R.string.welcome_title,
                    R.string.welcome_summary,
                    R.string.welcome_tip_pair_title,
                    R.string.welcome_tip_pair_body,
                    R.string.welcome_tip_oneshot_title,
                    R.string.welcome_tip_oneshot_body,
                    R.string.welcome_tip_trust_title,
                    R.string.welcome_tip_trust_body,
                    R.string.welcome_tip_battery_title,
                    R.string.welcome_tip_battery_body
                )) {
                    val text = tr(id)
                    rule.onNodeWithText(text).performScrollTo().assertIsDisplayed()
                    assertNotEllipsized(text)
                }
                val battery = rule.onNodeWithText(tr(R.string.welcome_battery_action)).performScrollTo()
                    .assertIsDisplayed().assertHasClickAction().fetchSemanticsNode().boundsInRoot
                assertTrue(battery.height >= 48 && battery.bottom <= hintBounds.top)
                assertNotEllipsized(tr(R.string.welcome_battery_action))
            }
        }
    }

    @Test
    @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.8f)
    fun overviewAndHelpStayReachableInBothLanguages() {
        rule.setContent {
            BridgeTheme {
                WelcomeContent(
                    firstRun = false, bridgeEnabled = false, bridgeBusy = false,
                    permitted = true, unrestricted = true, onBattery = {},
                    onEnable = {}, onDismiss = {}, onHelp = {}
                )
            }
        }
        for (language in listOf(AppLanguage.ENGLISH, AppLanguage.CHINESE)) {
            rule.runOnIdle { AppText.reload(app, language) }
            val done = rule.onNodeWithText(tr(R.string.got_it)).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            for (id in listOf(R.string.welcome_tip_send_body, R.string.help_downloads_location,
                R.string.welcome_tip_access_body, R.string.welcome_tip_bluetooth_body,
                R.string.welcome_tip_remote_body, R.string.welcome_tip_mode_body)) {
                val text = tr(id)
                rule.onNodeWithText(text).performScrollTo().assertIsDisplayed()
                assertNotEllipsized(text)
            }
            val help = rule.onNodeWithText(tr(R.string.welcome_help)).performScrollTo()
                .assertIsDisplayed().assertHasClickAction().fetchSemanticsNode().boundsInRoot
            assertTrue(help.height >= 48 && help.bottom <= done.top)
            assertNotEllipsized(tr(R.string.welcome_help))
        }
    }

    private fun assertNotEllipsized(text: String) {
        val node = rule.onNodeWithText(text, useUnmergedTree = true)
        val layouts = mutableListOf<TextLayoutResult>()
        node.performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layouts) }
        val result = layouts.single()
        assertFalse(text, result.isLineEllipsized(result.lineCount - 1))
    }
}
