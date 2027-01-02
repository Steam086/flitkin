package com.flitkin.bridge

import android.net.Network
import android.net.RouteInfo
import java.net.Inet6Address

enum class Phase(@param:androidx.annotation.StringRes private val labelId: Int) {
    OFF(R.string.bridge_off), STARTING(R.string.starting), WAITING(R.string.waiting_wifi),
    BINDING(R.string.connecting), LISTENING(R.string.waiting_device), ONLINE(R.string.device_connected), STOPPING(R.string.stopping);

    val label get() = tr(labelId)
}

enum class Receipt { SAVED, FAILED }

internal data class BridgeState(
    val phase: Phase = Phase.OFF,
    val ip4: String = "",
    val boundV6: List<Inet6Address> = emptyList(),
    val count: Int = 0,
    val receiving: Int = 0,
    val receipt: Receipt? = null,
    @param:androidx.annotation.StringRes val errorId: Int? = null,
    val wifiMac: WifiMac? = null,
    val ipv6Failure: Ipv6Failure? = null,
    val online: Set<String> = emptySet(),
    val lanResponses: Map<String, Long> = emptyMap(),
    val mode: RunMode = RunMode.RESIDENT,
    val maintainPhones: Boolean = false,
    val tailOnline: Set<String> = emptySet(), val tailConfigured: Boolean = false,
    val incoming: List<Pair<String, String>> = emptyList(),
    internal val hotspot: Hotspot? = null,
    val wifiNetwork: Network? = null,
    val ipv6Routes: Set<RouteInfo> = emptySet()
) {
    val ip6 get() = boundV6.firstOrNull()?.hostAddress.orEmpty()
    val error get() = errorId?.let { tr(it) }
    val ipv6Status get() = ipv6Failure?.message
    val localRoute get() = if (hotspot != null) HistoryValue.HOTSPOT.stored else HistoryValue.LAN.stored
    val enabled get() = phase != Phase.OFF && phase != Phase.STOPPING
    val busy get() = phase == Phase.STARTING || phase == Phase.STOPPING
    val title get() = when {
        receiving > 0 -> tr(R.string.receiving_files)
        phase == Phase.WAITING && tailOnline.isNotEmpty() -> tr(R.string.connected_tailscale)
        phase == Phase.WAITING && tailConfigured -> tr(R.string.bridge_on)
        phase == Phase.LISTENING && mode == RunMode.TEMPORARY -> tr(R.string.temporary_active)
        else -> phase.label
    }

    fun hasFolderPresence(peer: Computer, presence: Set<String>) =
        (phase == Phase.ONLINE || phase == Phase.LISTENING) && peer.pin in presence && peer.lanAllowed

    fun withControls(pins: Set<String>) = copy(
        phase = if (pins.isEmpty()) Phase.LISTENING else Phase.ONLINE, online = pins, lanResponses = lanResponses - pins
    )

    fun disconnected(binding: Boolean): BridgeState {
        val remote = incoming.filter { it.second == "Tailscale" }
        return BridgeState(mode = mode, maintainPhones = maintainPhones,
            tailOnline = tailOnline, tailConfigured = tailConfigured,
            phase = if (binding) Phase.BINDING else Phase.WAITING, count = count,
            incoming = remote, receiving = remote.size)
    }

    fun received(success: Boolean) = copy(
        count = count + if (success) 1 else 0,
        receiving = (receiving - 1).coerceAtLeast(0),
        receipt = if (success) Receipt.SAVED else Receipt.FAILED
    )
}

internal data class PeerStatus(
    val peer: Computer, val canSend: Boolean, val online: Boolean, val via: String? = null, val nameTag: String? = null,
    val readyToReceive: Boolean = false,
    val connectedVia: String? = if (online) via else null
) {
    val statusLabel get() = when {
        readyToReceive -> tr(R.string.ready_to_receive)
        online -> tr(R.string.online)
        canSend -> tr(R.string.connect_on_send)
        else -> tr(R.string.disconnected)
    }
    val routeAndTrust: String get() {
        val route = (connectedVia ?: via)?.historyLabel()
        val trust = tr(if (peer.permanent) R.string.trusted else R.string.temporary_short)
        return if (route == null) trust else tr(R.string.detail_pair, route, trust)
    }
    val subtitle get() = tr(R.string.detail_pair, statusLabel, routeAndTrust)

    val waitingForInbox get() = online && !canSend && !peer.mobile
}

internal fun Computer.fingerprintSuffix(peers: List<Computer>, minimum: Int = 8): String {
    val shared = peers.maxOfOrNull {
        if (it.pin == pin || it.name != name) 0 else it.pin.commonSuffixWith(pin).length
    } ?: 0
    return pin.takeLast(maxOf(minimum, shared + 1))
}

internal fun BridgeState.peerStatuses(peers: List<Computer>, accepting: Set<String>): List<PeerStatus> =
    pairedStatuses(peers, accepting).sortedWith(compareByDescending<PeerStatus> { it.canSend }.thenByDescending { it.online })

internal fun BridgeState.pairedStatuses(peers: List<Computer>, accepting: Set<String>): List<PeerStatus> {
    val byName = peers.groupBy { it.name }
    return peers.map { peer ->
        val lan = peer.route?.mode != RouteMode.TAIL
        val ready = lan && peer.pin in accepting
        val remote = enabled && !peer.mobile && peer.route?.enabled == true
        val connected = remote && peer.pin in tailOnline
        val namesakes = byName.getValue(peer.name)
        val tag = if (namesakes.size == 1) null else "#" + peer.fingerprintSuffix(namesakes, 4)
        PeerStatus(peer, nameTag = tag, readyToReceive = ready, canSend = ready || remote || (peer.mobile && enabled && ip4.isNotEmpty()),
            online = ready || (lan && peer.pin in online) || connected,
            via = when {
                ready -> localRoute
                remote -> "Tailscale"
                else -> null
            },
            connectedVia = when {
                ready || (lan && peer.pin in online) -> localRoute
                connected -> "Tailscale"
                else -> null
            })
    }
}

fun shouldRestore(enabled: Boolean, auto: Boolean, permitted: Boolean) = enabled && auto && permitted

internal fun retryMillis(failures: Int) = (5000L shl failures.coerceIn(0, 6)).coerceAtMost(300_000L)

internal fun PeerStatus.confirmationLabel(clipboard: Boolean): String {
    val name = peer.name + (nameTag?.let { " $it" } ?: "")
    return if (clipboard) tr(R.string.write_to_clipboard, name) else tr(R.string.send_to_device, name)
}
