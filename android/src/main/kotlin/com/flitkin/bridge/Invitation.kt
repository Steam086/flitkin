package com.flitkin.bridge

import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.security.MessageDigest
import java.util.Base64

internal fun pinOf(der: ByteArray): String =
    MessageDigest.getInstance("SHA-256").digest(der).joinToString("") { "%02x".format(it) }

internal sealed interface PairTarget {
    val ip: InetAddress
    val port: Int
}

internal data class Invitation(
    val name: String, override val ip: InetAddress, override val port: Int, val pin: String,
    val token: ByteArray, val expires: Long, val mobile: Boolean = false,
    val alternate: InetSocketAddress? = null
) : PairTarget {
    val peer get() = PairPeer(pin, name, ip, expires, mobile)

    fun qrText(): String {
        require(mobile)
        val model = Base64.getUrlEncoder().withoutPadding().encodeToString(name.encodeToByteArray())
        val secret = token.joinToString("") { "%02x".format(it) }
        return "FK3A|$model|${ip.hostAddress}|$port|$pin|$secret|$expires"
    }

    companion object {
        fun parse(text: String, now: Long): Invitation {
            require(text.length <= 512)
            val fields = text.split('|')
            val dual = fields[0] == "FK4"
            require(if (dual) fields.size == 9 else fields.size == 7 && fields[0] in setOf("FK3", "FK3A"))
            val name = Base64.getUrlDecoder().decode(fields[1]).decodeToString(throwOnInvalidSequence = true)
            require(validPairName(name))
            val ip = pairAddress(fields[2])
            val mobile = fields[0] == "FK3A"
            require(!(mobile || dual) || ip is Inet4Address)
            fun port(value: String): Int {
                require(value.matches(Regex("[1-9][0-9]{3,4}")))
                return value.toInt().also { require(it in 1024..65535) }
            }
            val alternate = if (dual) {
                val v6 = pairAddress(fields[7])
                require(v6 is Inet6Address)
                InetSocketAddress(v6, port(fields[8]))
            } else null
            val hex = Regex("[0-9a-f]{64}")
            require(fields[4].matches(hex) && fields[5].matches(hex))
            val expires = fields[6].toLong()
            require(expires in now + 1..now + 150)
            return Invitation(name, ip, port(fields[3]), fields[4],
                fields[5].chunked(2).map { it.toInt(16).toByte() }.toByteArray(), expires, mobile, alternate)
        }
    }
}

internal fun sameIPv6Site(local: InetAddress, peer: InetAddress, qr: Boolean): Boolean {
    if (!globalIPv6(local) || !globalIPv6(peer)) return false
    val a = local.address
    val b = peer.address
    val mask = if (qr) 0xfe else 0xff
    return (0 until 5).all { a[it] == b[it] } &&
        ((a[5].toInt() xor b[5].toInt()) and mask) == 0
}

internal fun Invitation.remainingMillis(): Int = peer.remainingMillis()

private fun safePairCharacter(code: Int) = when (Character.getType(code)) {
    Character.CONTROL.toInt(), Character.FORMAT.toInt(), Character.SURROGATE.toInt(),
    Character.LINE_SEPARATOR.toInt(), Character.PARAGRAPH_SEPARATOR.toInt() -> false
    else -> true
}

internal fun validPairName(name: String) = name.length <= 64 && name.isNotBlank() &&
    name.codePoints().allMatch(::safePairCharacter)

internal fun pairModel(model: String): String {
    val points = model.codePoints().filter(::safePairCharacter).limit(32).toArray()
    return String(points, 0, points.size).ifBlank { "Android" }
}

internal fun pairAddress(literal: String): InetAddress {
    val v6 = ':' in literal
    require(if (v6) literal.matches(Regex("[0-9a-fA-F:]{2,39}")) else
        literal.matches(Regex("""([0-9]{1,3}\.){3}[0-9]{1,3}""")) &&
            literal.split('.').all { it.toInt() in 0..255 && it.toInt().toString() == it })
    val ip = InetAddress.getByName(literal)
    require(if (v6) globalIPv6(ip) else ip is Inet4Address && ip.isSiteLocalAddress)
    return ip
}
