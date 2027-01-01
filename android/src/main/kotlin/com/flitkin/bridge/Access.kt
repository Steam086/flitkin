package com.flitkin.bridge

import java.io.Closeable
import java.io.IOException
import java.net.Inet4Address
import java.net.InetAddress
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

internal fun lanSource(local: InetAddress, peer: InetAddress, prefix: Int?): Boolean =
    local != peer && if (local is Inet4Address) {
        peer.isSiteLocalAddress && sameSubnet(local, peer, prefix)
    } else nearbyIPv6(local, peer)

internal fun permitted(saved: Computer?, probing: Boolean, kind: Int, port: Int, wake: Boolean = false): Boolean {
    if (saved != null && !saved.lanAllowed) return false
    if (port != 0 || wake && (kind != TAIL_STANDBY || saved?.mobile != false)) return false
    return when (kind) {
        0 -> probing || saved != null
        TAIL_UPLOAD, TAIL_STANDBY -> saved != null
        TAIL_HINT -> saved != null && saved.permanent && !saved.mobile
        CONTROL, ENROLL, CALLBACK -> saved != null && !saved.mobile
        FOLDER_CHANNEL -> saved?.permanent == true
        ClipWire.CHANNEL -> saved?.permanent == true && saved.clipSync and 15 != 0
        else -> false
    }
}

internal class Sessions {
    private class Grant(val pin: String)
    private val active = mutableMapOf<Closeable, Grant>()
    private class PeerCommit {
        val lock = ReentrantLock(true)
        var users = 0
    }
    private val commits = mutableMapOf<String, PeerCommit>()

    fun <T> withPeerCommit(pin: String, block: () -> T): T {
        val commit = synchronized(commits) {
            commits.getOrPut(pin) { PeerCommit() }.also { it.users++ }
        }
        try {
            return commit.lock.withLock(block)
        } finally {
            synchronized(commits) {
                if (--commit.users == 0) commits.remove(pin)
            }
        }
    }

    fun <T> publish(socket: Closeable, pin: String, block: () -> T): T {
        val original = authorizedPeer(socket, pin) { active.getValue(socket) }
        return withPeerCommit(pin) {
            // Recheck the registration after queuing. Run SAF calls outside the monitor.
            synchronized(this) {
                if (active[socket] !== original) throw IOException("Session revoked")
            }
            block()
        }
    }

    @Synchronized fun attach(socket: Closeable, pin: String, allowed: () -> Boolean): Boolean {
        if (socket in active || !allowed()) return false
        active[socket] = Grant(pin)
        return true
    }

    @Synchronized fun detach(socket: Closeable) { active.remove(socket) }

    fun revoke(pin: String): List<Closeable> = withPeerCommit(pin) {
        synchronized(this) {
            active.filterValues { it.pin == pin }.keys.toList()
                .also { it.forEach(active::remove) }
        }
    }

    @Synchronized fun requireActive(socket: Closeable) {
        if (socket !in active) throw IOException("Session revoked")
    }

    @Synchronized fun belongsTo(socket: Closeable, pin: String): Boolean = active[socket]?.pin == pin

    @Synchronized fun <T> authorizedPeer(socket: Closeable, pin: String, block: () -> T): T {
        if (!belongsTo(socket, pin)) throw IOException("Session revoked or wrong peer")
        return block()
    }

    @Synchronized fun <T> authorized(socket: Closeable, block: () -> T): T {
        requireActive(socket)
        return block()
    }
}

internal class Controls {
    private data class Link(val pin: String, val heartbeat: Boolean)
    private val sockets = mutableMapOf<Closeable, Link>()
    val online get() = sockets.values.mapTo(mutableSetOf()) { it.pin }
    fun renew(socket: Closeable, pin: String, heartbeat: Boolean = false) {
        sockets[socket] = Link(pin, heartbeat)
    }
    fun disconnect(socket: Closeable) { sockets.remove(socket) }

    fun heartbeats(pin: String) = sockets.filterValues { it.pin == pin && it.heartbeat }.keys.toList()
}
