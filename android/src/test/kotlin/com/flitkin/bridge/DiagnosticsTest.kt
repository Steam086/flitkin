package com.flitkin.bridge

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.attribute.PosixFilePermissions
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "en-rUS")
class DiagnosticsTest {
    @get:Rule val temp = TemporaryFolder()
    private val secret = "do-not-log-this-test-token"
    private val app get() = ApplicationProvider.getApplicationContext<Application>()
    private val store = DiagnosticStore { temp.root }
    private val directory get() = File(temp.root, DiagnosticStore.DIRECTORY)
    private fun entry(at: Long = System.currentTimeMillis()) =
        DiagnosticRecord(1, LogEvent.LAN, LogLevel.INFO, LogStatus.OK, time = at)
    private fun read(writer: DiagnosticRecorder): List<JSONObject> {
        val out = ByteArrayOutputStream()
        writer.exportTo(out)
        val data = out.toString("UTF-8")
        assertFalse(data.contains(secret))
        return data.lines().filter { it.isNotEmpty() }.map(::JSONObject)
    }

    @Test fun mediaSamplesExportOnlyFixedOutcomesAndTimings() {
        val now = System.currentTimeMillis()
        val sample = DiagnosticRecord(1, LogEvent.PREVIEW, LogLevel.INFO, LogStatus.OK,
            time = now, count = 3, elapsed = 81, reason = "preview_batch")
        for (reason in listOf("thumbnail_batch", "preview_batch", "detail_batch", "thumbnail_hit", "preview_hit",
            "preview_pending", "preview_miss")) {
            val row = checkNotNull(DiagnosticRecord.parse(sample.copy(reason = reason).json().toString(), now))
            assertEquals(81, row.getInt("ElapsedMS"))
            assertEquals(3, row.getInt("Count"))
            assertEquals(reason, row.getString("Reason"))
        }
        assertNull(DiagnosticRecord.parse(sample.copy(reason = secret).json().toString(), now))
        assertNull(DiagnosticRecord.parse(sample.copy(event = LogEvent.SEND).json().toString(), now))
    }

    @Test fun reconnectKeepsAllFamiliesAndDoesNotPromoteOneFailureToRootCause() {
        val writer = DiagnosticRecorder(store)
        try {
            val task = writer.begin(LogEvent.RECONNECT, 8, LanStage.BLE)
            task.candidate(1, 4, LanStage.SELECT, SecurityException(secret), 0)
            repeat(5) { task.candidate(it + 1, 4, LanStage.TCP, java.net.SocketTimeoutException(secret), 3000) }
            task.candidate(6, 6, LanStage.TLS, javax.net.ssl.SSLHandshakeException(secret), 25)
            task.candidate(7, 6, LanStage.ACK, java.io.EOFException(secret), 100)
            task.candidate(8, 6, LanStage.TCP, IOException(secret), 200, cancelled = true)
            task.finish(failed = true, stage = LanStage.RACE, attempts = 8)
            val rows = read(writer).dropLast(1)
            assertEquals(11, rows.size)
            assertEquals(1, rows.map { it.getInt("Task") }.distinct().size)
            assertEquals("warning", rows[1].getString("Status"))
            assertEquals(1, rows[1].getInt("Attempt"))
            assertEquals(0, rows[1].getLong("ElapsedMS"))
            assertEquals("tcp", rows[6].getString("Stage"))
            assertEquals(4, rows[6].getInt("Family"))
            assertEquals("tls", rows[7].getString("Stage"))
            assertEquals(6, rows[7].getInt("Family"))
            assertEquals("ack", rows[8].getString("Stage"))
            assertEquals("cancelled", rows[9].getString("Status"))
            assertFalse(rows.last().has("Cause"))
            assertEquals(8, rows.last().getInt("Attempts"))
            assertEquals("failed", rows.last().getString("Status"))
            val now = System.currentTimeMillis()
            for ((key, value) in listOf("Family" to 5, "Stage" to secret, "Attempt" to 9, "Attempt" to "1")) {
                val bad = JSONObject(rows[1].toString()).put(key, value)
                assertNull(DiagnosticRecord.forExport(bad.toString(), now))
            }
        } finally { writer.stop() }
    }

