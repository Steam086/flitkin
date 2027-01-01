package com.flitkin.bridge

import android.app.ActivityManager
import android.app.Application
import android.app.ApplicationExitInfo
import java.io.IOException
import java.io.OutputStream
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.CountDownLatch
import java.util.concurrent.RejectedExecutionException
import java.util.concurrent.ThreadLocalRandom
import java.util.concurrent.ThreadPoolExecutor
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

internal class DiagnosticRecorder(
    private val store: DiagnosticStore,
    private val clock: () -> Long = { System.nanoTime() }
) {
    private val queue = ThreadPoolExecutor(0, 1, 3, TimeUnit.SECONDS, ArrayBlockingQueue(128)) { work ->
        Thread(work, "flitkin-diagnostics").apply { isDaemon = true }
    }
    private val dropped = AtomicLong()
    private val writeFailures = AtomicLong()
    private val rateLimited = AtomicLong()
    private val invalidRecords = AtomicLong()
    private val sequence = AtomicLong()
    private val peers = mutableMapOf<String, Int>()
    @Synchronized private fun peerRef(pin: String?): Int = when {
        pin.isNullOrEmpty() || pin.length > 128 -> 0
        else -> peers[pin] ?: if (peers.size >= 512) 0 else (peers.size + 1).also { peers[pin] = it }
    }
    private val session = ThreadLocalRandom.current().nextInt(1, Int.MAX_VALUE)
    private val tasks = AtomicInteger()
    private val crashing = AtomicBoolean()
    @Volatile private var environment = DiagnosticEnvironment("unknown", false, false, false, false, false)

    private data class Window(var start: Long, var events: Int = 0, var skipped: Long = 0)
    private data class Key(val event: LogEvent, val level: LogLevel, val status: LogStatus, val stage: LanStage?, val family: Int,
                           val cause: List<String>?, val reason: String?, val systemCode: Int?)
    private val windows = mutableMapOf<Key, Window>()

    @Synchronized private fun sample(key: Key): Long? {
        val now = clock()
        val window = windows.getOrPut(key) {
            if (windows.size >= 512) windows.remove(windows.keys.first())
            Window(now)
        }
        if (now - window.start >= 15_000_000_000L) {
            window.start = now
            window.events = 0
        }
        if (window.events >= 3) {
            window.skipped++
            rateLimited.incrementAndGet()
            return null
        }
        window.events++
        return window.skipped.also { window.skipped = 0 }
    }

    private fun enqueue(work: () -> Unit): Boolean = try {
        queue.execute {
            try { work() }
            catch (_: Exception) { writeFailures.incrementAndGet() }
        }
        true
    } catch (_: RejectedExecutionException) {
        dropped.incrementAndGet()
        false
    }

    private fun previousExit(app: Application) {
        val exit = try {
            app.getSystemService(ActivityManager::class.java).getHistoricalProcessExitReasons(app.packageName, 0, 1).firstOrNull()
        } catch (e: RuntimeException) {
            log(LogEvent.PREVIOUS_EXIT, LogLevel.WARN, LogStatus.WARNING, e)
            return
        } ?: return
        if (System.currentTimeMillis() - exit.timestamp !in 0..TimeUnit.DAYS.toMillis(7)) return
        val reason = when (exit.reason) {
            ApplicationExitInfo.REASON_LOW_MEMORY -> "low_memory"
            ApplicationExitInfo.REASON_ANR -> "anr"
            ApplicationExitInfo.REASON_CRASH_NATIVE -> "native_crash"
            ApplicationExitInfo.REASON_CRASH -> "crash"
            ApplicationExitInfo.REASON_EXCESSIVE_RESOURCE_USAGE -> "excessive_resources"
            ApplicationExitInfo.REASON_INITIALIZATION_FAILURE -> "initialization_failure"
            else -> return
        }
        store.append(DiagnosticRecord(session, LogEvent.PREVIOUS_EXIT, LogLevel.WARN, LogStatus.WARNING,
            reason = reason, seq = sequence.incrementAndGet()))
    }

    fun initial(app: Application, language: String) {
        enqueue {
            var failure: Exception? = null
            environment = try {
                val prefs = app.startup
                DiagnosticEnvironment(language, prefs.getBoolean("auto", true), prefs.getBoolean("enhanced", false),
                    prefs.getBoolean(MAINTAIN_PHONES, false), prefs.getString("mode", null) == RunMode.TEMPORARY.name,
                    prefs.getBoolean(BLE_ENABLED, true))
            } catch (e: Exception) {
                failure = e
                environment.copy(language = language)
            }
            val problem = failure
            store.append(DiagnosticRecord(session, LogEvent.START, LogLevel.INFO, LogStatus.START, environment = environment, seq = sequence.incrementAndGet()))
            previousExit(app)
            if (problem != null) log(LogEvent.INITIALIZE, LogLevel.WARN, LogStatus.FAILED, problem)
        }
    }

    fun language(language: String) {
        enqueue {
            environment = environment.copy(language = language)
            store.append(DiagnosticRecord(session, LogEvent.LANGUAGE, LogLevel.INFO, LogStatus.OK, environment = environment, seq = sequence.incrementAndGet()))
        }
    }

    private fun counters() = mapOf("WriteFailures" to writeFailures.get(), "RateLimited" to rateLimited.get(),
        "QueueDropped" to dropped.get(), "InvalidRecords" to invalidRecords.get())

    private var reported = counters()

    // Only combine adjacent append operations, never cross a snapshot/export barrier.
    private inner class Append(val record: DiagnosticRecord) : Runnable {
        override fun run() {
            val batch = mutableListOf(record.copy(seq = sequence.incrementAndGet()))
            while (batch.size < 16 && queue.queue.peek() is Append) {
                batch += (queue.queue.remove() as Append).record.copy(seq = sequence.incrementAndGet())
            }
            val health = counters()
            if (reported != health) batch[batch.lastIndex] = batch.last().copy(health = health)
            try {
                val invalid = store.appendBatch(batch, environment)
                if (invalid == 0) reported = health
                invalidRecords.addAndGet(invalid.toLong())
            } catch (_: Exception) { writeFailures.addAndGet(batch.size.toLong()) }
        }
    }

    fun log(event: LogEvent, level: LogLevel, status: LogStatus, error: Throwable? = null, task: Int = 0,
            count: Int = 0, bytes: Long = 0, elapsed: Long = 0, stage: LanStage? = null,
            family: Int = 0, attempt: Int = 0, attempts: Int? = null, reason: String? = null,
            published: Boolean? = null, systemCode: Int? = null, timeoutMs: Int = 0, peerRef: Int = 0,
            terminal: Boolean = false) {
        val lan = event == LogEvent.LAN_ATTEMPT || event == LogEvent.RECONNECT || event == LogEvent.SCAN
        val pending = queue.queue.size
        if ((pending >= 96 && (lan || !terminal && level == LogLevel.INFO)) || pending >= 112 && !terminal && level == LogLevel.WARN) {
            dropped.incrementAndGet()
            return
        }
        val codes = error?.let(LogFault::codes)
        val skipped = if (terminal || task != 0 && (lan || status == LogStatus.START)) 0L
            else sample(Key(event, level, status, stage, family, codes, reason, systemCode)) ?: return
        val record = DiagnosticRecord(session, event, level, status, task = task, count = count, bytes = bytes,
            elapsed = elapsed, fault = error?.let { LogFault.from(it, codes = checkNotNull(codes)) }, stage = stage, family = family,
            attempt = attempt, attempts = attempts, reason = reason, published = published, systemCode = systemCode,
            timeoutMs = timeoutMs, peerRef = peerRef, suppressed = skipped)
        try { queue.execute(Append(record)) }
        catch (_: RejectedExecutionException) { dropped.incrementAndGet() }
    }

    fun begin(event: LogEvent, count: Int = 0, stage: LanStage? = null, peer: String? = null,
              startNanos: Long? = null): DiagnosticTask {
        val id = tasks.incrementAndGet()
        val ref = peerRef(peer)
        log(event, LogLevel.INFO, LogStatus.START, task = id, count = count, stage = stage, peerRef = ref)
        return DiagnosticTask(this, event, id, startNanos ?: clock(), ref)
    }

    fun elapsed(start: Long) = (clock() - start) / 1_000_000

    fun crash(error: Throwable) {
        if (!crashing.compareAndSet(false, true)) return
        try {
            store.crash(DiagnosticRecord(session, LogEvent.CRASH, LogLevel.ERROR, LogStatus.FAILED,
                fault = LogFault.from(error, fatal = true), environment = environment, seq = sequence.incrementAndGet()))
        } finally {
            crashing.set(false)
        }
    }

    fun exportTo(output: OutputStream): Boolean {
        val ready = CountDownLatch(1)
        if (!enqueue { ready.countDown() } || !ready.await(2, TimeUnit.SECONDS)) throw IOException()
        val health = store.exportTo(output, currentSession = session).toMutableMap()
        for ((key, value) in counters()) health[key] = (health[key] ?: 0L) + value
        val partial = listOf("InvalidRecords", "WriteFailures", "QueueDropped", "InvalidLines", "SkippedFiles").any { health.getValue(it) > 0 }
        val summary = DiagnosticRecord(session, LogEvent.HEALTH, if (partial) LogLevel.WARN else LogLevel.INFO,
            if (partial) LogStatus.PARTIAL else LogStatus.OK, environment = environment, health = health,
            seq = sequence.incrementAndGet())
        val line = DiagnosticRecord.forExport(summary.json().toString(), summary.time) ?: throw IOException()
        output.write((line + "\n").encodeToByteArray())
        output.flush()
        return partial
    }

    fun stop() { queue.shutdown() }
}

