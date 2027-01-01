package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test

class WakeBudgetTest {
    private val budget = WakeBudget()
    private val none = WakeBudget.Plan()

    @Test fun requiresExplicitEnhancedModeAndScreenOff() {
        budget.renew("a", 1000)
        assertEquals(none, budget.plan(2000, false, false))
        assertEquals(none, budget.plan(2000, true, true))
        assertEquals(WakeBudget.Plan(96000), budget.plan(2000, false, true))
        assertEquals(none, budget.plan(96000, false, true))
    }

    @Test fun disconnectDoesNotExtendOtherSessions() {
        budget.renew("a", 0)
        budget.renew("b", 10000)
        budget.disconnect("b")
        assertEquals(WakeBudget.Plan(95000), budget.plan(40000, false, true))
        budget.disconnect("a")
        assertEquals(none, budget.plan(41000, false, true))
        assertFalse(budget.connected)
    }

    @Test fun stalledStreamsExpireAndLateProgressCannotReacquireAfterClose() {
        budget.begin(0)
        assertFalse(budget.progress(3000))
        assertEquals(none, budget.plan(15000, false, false))
        assertTrue(budget.progress(16000))
        assertEquals(WakeBudget.Plan(0, 31000), budget.plan(16500, false, false))
        budget.end()
        assertFalse(budget.progress(30000))
        assertEquals(none, budget.plan(30000, false, false))
    }

    @Test fun overlappingTransfersStayAwakeUntilLastCloses() {
        budget.begin(0)
        budget.begin(5000)
        budget.end()
        assertEquals(none, budget.plan(6000, true, false))
        assertEquals(WakeBudget.Plan(0, 20000), budget.plan(6000, false, false))
        budget.end()
        assertEquals(none, budget.plan(7000, false, false))
    }

    @Test fun avoidRedundantLocksAndKeepTransferAliveIfStandbyEnds() {
        budget.renew("a", 0)
        budget.begin(5000)
        assertEquals(WakeBudget.Plan(95000), budget.plan(6000, false, true))
        assertEquals(WakeBudget.Plan(0, 20000), budget.plan(6000, false, false))
        budget.progress(94000)
        assertEquals(109000L, budget.plan(95001, false, true).transferUntil)
    }
}
