package com.flitkin.bridge

import java.net.Inet4Address
import java.net.InetAddress
import org.junit.Assert.*
import org.junit.Test

class DeviceRoutesTest {
    private val route = TailRoute("100.64.0.7", automatic = true)
    private val peer = Computer("pc", "电脑", route = route)
    private val task = SendState(peer.name, batchId = "batch", startedAt = 1L, pin = peer.pin, route = "Tailscale")

    private fun BridgeState.channels(device: Computer = peer, send: SendState? = null,
                                     ready: Set<String> = emptySet()) =
        deviceChannels(device, ready, send).associate { it.name to it.status }

    @Test fun preferencesExplainIdleChannelsButNeverEstablishThem() {
        val idle = BridgeState(Phase.LISTENING, tailConfigured = true)
        assertEquals(mapOf(HistoryValue.LAN.stored to ChannelStatus.DISCONNECTED, "Tailscale" to ChannelStatus.DISCONNECTED), idle.channels())
        assertEquals(ChannelStatus.UNCONFIGURED, idle.channels(peer.copy(route = null))["Tailscale"])
        assertEquals(ChannelStatus.DISABLED, idle.channels(peer.copy(route = route.copy(mode = RouteMode.LAN)))["Tailscale"])
        assertEquals(ChannelStatus.DISABLED, idle.channels(peer.copy(route = route.copy(mode = RouteMode.TAIL)))[HistoryValue.LAN.stored])
        assertEquals(ChannelStatus.WAITING, idle.channels(peer.copy(route = route.resolve(null)))["Tailscale"])
        assertEquals(ChannelStatus.UNSUPPORTED, idle.channels(peer.copy(route = null, expires = Long.MAX_VALUE))["Tailscale"])
        assertEquals(ChannelStatus.UNSUPPORTED, idle.channels(peer.copy(route = null, phoneAddress = "192.168.1.5"))["Tailscale"])
    }

    @Test fun channelsAndTransfersAreIndependentAndScopedByPin() {
        val remote = BridgeState(Phase.WAITING, tailOnline = setOf("pc"))
        val both = mapOf(HistoryValue.LAN.stored to ChannelStatus.CONNECTED, "Tailscale" to ChannelStatus.CONNECTED)
        assertEquals(both, remote.channels(ready = setOf("pc")))
        val live = remote.withControls(setOf("pc"))
        assertEquals(both, live.channels(send = task.copy(startedAt = null)))
        assertEquals(both, live.channels(send = task.copy(outcome = UiMessage { "完成" })))
        assertEquals(both, live.copy(incoming = listOf("other" to HistoryValue.LAN.stored)).channels(send = task.copy(pin = "other")))
        assertEquals(mapOf(HistoryValue.LAN.stored to ChannelStatus.CONNECTED, "Tailscale" to ChannelStatus.SENDING), live.channels(send = task))
        val inbound = live.copy(incoming = listOf("pc" to HistoryValue.LAN.stored, "pc" to HistoryValue.LAN.stored))
        assertEquals(mapOf(HistoryValue.LAN.stored to ChannelStatus.RECEIVING, "Tailscale" to ChannelStatus.CONNECTED), inbound.channels())
        assertEquals(mapOf(HistoryValue.LAN.stored to ChannelStatus.RECEIVING, "Tailscale" to ChannelStatus.SENDING), inbound.channels(send = task))
    }

    @Test fun simultaneousTransfersNeedNoIdleSocketsAndSurviveLocalRouteChanges() {
        val ap = Hotspot("ap0", InetAddress.getByName("192.168.4.1") as Inet4Address, 24)
        val state = BridgeState(Phase.LISTENING, hotspot = ap,
            incoming = listOf("pc" to HistoryValue.HOTSPOT.stored, "pc" to "Tailscale"))
        assertEquals(mapOf(HistoryValue.HOTSPOT.stored to ChannelStatus.RECEIVING, "Tailscale" to ChannelStatus.DUPLEX), state.channels(send = task))
        val local = task.copy(route = HistoryValue.HOTSPOT.stored)
        assertEquals(mapOf(HistoryValue.HOTSPOT.stored to ChannelStatus.DUPLEX, "Tailscale" to ChannelStatus.RECEIVING), state.channels(send = local))
        val changed = state.copy(hotspot = null, incoming = emptyList())
        assertEquals(ChannelStatus.SENDING, changed.channels(send = local)[HistoryValue.HOTSPOT.stored])
        assertEquals(ChannelStatus.DISCONNECTED, changed.channels(send = local)[HistoryValue.LAN.stored])
    }
}
