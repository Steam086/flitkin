package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.ssl.SSLSockets
import android.os.Build
import java.io.DataInputStream
import java.io.IOException
import java.io.OutputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Socket
import javax.net.ssl.SSLPeerUnverifiedException
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*

private const val PAIR_PORT = 27485
private const val PAIR_ALPN = "flitkin-tail-pair/1"
private const val PAIR_EXPORTER = "EXPORTER-FlitKin-tail-pair-v1"

internal fun SSLSocket.tailPairIdentity(expected: String?): Pair<String, String> {
    enabledProtocols = arrayOf("TLSv1.3")
    sslParameters = sslParameters.apply { applicationProtocols = arrayOf(PAIR_ALPN) }
    soTimeout = 10000
    startHandshake()
    if (applicationProtocol != PAIR_ALPN) throw TailConnectionFailure(R.string.tail_pair_rejected)
    val host = pinOf(session.peerCertificates.single().encoded)
    val guest = pinOf(checkNotNull(session.localCertificates).single().encoded)
    if (host == guest || expected != null && host != expected) throw SSLPeerUnverifiedException("Unexpected peer")
    return host to guest
}

internal suspend fun tailPairExchange(
    input: DataInputStream, output: OutputStream, model: String, proof: ManualProof,
    confirm: suspend (String, String) -> Boolean, ready: () -> Unit = {}, save: (String, ByteArray) -> Unit
) {
    val phone = pairModel(model).encodeToByteArray()
    output.write(byteArrayOf(1, 2, phone.size.toByte()) + phone)
    output.flush()
    when (input.readUnsignedByte()) {
        1 -> Unit
        2, 5 -> throw TailConnectionFailure(R.string.tail_pair_busy)
        3 -> throw TailConnectionFailure(R.string.tail_pair_limited)
        else -> throw TailConnectionFailure(R.string.tail_pair_rejected)
    }
    check(input.readUnsignedByte() == 1 && input.readUnsignedByte() == 1)
    val size = input.readUnsignedByte()
    check(size in 1..128)
    val name = ByteArray(size).also(input::readFully).decodeToString(throwOnInvalidSequence = true)
    check(validPairName(name))
    ready()
    withTimeout(120_000) {
        val remote = async(Dispatchers.IO) {
            if (input.read() != 1) throw TailConnectionFailure(R.string.tail_pair_declined)
        }
        try {
            val accepted = confirm(name, proof.checkCode())
            ensureActive()
            output.write(if (accepted) 1 else 2)
            output.flush()
            if (!accepted) throw TailConnectionFailure(R.string.tail_pair_declined)
            remote.await()
        } finally {
            if (!remote.isCompleted) input.closeQuietly()
        }
    }
    currentCoroutineContext().ensureActive()
    save(name, proof.tag("FlitKin/5/computer-discovery"))
    val receipt = try {
        output.write(1)
        output.flush()
        input.read()
    } catch (e: IOException) { throw PairFailure(PairProblem.SAVE_RECEIPT, e) }
    if (receipt != 1) throw PairFailure(PairProblem.SAVE_RECEIPT)
}

// Never send a guessed private hostname to the system's default or private DNS resolver.
internal fun LinkProperties.hasMagicDns(): Boolean = !isPrivateDnsActive && dnsServers.isNotEmpty() && dnsServers.all {
    it == InetAddress.getByName("100.100.100.100") || it == InetAddress.getByName("fd7a:115c:a1e0::53")
}

internal fun Network.tailAddresses(host: String): List<InetAddress> {
    tailLiteral(host)?.let { return listOf(it) }
    require(tailHost(host))
    return getAllByName("$host.").filter(::tailAddress).sortedBy { it.address.size }
}

internal suspend fun matchTailHost(app: Context, peer: Computer, route: TailRoute): String = withContext(Dispatchers.IO) {
    val cm = app.getSystemService(ConnectivityManager::class.java)
    val net = cm.activeNetwork ?: throw TailConnectionFailure(R.string.no_network)
    tailNetwork(net, cm.getNetworkCapabilities(net)).requireAllowed(route)
    val props = cm.getLinkProperties(net)
    val host = tailMagicHost(peer.name, props?.domains)
    if (host == null || props?.hasMagicDns() != true || props.linkAddresses.none { tailAddress(it.address) })
        throw TailConnectionFailure(R.string.tail_no_match)
    check(Computers.all.value.any { it.pin == peer.pin && it.permanent && !it.mobile && it.name == peer.name })
    ensureActive()
    if (cm.activeNetwork != net) throw TailConnectionFailure(R.string.check_vpn)
    tailNetwork(net, cm.getNetworkCapabilities(net)).requireAllowed(route)
    net.tailAddresses(host).firstOrNull()?.hostAddress ?: throw TailConnectionFailure(R.string.tail_no_match)
}

