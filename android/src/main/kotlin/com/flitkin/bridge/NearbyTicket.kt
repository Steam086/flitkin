package com.flitkin.bridge

import java.net.Inet4Address
import java.net.InetAddress
import java.net.InetSocketAddress
import java.nio.ByteBuffer
import java.security.SecureRandom
import java.util.Base64
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

internal val nearbyService = UUID(0x464b420100000000L, 0)
internal val nearbyMask = UUID(-1L shl 32, 0)
private fun UUID.raw() = ByteBuffer.allocate(16).putLong(mostSignificantBits).putLong(leastSignificantBits).array()

internal fun nearbyCharacteristic(key: ByteArray, service: UUID): UUID {
    val id = ByteBuffer.wrap(signDiscovery(key, "FlitKin/nearby/id", service.raw()))
    return UUID(id.long, id.long)
}

internal class NearbyTicket(val pin: String, val expires: Long, val hello: ByteArray,
                            val endpoints: List<InetSocketAddress>) {
    companion object {
        fun qr(text: String, now: Long): NearbyTicket {
            require(text.length <= 320 && text.startsWith("FKR1|"))
            return parse(Base64.getUrlDecoder().decode(text.substring(5)), now)
        }

        fun decrypt(key: ByteArray, service: UUID, value: ByteArray, now: Long): NearbyTicket {
            require(key.size == 32 && value.size <= 256 &&
                service.mostSignificantBits and nearbyMask.mostSignificantBits == nearbyService.mostSignificantBits)
            val raw = service.raw()
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, SecretKeySpec(signDiscovery(key, "FlitKin/nearby/key"), "AES"),
                GCMParameterSpec(128, raw, 4, 12))
            cipher.updateAAD(raw)
            return parse(cipher.doFinal(value), now)
        }

        private fun parse(data: ByteArray, now: Long): NearbyTicket {
            val b = ByteBuffer.wrap(data)
            require(b.int == 0x464b5231)
            val pin = ByteArray(32).also { b.get(it) }.joinToString("") { "%02x".format(it) }
            val expires = b.long
            require(expires in now + 1..now + 150)
            val hello = "FKR1".encodeToByteArray() + ByteArray(16).also { b.get(it) }
            val endpoints = mutableListOf<InetSocketAddress>()
            while (b.hasRemaining()) {
                val size = b.get().toInt()
                require((size == 4 || size == 16) && endpoints.size < 8)
                val ip = InetAddress.getByAddress(ByteArray(size).also { b.get(it) })
                val port = b.short.toInt() and 65535
                require(ip.address.size == size && port >= 1024)
                require((ip is Inet4Address && ip.isSiteLocalAddress) || globalIPv6(ip))
                endpoints.add(InetSocketAddress(ip, port))
            }
            require(endpoints.isNotEmpty())
            return NearbyTicket(pin, expires, hello, endpoints)
        }
    }
}

internal const val NEARBY_REPLY_SIZE = 16 + 12 + 4 + 2 * 16 + 16
internal fun nearbyReplyID(service: UUID) = UUID(0x464b420200000000L or (service.mostSignificantBits and 0xffffffffL),
    service.leastSignificantBits)

internal fun NearbyTicket.returnPacket(key: ByteArray, service: UUID, sources: List<InetAddress>): ByteArray? {
    require(key.size == 32 && hello.size == 20)
    val v4 = sources.firstOrNull { it is Inet4Address && it.isSiteLocalAddress }
    val v6 = sources.filter(::globalIPv6).distinct().take(2)
    if (v4 == null && v6.isEmpty()) return null
    val body = ByteBuffer.allocate(36).put(v4?.address ?: ByteArray(4))
    for (ip in v6) body.put(ip.address)
    val nonce = ByteArray(12).also(SecureRandom()::nextBytes)
    val cipher = Cipher.getInstance("AES/GCM/NoPadding")
    val secret = signDiscovery(key, "FlitKin/nearby/return", service.raw())
    cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(secret, "AES"), GCMParameterSpec(128, nonce))
    cipher.updateAAD(hello, 4, 16)
    return nearbyCharacteristic(key, service).raw() + nonce + cipher.doFinal(body.array())
}

internal fun nearbyIPv6(a: InetAddress, b: InetAddress): Boolean =
    globalIPv6(a) && globalIPv6(b) && a.address.copyOf(5).contentEquals(b.address.copyOf(5)) &&
        ((a.address[5].toInt() xor b.address[5].toInt()) and 0xfc == 0)
