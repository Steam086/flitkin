package com.flitkin.bridge

import android.net.ssl.SSLSockets
import java.io.DataInputStream
import java.io.DataOutputStream
import java.net.InetAddress
import java.nio.ByteBuffer
import java.security.MessageDigest
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import javax.net.ssl.SSLSocket

internal class ManualJoin private constructor(
    override val ip: InetAddress, override val port: Int, val code: String, val localID: String? = null,
    val beacon: PairBeacon? = null, val alternate: ManualJoin? = null, private val pairAgain: Boolean = false
) : PairTarget {
    fun checkNearbyHost(host: String) {
        val id = localID ?: return
        val peer = Computers.all.value.firstOrNull { it.pin == host }
        if (!matchesLocalID(id, host) || pairAgain != (peer != null)) throw PairFailure(PairProblem.INVITATION)
        if (peer != null && !Bridge.state.value.pairedStatuses(listOf(peer), Outbox.ready.value).single().canPairAgain)
            throw PairFailure(PairProblem.INVITATION)
    }

    companion object {
        fun nearby(endpoint: LocalEndpoint, code: String): ManualJoin {
            require(code.matches(Regex("[0-9]{6}")) && endpoint.port in 1024..65535)
            val alternate = endpoint.alternate?.let {
                require(it.id == endpoint.id && it.pairAgain == endpoint.pairAgain && it.alternate == null &&
                    endpoint.ip.address.size == 4 && it.ip.address.size == 16)
                nearby(it, code)
            }
            return ManualJoin(endpoint.ip, endpoint.port, code, endpoint.id, endpoint.beacon, alternate, endpoint.pairAgain)
        }

        fun parse(address: String, port: String, code: String): ManualJoin {
            require(port.matches(Regex("[0-9]{1,5}")) && port.toInt() in 1..65535)
            require(code.matches(Regex("[0-9]{6}")))
            return ManualJoin(pairAddress(address), port.toInt(), code)
        }
    }
}

internal fun splitPairText(text: String): Triple<String, String, String>? {
    if (text.length > 128) return null
    val match = Regex("""(?:\[([0-9a-fA-F:]+)]|([0-9.]+)):([0-9]{1,5})(?:#([0-9]{6}))?""").matchEntire(text.trim()) ?: return null
    val (v6, v4, port, code) = match.destructured
    val ip = v6.ifEmpty { v4 }
    if (port.toInt() == 0 || port.toInt() > 65535 || runCatching { pairAddress(ip) }.isFailure) return null
    return Triple(ip, port, code)
}

internal class ManualProof(key: ByteArray) {
    private val secret = SecretKeySpec(key, "HmacSHA256")
    fun tag(value: String): ByteArray = Mac.getInstance("HmacSHA256").run {
        init(secret)
        doFinal(value.encodeToByteArray())
    }
    fun checkCode() = (ByteBuffer.wrap(tag("check")).long.toULong() % 1000000uL).toString().padStart(6, '0')
}

private const val PHONE_ALPN = "flitkin-phone-pair/1"
private const val BLE_ALPN = "flitkin-ble-pair/1"
internal const val BLE_EXPORTER = "EXPORTER-FlitKin-ble-pair-v1"

internal fun ManualJoin.handshake(socket: SSLSocket, model: String, claim: () -> Boolean): Pair<PairPeer, String>? {
    val protocol = if (beacon != null) BLE_ALPN else PHONE_ALPN
    socket.enabledProtocols = arrayOf("TLSv1.3")
    socket.sslParameters = socket.sslParameters.apply { applicationProtocols = arrayOf(protocol) }
    socket.soTimeout = 6000
    socket.startHandshake()
    check(socket.applicationProtocol == protocol)
    val host = pinOf(socket.session.peerCertificates.single().encoded)
    checkNearbyHost(host)
    val guest = pinOf(checkNotNull(socket.session.localCertificates).single().encoded)
    check(host != guest)
    val key = checkNotNull(SSLSockets.exportKeyingMaterial(socket, "EXPORTER-FlitKin-pair-v1",
        (host + guest).encodeToByteArray(), 32))
    val proof = ManualProof(key)
    val input = DataInputStream(socket.inputStream)
    beacon?.checkTime()
    if (!claim()) return null
    val output = DataOutputStream(socket.outputStream)
    if (beacon != null) {
        output.write(checkNotNull(SSLSockets.exportKeyingMaterial(socket, BLE_EXPORTER, beacon.challenge, 32)))
    }
    sendPairHello(output, proof.tag("join$code"), model)
    check(MessageDigest.isEqual(proof.tag("invite$code"), ByteArray(32).also(input::readFully)))
    val size = input.readUnsignedByte()
    check(size in 1..128)
    val name = ByteArray(size).also(input::readFully).decodeToString(throwOnInvalidSequence = true)
    check(validPairName(name))
    val expires = input.readLong()
    val now = System.currentTimeMillis() / 1000
    check(expires in now + 1..now + 150 && (beacon == null || expires == beacon.expires))
    return PairPeer(host, name, ip, expires, false) to proof.checkCode()
}
