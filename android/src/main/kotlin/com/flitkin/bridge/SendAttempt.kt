package com.flitkin.bridge

import java.io.InputStream
import java.io.InterruptedIOException
import java.net.Socket
import kotlin.concurrent.thread

internal const val TRANSFER_STALL_MILLIS = 45_000L
internal const val TRANSFER_STALL_NANOS = TRANSFER_STALL_MILLIS * 1_000_000L
internal const val FILE_OFFER_MS = 60_000
internal const val APPROVAL_GRACE_MS = 15_000
internal const val RECEIPT_QUERY_MS = 10_000

// Keep the raw socket for cancellation because TLS close can block.
internal class SendAttempt(val transport: Socket, private val cancelProvider: (() -> Unit)? = null) {
    @Volatile private var stopped = false
    private var source: InputStream? = null
    @Volatile var digestStarted = false
        private set
    var receipt: String? = null
        private set

    @Volatile var lastProgress = -1L
    @Volatile var waitingForApproval = false
    @Volatile var finalizing = false
    var channelTimeoutMs = 0
    val stallTimeoutMs get() = when {
        finalizing -> FINALIZE_TIMEOUT
        waitingForApproval -> FILE_OFFER_MS + APPROVAL_GRACE_MS
        else -> TRANSFER_STALL_MILLIS.toInt()
    }
    fun stalled(now: Long): Boolean {
        if (lastProgress < 0) lastProgress = now
        return now - lastProgress >= stallTimeoutMs
    }

    fun checkRunning() {
        if (stopped) throw InterruptedIOException("Send cancelled")
    }

    @Synchronized fun attach(input: InputStream) {
        checkRunning()
        source = input
    }

    @Synchronized fun beginDigest() {
        checkRunning()
        digestStarted = true
    }

    @Synchronized fun confirmed(name: String) {
        checkRunning()
        receipt = name
    }

    @Synchronized fun abort() {
        if (stopped) return
        stopped = true
        val input = source
        thread(name = "flitkin-cancel") {
            runCatching { transport.setSoLinger(true, 0) }
            transport.closeQuietly()
            runCatching { cancelProvider?.invoke() }
            input?.closeQuietly()
        }
    }
}
