package com.flitkin.bridge

import java.net.InetAddress
import java.net.NetworkInterface

class WifiMac internal constructor(val detected: String?) {
    override fun toString() = "WifiMac(redacted)"
}

private val compact = Regex("[0-9A-Fa-f]{12}")
private val separated = Regex("[0-9A-Fa-f]{2}([:-])[0-9A-Fa-f]{2}(?:\\1[0-9A-Fa-f]{2}){4}")

internal fun normalizeMac(input: String): String? {
    val text = input.trim()
    if (!compact.matches(text) && !separated.matches(text)) return null
    val hex = text.replace(":", "").replace("-", "").uppercase()
    if (hex == "000000000000" || hex == "020000000000" || hex.take(2).toInt(16) and 1 != 0) return null
    return hex.chunked(2).joinToString(":")
}

internal fun wifiMac(local: InetAddress): WifiMac {
    val value = runCatching {
        NetworkInterface.getByInetAddress(local)?.takeIf { it.name == "wlan0" }
            ?.hardwareAddress?.takeIf { it.size == 6 }
            ?.joinToString("") { "%02X".format(it) }?.let(::normalizeMac)
    }.getOrNull()
    return WifiMac(value)
}