    @Test fun discoveryErrorsDoNotHideAnotherStageOrListenerFamily() {
        val writer = DiagnosticRecorder(store)
        try {
            repeat(6) {
                writer.log(LogEvent.DISCOVERY, LogLevel.WARN, LogStatus.WARNING, IOException(secret),
                    stage = LanStage.UDP_SELECT)
                writer.log(LogEvent.SERVER, LogLevel.INFO, LogStatus.OK, stage = LanStage.BIND, family = 6)
            }
            writer.log(LogEvent.DISCOVERY, LogLevel.WARN, LogStatus.WARNING, IOException(secret),
                stage = LanStage.UDP_BIND)
            writer.log(LogEvent.SERVER, LogLevel.INFO, LogStatus.OK, stage = LanStage.BIND, family = 4)
            val rows = read(writer).dropLast(1)
            assertEquals(8, rows.size)
            assertEquals("udp_bind", rows[6].getString("Stage"))
            assertEquals(4, rows[7].getInt("Family"))
        } finally { writer.stop() }
    }

    @Test fun startupExportContainsOnlyTheAllowedEnvironment() {
        app.startup.edit().putString("private_test_value", secret).apply()
        Diagnostics.language()
        Diagnostics.warn(LogEvent.NOTIFICATION, IOException(secret))
        val out = ByteArrayOutputStream()
        Diagnostics.exportTo(out)
        val data = out.toString("UTF-8")
        assertFalse(data.contains(secret))
        assertFalse(data.contains("private_test_value"))
        val lines = data.lines().filter(String::isNotEmpty).map(::JSONObject)
        assertTrue(lines.any { it.getString("Event") == "os.notification" })
        val env = lines.last { it.getString("Event") == "config.language" }.getJSONObject("Environment")
        assertEquals("en", env.getString("Language"))
        assertEquals(BuildConfig.VERSION_NAME, env.getString("App"))
        assertEquals(35, env.getInt("SystemAPI"))
        assertTrue(env.has("Restore"))
    }

    @Test fun recordingIsNonBlockingBoundedAndKeepsCauseAndTask() {
        var elapsed = 0L
        val writer = DiagnosticRecorder(store) { elapsed }
        try {
            val error = PairFailure(PairProblem.TIMEOUT, IOException("content://$secret\nAuthorization: $secret"))
            val job = writer.begin(LogEvent.PAIR, 2)
            elapsed += 3_000_000
            job.finish(error, bytes = 7)
            repeat(5000) { writer.log(LogEvent.LAN_RETRY, LogLevel.WARN, LogStatus.RETRY, error) }
            elapsed += 16_000_000_000L
            writer.log(LogEvent.LAN_RETRY, LogLevel.WARN, LogStatus.RETRY, error)
            val rows = read(writer)
            val task = rows.filter { it.getString("Event") == "pair.join" }
            assertEquals(2, task.size)
            assertEquals(task.first().getInt("Task"), task.last().getInt("Task"))
            assertEquals("ERROR", task.last().getString("Level"))
            assertEquals(3L, task.last().getLong("ElapsedMS"))
            assertEquals(8L, task.last().getLong("SizeBucket"))
            assertFalse(task.last().has("Bytes"))
            assertTrue(task.last().getJSONArray("Cause").toString().contains("pair_TIMEOUT"))
            assertTrue(task.last().getJSONArray("Cause").toString().contains("IOException"))
            assertTrue(task.last().getJSONArray("Frames").length() > 0)
            val retries = rows.filter { it.getString("Event") == "lan.retry" }
            assertEquals(4, retries.size)
            assertEquals(4997L, retries.last().getLong("Suppressed"))
            assertFalse(directory.listFiles()!!.any { it.readText().contains(secret) })
        } finally { writer.stop() }
    }

