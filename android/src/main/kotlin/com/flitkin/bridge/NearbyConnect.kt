package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import java.io.IOException
import java.net.InetAddress
import java.net.Inet6Address
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.net.InetSocketAddress
import java.net.Socket
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.Channel

internal class NearbyError(
    val detail: UiMessage,
    cause: Throwable? = null,
    @param:androidx.annotation.StringRes val hint: Int = R.string.computer_no_lan,
    val reason: String? = null
) : IOException(null, cause) {
    override val message get() = detail.render()
}

internal data class Dial(val network: Network?, val local: InetAddress, val remote: InetSocketAddress)

internal fun Context.dials(state: BridgeState, ticket: NearbyTicket): List<Dial> {
    if (!state.enabled || state.ip4.isEmpty()) return emptyList()
    val v4 = InetAddress.getByName(state.ip4)
    val hotspot = state.hotspot
    if (hotspot != null) return ticket.endpoints.filter { hotspot.current() && hotspot.allows(it.address) }
        .map { Dial(null, v4, it) }
    val cm = getSystemService(ConnectivityManager::class.java)
    val network = state.wifiNetwork ?: return emptyList()
    val prefix = cm.wifiPrefix(network, state.ip4) ?: return emptyList()
    return nearbyDials(state, ticket, v4, prefix)
}

internal fun nearbyDials(state: BridgeState, ticket: NearbyTicket, v4: InetAddress, prefix: Int): List<Dial> {
    val fallback = mutableListOf<Dial>()
    val primary = ticket.endpoints.distinct().mapNotNull { remote ->
        val ip = remote.address
        if (ip == v4 || ip in state.boundV6 || state.missingIPv6Route(ip)) return@mapNotNull null
        if (sameSubnet(v4, ip, prefix) && ip.isSiteLocalAddress)
            return@mapNotNull Dial(state.wifiNetwork, v4, remote)
        val sources = state.boundV6.filter { nearbyIPv6(it, ip) }.distinct()
        sources.getOrNull(1)?.let { fallback.add(Dial(state.wifiNetwork, it, remote)) }
        sources.firstOrNull()?.let { Dial(state.wifiNetwork, it, remote) }
    }
    return (primary + fallback).take(8)
}

private fun BridgeState.matches(state: BridgeState, local: InetAddress) =
    enabled && ip4 == state.ip4 && wifiNetwork == state.wifiNetwork && hotspot == state.hotspot &&
        (local !is java.net.Inet6Address || local in boundV6)

internal fun verifyReconnection(socket: SSLSocket, ticket: NearbyTicket,
                                stage: (LanStage) -> Unit = {}, authorize: () -> Unit) {
    socket.verifyDesktop(ticket.pin) { stage(LanStage.PIN) }
    stage(LanStage.AUTHORIZE)
    socket.soTimeout = 7000
    authorize()
    stage(LanStage.HELLO)
    socket.openData(CALLBACK, body = ticket.hello) { stage(LanStage.ACK) }
}

private fun Dial.attempt(plain: Socket, context: SSLContext, state: BridgeState, ticket: NearbyTicket,
                         stage: (LanStage) -> Unit, selectionFailed: (Exception) -> Unit) {
    plain.bindLanSource(local, { failure ->
        if (failure != null) selectionFailed(failure)
        stage(LanStage.BIND)
    }) { network?.bindSocket(it) }
    stage(LanStage.TCP)
    plain.connect(remote, 3000)
    stage(LanStage.TLS)
    (context.socketFactory.createSocket(plain, remote.address.hostAddress, remote.port, true) as SSLSocket).use { socket ->
        try {
            verifyReconnection(socket, ticket, stage) {
                check(ticket.expires > System.currentTimeMillis() / 1000 && Bridge.state.value.matches(state, local))
                check(Computers.sessions.attach(socket, ticket.pin) { Computers.allowed(ticket.pin, CALLBACK, 0) })
            }
            stage(LanStage.CLOSE)
        } finally { Computers.sessions.detach(socket) }
    }
}

