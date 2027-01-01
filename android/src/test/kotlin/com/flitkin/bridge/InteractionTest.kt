package com.flitkin.bridge

import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.junit.Assert.*
import org.junit.Test

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN")
class InteractionTest {
    private val computer = Computer("abcd1234", "电脑")
    private val listening = BridgeState(Phase.LISTENING, ip4 = "192.168.1.2")

    @Test fun closingProtectsBothDirectionsIncludingPendingReceipt() {
        val sending = SendState("电脑", size = 50, sent = 50, batchId = "a")
        val done = sending.copy(outcome = UiMessage { "已送达" })
        assertFalse(hasTransfer(listening, null))
        assertTrue(hasTransfer(listening, sending))
        assertFalse(hasTransfer(listening, done))
        assertTrue(hasTransfer(listening.copy(receiving = 1), done))
        assertTrue(hasTransfer(listening.copy(receiving = 2), null))
    }

    @Test fun aHeartbeatOrRouteIsNotAConfirmedReceiveChannel() {
        val state = listening.withControls(setOf(computer.pin))
        val peers = listOf(computer)
        assertEquals("在线", state.peerStatuses(peers, emptySet()).single().statusLabel)
        val remote = computer.copy(route = TailRoute("100.64.0.1"))
        val onDemand = state.peerStatuses(listOf(remote), emptySet()).single()
        assertTrue(onDemand.canSend)
        assertFalse(onDemand.readyToReceive)
        assertEquals("在线", onDemand.statusLabel)
        val idle = listening.peerStatuses(listOf(remote), emptySet()).single()
        assertTrue(idle.canSend)
        assertFalse(idle.online)
        assertEquals("发送时连接", idle.statusLabel)
        assertEquals("未连接", listening.peerStatuses(peers, emptySet()).single().statusLabel)
        val ready = state.peerStatuses(peers, setOf(computer.pin)).single()
        assertTrue(ready.readyToReceive)
        assertEquals("可接收", ready.statusLabel)
    }

    @Test fun confirmationDisambiguatesDevicesWithTheSameName() {
        val peers = listOf(computer, computer.copy(pin = "ffff1234"))
        val targets = listening.peerStatuses(peers, peers.map { it.pin }.toSet())
        for (clipboard in listOf(true, false)) {
            assertEquals(2, targets.map { it.confirmationLabel(clipboard) }.distinct().size)
        }
        assertEquals("写入「电脑 #d1234」的剪贴板", targets.first().confirmationLabel(true))
        assertEquals("发送给「电脑 #d1234」", targets.first().confirmationLabel(false))
    }

    @Test fun trayShowsTheScopeAfterClearingSelection() {
        assertNull(traySendLabel(0, 0))
        assertEquals("发送所选 (1)", traySendLabel(3, 1))
        assertEquals("发送全部 (3)", traySendLabel(3, 0))
    }

    @Test fun unsentDraftIsProtectedAcrossTabsAndOnFailure() {
        val draft = SendDraft()
        assertFalse(draft.hasUnsentText)
        draft.paste("临时文本")
        draft.kind = SendKind.File
        assertTrue(draft.hasUnsentText)
        draft.pending = "a"
        assertFalse(draft.hasUnsentText)
        draft.pending = null
        assertTrue(draft.hasUnsentText)
    }
}
