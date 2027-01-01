package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Build
import android.system.ErrnoException
import android.system.OsConstants
import java.io.IOException
import java.net.ConnectException
import java.net.Inet6Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.NoRouteToHostException
import java.net.Socket
import java.net.SocketTimeoutException
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLSocket

internal fun Throwable.boundedCauses() = generateSequence(this) { it.cause }.take(16)

private fun Throwable.hasErrno(name: String) = boundedCauses().any {
    if (it is ErrnoException) OsConstants.errnoName(it.errno) == name else it.message?.contains(name) == true
}

private fun IOException.connectProblem() = when {
    this is SocketTimeoutException || hasErrno("ETIMEDOUT") -> PairProblem.TIMEOUT
    hasErrno("ECONNREFUSED") || this is ConnectException && message?.contains("refused", true) == true -> PairProblem.REFUSED
    this is NoRouteToHostException || hasErrno("EHOSTUNREACH") || hasErrno("ENETUNREACH") -> PairProblem.UNREACHABLE
    else -> PairProblem.CONNECT
}

internal fun BridgeState.pairSource(ip: InetAddress, qr: Boolean = true, beacon: PairBeacon? = null): InetAddress {
    if (ip4.isEmpty()) throw PairFailure(PairProblem.WIFI)
    if (ip is Inet6Address) {
        if (hotspot != null) throw PairFailure(PairProblem.HOTSPOT)
        if (ip in boundV6) throw PairFailure(PairProblem.SELF)
        return boundV6.firstOrNull { sameIPv6Site(it, ip, qr) }
            ?: boundV6.firstOrNull { beacon != null && nearbyIPv6(it, ip) }
            ?: boundV6.firstOrNull() ?: throw PairFailure(PairProblem.NO_IPV6)
    }
    val local = InetAddress.getByName(ip4)
    if (ip == local) throw PairFailure(PairProblem.SELF)
    return local
}

internal fun ConnectivityManager.wifiPrefix(network: Network, ip4: String): Int? {
    val props = getLinkProperties(network) ?: return null
    if (props.interfaceName != "wlan0" ||
        getNetworkCapabilities(network)?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) != true) return null
    return props.linkAddresses.firstOrNull { it.address.hostAddress == ip4 }?.prefixLength
}

internal fun BridgeState.keepsPairSource(start: BridgeState, local: InetAddress, cm: ConnectivityManager): Boolean {
    if (!enabled || ip4 != start.ip4 || hotspot != start.hotspot || wifiNetwork != start.wifiNetwork) return false
    if (local is Inet6Address && local !in boundV6) return false
    if (hotspot != null) return hotspot.current()
    return wifiNetwork != null && cm.wifiPrefix(wifiNetwork, ip4) != null
}

internal fun PairDial.connectSocket(local: InetAddress, vpnPresent: () -> Boolean, selectNetwork: (Socket) -> Unit) {
    val failure = try {
        raw.bindLanSource(local, selectNetwork)
    } catch (e: IOException) {
        throw PairFailure(PairProblem.BIND, e)
    } catch (e: SecurityException) {
        throw PairFailure(PairProblem.BIND, e)
    }
    vpnRestricted = failure != null &&
        (failure is SecurityException || failure.hasErrno("EPERM") || failure.hasErrno("EACCES")) &&
        runCatching(vpnPresent).getOrDefault(false)
    try {
        raw.connect(InetSocketAddress(target.ip, target.port), 5000)
    } catch (e: IOException) {
        throw PairFailure(e.connectProblem(), e)
    } catch (e: SecurityException) {
        throw PairFailure(PairProblem.CONNECT, e)
    }
}

internal class Pairing(first: PairDial, val camera: Boolean = false) {
    constructor(target: PairTarget, camera: Boolean = false) : this(PairDial(target), camera)

    private val target = first.target
    private val race = PairRace(first)
    val mobile get() = target is Invitation && target.mobile
    val dual get() = race.dual
    val ipv6 get() = race.selected.target.ip is Inet6Address
    val protocol get() = if (ipv6) "IPv6" else "IPv4"
    val manual get() = target is ManualJoin
    val nearby get() = target is ManualJoin && target.localID != null
    val ipv6Prefix get() = when {
        target !is ManualJoin -> 47
        (target.alternate ?: target).beacon != null -> 46
        else -> 48
    }
    val bluetooth get() = (race.selected.target as? ManualJoin)?.beacon != null
    val initialName get() = (target as? Invitation)?.name ?: tr(R.string.connect_computer)