internal class DiagnosticTask(
    private val recorder: DiagnosticRecorder, private val event: LogEvent, val id: Int, private val start: Long, val peerRef: Int = 0
) {
    fun finish(error: Throwable? = null, failed: Boolean = error != null, cancelled: Boolean = false,
               count: Int = 0, bytes: Long = 0, stage: LanStage? = null, attempts: Int? = null,
               reason: String? = null, published: Boolean? = null, timeoutMs: Int = 0) {
        val outcome = when ((error as? OfferDeclined)?.code) {
            TIMED_OUT -> "approval_timeout"
            RECEIVER_BUSY -> "receiver_busy"
            DECLINED -> "declined"
            else -> reason
        }
        val status = when {
            cancelled || reason == "skipped" || error?.boundedCauses()?.any { it is java.util.concurrent.CancellationException } == true -> LogStatus.CANCELLED
            reason == "expired" -> LogStatus.EXPIRED
            reason == "declined" -> LogStatus.DENIED
            error is OfferDeclined || error is SecurityException -> LogStatus.DENIED
            failed -> LogStatus.FAILED
            else -> LogStatus.OK
        }
        val level = when {
            status == LogStatus.DENIED && outcome != "declined" -> LogLevel.WARN
            status != LogStatus.FAILED -> LogLevel.INFO
            event == LogEvent.PROBE || event == LogEvent.SCAN || event == LogEvent.RECONNECT -> LogLevel.WARN
            else -> LogLevel.ERROR
        }
        recorder.log(event, level, status, error, id, count, bytes, recorder.elapsed(start), stage, attempts = attempts,
            reason = outcome, published = published, timeoutMs = timeoutMs, peerRef = peerRef, terminal = true)
    }

    fun checkpoint(stage: LanStage, count: Int = 0, bytes: Long = 0) {
        recorder.log(event, LogLevel.INFO, LogStatus.OK, task = id, count = count, bytes = bytes,
            elapsed = recorder.elapsed(start), stage = stage, peerRef = peerRef)
    }

    fun candidate(index: Int, family: Int, stage: LanStage, error: Throwable?, elapsed: Long, cancelled: Boolean = false) {
        val status = when {
            cancelled -> LogStatus.CANCELLED
            error == null -> LogStatus.OK
            stage == LanStage.SELECT -> LogStatus.WARNING
            else -> LogStatus.FAILED
        }
        val level = if (cancelled || error == null) LogLevel.INFO else LogLevel.WARN
        recorder.log(LogEvent.LAN_ATTEMPT, level, status, error, id, elapsed = elapsed,
            stage = stage, family = family, attempt = index)
    }
}

