package com.flitkin.bridge

import android.app.Application
import android.app.Notification
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35])
class BridgeNotificationTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()

    @Suppress("DEPRECATION")
    @Test fun ongoingNotificationUsesSystemLayoutInEveryMode() {
        for (mode in RunMode.entries) {
            val notification = app.bridgeNotification(mode)
            assertEquals(R.drawable.ic_tile_bridge, notification.smallIcon.resId)
            assertNull(notification.contentView)
            assertNull(notification.bigContentView)
            assertNull(notification.headsUpContentView)
            assertTrue(notification.flags and Notification.FLAG_ONGOING_EVENT != 0)
            assertEquals(tr(R.string.mode_notification, mode.label), notification.extras.getString(Notification.EXTRA_TITLE))
        }
    }

    @Test fun opensMainWithoutStartingASendAndOffersOnlyClipboardAndImage() {
        val notification = app.bridgeNotification(RunMode.RESIDENT)
        val open = shadowOf(notification.contentIntent).savedIntent
        assertEquals(Main::class.java.name, open.component?.className)
        assertNull(open.action)
        assertEquals(listOf(QUICK_PASTE, QUICK_PHOTO), notification.actions.map {
            shadowOf(it.actionIntent).savedIntent.action
        })
    }
}