    val vpnRestricted get() = race.selected.vpnRestricted

    private fun wifiNetwork(cm: ConnectivityManager, state: BridgeState, local: InetAddress, target: PairTarget): Network {
        val ipv6 = target.ip is Inet6Address
        val network = state.wifiNetwork ?: throw PairFailure(PairProblem.WIFI)
        val prefix = cm.wifiPrefix(network, state.ip4) ?: throw PairFailure(PairProblem.WIFI)
        if (!ipv6 && prefix !in 1..32) throw PairFailure(PairProblem.WIFI)
        val allowed = when {
            !ipv6 -> lanSource(local, target.ip, prefix)
            target is ManualJoin && target.beacon != null -> nearbyIPv6(local, target.ip)
            else -> sameIPv6Site(local, target.ip, qr = target is Invitation)
        }
        if (!allowed) throw PairFailure(PairProblem.SUBNET)
        return network
    }

    private val answer = ArrayBlockingQueue<Boolean>(1)

    private var permanent = false
    fun approve(trusted: Boolean) {
        permanent = trusted
        answer.offer(true)
    }
    fun cancel() {
        race.cancel()
        answer.offer(false)
    }

    fun connect(app: Context, showCode: (String, String, Boolean) -> Unit) {
        val task = Diagnostics.begin(LogEvent.PAIR)
        try {
            exchangeInvitation(app, showCode)
            task?.finish(cancelled = race.cancelled)
        } catch (e: Exception) {
            task?.finish(e, cancelled = race.cancelled)
            throw e
        }
    }

    private fun exchangeInvitation(app: Context, showCode: (String, String, Boolean) -> Unit) {
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val state = Bridge.state.value
        val tls by lazy {
            when (target) {
                is Invitation -> Identity.create(app, target.pin)
                is ManualJoin -> Identity.manualJoin(app)
            }
        }
        race.run { dial, claim ->
            val destination = dial.target
            val ip = destination.ip
            val beacon = (destination as? ManualJoin)?.beacon
            beacon?.checkTime()
            val local = state.pairSource(ip, qr = destination is Invitation, beacon = beacon)
            val hotspot = state.hotspot
            val network = if (hotspot != null) {
                if (hotspot.ip != local || !hotspot.current() || !hotspot.allows(ip)) throw PairFailure(PairProblem.HOTSPOT)
                null
            } else wifiNetwork(cm, state, local, destination)
            if (destination is Invitation) destination.remainingMillis()
            val factory = tls.socketFactory
            @Suppress("DEPRECATION")
            dial.connectSocket(local, vpnPresent = {
                cm.allNetworks.any { cm.getNetworkCapabilities(it)?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true }
            }) { network?.bindSocket(it) }
            (factory.createSocket(dial.raw, ip.hostAddress, destination.port, true) as SSLSocket).use { socket ->
                val (peer, checkCode) = when (destination) {
                    is Invitation -> destination.peer to null
                    is ManualJoin -> destination.handshake(socket, Build.MODEL, claim) ?: return@use
                }
                check(peer.pin != Identity.fingerprint())
                val existing = Computers.all.value.find { it.pin == peer.pin }
                check(existing == null || existing.mobile == peer.mobile && existing.lanAllowed)
                fun confirm(code: String): Boolean {
                    showCode(peer.name, code, existing != null)
                    return answer.poll(peer.remainingMillis().toLong(), TimeUnit.MILLISECONDS)
                        ?: throw PairFailure(PairProblem.CONFIRM_TIMEOUT)
                }
                fun save(key: ByteArray?) {
                    if (race.cancelled || !Bridge.state.value.keepsPairSource(state, local, cm))
                        throw PairFailure(PairProblem.NETWORK_CHANGED)
                    if (destination is ManualJoin) destination.checkNearbyHost(peer.pin)
                    Computers.savePair(app, peer.pin, peer.name, existing != null, ip, key, permanent)
                }
                if (destination is ManualJoin) {
                    check(confirm(checkNotNull(checkCode)))
                    finishPair(socket, peer, true, ::save)
                } else exchange(socket, destination as Invitation, Build.MODEL, ::confirm, claim, ::save)
            }
        }
    }
}
