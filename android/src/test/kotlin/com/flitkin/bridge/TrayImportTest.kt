package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class TrayImportTest {
    private val request = TrayImport("batch", listOf(SendSource.Text("example")))
    private val plan = copyPlan(listOf(TrayItem(1, "film.mp4", 2L shl 30)), 3L shl 30)

    @Test fun queueRejectsDuplicatesAndExcessWorkBeforeGrantingAccess() {
        val app = androidx.test.core.app.ApplicationProvider.getApplicationContext<android.content.Context>()
        val first = TrayImport("one", request.files)
        val waiting = (2..8).map { TrayImport("slot-$it", request.files) }
        val next = TrayImport("next", request.files)
        try {
            assertNull(TrayImports.start(app, first))
            assertEquals(ImportResult.BUSY, TrayImports.start(app, TrayImport(first.id, request.files)))
            val oversized = TrayImport("too-many", List(MAX_BATCH_FILES) { request.files.single() })
            assertEquals(ImportResult.BUSY, TrayImports.start(app, oversized))
            waiting.forEach { assertNull(TrayImports.start(app, it)) }
            assertEquals(ImportResult.BUSY, TrayImports.start(app, next))
            assertEquals(8, TrayImports.jobs.value.size)
            TrayImports.finish(first, ImportResult.SUCCESS)
            assertEquals(ImportResult.BUSY, TrayImports.start(app, first))
            assertNull(TrayImports.start(app, next))
        } finally {
            for (job in waiting + first + next) TrayImports.finish(job, ImportResult.SUCCESS)
        }
        assertTrue(TrayImports.jobs.value.isEmpty())
    }

    @Test fun confirmationOnlyAppliesToTheCurrentRequest() = runBlocking {
        val decision = async(start = CoroutineStart.UNDISPATCHED) { request.awaitDecision(plan) }
        assertSame(plan, request.progress.value.review)
        request.confirmCopy()
        assertFalse(request.sendInstead { error("already copying") })
        assertEquals(CopyDecision.Copy, decision.await())
        assertNull(request.progress.value.review)
    }

    @Test fun lowSpaceBlocksCopyAndFailedGrantHandoffAllowsRetry() = runBlocking {
        val decision = async(start = CoroutineStart.UNDISPATCHED) { request.awaitDecision(plan.copy(fits = false)) }
        request.confirmCopy()
        assertFalse(request.sendInstead { false })
        assertTrue(request.sendInstead { true })
        assertFalse(request.sendInstead { error("duplicate send") })
        assertEquals(CopyDecision.Send, decision.await())
        assertNull(request.progress.value.review)
    }

    @Test fun cancellationAndTimeoutNeverApproveCopyOrStartALateSend() = runBlocking {
        val decision = async(start = CoroutineStart.UNDISPATCHED) { request.awaitDecision(plan) }
        request.cancel()
        assertEquals(CopyDecision.Cancel, decision.await())
        assertFalse(request.sendInstead { error("cancelled") })
        val expired = TrayImport("next", request.files)
        assertNull(expired.awaitDecision(plan, timeoutMillis = 0))
        assertNull(expired.progress.value.review)
        assertFalse(expired.sendInstead { error("expired") })
    }
}
