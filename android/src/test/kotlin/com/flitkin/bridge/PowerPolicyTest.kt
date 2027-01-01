package com.flitkin.bridge

import android.app.Application
import android.app.KeyguardManager
import android.content.Intent
import android.os.Looper
import android.os.PowerManager
import androidx.core.content.edit
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PowerPolicyTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val power = shadowOf(app.getSystemService(PowerManager::class.java))

    @Test fun failedPolicyInitializationUnregistersScreenReceiver() {
        val before = shadowOf(app).registeredReceivers
        app.startup.edit { putString("enhanced", "invalid") }
        try {
            assertThrows(ClassCastException::class.java) { PowerPolicy(app, RunMode.RESIDENT) }
            assertEquals(before, shadowOf(app).registeredReceivers)
        } finally { app.startup.edit { remove("enhanced") } }
    }

    @Test fun stoppedServiceCannotPostLateRemoteEventsToNextService() {
        val service = Robolectric.buildService(Relay::class.java).create()
        val old = service.get()
        Bridge.started(RunMode.RESIDENT)
        old.updateRemote { it.copy(receiving = 1) }
        assertEquals(1, Bridge.state.value.receiving)
        service.destroy()
        Bridge.started(RunMode.RESIDENT)
        try {
            Bridge.updateSession { it.copy(receiving = 1) }
            old.updateRemote { it.received(false) }
            assertEquals(1, Bridge.state.value.receiving)
            assertNull(Bridge.state.value.receipt)
        } finally { Bridge.stopped() }
    }

    private fun screen(on: Boolean) {
        power.turnScreenOn(on)
        shadowOf(Looper.getMainLooper()).idle()
    }

    @Test fun heartbeatKeepsEnhancedOptInAndLegacyFlagsWithoutHoldingStandardStandbyAwake() {
        screen(false)
        app.startup.edit { putBoolean("enhanced", false) }
        power.setIgnoringBatteryOptimizations(app.packageName, true)
        val policy = PowerPolicy(app, RunMode.RESIDENT)
        try {
            assertTrue(policy.passive)
            assertTrue(policy.idle.value)
            assertEquals(0, policy.renew("phone"))
            assertFalse(policy.held())
            assertEquals(6, policy.renew("original", report = true))
            app.startup.edit { putBoolean("enhanced", true) }
            shadowOf(Looper.getMainLooper()).idle()
            assertFalse(policy.idle.value)
            assertTrue(policy.held())
            assertFalse(policy.passive)
            assertEquals(15, policy.renew("original", report = true))
            screen(true)
            assertFalse(policy.idle.value)
            assertFalse(policy.held())
            assertEquals(3, policy.renew("original", report = true))
            screen(false)
            assertTrue(policy.held())
            app.startup.edit { putBoolean("enhanced", false) }
            shadowOf(Looper.getMainLooper()).idle()
            assertTrue(policy.idle.value)
            assertFalse(policy.held())
            screen(true)
            assertFalse(policy.idle.value)
        } finally { policy.stop() }
        assertFalse(policy.held())
        assertEquals(0, policy.renew("late", report = true))
    }

    @Test fun screenEventsDoNotAcquireStandbyPowerOrSurviveServiceStop() {
        screen(true)
        val events = mutableListOf<Boolean>()
        val policy = PowerPolicy(app, RunMode.RESIDENT) { events.add(it) }
        try {
            screen(false)
            assertFalse(policy.held())
            assertFalse(policy.unlocked.value)
            screen(true)
            assertFalse(policy.held())
            assertTrue(policy.unlocked.value)
            val keyguard = shadowOf(app.getSystemService(KeyguardManager::class.java))
            keyguard.setIsDeviceLocked(true)
            screen(false)
            screen(true)
            assertFalse(policy.unlocked.value)
            keyguard.setIsDeviceLocked(false)
            app.sendBroadcast(Intent(Intent.ACTION_USER_PRESENT))
            shadowOf(Looper.getMainLooper()).idle()
            assertTrue(policy.unlocked.value)
        } finally { policy.stop() }
        screen(false)
        assertEquals(listOf(false, true, false, true), events)
    }

    @Test fun enhancedPreferenceDoesNotChangeTemporaryStandby() {
        screen(false)
        app.startup.edit { putBoolean("enhanced", true) }
        val policy = PowerPolicy(app, RunMode.TEMPORARY)
        try {
            assertTrue(policy.idle.value)
            assertTrue(policy.passive)
            assertEquals(0, policy.renew("peer", report = true))
            assertFalse(policy.held())
            policy.duringTransfer { assertTrue(policy.held()) }
            assertFalse(policy.held())
        } finally { policy.stop() }
    }

    @Test fun migrateOnlyActiveOptionsAndKeepLaterChangesAcrossLaunches() {
        fun verify(old: String?, boost: Boolean, mode: RunMode, maintain: Boolean, enhanced: Boolean) {
            app.startup.edit {
                clear()
                putString("mode", old)
                putBoolean("auto", false)
                putBoolean("enabled", true)
            }
            app.getSharedPreferences("power", 0).edit { putBoolean("enhanced", boost) }
            assertEquals(mode, app.preferredMode)
            assertEquals(mode.name, app.startup.getString("mode", null))
            assertEquals(maintain, app.startup.getBoolean(MAINTAIN_PHONES, !maintain))
            assertEquals(enhanced, app.startup.getBoolean("enhanced", !enhanced))
            assertFalse(app.startup.getBoolean("auto", true))
            assertTrue(app.startup.getBoolean("enabled", false))
        }
        verify(null, false, RunMode.RESIDENT, false, false)
        verify(null, true, RunMode.RESIDENT, true, true)
        verify("PASSIVE", true, RunMode.RESIDENT, false, false)
        verify("TEMPORARY", true, RunMode.TEMPORARY, false, false)
        verify("unknown", false, RunMode.RESIDENT, false, false)
        verify("ALWAYS", false, RunMode.RESIDENT, true, false)
        verify("ALWAYS", true, RunMode.RESIDENT, true, true)
        app.startup.edit {
            putBoolean(MAINTAIN_PHONES, false)
            putString("mode", "TEMPORARY")
        }
        assertEquals(RunMode.TEMPORARY, app.preferredMode)
        app.startup.edit { putString("mode", "RESIDENT") }
        assertEquals(RunMode.RESIDENT, app.preferredMode)
        assertFalse(app.startup.getBoolean(MAINTAIN_PHONES, true))
        assertTrue(app.startup.getBoolean("enhanced", false))
    }
}