internal suspend fun Context.reconnectNearby(ticket: NearbyTicket, source: LanStage): String {
    val task = Diagnostics.begin(LogEvent.RECONNECT, ticket.endpoints.size, source)
    val started = AtomicInteger()
    var stage = LanStage.NETWORK
    return try {
        val name = reconnect(ticket, task, started) { stage = it }
        task?.finish(stage = LanStage.ACK, attempts = started.get())
        name
    } catch (e: Exception) {
        task?.finish(if (stage == LanStage.RACE && e is NearbyError) null else e,
            failed = true, stage = stage, attempts = started.get(), reason = (e as? NearbyError)?.reason)
        throw e
    }
}

private suspend fun Context.reconnect(ticket: NearbyTicket, task: DiagnosticTask?, started: AtomicInteger,
                                      stage: (LanStage) -> Unit) = withContext(Dispatchers.IO) {
    val state = Bridge.state.value
    if (!state.enabled || state.ip4.isEmpty()) throw NearbyError(msg(R.string.enable_and_connect))
    stage(LanStage.PEER)
    val peer = Computers.all.value.find { it.pin == ticket.pin && !it.mobile && !it.expired }
        ?: throw NearbyError(msg(R.string.use_add_device))
    stage(LanStage.POLICY)
    if (peer.route?.mode == RouteMode.TAIL) throw NearbyError(msg(R.string.tail_only))
    stage(LanStage.CANDIDATES)
    val targets = dials(state, ticket)
    val missingRoute = ticket.endpoints.any { state.missingIPv6Route(it.address) } &&
        targets.none { it.local is Inet6Address }
    if (targets.isEmpty()) {
        if (missingRoute) throw reconnectFailure(null, connected = false, missingRoute = true, vpnRestricted = false)
        throw NearbyError(msg(R.string.subnet_not_found))
    }
    stage(LanStage.IDENTITY)
    val tls = Identity.create(this@reconnect, ticket.pin)
    stage(LanStage.RACE)
    val result = Channel<Exception?>(targets.size)
    val sockets = targets.map { Socket() }
    val vpnBlocked = AtomicBoolean(false)
    val connected = AtomicBoolean(false)
    val attempts = targets.mapIndexed { index, target ->
        launch {
            delay(80L * index)
            started.incrementAndGet()
            val start = System.nanoTime()
            val family = if (target.local is Inet6Address) 6 else 4
            var step = if (target.network == null) LanStage.BIND else LanStage.SELECT
            fun elapsed() = (System.nanoTime() - start) / 1_000_000
            val failure = try {
                sockets[index].use { socket ->
                    target.attempt(socket, tls, state, ticket, {
                        step = it
                        if (it == LanStage.TLS) connected.set(true)
                    }) { error ->
                        if (error.isVpnRestriction()) vpnBlocked.set(true)
                        task?.candidate(index + 1, family, LanStage.SELECT, error, elapsed())
                    }
                }
                null
            } catch (e: Exception) { e }
            task?.candidate(index + 1, family, if (failure == null) LanStage.ACK else step,
                failure, elapsed(), cancelled = !isActive && failure != null)
            ensureActive()
            result.trySend(failure)
        }
    }
    try {
        var last: Exception? = null
        repeat(targets.size) {
            last = result.receive() ?: return@withContext peer.name
        }
        val restricted = vpnBlocked.get() && getSystemService(ConnectivityManager::class.java).activeVpnState() == true
        val stillMissing = missingRoute && ticket.endpoints.any { Bridge.state.value.missingIPv6Route(it.address) }
        throw reconnectFailure(last, connected.get(), stillMissing, restricted)
    } finally {
        attempts.forEach { it.cancel() }
        sockets.forEach { it.closeQuietly() }
    }
}

internal fun reconnectFailure(cause: Exception?, connected: Boolean, missingRoute: Boolean, vpnRestricted: Boolean): NearbyError {
    if (connected) return NearbyError(msg(R.string.reconnect_unverified), cause, R.string.reconnect_unverified)
    if (missingRoute) {
        val hint = if (vpnRestricted) R.string.ipv6_route_and_vpn else R.string.ipv6_no_default_route
        return NearbyError(msg(hint), cause, hint, reason = "ipv6_no_default_route")
    }
    if (vpnRestricted) return NearbyError(msg(R.string.lan_reconnect_vpn), cause, R.string.computer_vpn_lan,
        reason = "vpn_restricted")
    return NearbyError(msg(R.string.lan_reconnect_failed), cause)
}
