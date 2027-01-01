package com.flitkin.bridge

import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.EOFException
import java.io.IOException
import java.net.InetAddress
import javax.net.ssl.SSLPeerUnverifiedException
import javax.net.ssl.SSLSocket

internal enum class PairProblem {
    WIFI, HOTSPOT, NO_IPV6, SELF, SUBNET, BIND, CONNECT, TIMEOUT, REFUSED, UNREACHABLE,
    INVITATION, EXPIRED, CONFIRM_TIMEOUT, REVERSE_TIMEOUT, REVERSE_REFUSED, REVERSE_CONNECT, REVERSE_VERIFY,
    NETWORK_CHANGED, SAVE_RECEIPT
}

internal class PairFailure(val problem: PairProblem, cause: Throwable? = null) : IOException(problem.name, cause)

internal fun exchange(
    socket: SSLSocket, invite: Invitation, model: String, confirm: (String) -> Boolean,
    claim: () -> Boolean = { true }, save: (ByteArray?) -> Unit
) {
    invite.remainingMillis()
    socket.enabledProtocols = arrayOf("TLSv1.3")
    socket.soTimeout = 6000
    socket.startHandshake()
    if (pinOf(socket.session.peerCertificates.first().encoded) != invite.pin)
        throw SSLPeerUnverifiedException("Pairing certificate mismatch")
    // Only the winning authenticated socket may spend the invitation token.
    invite.remainingMillis()
    if (!claim()) return
    val input = DataInputStream(socket.inputStream)
    val output = DataOutputStream(socket.outputStream)
    sendPairHello(output, invite.token, model)
    val code = try {
        ByteArray(6).also(input::readFully).decodeToString()
    } catch (e: EOFException) {
        throw PairFailure(PairProblem.INVITATION, e)
    }
    if (!code.matches(Regex("[0-9]{6}"))) throw PairFailure(PairProblem.INVITATION)
    invite.remainingMillis()
    check(confirm(code))
    finishPair(socket, invite.peer, false, save)
}

internal fun sendPairHello(output: DataOutputStream, proof: ByteArray, model: String) {
    val name = pairModel(model).encodeToByteArray()
    output.write(proof)
    output.writeByte(name.size)
    output.write(name)
    output.flush()
}

internal class PairPeer(val pin: String, val name: String, val ip: InetAddress, val expires: Long, val mobile: Boolean) {
    fun remainingMillis() = (expires * 1000 - System.currentTimeMillis()).also {
        if (it !in 1..150000) throw PairFailure(PairProblem.EXPIRED)
    }.toInt()
}

internal fun finishPair(socket: SSLSocket, invite: PairPeer, manual: Boolean, save: (ByteArray?) -> Unit) {
    val input = DataInputStream(socket.inputStream)
    val output = DataOutputStream(socket.outputStream)
    Computers.probing(invite.pin, invite.ip, invite.expires) { probe ->
        socket.soTimeout = invite.remainingMillis()
        output.writeByte(1)
        output.flush()
        if (manual) check(input.read() == 1)
        when (input.read()) {
            1 -> if (!probe.observed) throw PairFailure(PairProblem.REVERSE_VERIFY)
            2 -> throw PairFailure(PairProblem.REVERSE_TIMEOUT)
            3 -> throw PairFailure(PairProblem.REVERSE_REFUSED)
            4 -> throw PairFailure(PairProblem.REVERSE_CONNECT)
            5 -> throw PairFailure(PairProblem.REVERSE_VERIFY)
            else -> throw IOException("Missing probe receipt")
        }
        val key = if (invite.mobile) ByteArray(32).also(input::readFully) else null
        socket.soTimeout = invite.remainingMillis()
        save(key)
        val receipt = try {
            output.writeByte(1)
            output.flush()
            input.read()
        } catch (e: IOException) {
            throw PairFailure(PairProblem.SAVE_RECEIPT, e)
        }
        if (receipt != 1) throw PairFailure(PairProblem.SAVE_RECEIPT)
    }
}
