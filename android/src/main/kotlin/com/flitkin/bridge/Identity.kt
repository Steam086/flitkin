package com.flitkin.bridge

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.math.BigInteger
import java.net.Socket
import java.security.*
import java.security.cert.CertificateException
import java.security.cert.CertificateNotYetValidException
import java.security.cert.X509Certificate
import java.security.spec.ECGenParameterSpec
import java.util.Date
import javax.net.ssl.*
import javax.security.auth.x500.X500Principal

internal class PeerNotYetValidException(val validFrom: Long, cause: CertificateNotYetValidException) :
    CertificateNotYetValidException() {
    init { initCause(cause) }
}

internal object Identity {
    private const val ALIAS = "FlitKinPhoneTLS"

    fun create(app: Context, pairingPin: String? = null) = context(app, pairingPin, false)

    // Only the temporary QR listener accepts unknown client certificates.
    fun invitation(app: Context) = context(app, null, true)

    // Joining requires user confirmation; LAN pairing also verifies the reverse path.
    fun manualJoin(app: Context) = context(app, null, false, joining = true)

    fun fingerprint(): String = KeyStore.getInstance("AndroidKeyStore").run {
        load(null)
        pinOf(getCertificate(ALIAS).encoded)
    }

    @Synchronized private fun context(app: Context, pairingPin: String?, inviting: Boolean, joining: Boolean = false): SSLContext {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        Computers.load(app)
        if (!store.containsAlias(ALIAS)) {
            val spec = KeyGenParameterSpec.Builder(ALIAS,
                KeyProperties.PURPOSE_SIGN or KeyProperties.PURPOSE_VERIFY)
                .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                .setDigests(KeyProperties.DIGEST_NONE, KeyProperties.DIGEST_SHA256,
                    KeyProperties.DIGEST_SHA384, KeyProperties.DIGEST_SHA512)
                .setCertificateSubject(X500Principal("CN=FlitKin Android"))
                .setCertificateSerialNumber(BigInteger(128, SecureRandom()))
                .setCertificateNotBefore(Date(System.currentTimeMillis() - 86_400_000))
                .setCertificateNotAfter(Date(System.currentTimeMillis() + 315_360_000_000L))
                .build()
            KeyPairGenerator.getInstance("EC", "AndroidKeyStore").apply {
                initialize(spec)
                generateKeyPair()
            }
        }
        val pin = peerTrust(pairingPin, inviting, joining)
        return SSLContext.getInstance("TLS").apply { init(arrayOf(keyManager(store)), arrayOf(pin), null) }
    }

    // The app keystore may contain other EC identities. Advertise only the displayed fingerprint.
    fun keyManager(store: KeyStore) = object : X509ExtendedKeyManager() {
        private val key = store.getKey(ALIAS, null) as PrivateKey
        private val cert = store.getCertificate(ALIAS) as X509Certificate

        override fun getPrivateKey(alias: String?) = key.takeIf { alias == ALIAS }
        override fun getCertificateChain(alias: String?) = if (alias == ALIAS) arrayOf(cert) else null

        override fun getClientAliases(type: String?, issuers: Array<out Principal>?) =
            if (type == key.algorithm && (issuers.isNullOrEmpty() || cert.issuerX500Principal in issuers))
                arrayOf(ALIAS) else null

        override fun getServerAliases(type: String?, issuers: Array<out Principal>?) = getClientAliases(type, issuers)
        override fun chooseClientAlias(types: Array<out String>?, issuers: Array<out Principal>?, socket: Socket?) =
            types?.firstNotNullOfOrNull { getClientAliases(it, issuers)?.first() }
        override fun chooseServerAlias(type: String?, issuers: Array<out Principal>?, socket: Socket?) =
            getServerAliases(type, issuers)?.first()
        override fun chooseEngineClientAlias(types: Array<out String>?, issuers: Array<out Principal>?, engine: SSLEngine?) =
            chooseClientAlias(types, issuers, null)
        override fun chooseEngineServerAlias(type: String?, issuers: Array<out Principal>?, engine: SSLEngine?) =
            chooseServerAlias(type, issuers, null)
    }

    fun peerTrust(pairingPin: String?, inviting: Boolean, joining: Boolean = false): X509TrustManager {
        require(!inviting || pairingPin == null)
        require(!joining || !inviting && pairingPin == null)
        return object : X509TrustManager {
            override fun getAcceptedIssuers() = emptyArray<X509Certificate>()

            override fun checkServerTrusted(chain: Array<out X509Certificate>?, type: String) =
                verify(chain) { joining || pairingPin != null && it == pairingPin }

            override fun checkClientTrusted(chain: Array<out X509Certificate>?, type: String) =
                verify(chain) { inviting || (!joining && pairingPin == null && Computers.trusted(it)) }

            private fun verify(chain: Array<out X509Certificate>?, allowed: (String) -> Boolean) {
                val leaf = chain?.firstOrNull() ?: throw CertificateException("Missing peer")
                if (!allowed(pinOf(leaf.encoded))) throw CertificateException("Unknown peer")
                try {
                    leaf.checkValidity()
                } catch (e: CertificateNotYetValidException) {
                    if (!joining && pairingPin == null) throw e
                    throw PeerNotYetValidException(leaf.notBefore.time, e)
                }
            }
        }
    }
}
