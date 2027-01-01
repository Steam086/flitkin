package com.flitkin.bridge

import java.io.*
import java.util.Collections
import java.util.WeakHashMap
import javax.net.ssl.SSLProtocolException
import javax.net.ssl.SSLSocket

internal const val PHONE_DATA = "flitkin-phone/2"
internal const val CONTROL = 5
internal const val ENROLL = 6
internal const val CALLBACK = 8
internal const val TAIL_HINT = 9

internal const val OPEN = 1
internal const val READY = 2
internal const val ERROR = 3
internal const val CAP_BATCH = 1L
internal const val CAP_TREE = 2L
internal const val CAP_MEDIA = 4L
internal const val CAP_SCREEN = 8L
internal const val CAP_SEARCH = 16L
internal const val CAP_CLIP = 32L
internal const val CAP_FRAMED_STANDBY = 64L
internal const val CAP_ROOT_ACCESS = 128L
internal const val CAP_TYPED_OFFER = 256L
internal const val CAP_MEDIA_CODEC = 512L
internal const val CAP_CLIP_CODEC = 1024L

internal fun requiredCaps(op: Int): Long = when (op) {
    TAIL_UPLOAD -> CAP_TYPED_OFFER
    TAIL_BROWSE -> CAP_ROOT_ACCESS or CAP_TYPED_OFFER
    TAIL_STANDBY -> CAP_FRAMED_STANDBY or CAP_ROOT_ACCESS or CAP_TYPED_OFFER
    CONTROL -> CAP_FRAMED_STANDBY
    ClipWire.CHANNEL -> CAP_CLIP or CAP_CLIP_CODEC
    else -> 0L
}

internal class NegotiationFailure : SSLProtocolException("Invalid data channel negotiation")

private fun wireCheck(ok: Boolean) {
    if (!ok) throw NegotiationFailure()
}

internal fun allowedCaps(op: Int, mobile: Boolean, inbound: Boolean = false): Long = when (op) {
    TAIL_UPLOAD -> CAP_BATCH or CAP_TYPED_OFFER
    TAIL_BROWSE, TAIL_STANDBY -> {
        var caps = CAP_BATCH or CAP_TREE or CAP_MEDIA or CAP_MEDIA_CODEC or requiredCaps(op)
        val desktopServes = if (inbound) op == TAIL_STANDBY else op == TAIL_BROWSE
        if (!mobile && desktopServes) caps = caps or CAP_SEARCH
        if (!mobile && op == TAIL_STANDBY) caps = caps or CAP_SCREEN
        caps
    }
    CONTROL -> if (mobile) 0 else CAP_SCREEN or CAP_FRAMED_STANDBY
    ClipWire.CHANNEL -> requiredCaps(op)
    else -> 0
}

internal data class ControlFrame(val type: Int, val code: Int = 0, val caps: Long = 0, val required: Long = 0,
                                 val os: Int = 0, val wake: Boolean = false) {
    fun encode(): ByteArray {
        val bytes = ByteArrayOutputStream()
        DataOutputStream(bytes).apply {
            writeByte(type)
            writeShort(0)
            if (type != READY) writeByte(code)
            if (type != ERROR) writeLong(caps)
            if (type == OPEN) writeLong(required)
            if (os != 0) { writeShort(1); writeShort(1); writeByte(os) }
            if (wake) { writeShort(0x8002); writeShort(1); writeByte(1) }
        }
        return bytes.toByteArray().apply {
            this[1] = ((size - 3) ushr 8).toByte()
            this[2] = (size - 3).toByte()
        }
    }

    fun validSelection(selected: Long, allowed: Long): Boolean =
        required and selected == required && selected and (caps and allowed) == selected &&
            (selected and CAP_TREE == 0L || selected and CAP_BATCH != 0L) &&
            (selected and CAP_MEDIA == 0L || selected and CAP_TREE != 0L) &&
            (selected and CAP_SEARCH == 0L || selected and CAP_MEDIA != 0L) &&
            (selected and CAP_MEDIA_CODEC == 0L || selected and CAP_MEDIA != 0L) &&
            selected and requiredCaps(code) == requiredCaps(code)

    fun selectCaps(allowed: Long) = (caps and allowed).takeIf { validSelection(it, allowed) }

    fun reply(input: InputStream): Long {
        val response = read(DataInputStream(input))
        wireCheck(response.type == READY && validSelection(response.caps, caps))
        return response.caps
    }

    companion object {
        fun read(input: DataInputStream): ControlFrame {
            val type = input.readUnsignedByte()
            val size = input.readUnsignedShort()
            wireCheck(type in OPEN..ERROR && size <= 1024)
            val body = DataInputStream(ByteArray(size).also(input::readFully).inputStream())
            val code = if (type == READY) 0 else body.readUnsignedByte()
            val caps = if (type == ERROR) 0 else body.readLong()
            val required = if (type == OPEN) body.readLong() else 0
            return ControlFrame(type, code, caps, required).extensions(body)
        }
    }

    fun extensions(body: DataInputStream): ControlFrame {
        var os = 0
        var wake = false
        var last = 0
        var count = 0
        while (body.available() != 0) {
            val tag = body.readUnsignedShort()
            val id = tag and 0x7fff
            val n = body.readUnsignedShort()
            wireCheck(++count <= 32 && id > last && n <= body.available())
            last = id
            when (id) {
                1 -> {
                    wireCheck((type == OPEN || type == READY || type == STANDBY_STATUS) && n == 1)
                    os = body.readUnsignedByte()
                }
                2 -> {
                    wireCheck(tag == 0x8002 && type == OPEN && code == TAIL_STANDBY && n == 1 && body.read() == 1)
                    wake = true
                }
                3 -> wireCheck(type == STANDBY_STATUS && n == 4 && body.skipBytes(4) == 4)
                else -> wireCheck(tag < 0x8000 && body.skipBytes(n) == n)
            }
        }
        return copy(os = os, wake = wake)
    }
}