internal class DiagnosticCrashHandler(
    val previous: Thread.UncaughtExceptionHandler, private val recorder: DiagnosticRecorder
) : Thread.UncaughtExceptionHandler {
    override fun uncaughtException(thread: Thread, error: Throwable) {
        try { recorder.crash(error) }
        catch (_: Throwable) { /* Preserve the original crash. */ }
        finally { previous.uncaughtException(thread, error) }
    }
}

internal object Diagnostics {
    @Volatile private var recorder: DiagnosticRecorder? = null

    fun install(app: Application) {
        val writer = DiagnosticRecorder(DiagnosticStore { app.noBackupFilesDir })
        recorder?.stop()
        recorder = writer
        val current = Thread.getDefaultUncaughtExceptionHandler() ?: return
        val previous = (current as? DiagnosticCrashHandler)?.previous ?: current
        Thread.setDefaultUncaughtExceptionHandler(DiagnosticCrashHandler(previous, writer))
    }

    fun ready(app: Application) = recorder?.initial(app, languageTag())
    private fun languageTag() = if (AppText.locale.language == "zh") "zh-CN" else "en"
    fun language() = recorder?.language(languageTag())
    fun serviceStarting() = recorder?.log(LogEvent.SERVICE_START, LogLevel.INFO, LogStatus.START)
    fun info(event: LogEvent) = recorder?.log(event, LogLevel.INFO, LogStatus.OK)
    fun preview(sample: PreviewSample, count: Int = 1, elapsed: Long = 0, status: LogStatus = LogStatus.OK) {
        recorder?.log(LogEvent.PREVIEW, LogLevel.INFO, status, count = count, elapsed = elapsed,
            reason = sample.name.lowercase())
    }

