package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test

class RunModeTest {
    @Test fun onlyResidentSessionsCanMaintainPhonesAndKeepThatChoiceAcrossNetworkChanges() {
        assertFalse(RunMode.TEMPORARY.maintainPhones(true))
        assertFalse(RunMode.RESIDENT.maintainPhones(false))
        assertTrue(RunMode.RESIDENT.maintainPhones(true))
        val state = BridgeState(Phase.ONLINE, mode = RunMode.RESIDENT, maintainPhones = true)
        assertTrue(state.disconnected(true).maintainPhones)
        assertTrue(state.disconnected(false).maintainPhones)
    }

    @Test fun temporarySessionNeverExtendsForProbesOrRepeatedChecks() {
        val tile = IdleWindow(500, false)
        assertEquals(600_000L, tile.remaining(500))
        assertFalse(tile.expire(600_499))
        assertEquals(1L, tile.remaining(600_499))
        assertFalse(tile.begin(600_500))
        assertTrue(tile.expire(600_500))
        assertFalse(tile.begin(600_501))
        val share = IdleWindow(500, true)
        assertEquals(120_000L, share.remaining(500))
        assertTrue(share.expire(120_500))
    }

    @Test fun overlappingWorkAndLateReceiptsDeferShutdownUntilLastCompletion() {
        val idle = IdleWindow(0, false)
        assertTrue(idle.begin(599_999))
        assertTrue(idle.begin(650_000))
        assertNull(idle.remaining(650_001))
        assertFalse(idle.expire(900_000))
        idle.end(901_000)
        assertFalse(idle.expire(1_200_000))
        idle.end(1_210_000)
        assertFalse(idle.expire(1_329_999))
        assertTrue(idle.begin(1_329_999))
        idle.end(1_400_000)
        assertEquals(120_000L, idle.remaining(1_400_000))
        assertTrue(idle.expire(1_520_000))
    }

    @Test fun aPairedTabletCanBeDialedWithoutClaimingItIsOnline() {
        val mobile = Computer("phone", "手机", "192.168.0.15")
        val pc = Computer("mac", "Mac")
        val peers = listOf(pc, mobile)
        val state = BridgeState(Phase.LISTENING, ip4 = "192.168.0.18", mode = RunMode.RESIDENT)
        val status = state.peerStatuses(peers, emptySet())
        assertTrue(status.first().peer == mobile && status.first().canSend)
        assertFalse(status.last().canSend)
        assertFalse(status.any { it.online })
        val lost = state.disconnected(false)
        assertFalse(lost.peerStatuses(peers, emptySet()).any { it.canSend })
        assertEquals(RunMode.RESIDENT, lost.mode)
        assertEquals(RunMode.TEMPORARY, state.copy(mode = RunMode.TEMPORARY).disconnected(true).mode)
    }
}