// A resumed TLS session can span sockets with different channels and permissions.
private val negotiated = Collections.synchronizedMap(WeakHashMap<SSLSocket, ControlFrame>())

internal fun SSLSocket.enableData() {
    sslParameters = sslParameters.apply { applicationProtocols = arrayOf(PHONE_DATA) }
}

internal fun SSLSocket.checkDataProtocol() = wireCheck(applicationProtocol == PHONE_DATA)

internal fun SSLSocket.openData(op: Int, mobile: Boolean = false, streaming: Boolean = false,
                                body: ByteArray? = null, sent: () -> Unit = {}) {
    checkDataProtocol()
    val required = requiredCaps(op) or when {
        !mobile && (op == TAIL_UPLOAD || op == TAIL_STANDBY || op == TAIL_BROWSE && !streaming) -> CAP_BATCH
        else -> 0L
    }
    val request = ControlFrame(OPEN, op, allowedCaps(op, mobile), required)
    outputStream.write(request.encode())
    if (body != null) outputStream.write(body)
    outputStream.flush()
    sent()
    negotiated[this] = ControlFrame(READY, op, request.reply(inputStream))
}

internal fun SSLSocket.receiveOpen(): ControlFrame {
    checkDataProtocol()
    return try {
        ControlFrame.read(DataInputStream(inputStream)).also { wireCheck(it.type == OPEN) }
    } catch (e: IOException) {
        rejectOpen()
        throw e
    }
}

internal fun SSLSocket.rejectOpen() {
    outputStream.write(ControlFrame(ERROR, 1).encode())
    outputStream.flush()
}

internal fun SSLSocket.acceptOpen(request: ControlFrame, allowed: Long, output: OutputStream = outputStream) {
    val selected = request.selectCaps(allowed)
    if (selected == null) {
        rejectOpen()
        throw SSLProtocolException("Unsupported required capabilities")
    }
    negotiated[this] = ControlFrame(READY, request.code, selected)
    output.write(ControlFrame(READY, caps = selected).encode())
    output.flush()
}

internal fun Closeable.directChannel(op: Int) = this is SSLSocket && negotiated[this]?.code == op
private fun Closeable?.hasCap(bit: Long) = this is SSLSocket && (negotiated[this]?.caps ?: 0L) and bit != 0L
internal fun Closeable.screenWire() = hasCap(CAP_SCREEN)
internal fun Closeable.searchWire() = hasCap(CAP_SEARCH)
internal fun Closeable.mediaWire() = hasCap(CAP_MEDIA) && hasCap(CAP_MEDIA_CODEC)
internal fun Closeable?.batchWire() = hasCap(CAP_BATCH)
internal fun Closeable.treeOp() = if (hasCap(CAP_TREE)) STREAM_TREE else 0