    @Test fun blockedStorageDoesNotBlockCallersOrRetainAnUnboundedQueue() {
        val started = CountDownLatch(1)
        val proceed = CountDownLatch(1)
        val slow = DiagnosticStore {
            started.countDown()
            assertTrue(proceed.await(5, TimeUnit.SECONDS))
            temp.root
        }
        val recorder = DiagnosticRecorder(slow)
        try {
            recorder.log(LogEvent.START, LogLevel.INFO, LogStatus.START)
            assertTrue(started.await(2, TimeUnit.SECONDS))
            val finished = CountDownLatch(1)
            thread {
                repeat(1000) {
                    for (event in LogEvent.entries) recorder.log(event, LogLevel.INFO, LogStatus.OK)
                }
                recorder.log(LogEvent.SERVER, LogLevel.ERROR, LogStatus.FAILED, IOException(secret))
                finished.countDown()
            }
            assertTrue(finished.await(2, TimeUnit.SECONDS))
            proceed.countDown()
            val rows = read(recorder)
            assertTrue(rows.size <= 99)
            assertTrue(rows.any { it.getString("Level") == "ERROR" })
            assertTrue(rows.last().getJSONObject("Health").getLong("QueueDropped") > 0)
        } finally {
            proceed.countDown()
            recorder.stop()
        }
    }

    @Test fun fatalReportIsSynchronousAndAlwaysChainsThePreviousHandler() {
        val recorder = DiagnosticRecorder(store)
        val original = IllegalStateException("/private/$secret", IOException(secret))
        val owner = Thread.currentThread()
        var calls = 0
        val previous = Thread.UncaughtExceptionHandler { thread, error ->
            assertSame(owner, thread)
            assertSame(original, error)
            calls++
        }
        val crash = DiagnosticCrashHandler(previous, recorder)
        crash.uncaughtException(owner, original)
        val file = File(directory, DiagnosticStore.CRASH)
        assertTrue(file.isFile && file.length() <= DiagnosticStore.LINE_LIMIT)
        val line = file.readText()
        assertFalse(line.contains(secret))
        assertTrue(line.contains("DiagnosticsTest.kt:"))
        assertTrue(line.contains("Environment"))
        assertEquals("app.crash", JSONObject(line).getString("Event"))
        val failedStorage = DiagnosticRecorder(DiagnosticStore { throw IOException(secret) })
        DiagnosticCrashHandler(previous, failedStorage).uncaughtException(owner, original)
        assertEquals(2, calls)
        recorder.stop()
        failedStorage.stop()
    }

    @Test fun rotationKeepsAtMostThreePrivateLogsPlusACrashSlot() {
        val fault = LogFault(listOf("IOException"), List(16) { "DiagnosticRecord.kt:230:validateFilteredRecord" })
        repeat(1100) { store.append(entry().copy(task = it + 1, fault = fault)) }
        store.crash(entry().copy(event = LogEvent.CRASH))
        assertEquals(4, directory.listFiles()!!.size)
        for (file in directory.listFiles()!!) {
            assertTrue(file.length() in 1..DiagnosticStore.LIMIT.toLong())
            assertEquals("rw-------", PosixFilePermissions.toString(Files.getPosixFilePermissions(file.toPath())))
        }
        val out = ByteArrayOutputStream()
        store.exportTo(out)
        val tasks = out.toString("UTF-8").lines().filter(String::isNotEmpty).map { JSONObject(it).optInt("Task") }
        assertTrue(1100 in tasks)
        assertFalse(1 in tasks)
    }