    fun bleReturn(ok: Boolean, error: Throwable? = null) {
        recorder?.log(LogEvent.DISCOVERY, if (ok) LogLevel.INFO else LogLevel.WARN,
            if (ok) LogStatus.OK else LogStatus.WARNING, error, stage = LanStage.BLE_RETURN)
    }

    fun wifi(previous: WifiLink?, next: WifiLink?, trigger: LanStage) {
        if (next == null) {
            note(LogEvent.SERVICE_NETWORK, trigger, "wifi_lost", level = LogLevel.INFO)
            return
        }
        val sameNetwork = previous != null && previous.network == next.network
        if (!sameNetwork || previous.local != next.local || previous.prefix != next.prefix) {
            note(LogEvent.SERVICE_NETWORK, trigger, "wifi_changed", level = LogLevel.INFO)
        }
        if (next.ipv6.isEmpty()) return
        val wasMissing = sameNetwork && previous.ipv6.isNotEmpty() && !previous.ipv6DefaultRoute
        if (!next.ipv6DefaultRoute && !wasMissing) {
            note(LogEvent.DISCOVERY, trigger, "ipv6_no_default_route")
        } else if (next.ipv6DefaultRoute && wasMissing) {
            note(LogEvent.DISCOVERY, trigger, "ipv6_route_restored", level = LogLevel.INFO)
        }
    }

    fun discovery(stage: LanStage, error: Throwable) {
        if (error is java.util.concurrent.CancellationException) return
        val status = if (error is SecurityException) LogStatus.DENIED else LogStatus.WARNING
        recorder?.log(LogEvent.DISCOVERY, LogLevel.WARN, status, error, stage = stage)
    }

    fun listener(family: Int, error: Exception? = null) {
        val status = if (error == null) LogStatus.OK else LogStatus.FAILED
        recorder?.log(LogEvent.SERVER, if (error == null) LogLevel.INFO else LogLevel.WARN, status,
            error, stage = LanStage.BIND, family = family)
    }

    fun warn(event: LogEvent, error: Throwable? = null) {
        val status = when {
            error is java.util.concurrent.CancellationException -> return
            error is SecurityException -> LogStatus.DENIED
            event == LogEvent.LAN_RETRY || event == LogEvent.TAIL_RETRY -> LogStatus.RETRY
            else -> LogStatus.WARNING
        }
        recorder?.log(event, LogLevel.WARN, status, error)
    }
    fun denied(event: LogEvent, error: Throwable? = null) = recorder?.log(event, LogLevel.WARN, LogStatus.DENIED, error)
    fun error(event: LogEvent, error: Throwable) = recorder?.log(event, LogLevel.ERROR, LogStatus.FAILED, error)
    fun begin(event: LogEvent, count: Int = 0, stage: LanStage? = null, peer: String? = null,
              startNanos: Long? = null) = recorder?.begin(event, count, stage, peer, startNanos)

    fun note(event: LogEvent, stage: LanStage, reason: String, error: Throwable? = null,
             task: DiagnosticTask? = null, systemCode: Int? = null, timeoutMs: Int = 0, level: LogLevel = LogLevel.WARN,
             published: Boolean? = null) {
        if (error is java.util.concurrent.CancellationException) return
        val status = when {
            reason == "retry" -> LogStatus.RETRY
            level == LogLevel.ERROR -> LogStatus.FAILED
            level == LogLevel.INFO -> LogStatus.OK
            else -> LogStatus.WARNING
        }
        recorder?.log(event, level, status, error, task?.id ?: 0, stage = stage, reason = reason,
            systemCode = systemCode, timeoutMs = timeoutMs, peerRef = task?.peerRef ?: 0, published = published)
    }

    fun inbound(ipv6: Boolean, stage: LanStage, status: LogStatus, error: Exception? = null) {
        val level = if (status == LogStatus.OK || status == LogStatus.CANCELLED) LogLevel.INFO else LogLevel.WARN
        recorder?.log(LogEvent.LAN_INBOUND, level, status, error, stage = stage, family = if (ipv6) 6 else 4)
    }

    inline fun <T> track(event: LogEvent, block: () -> T): T {
        val task = begin(event)
        return try {
            block().also { task?.finish() }
        } catch (error: Exception) {
            task?.finish(error)
            throw error
        }
    }

    fun exportTo(output: OutputStream) = checkNotNull(recorder).exportTo(output)
}
