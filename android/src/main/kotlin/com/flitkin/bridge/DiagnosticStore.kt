package com.flitkin.bridge

import java.io.File
import java.io.IOException
import java.io.OutputStream
import java.nio.ByteBuffer
import java.nio.channels.Channels
import java.nio.channels.FileChannel
import java.nio.file.FileAlreadyExistsException
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.Path
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import java.nio.file.StandardOpenOption.*
import java.nio.file.attribute.PosixFilePermissions
import java.time.Instant
import org.json.JSONObject

// Crash reports cannot wait behind the normal writer.
internal class DiagnosticStore(private val parent: () -> File) {
    companion object {
        const val DIRECTORY = "diagnostics-v1"
        const val CRASH = "last-crash.jsonl"
        const val LIMIT = 256 * 1024
        const val LINE_LIMIT = 4096
        const val GENERATIONS = 3
        private val directoryMode = PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------"))
        private val fileMode = PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------"))
        private fun name(index: Int) = "android-$index.jsonl"
    }

    private fun root(): Path {
        val dir = parent().toPath().resolve(DIRECTORY)
        if (!Files.exists(dir, NOFOLLOW_LINKS)) {
            try { Files.createDirectory(dir, directoryMode) }
            catch (_: FileAlreadyExistsException) { /* The crash writer can create it first. */ }
        }
        if (!Files.isDirectory(dir, NOFOLLOW_LINKS)) throw IOException()
        return dir
    }

    private fun encoded(record: DiagnosticRecord): ByteArray {
        val json = record.json().toString()
        val line = (json + "\n").encodeToByteArray()
        if (line.size > LINE_LIMIT || DiagnosticRecord.forExport(json, record.time) == null) throw IOException()
        return line
    }

    private fun FileChannel.writeLine(data: ByteArray) {
        val buf = ByteBuffer.wrap(data)
        while (buf.hasRemaining()) if (write(buf) == 0) throw IOException()
    }

    fun append(record: DiagnosticRecord) = appendBatch(listOf(record), null)

    @Synchronized fun appendBatch(records: List<DiagnosticRecord>, environment: DiagnosticEnvironment?): Int {
        var invalid = 0
        val lines = records.mapNotNull { record ->
            try { record to encoded(record) } catch (_: IOException) { invalid++; null }
        }
        if (lines.isEmpty()) return invalid
        val dir = root()
        val file = dir.resolve(name(0))
        var fresh = !Files.exists(file, NOFOLLOW_LINKS)
        if (!fresh) {
            if (!Files.isRegularFile(file, NOFOLLOW_LINKS)) throw IOException()
            val size = Files.size(file)
            if (size > LIMIT) {
                Files.delete(file)
                fresh = true
            } else if (size > LIMIT - lines.sumOf { it.second.size }) {
                for (n in GENERATIONS - 1 downTo 1) {
                    val from = dir.resolve(name(n - 1))
                    if (Files.isRegularFile(from, NOFOLLOW_LINKS)) Files.move(from, dir.resolve(name(n)), REPLACE_EXISTING)
                }
                fresh = true
            }
        }
        FileChannel.open(file, setOf(CREATE, WRITE, APPEND, NOFOLLOW_LINKS), fileMode).use { channel ->
            lines.forEachIndexed { index, (record, line) ->
                if (index == 0 && fresh && environment != null && record.environment == null)
                    channel.writeLine(encoded(record.copy(environment = environment)))
                else channel.writeLine(line)
            }
        }
        return invalid
    }

    fun crash(record: DiagnosticRecord) {
        val data = encoded(record)
        val file = root().resolve(CRASH)
        Files.deleteIfExists(file)
        FileChannel.open(file, setOf(CREATE_NEW, WRITE, NOFOLLOW_LINKS), fileMode).use {
            it.writeLine(data)
            it.force(true)
        }
    }

    @Synchronized private fun readers(rotated: () -> Unit, skipped: () -> Unit): List<Pair<FileChannel, Long>> {
        val dir = root()
        val result = mutableListOf<Pair<FileChannel, Long>>()
        for (name in (GENERATIONS - 1 downTo 0).map(::name) + CRASH) {
            val file = dir.resolve(name)
            if (Files.notExists(file, NOFOLLOW_LINKS)) continue
            try {
                if (!Files.isRegularFile(file, NOFOLLOW_LINKS)) throw IOException()
                val channel = FileChannel.open(file, READ, NOFOLLOW_LINKS)
                try {
                    val length = channel.size()
                    val max = if (name == CRASH) LINE_LIMIT else LIMIT
                    if (length !in 1..max.toLong()) throw IOException()
                    result += channel to length
                    if (name != name(0) && name != CRASH) rotated()
                } catch (e: IOException) {
                    channel.close()
                    throw e
                }
            } catch (_: IOException) { skipped() }
        }
        return result
    }

    fun exportTo(output: OutputStream, now: Long = System.currentTimeMillis(), currentSession: Int = 0): Map<String, Long> {
        var skipped = 0L
        var invalid = 0L
        var oldest = now
        var exported = 0L
        val history = mutableMapOf<Int, JSONObject>()
        val snapshots = mutableMapOf<Int, JSONObject>()
        var rotated = false
        val readers = readers({ rotated = true }, { skipped++ })
        try {
            val writer = output.bufferedWriter(Charsets.UTF_8)
            for ((channel, length) in readers) {
                val source = Channels.newInputStream(channel).buffered()
                val line = ByteArray(LINE_LIMIT)
                var used = 0
                for (i in 0 until length.toInt()) {
                    val next = try { source.read() } catch (_: IOException) { -1 }
                    if (next == -1) { skipped++; break }
                    if (next == 10) {
                        var expired = false
                        val row = if (used !in 1 until LINE_LIMIT) null else
                            DiagnosticRecord.parse(line.decodeToString(0, used), now) { old ->
                                expired = true
                                old.optJSONObject("Environment")?.let { snapshots[old.getInt("Session")] = it }
                            }
                        if (row != null) {
                            val session = row.getInt("Session")
                            if (session != currentSession) row.optJSONObject("Health")?.let { history[session] = it }
                            val env = snapshots.remove(session)
                            if (env != null && !row.has("Environment")) row.put("Environment", env)
                            oldest = minOf(oldest, Instant.parse(row.getString("UTC")).toEpochMilli())
                            writer.write(row.toString())
                            writer.newLine()
                            exported++
                        } else if (!expired) invalid++
                        used = 0
                    } else if (used < LINE_LIMIT) line[used++] = next.toByte()
                }
                if (used != 0) invalid++
            }
            if (exported == 0L) throw IOException()
            writer.flush()
            val summary = mutableMapOf("InvalidLines" to invalid, "SkippedFiles" to skipped, "Exported" to exported,
                "CoverageHours" to (now - oldest) / 3_600_000L, "Rotated" to if (rotated) 1L else 0L)
            for (key in listOf("QueueDropped", "WriteFailures", "RateLimited", "InvalidRecords"))
                summary[key] = history.values.sumOf { it.optLong(key) }
            return summary
        } finally {
            readers.forEach { runCatching { it.first.close() } }
        }
    }
}