    @Test fun exportDoesNotCopyLegacyMalformedInjectedOrExpiredRecords() {
        val now = System.currentTimeMillis()
        store.append(entry(now))
        store.append(entry(now - TimeUnit.DAYS.toMillis(8)).copy(bytes = 90))
        val bad = File(directory, "android-1.jsonl")
        bad.appendText(entry().json().put("Payload", secret).toString() + "\n")
        bad.appendText(entry().json().put("Event", secret).toString() + "\n")
        bad.appendText(entry().json().put("Bytes", secret).toString() + "\n")
        bad.appendText(entry().copy(fault = LogFault(listOf("IOException"), listOf("/$secret/X.kt:1:m"))).json().toString() + "\n")
        bad.appendText(secret.repeat(400) + "\n")
        val target = temp.newFile("legacy.txt")
        target.writeText(entry().copy(task = 99).json().toString() + "\n")
        Files.createSymbolicLink(File(directory, "android-2.jsonl").toPath(), target.toPath())
        File(directory, "old.txt").writeText(secret)
        val out = ByteArrayOutputStream()
        store.exportTo(out, now)
        val data = out.toString("UTF-8").trim()
        assertFalse(data.contains(secret))
        assertEquals(1, data.lines().size)
        assertFalse(JSONObject(data).has("Task"))
    }

    @Test fun releaseFramesKeepObfuscatedOwnersAndLinesWithoutSourcePaths() {
        val error = IOException(secret)
        error.stackTrace = arrayOf(
            StackTraceElement("rj1", "d", "SourceFile", 7),
            StackTraceElement("ym1", "a", null, 15),
            StackTraceElement("com.flitkin.bridge.Type", "method", "/$secret/Fake.kt", 3))
        assertEquals(listOf("rj1.kt:7:d", "ym1.kt:15:a"), LogFault.from(error).frames)
    }

    @Test fun aBrokenLogFileCannotDisableLaterRecording() {
        store.append(entry())
        val current = File(directory, "android-0.jsonl")
        current.writeBytes(ByteArray(DiagnosticStore.LIMIT + 1))
        store.append(entry().copy(task = 2))
        assertTrue(current.length() in 1..DiagnosticStore.LIMIT.toLong())
        val out = ByteArrayOutputStream()
        store.exportTo(out)
        assertEquals(2, JSONObject(out.toString("UTF-8")).getInt("Task"))
    }

    @Test fun malformedStackAndCyclicCausesStayBounded() {
        val a = IOException(secret)
        val b = IOException(secret)
        a.initCause(b)
        b.initCause(a)
        a.stackTrace = arrayOf(StackTraceElement("com.flitkin.bridge.Class", "method", "/$secret/Fake.kt", 4))
        val fault = LogFault.from(a)
        assertTrue(fault.causes.size <= 8)
        assertTrue(fault.frames.size <= 3)
        assertFalse(fault.toString().contains(secret))
    }

    @Test fun distinctCausesKeepTheirStructuredDetails() {
        assertEquals(listOf("v4_TIMEOUT", "v6_REFUSED", "vpn_restricted"),
            LogFault.from(PairRoutesFailed(PairProblem.TIMEOUT, PairProblem.REFUSED, true)).causes)
        assertEquals("source_changed", LogFault.from(SourceChanged()).causes.first())
        assertEquals("insufficient_space", LogFault.from(DownloadSpace(null)).causes.first())
        for (publishing in listOf(true, false)) {
            val error = SafInboxError(IOException(secret), publishing)
            assertEquals(if (publishing) "saf_publish_uncertain" else "saf_open_failed", LogFault.from(error).causes.first())
        }
        assertEquals("clipboard_busy", LogFault.from(ClipboardFailure(R.string.clipboard_image_busy)).causes.first())
        assertEquals("clipboard_invalid", LogFault.from(ClipboardFailure(R.string.clipboard_image_invalid)).causes.first())
        val writer = DiagnosticRecorder(store)
        try {
            repeat(5) { writer.log(LogEvent.SEND, LogLevel.ERROR, LogStatus.FAILED, SourceChanged()) }
            writer.log(LogEvent.SEND, LogLevel.ERROR, LogStatus.FAILED, DownloadSpace(null))
            val events = read(writer)
            assertTrue(events.any { it.optJSONArray("Cause")?.optString(0) == "insufficient_space" })
            assertEquals(2, events.last().getJSONObject("Health").getInt("RateLimited"))
        } finally { writer.stop() }
    }

