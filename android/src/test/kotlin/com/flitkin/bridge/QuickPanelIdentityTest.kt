package com.flitkin.bridge

import android.content.Context
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.text.TextLayoutResult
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
@Config(sdk = [35], qualifiers = "en-rUS-w320dp-h720dp-mdpi", fontScale = 2f)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class QuickPanelIdentityTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val name = "Design Studio desktop computer for presentations"
    private val suffix = "00abcdee"
    private val peers = listOf("1", "2").map { Computer(it.repeat(56) + suffix, name) }
    private val retries = mutableListOf<String>()

    @Before fun prepare() {
        Bridge.started(RunMode.RESIDENT)
        Bridge.onRetryInbox = { retries += it }
        for (peer in peers) Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
    }

    @After fun reset() {
        Bridge.onRetryInbox = null
        Bridge.stopped()
        for (peer in peers) Computers.remove(app, peer.pin)
    }

    private fun show(shortcut: String? = null) {
        val files = listOf(SendSource.Text("Draft"))
        rule.setContent { BridgeTheme { QuickPanel(files, shortcut, {}, {}, {}, true, {}) } }
    }

    private fun SemanticsNodeInteraction.layout(): TextLayoutResult {
        val results = mutableListOf<TextLayoutResult>()
        performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(results) }
        return results.single()
    }

    private fun checkTag(tag: String) {
        val node = rule.onNodeWithText(tag, useUnmergedTree = true).performScrollTo().assertIsDisplayed()
        val layout = node.layout()
        assertTrue(layout.layoutInput.density.fontScale >= 1.9f)
        assertFalse(layout.hasVisualOverflow)
        assertFalse((0 until layout.lineCount).any(layout::isLineEllipsized))
        assertEquals(tag.length, layout.getLineEnd(layout.lineCount - 1, visibleEnd = true))
        val bounds = node.fetchSemanticsNode().boundsInRoot
        assertTrue(bounds.width + 1 >= layout.size.width)
        assertTrue(bounds.height + 1 >= layout.size.height)
    }

    @Test fun bothCardsExposeTheDistinctiveDigitAndTapTheRightPin() {
        show()
        val names = rule.onAllNodesWithText(name, useUnmergedTree = true).assertCountEquals(2)
        for (index in peers.indices) {
            val layout = names[index].layout()
            assertTrue(layout.isLineEllipsized(layout.lineCount - 1))
            checkTag("#${index + 1}$suffix")
        }
        rule.onNodeWithText("#2$suffix").assertHasClickAction().performClick()
        rule.onNodeWithText(tr(R.string.quick_connecting, "$name #2$suffix")).assertExists()
        assertEquals(listOf(peers.last().pin), retries)
    }

    @Test fun aShortcutStillShowsTheTagNextToTheTrailingCopyAction() {
        show(peers.first().shortcutId())
        rule.onNodeWithText("#2$suffix").assertDoesNotExist()
        checkTag("#1$suffix")
        rule.onNodeWithText(tr(R.string.quick_copy)).assertIsDisplayed()
    }
}
