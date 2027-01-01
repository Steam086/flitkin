package com.flitkin.bridge

import android.app.Application
import android.content.res.Configuration
import androidx.activity.compose.setContent
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.test.core.app.ApplicationProvider
import java.net.InetAddress
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-port-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PlayerRotationTest {
    @get:Rule val rule = createEmptyComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desktop", "电脑")

    @After fun cleanup() {
        Bridge.stopped()
        Computers.remove(app, peer.pin)
    }

    @Test fun returningFromLandscapePlayerKeepsPreviewScrolledFolderAndBackStack() = checkReturn(preview = true)

    @Test fun directPlaybackReturnsToTheScrolledFolderAfterRotation() = checkReturn(preview = false)

    private fun checkReturn(preview: Boolean) {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        val cx = app.installPlayer("cx", "CX", pkg = "com.cxinventor.file.explorer")
        if (!preview) app.folderDisplay.edit().putString("videoPlayer", cx.flattenToString()).apply()
        val root = FolderItem("root", "共享资料", -1, -1)
        val child = FolderItem("child", "旅行视频", -1, -1)
        val movies = List(40) { FolderItem("item$it", "第${it + 1}集.mp4", 1234, 5678) }
        val movie = movies[23]
        val reads = mutableListOf<String>()
        Robolectric.buildActivity(Main::class.java).use { host ->
            val main = host.create().get()
            main.setContent {
                BridgeTheme {
                    FolderBrowser(peer, true, root, {}, readPage = { id, _ ->
                        reads += id
                        FolderPage(HistoryValue.LAN.stored, if (id == root.id) listOf(child) else movies)
                    }) { fail("Unexpected folder exit") }
                }
            }
            host.start().resume().visible()
            rule.onNodeWithText(child.name).performClick()
            rule.onNodeWithTag("folder-items").performScrollToIndex(23)
            if (preview) {
                rule.previewVideo(movie.name)
                rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
                rule.onNodeWithText("CX").performClick()
                rule.onNodeWithText(tr(R.string.open_once)).performClick()
            } else rule.onNodeWithText(movie.name).performClick()
            rule.waitUntil(5000) { shadowOf(app).peekNextStartedActivity() != null }
            val view = checkNotNull(shadowOf(app).nextStartedActivity)
            assertEquals(cx, view.component)
            val portrait = Configuration(main.resources.configuration)
            val landscape = Configuration(portrait).apply {
                orientation = Configuration.ORIENTATION_LANDSCAPE
                screenWidthDp = portrait.screenHeightDp
                screenHeightDp = portrait.screenWidthDp
            }
            if (preview) rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertExists()
            else rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
            host.pause().stop()
            host.configurationChange(landscape)
            assertSame("landscape", main, host.get())
            VideoPlayback.stop()
            host.restart().start().resume().visible()
            host.configurationChange(portrait)
            assertSame("portrait", main, host.get())
            if (preview) rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
            else rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
            rule.onNodeWithText(child.name).assertIsDisplayed()
            rule.onNodeWithText(movie.name).assertIsDisplayed()
            assertEquals(listOf(root.id, child.id), reads)
            rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
            rule.onNodeWithText(root.name).assertIsDisplayed()
        }
    }
}
