package com.flitkin.bridge

import android.content.Context
import android.net.ConnectivityManager
import android.os.Build
import java.io.*
import java.net.*
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.TimeUnit
import javax.net.ssl.*

internal fun readScanner(input: DataInputStream, token: ByteArray): String {
    require(MessageDigest.isEqual(token, ByteArray(32).also(input::readFully)))
    val length = input.readUnsignedByte()
    require(length in 1..128)
    val name = ByteArray(length).also(input::readFully).decodeToString(throwOnInvalidSequence = true)
    require(validPairName(name))
    return name
}

internal fun acceptScanner(socket: SSLSocket, invite: Invitation, name: String,
    confirm: (String, String) -> Boolean, probe: (String) -> Unit, save: (String, ByteArray) -> Unit) {
    invite.remainingMillis()
    val pin = pinOf(socket.session.peerCertificates.first().encoded)
    check(pin != invite.pin)
    val random = SecureRandom()
    val code = random.nextInt(1000000).toString().padStart(6, '0')
    val input = DataInputStream(socket.inputStream)
    val output = DataOutputStream(socket.outputStream)
    output.write(code.encodeToByteArray())
    output.flush()
    check(confirm(name, code))
    socket.soTimeout = invite.remainingMillis()
    check(input.read() == 1)
    probe(pin)
    socket.soTimeout = invite.remainingMillis()
    val key = ByteArray(32).also(random::nextBytes)
    output.writeByte(1)
    output.write(key)
    output.flush()
    check(input.read() == 1)
    invite.remainingMillis()
    save(pin, key)
    output.writeByte(1)
    output.flush()
}

internal class PhoneInvitation(private val address: String) : Closeable {
    private val answer = ArrayBlockingQueue<Boolean>(1)
    @Volatile private var server: SSLServerSocket? = null
    @Volatile private var client: SSLSocket? = null
    @Volatile private var closed = false

    private var permanent = false
    fun approve(trusted: Boolean) {
        permanent = trusted
        answer.offer(true)
    }
    override fun close() {
        closed = true
        answer.offer(false)
        server?.closeQuietly()
        client?.takeUnless { it.isClosed }?.let { socket ->
            kotlin.concurrent.thread(name = "flitkin-cancel-invite") { socket.closeQuietly() }
        }
    }

    fun run(app: Context, show: (String) -> Unit, verify: (String, String, Boolean) -> Unit) =
        Diagnostics.track(LogEvent.INVITE) { listen(app, show, verify) }

    private fun listen(app: Context, show: (String) -> Unit, verify: (String, String, Boolean) -> Unit) {
        val local = InetAddress.getByName(address)
        val cm = app.getSystemService(ConnectivityManager::class.java)
        val hotspot = Bridge.state.value.hotspot
        @Suppress("DEPRECATION")
        val network = if (hotspot != null) null else cm.allNetworks.first { net ->
            cm.getLinkProperties(net)?.let { props -> props.interfaceName == "wlan0" &&
                props.linkAddresses.any { it.address == local } } == true
        }
        val prefix = hotspot?.prefix ?: cm.getLinkProperties(network)?.linkAddresses?.first { it.address == local }?.prefixLength
        fun current() = !closed && Bridge.state.value.ip4 == address && Bridge.state.value.hotspot == hotspot &&
            if (hotspot != null) hotspot.ip == local && hotspot.current()
            else cm.getLinkProperties(network)?.linkAddresses?.any { it.address == local } == true
        val tls = Identity.invitation(app)
        (tls.serverSocketFactory.createServerSocket() as SSLServerSocket).use { listener ->
            server = listener
            check(current())
            listener.enabledProtocols = arrayOf("TLSv1.3")
            listener.needClientAuth = true
            listener.bind(InetSocketAddress(local, 0), 4)
            val invite = Invitation(pairModel(Build.MODEL), local, listener.localPort,
                Identity.fingerprint(), ByteArray(32).also(SecureRandom()::nextBytes),
                System.currentTimeMillis() / 1000 + 120, true)
            show(invite.qrText())
            while (current()) {
                listener.soTimeout = invite.remainingMillis()
                val socket = listener.accept() as SSLSocket
                client = socket
                socket.use claim@{
                    val remote = socket.inetAddress
                    if (!current() || remote == local || !remote.isSiteLocalAddress ||
                        !sameSubnet(local, remote, prefix) || hotspot?.allows(remote) == false) return@claim
                    val name = try {
                        socket.soTimeout = minOf(5000, invite.remainingMillis())
                        socket.startHandshake()
                        readScanner(DataInputStream(socket.inputStream), invite.token)
                    } catch (e: IOException) {
                        Diagnostics.warn(LogEvent.LAN_HANDSHAKE, e)
                        return@claim
                    } catch (e: IllegalArgumentException) {
                        Diagnostics.denied(LogEvent.LAN_REJECT, e)
                        return@claim
                    }
                    listener.close()
                    val scanner = pinOf(socket.session.peerCertificates.first().encoded)
                    val existing = Computers.all.value.find { it.pin == scanner }
                    check(existing == null || existing.mobile)
                    acceptScanner(socket, invite, name, { model, code ->
                        verify(model, code, existing != null)
                        answer.poll(invite.remainingMillis().toLong(), TimeUnit.MILLISECONDS) == true && current()
                    }, { pin ->
                        val context = Identity.create(app, pin)
                        Socket().use { plain ->
                            plain.bindLanSource(local) { network?.bindSocket(it) }
                            phoneChannel(plain, context, remote, pin, 0).use { probe ->
                                val reply = ByteArray(4).also(DataInputStream(probe.inputStream)::readFully)
                                check(reply.contentEquals(remote.address))
                            }
                        }
                    }) { pin, key ->
                        check(current())
                        Computers.savePair(app, pin, name, existing != null, remote, key, permanent)
                    }
                    return
                }
            }
            error("Wi-Fi changed")
        }
    }
}
