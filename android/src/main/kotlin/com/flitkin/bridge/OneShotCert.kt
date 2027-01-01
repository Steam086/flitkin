package com.flitkin.bridge

import android.net.ssl.SSLSockets
import java.math.BigInteger
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.SecureRandom
import java.security.Signature
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.spec.ECGenParameterSpec
import java.time.Instant
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import java.util.Locale
import javax.net.ssl.*
import javax.security.auth.x500.X500Principal

internal const val SHOT_QR = "flitkin-oneshot-qr/1"
internal const val SHOT_CODE = "flitkin-oneshot-code/1"

internal fun SSLSocket.startOneShot(clientProtocol: String? = null) {
    useClientMode = clientProtocol != null
    if (!useClientMode) needClientAuth = false
    enabledProtocols = arrayOf("TLSv1.3")
    val protocols = if (clientProtocol == null) arrayOf(SHOT_QR, SHOT_CODE) else arrayOf(clientProtocol)
    sslParameters = sslParameters.apply { applicationProtocols = protocols }
    startHandshake()
    check(applicationProtocol in protocols && session.protocol == "TLSv1.3")
}

internal fun SSLSocket.oneShotExporter(): ByteArray =
    checkNotNull(SSLSockets.exportKeyingMaterial(this, "EXPORTER-FlitKin-oneshot-v1", byteArrayOf(), 32))

internal fun oneShotClient(pin: String?): SSLContext {
    // In code mode, authenticate the TLS exporter before reading the manifest.
    val trust = object : X509TrustManager {
        override fun getAcceptedIssuers() = emptyArray<X509Certificate>()
        override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String): Unit =
            throw CertificateException()
        override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) {
            val leaf = chain.firstOrNull() ?: throw CertificateException()
            leaf.checkValidity()
            if (pin != null && pinOf(leaf.encoded) != pin) throw CertificateException("Pin mismatch")
        }
    }
    return SSLContext.getInstance("TLSv1.3").apply { init(null, arrayOf(trust), null) }
}

private fun der(tag: Int, vararg fields: ByteArray): ByteArray {
    val size = fields.sumOf { it.size }
    require(size <= 65535)
    val length = when {
        size < 128 -> byteArrayOf(size.toByte())
        size < 256 -> byteArrayOf(0x81.toByte(), size.toByte())
        else -> byteArrayOf(0x82.toByte(), (size ushr 8).toByte(), size.toByte())
    }
    return fields.fold(byteArrayOf(tag.toByte()) + length) { bytes, field -> bytes + field }
}

internal class OneShotCert {
    val context: SSLContext
    val certificate: X509Certificate
    val pin get() = pinOf(certificate.encoded)

    init {
        val keys = KeyPairGenerator.getInstance("EC").apply {
            initialize(ECGenParameterSpec("secp256r1"))
        }.generateKeyPair()
        val name = X500Principal("CN=FlitKin OneShot").encoded
        val algorithm = der(0x30, der(6, "2a8648ce3d040302".hexToByteArray()))
        val now = Instant.now()
        val utc = DateTimeFormatter.ofPattern("yyMMddHHmmss'Z'", Locale.US).withZone(ZoneOffset.UTC)
        fun time(offset: Long) = der(0x17, utc.format(now.plusSeconds(offset)).encodeToByteArray())
        val serial = BigInteger(128, SecureRandom()) + BigInteger.ONE
        val tbs = der(0x30, der(0xa0, der(2, byteArrayOf(2))), der(2, serial.toByteArray()),
            algorithm, name, der(0x30, time(-3600), time(86400)), name, keys.public.encoded)
        val signature = Signature.getInstance("SHA256withECDSA").run {
            initSign(keys.private)
            update(tbs)
            sign()
        }
        val encoded = der(0x30, tbs, algorithm, der(3, byteArrayOf(0), signature))
        certificate = CertificateFactory.getInstance("X.509")
            .generateCertificate(encoded.inputStream()) as X509Certificate
        val password = CharArray(0)
        val store = KeyStore.getInstance("PKCS12").apply {
            load(null, password)
            setKeyEntry("oneshot", keys.private, password, arrayOf(certificate))
        }
        val managers = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm())
        managers.init(store, password)
        context = SSLContext.getInstance("TLSv1.3").apply { init(managers.keyManagers, null, null) }
    }
}
