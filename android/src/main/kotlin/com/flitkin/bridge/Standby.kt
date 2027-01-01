package com.flitkin.bridge

import java.io.*
import java.net.SocketTimeoutException
import java.nio.ByteBuffer

internal const val PING = 0x10
internal const val PONG = 0x11
internal const val STANDBY_STATUS = 0x12
internal const val OFFER = 0x13
internal const val ACCEPT = 0x14
internal const val SCREEN = 0x15
internal const val SCREEN_ACK = 0x16
internal const val STATE_ASLEEP = 4
internal const val STATE_PASSIVE = 16
internal const val STATE_TAIL_HINTS = 32

internal data class StandbyFrame(val type: Int, val code: Int = 0)

internal fun OutputStream.standby(type: Int, code: Int = 0) {
    write(if (type == PING || type == PONG) byteArrayOf(type.toByte(), 0, 0)
        else byteArrayOf(type.toByte(), 0, 1, code.toByte()))
    flush()
}

internal fun OutputStream.status(state: Int, address: ByteArray? = null) {
    require(address == null || address.size == 4)
    val size = if (address == null) 4 else 12
    val frame = ByteBuffer.allocate(3 + size).put(STANDBY_STATUS.toByte()).putShort(size.toShort()).putInt(state)
    if (address != null) frame.putShort(3).putShort(4).put(address)
    write(frame.array())
    flush()
}

internal fun DataInputStream.extensionBytes(): DataInputStream {
    val size = readUnsignedShort()
    if (size > 1024) throw NegotiationFailure()
    return DataInputStream(ByteArray(size).also(::readFully).inputStream())
}

internal fun DataInputStream.standbyFrame(): StandbyFrame {
    val type = readUnsignedByte()
    // Only an idle timeout before the first byte can restart a frame.
    val body = try { extensionBytes() } catch (e: SocketTimeoutException) {
        throw IOException("Incomplete standby frame", e)
    }
    val code = when (type) {
        PING, PONG -> 0
        SCREEN, SCREEN_ACK -> body.readUnsignedByte().also { if (it > 1) throw NegotiationFailure() }
        OFFER, ACCEPT -> body.readUnsignedByte().also {
            if (it != TAIL_UPLOAD && it != TAIL_BROWSE) throw NegotiationFailure()
            ControlFrame(type).extensions(body)
        }
        STANDBY_STATUS -> body.readInt().also { ControlFrame(type).extensions(body) }
        else -> throw NegotiationFailure()
    }
    if (body.available() != 0) throw NegotiationFailure()
    return StandbyFrame(type, code)
}
