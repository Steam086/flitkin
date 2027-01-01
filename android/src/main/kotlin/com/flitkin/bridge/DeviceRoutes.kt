package com.flitkin.bridge

internal enum class ChannelStatus(@param:androidx.annotation.StringRes private val labelId: Int, val live: Boolean = false) {
    SENDING(R.string.sending_status, true), RECEIVING(R.string.receiving_status, true), DUPLEX(R.string.duplex, true),
    CONNECTED(R.string.connected, true), DISCONNECTED(R.string.disconnected), DISABLED(R.string.disabled),
    UNCONFIGURED(R.string.not_added), WAITING(R.string.pending_sync), UNSUPPORTED(R.string.unsupported);

    val label get() = tr(labelId)
}

internal data class DeviceChannel(val name: String, val status: ChannelStatus)

internal fun BridgeState.deviceLinks(pin: String, accepting: Set<String>) = buildList {
    if (pin in accepting || pin in online) add(localRoute)
    if (pin in tailOnline) add("Tailscale")
}

internal data class DeviceTraffic(val sending: String?, val receiving: List<String>)

internal fun BridgeState.deviceTraffic(pin: String, active: SendState?) = DeviceTraffic(
    active?.takeIf { it.pin == pin && it.startedAt != null && it.result == null }?.route,
    incoming.filter { it.first == pin }.map { it.second }.distinct()
)

internal fun BridgeState.deviceChannels(peer: Computer, accepting: Set<String>, active: SendState?): List<DeviceChannel> {
    val links = deviceLinks(peer.pin, accepting)
    val traffic = deviceTraffic(peer.pin, active)
    val route = peer.route
    val names = linkedSetOf(localRoute)
    traffic.sending?.let(names::add)
    names.addAll(traffic.receiving)
    names.add("Tailscale")
    return names.map { name ->
        val send = traffic.sending == name
        val receive = name in traffic.receiving
        DeviceChannel(name, when {
            send && receive -> ChannelStatus.DUPLEX
            send -> ChannelStatus.SENDING
            receive -> ChannelStatus.RECEIVING
            name in links -> ChannelStatus.CONNECTED
            name != "Tailscale" -> if (route?.mode == RouteMode.TAIL) ChannelStatus.DISABLED else ChannelStatus.DISCONNECTED
            peer.mobile || !peer.permanent -> ChannelStatus.UNSUPPORTED
            route == null -> ChannelStatus.UNCONFIGURED
            route.mode == RouteMode.LAN -> ChannelStatus.DISABLED
            route.automatic && route.host.isBlank() -> ChannelStatus.WAITING
            else -> ChannelStatus.DISCONNECTED
        })
    }
}