    @Test fun reportsPendingWriteFailuresAndRejectsUntrustedFields() {
        var fail = true
        val writer = DiagnosticRecorder(DiagnosticStore { if (fail) throw IOException(secret) else temp.root })
        try {
            writer.log(LogEvent.SEND, LogLevel.ERROR, LogStatus.FAILED, IOException(secret))
            val stream = ByteArrayOutputStream()
            runCatching { writer.exportTo(stream) }
            fail = false
            writer.log(LogEvent.RECEIVE, LogLevel.INFO, LogStatus.OK)
            val last = read(writer).last()
            assertEquals("partial", last.getString("Status"))
            assertEquals(1, last.getJSONObject("Health").getInt("WriteFailures"))
            assertEquals(BuildConfig.VERSION_CODE, last.getJSONObject("Environment").getInt("VersionCode"))
            for (key in listOf("Reason", "Stage", "SystemCode", "Health", "TimeoutMS", "Published")) {
                assertNull(DiagnosticRecord.forExport(entry().json().put(key, secret).toString(), System.currentTimeMillis()))
            }
        } finally { writer.stop() }
    }

    @Test fun oldClipboardLengthsAreNotExportedAndOversizedLinesDoNotTruncateLaterErrors() {
        val writer = DiagnosticRecorder(store)
        try {
            store.append(entry())
            val current = File(directory, "android-0.jsonl")
            val old = entry().copy(event = LogEvent.CLIPBOARD).json().put("Schema", 1).put("Bytes", 12345)
            current.appendText("$old\n" + "x".repeat(5000) + "\n")
            writer.begin(LogEvent.SEND).finish(IOException(secret))
            val rows = read(writer)
            assertFalse(rows.first { it.getString("Event") == "transfer.clipboard" }.has("Bytes"))
            assertTrue(rows.any { it.getString("Event") == "transfer.send" && it.getString("Status") == "failed" })
            assertEquals(1, rows.last().getJSONObject("Health").getInt("InvalidLines"))
        } finally { writer.stop() }
    }

    @Test fun previousAnrKeepsOnlyExitCategoryOnImmediateExport() {
        val manager = app.getSystemService(android.app.ActivityManager::class.java)
        val exit = org.robolectric.shadows.ShadowActivityManager.ApplicationExitInfoBuilder.newBuilder()
            .setProcessName(app.packageName).setReason(android.app.ApplicationExitInfo.REASON_ANR)
            .setTimestamp(System.currentTimeMillis()).setDescription(secret).build()
        org.robolectric.Shadows.shadowOf(manager).addApplicationExitInfo(exit)
        val writer = DiagnosticRecorder(store)
        try {
            writer.initial(app, "en")
            val row = read(writer).single { it.getString("Event") == "app.previous_exit" }
            assertEquals("anr", row.getString("Reason"))
        } finally { writer.stop() }
    }

    @Test fun previousSessionHealthAndSnapshotSurviveAnUpgrade() {
        val old = entry(System.currentTimeMillis() - TimeUnit.DAYS.toMillis(8))
            .copy(environment = DiagnosticEnvironment("zh-CN", false, true, false, false, false))
        store.append(old)
        store.append(entry().copy(health = mapOf("QueueDropped" to 4L)))
        val writer = DiagnosticRecorder(store)
        try {
            writer.initial(app, "en")
            val rows = read(writer)
            assertEquals("zh-CN", rows.first().getJSONObject("Environment").getString("Language"))
            assertEquals("en", rows.last().getJSONObject("Environment").getString("Language"))
            assertEquals("partial", rows.last().getString("Status"))
            assertEquals(4L, rows.last().getJSONObject("Health").getLong("QueueDropped"))
        } finally { writer.stop() }
    }

