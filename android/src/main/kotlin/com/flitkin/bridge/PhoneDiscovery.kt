package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.net.ssl.SSLSockets
import java.net.InetSocketAddress
import java.net.Proxy
import java.net.Socket
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import kotlinx.coroutines.*

internal data class PhonePresence(val label: String, val invited: Boolean)

private const val DISCOVER = "flitkin-phone-discover/1"

internal fun discoverySocket(raw: Socket, endpoint: LocalEndpoint): SSLSocket {
    // Automatic discovery must never present the phone's pairing certificate.
    val tls = SSLContext.getInstance("TLS").apply {
        init(emptyArray(), arrayOf(Identity.peerTrust(null, inviting = false, joining = true)), null)
    }
    return tls.socketFactory.createSocket(raw, endpoint.ip.hostAddress, endpoint.port, true) as SSLSocket
}

internal fun exchangePhonePresence(
    socket: SSLSocket, endpoint: LocalEndpoint, phoneID: ByteArray,
    current: () -> Boolean, update: (PhonePresence) -> Unit
) {
    require(phoneID.size == 16)
    socket.enabledProtocols = arrayOf("TLSv1.3")
    socket.sslParameters = socket.sslParameters.apply { applicationProtocols = arrayOf(DISCOVER) }
    socket.soTimeout = 7000
    socket.startHandshake()
    if (socket.applicationProtocol != DISCOVER ||
        !matchesLocalID(endpoint.id, pinOf(socket.session.peerCertificates.single().encoded))) {
        throw PairFailure(PairProblem.INVITATION)
    }
    endpoint.beacon?.checkTime()
    if (!current()) return
    val output = socket.outputStream
    val input = socket.inputStream
    val proof = endpoint.beacon?.let {
        checkNotNull(SSLSockets.exportKeyingMaterial(socket, BLE_EXPORTER, it.challenge, 32))
    }
    output.write(endpoint.id.hexToByteArray() + phoneID + if (proof == null) byteArrayOf(0) else byteArrayOf(1) + proof)
    output.flush()
    val label = phoneID.toHexString(0, 3).uppercase()
    var last = -1
    while (true) {
        val request = input.read()
        if (request !in 0..1 || request < last || !current()) return
        if (request != last) update(PhonePresence(label, request == 1))
        output.write(request)
        output.flush()
        last = request
    }
}

internal suspend fun Context.showPhone(
    state: BridgeState, endpoints: () -> List<LocalEndpoint>, phoneID: ByteArray, update: (PhonePresence?) -> Unit
) = withContext(Dispatchers.IO) {
    val cm = getSystemService(ConnectivityManager::class.java)
    while (isActive) {
        for (endpoint in endpoints()) {
            ensureActive()
            try {
                val local = state.pairSource(endpoint.ip, qr = false, beacon = endpoint.beacon)
                fun current(): Boolean {
                    val live = Bridge.state.value
                    if (!isActive || !live.keepsPairSource(state, local, cm) ||
                        !live.acceptsLocalPair(endpoint.ip, localPairPrefix(live), endpoint.beacon)) return false
                    val row = endpoints()
                    if (row.none { it.ip == endpoint.ip && it.port == endpoint.port }) return false
                    val peers = live.pairedStatuses(Computers.all.value, Outbox.ready.value)
                    return nearbyCandidates(listOf(row), peers).isNotEmpty()
                }
                if (!current()) continue
                val raw = Socket(Proxy.NO_PROXY)
                raw.guarded {
                    raw.bindLanSource(local) { state.wifiNetwork?.bindSocket(it) }
                    raw.connect(InetSocketAddress(endpoint.ip, endpoint.port), 2500)
                    discoverySocket(raw, endpoint).use { socket ->
                        exchangePhonePresence(socket, endpoint, phoneID, ::current, update)
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                ensureActive()
                Diagnostics.discovery(LanStage.OFFER, e)
            } finally {
                update(null)
            }
        }
        delay(4000)
    }
}
