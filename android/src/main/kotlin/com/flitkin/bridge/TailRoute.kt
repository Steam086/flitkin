package com.flitkin.bridge

import java.io.DataInputStream
import java.io.IOException
import java.net.InetAddress

internal enum class RouteMode(@param:androidx.annotation.StringRes private val labelId: Int) {
    AUTO(R.string.prefer_lan), LAN(R.string.lan_only), TAIL(R.string.tail_only_mode);

    val label get() = tr(labelId)
}

internal data class TailRoute(
    val host: String, val mode: RouteMode = RouteMode.AUTO,
    val cellular: Boolean = false, val receive: Boolean = false,
    val automatic: Boolean = false
) {
    val enabled get() = mode != RouteMode.LAN && host.isNotEmpty()

    val storedHost get() = if (automatic) "" else host

    fun resolve(hint: String?) = if (automatic) copy(host = hint.orEmpty()) else this
}

private val tailPrefix = byteArrayOf(0xfd.toByte(), 0x7a, 0x11, 0x5c, 0xa1.toByte(), 0xe0.toByte())

internal fun tailAddress(ip: InetAddress): Boolean {
    val b = ip.address
    return when (b.size) {
        4 -> b[0].toInt() == 100 && b[1].toInt() and 192 == 64
        16 -> tailPrefix.indices.all { b[it] == tailPrefix[it] }
        else -> false
    }
}

internal fun readTailHint(input: DataInputStream): String {
    val size = input.readUnsignedByte()
    if (size != 4 && size != 16) throw IOException("Invalid Tailscale address length")
    val ip = InetAddress.getByAddress(ByteArray(size).also(input::readFully))
    if (ip.address.size != size || !tailAddress(ip)) throw IOException("Not a Tailscale address")
    return ip.hostAddress ?: throw IOException("Missing Tailscale address")
}

internal fun tailHost(host: String): Boolean {
    if (host.length !in 3..253) return false
    if (host.endsWith(".ts.net")) {
        val parts = host.split('.')
        return parts.size >= 4 && parts.all { it.matches(Regex("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?")) }
    }
    return tailLiteral(host) != null
}

internal fun tailLiteral(host: String): InetAddress? {
    val ip = when {
        ':' in host && host.matches(Regex("[0-9a-fA-F:]{2,39}")) ->
            runCatching { InetAddress.getByName(host) }.getOrNull()?.takeIf { it.address.size == 16 }
        host.matches(Regex("[0-9]{1,3}(?:[.][0-9]{1,3}){3}")) -> {
            val bytes = host.split('.').map {
                val n = it.toInt()
                if (n > 255 || n.toString() != it) return null
                n.toByte()
            }
            InetAddress.getByAddress(bytes.toByteArray())
        }
        else -> null
    }
    return ip?.takeIf(::tailAddress)
}

internal class TailQr private constructor(val pin: String, val host: String) {
    companion object {
        fun parse(text: String): TailQr {
            require(text.length <= 128)
            val fields = text.split(':', limit = 4)
            require(fields.size == 4 && fields[0] == "flitkin-tail" && fields[1] == "1")
            require(fields[2].matches(Regex("[0-9a-f]{64}")) && tailLiteral(fields[3]) != null)
            return TailQr(fields[2], fields[3])
        }
    }
}

internal fun tailMagicHost(name: String, domains: String?): String? {
    val suffix = domains?.trim()?.lowercase()?.removeSuffix(".") ?: return null
    val label = name.lowercase().removeSuffix(".local").replace(Regex(" +"), "-")
    if ('.' in label || !suffix.endsWith(".ts.net") || suffix.count { it == '.' } != 2) return null
    return "$label.$suffix".takeIf(::tailHost)
}

internal fun allowedNetwork(vpn: Boolean, wifi: Boolean, mobile: Boolean, allowMobile: Boolean) =
    vpn && (allowMobile || (wifi && !mobile))