    @Test fun lanCongestionKeepsBusinessFailureAndInvalidRowsDoNotPoisonTheBatch() {
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        val writer = DiagnosticRecorder(DiagnosticStore {
            started.countDown()
            check(release.await(5, TimeUnit.SECONDS))
            temp.root
        })
        try {
            writer.log(LogEvent.START, LogLevel.INFO, LogStatus.START)
            assertTrue(started.await(2, TimeUnit.SECONDS))
            repeat(24) {
                val probe = writer.begin(LogEvent.RECONNECT, 8)
                repeat(8) { probe.candidate(it + 1, 4, LanStage.TCP, IOException(secret), 100) }
                probe.finish(failed = true, stage = LanStage.RACE, attempts = 8)
            }
            writer.log(LogEvent.SEND, LogLevel.ERROR, LogStatus.FAILED, reason = secret)
            writer.begin(LogEvent.SEND).finish(SourceChanged())
            release.countDown()
            val rows = read(writer)
            assertTrue(rows.any { it.optJSONArray("Cause")?.optString(0) == "source_changed" })
            assertEquals(1L, rows.last().getJSONObject("Health").getLong("InvalidRecords"))
            assertTrue(rows.last().getJSONObject("Health").getLong("QueueDropped") > 0)
        } finally { release.countDown(); writer.stop() }
    }

    @Test fun taskOutcomesSeparateDenialsFromTimeoutsAndProbeFailures() {
        val writer = DiagnosticRecorder(store)
        try {
            for (code in listOf(DECLINED, TIMED_OUT, RECEIVER_BUSY)) {
                writer.begin(LogEvent.SEND).finish(OfferDeclined(code), reason = "declined")
            }
            writer.begin(LogEvent.PROBE).finish(IOException(secret))
            writer.begin(LogEvent.DOWNLOAD).finish(SecurityException(secret))
            writer.begin(LogEvent.SEND).finish(IOException(secret, java.util.concurrent.CancellationException()))
            val results = read(writer).filter { it.has("Task") && it.getString("Status") != "begin" }
            assertEquals(listOf("declined", "approval_timeout", "receiver_busy"), results.take(3).map { it.getString("Reason") })
            assertEquals(listOf("INFO", "WARN", "WARN", "WARN", "WARN", "INFO"), results.map { it.getString("Level") })
            assertEquals(listOf("denied", "denied", "denied", "failed", "denied", "cancelled"), results.map { it.getString("Status") })
        } finally { writer.stop() }
    }

    @Test fun rotationRestoresEnvironmentAndRejectsFakeSizeBuckets() {
        store.append(entry())
        File(directory, "android-0.jsonl").appendBytes(ByteArray(DiagnosticStore.LIMIT - File(directory, "android-0.jsonl").length().toInt()))
        val writer = DiagnosticRecorder(store)
        try {
            writer.begin(LogEvent.SEND).finish(bytes = 741)
            val rows = read(writer)
            assertTrue(rows.first { it.has("Task") }.has("Environment"))
            assertTrue(rows.last().getJSONObject("Health").getBoolean("Rotated"))
            assertEquals(1024L, rows.last { it.has("Task") }.getLong("SizeBucket"))
            assertNull(DiagnosticRecord.forExport(entry().json().put("SizeBucket", 741).toString(), System.currentTimeMillis()))
        } finally { writer.stop() }
    }

    @Test fun startupAndQueuedEventsHaveAnOrderedSequenceEvenWhenStorageIsSlow() {
        val started = CountDownLatch(1)
        val release = CountDownLatch(1)
        val writer = DiagnosticRecorder(DiagnosticStore {
            started.countDown()
            check(release.await(5, TimeUnit.SECONDS))
            temp.root
        })
        try {
            writer.log(LogEvent.INITIALIZE, LogLevel.INFO, LogStatus.OK)
            assertTrue(started.await(2, TimeUnit.SECONDS))
            writer.initial(app, "en")
            writer.language("zh-CN")
            writer.begin(LogEvent.SEND).finish()
            release.countDown()
            val seq = read(writer).map { it.getLong("Seq") }
            assertEquals(seq.sorted().distinct(), seq)
        } finally { release.countDown(); writer.stop() }
    }
}
