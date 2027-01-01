package com.flitkin.bridge

import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createComposeRule
import java.io.Closeable
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class ReceiveDialogTest {
    @get:Rule val rule = createComposeRule()

    @Test @Config(qualifiers = "zh-rCN-w640dp-h360dp-land-mdpi", fontScale = 1f)
    fun landscapeApprovalStaysReachable() = checkActions(accept = true)

    @Test @Config(qualifiers = "en-rUS-w640dp-h360dp-land-mdpi", fontScale = 1.3f)
    fun landscapeDeclineStaysReachable() = checkActions(accept = false)

    @Test @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi", fontScale = 1.8f)
    fun largeTextDoesNotClipActions() = checkActions(accept = true)

    private fun checkActions(accept: Boolean) {
        val peer = Computer("ab".repeat(32), "Studio Mac", expires = System.currentTimeMillis() + 86_400_000)
        val socket = Closeable {}
        val files = List(10) { FileMetadata("photo-$it.jpg", 12345) }
        val offer = Manifest(UUID.randomUUID(), files.size, 0, files)
        val ready = CountDownLatch(1)
        val response = FutureTask { runCatching { Incoming.approve(socket, peer, offer, { ready.countDown() }) {} } }
        check(Computers.sessions.attach(socket, peer.pin) { true })
        thread { response.run() }
        try {
            assertTrue(ready.await(5, TimeUnit.SECONDS))
            rule.setContent { BridgeTheme { ReceiveDialog() } }
            val receive = rule.onNodeWithText(tr(R.string.receive))
            val decline = rule.onNodeWithText(tr(R.string.decline))
            fun bounds() = listOf(decline, receive).map {
                val box = it.assertIsDisplayed().assertIsEnabled().fetchSemanticsNode().boundsInRoot
                assertTrue("Clipped action: $box", box.height >= 48 && box.width >= 48)
                box
            }
            val initial = bounds()
            assertTrue(initial.first().right <= initial.last().left)
            val timer = rule.onNodeWithText(qty(R.plurals.auto_decline, 60))
            val countdown = timer.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue(countdown.height > 0 && countdown.bottom <= initial.first().top)
            rule.onNode(hasScrollToIndexAction()).performScrollToNode(hasText(files.last().name))
            val last = rule.onNodeWithText(files.last().name).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertTrue(last.bottom <= countdown.top)
            assertEquals(countdown, timer.assertIsDisplayed().fetchSemanticsNode().boundsInRoot)
            assertEquals(initial, bounds())
            (if (accept) receive else decline).performTouchInput { click() }
            val decision = response.get(5, TimeUnit.SECONDS)
            if (accept) assertEquals(offer, decision.getOrThrow())
            else assertTrue(decision.exceptionOrNull() is OfferDeclined)
        } finally {
            Incoming.clear(peer.pin)
            Computers.sessions.detach(socket)
            response.get(5, TimeUnit.SECONDS)
        }
    }
}
