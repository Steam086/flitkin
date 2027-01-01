package com.flitkin.bridge

import java.math.BigInteger
import java.math.BigInteger.ONE
import java.security.MessageDigest
import java.security.SecureRandom
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

private fun hmac(key: ByteArray, message: ByteArray): ByteArray = Mac.getInstance("HmacSHA256").run {
    init(SecretKeySpec(key, "HmacSHA256"))
    doFinal(message)
}

internal fun oneShotQRProof(exporter: ByteArray, token: ByteArray): ByteArray {
    require(exporter.size == 32 && token.size == 32)
    return hmac(exporter, "qr|".encodeToByteArray() + token)
}

// RFC 3526 group 14 uses unsigned wire values. Strip BigInteger's sign byte.
internal object OneShotSpake2 {
    const val WIDTH = 256
    val p = BigInteger(
        "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
        "29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
        "EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
        "E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
        "EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3D" +
        "C2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F" +
        "83655D23DCA3AD961C62F356208552BB9ED529077096966D" +
        "670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B" +
        "E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9" +
        "DE2BCBF6955817183995497CEA956AE515D2261898FA0510" +
        "15728E5A8AACAA68FFFFFFFFFFFFFFFF", 16)
    private val q = (p - ONE).shiftRight(1)
    private val g = BigInteger.valueOf(2)
    private val m = expand("FlitKin-SPAKE2-v1-M")
    private val n = expand("FlitKin-SPAKE2-v1-N")
    private val random = SecureRandom()

    private fun hash(vararg parts: ByteArray) = MessageDigest.getInstance("SHA-256").run {
        parts.forEach { update(it) }
        digest()
    }

    private fun expand(label: String): BigInteger {
        val bytes = ByteArray(WIDTH)
        repeat(8) { hash(label.encodeToByteArray(), byteArrayOf(0, 0, 0, it.toByte())).copyInto(bytes, it * 32) }
        return BigInteger(1, bytes).modPow(g, p)
    }

    private fun scalar(): BigInteger {
        while (true) {
            val value = BigInteger(q.bitLength(), random)
            if (value.signum() > 0 && value < q) return value
        }
    }

    internal fun encode(value: BigInteger): ByteArray {
        require(value.signum() >= 0 && value.bitLength() <= WIDTH * 8)
        val bytes = value.toByteArray()
        return ByteArray(WIDTH).also {
            bytes.copyInto(it, maxOf(0, WIDTH - bytes.size), maxOf(0, bytes.size - WIDTH))
        }
    }

    private fun validate(raw: ByteArray): BigInteger {
        require(raw.size == WIDTH)
        val x = BigInteger(1, raw)
        require(x > ONE && x < p && x.modPow(q, p) == ONE)
        return x
    }

    class Confirmations(val client: ByteArray, val server: ByteArray)

    class Exchange(private val exporter: ByteArray, code: String, private val server: Boolean,
                   private val secret: BigInteger = scalar()) {
        init {
            require(exporter.size == 32 && code.matches(Regex("[0-9]{6}")))
            require(secret.signum() > 0 && secret < q)
        }

        private val raw = hash("FlitKin-SPAKE2-v1-w|".encodeToByteArray(), exporter, code.encodeToByteArray())
        private val w = BigInteger(1, raw).mod(q - ONE) + ONE
        val element = encode((g.modPow(secret, p) * (if (server) n else m).modPow(w, p)).mod(p))

        fun confirmations(peer: ByteArray): Confirmations {
            val base = validate(peer) * (if (server) m else n).modPow(q - w, p)
            val key = encode(base.modPow(secret, p))
            val tt = hash("FlitKin-SPAKE2-v1-TT|".encodeToByteArray(), exporter,
                if (server) peer else element, if (server) element else peer, key, raw)
            return Confirmations(hmac(tt, "client-confirm".encodeToByteArray()),
                hmac(tt, "server-confirm".encodeToByteArray()))
        }
    }
}