internal suspend fun <T> tailSetup(app: Context, route: TailRoute,
                                   action: suspend (Network, Socket, () -> Unit) -> T): T = withContext(Dispatchers.IO) {
    val cm = app.getSystemService(ConnectivityManager::class.java)
    val net = cm.activeNetwork ?: throw TailConnectionFailure(R.string.no_network)
    val invalid = CompletableDeferred<Int>()
    fun recheck() {
        ensureActive()
        if (invalid.isCompleted || net != cm.activeNetwork) throw TailConnectionFailure(R.string.check_vpn)
        tailNetwork(net, cm.getNetworkCapabilities(net)).requireAllowed(route)
    }
    recheck()
    val changes = object : ConnectivityManager.NetworkCallback() {
        override fun onLost(network: Network) { if (network == net) invalid.complete(R.string.check_vpn) }
        override fun onAvailable(network: Network) { if (network != net) invalid.complete(R.string.check_vpn) }
        override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
            if (network != net) return
            val path = tailNetwork(net, caps)
            if (path == null) invalid.complete(R.string.check_vpn)
            else if (!path.allows(route)) invalid.complete(R.string.tail_mobile_blocked)
        }
    }
    cm.registerDefaultNetworkCallback(changes)
    try {
        Socket().use { plain ->
            val guard = launch(start = CoroutineStart.UNDISPATCHED) {
                try { throw TailConnectionFailure(invalid.await()) }
                finally { plain.closeQuietly() }
            }
            try {
                recheck()
                action(net, plain, ::recheck)
            } finally { guard.cancel() }
        }
    } finally { cm.unregisterNetworkCallback(changes) }
}

internal suspend fun joinTail(app: Context, route: TailRoute, qr: TailQr?, onSaved: (Computer) -> Unit = {},
                              confirm: suspend (String, String) -> Boolean): Computer {
    require(route.enabled && tailHost(route.host) && (qr == null || route.host == qr.host))
    return tailSetup(app, route) { net, plain, recheck ->
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val local = cm.getLinkProperties(net)?.linkAddresses.orEmpty().map { it.address }.filter(::tailAddress)
        if (local.isEmpty()) throw TailConnectionFailure(R.string.check_vpn)
        val ip = net.tailAddresses(route.host).firstOrNull { remote ->
            remote !in local && local.any { it.address.size == remote.address.size }
        } ?: throw TailConnectionFailure(R.string.no_tail_address)
        recheck()
        net.bindSocket(plain)
        plain.connect(InetSocketAddress(ip, PAIR_PORT), 5000)
        if (plain.localAddress !in local) throw TailConnectionFailure(R.string.check_vpn)
        val tls = if (qr != null) Identity.create(app, qr.pin) else Identity.manualJoin(app)
        (tls.socketFactory.createSocket(plain, ip.hostAddress, PAIR_PORT, true) as SSLSocket).use { socket ->
            val (host, guest) = socket.tailPairIdentity(qr?.pin)
            val key = checkNotNull(SSLSockets.exportKeyingMaterial(socket, PAIR_EXPORTER, (host + guest).encodeToByteArray(), 32))
            val target = if (route.host.endsWith(".ts.net")) route
                else TailRoute(checkNotNull(ip.hostAddress), cellular = route.cellular, automatic = true)
            fun allowed() {
                recheck()
                if (Computers.all.value.any { it.pin == host }) throw TailConnectionFailure(R.string.tail_pair_known)
                if (Computers.all.value.any { it.route?.host == route.host || it.tailHint?.let(::tailLiteral) == ip ||
                        it.route?.host?.let(::tailLiteral) == ip }) throw SSLPeerUnverifiedException("Address already paired")
            }
            check(Computers.sessions.attach(plain, host) { allowed(); true })
            try {
                tailPairExchange(DataInputStream(socket.inputStream), socket.outputStream, Build.MODEL, ManualProof(key),
                    { name, code -> confirm(name, code).also { if (it) allowed() } },
                    ready = { socket.soTimeout = 120_000 }) { name, discovery ->
                    socket.soTimeout = 10000
                    Computers.saveTailPair(app, host, name, target, discovery) {
                        allowed()
                        Computers.sessions.requireActive(plain)
                    }
                    Computers.all.value.singleOrNull { it.pin == host && it.route == target }?.let(onSaved)
                }
                Computers.sessions.requireActive(plain)
                Computers.all.value.single { it.pin == host && it.route == target }
            } finally { Computers.sessions.detach(plain) }
        }
    }
}
