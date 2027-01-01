package com.flitkin.bridge

import java.lang.management.ManagementFactory
import java.util.Locale
import java.util.concurrent.Executors
import java.util.concurrent.locks.LockSupport
import kotlin.math.ceil
import kotlinx.coroutines.*
import org.junit.Assume.assumeTrue
import org.junit.Test

class StreamSeekBenchmarkTest {
    private val movie = FolderItem("benchmark", "sample.mkv", 64L shl 30, 42)
    private val samples = (System.getenv("FLITKIN_SEEK_SAMPLES")?.toInt() ?: 100).coerceIn(1, 200)

    private fun List<Long>.ms(percent: Int): String {
        val index = ceil(size * percent / 100.0).toInt() - 1
        return String.format(Locale.ROOT, "%.4f", sorted()[index] / 1e6)
    }

    private val columns = "rtt_ms,mbps,n,p50_ms,p95_ms,p99_ms,max_ms,send_p95_ms,first_p95_ms,frame_p95_ms," +
        "unused_before_B,unused_after_B,hot_p95_ms,hits,hot_reads,scrub_p95_ms,scrub_B,goodput_Mbps," +
        "steady_Mbps,linear_requests,requests,peak_B,peak_ranges,arrays,full8"

    private fun profile(
        rtt: Int, mbps: Int, network: StreamNetwork = StreamNetwork(rtt, mbps), trials: Int = samples,
    ): String {
        val chunk = ByteArray(128 * 1024)
        val seek = mutableListOf<Long>()
        val first = mutableListOf<Long>()
        val complete = mutableListOf<Long>()
        val wait = mutableListOf<Long>()
        val hot = mutableListOf<Long>()
        val scrub = mutableListOf<Long>()
        var wastedBefore = 0L
        var wastedAfter = 0L
        var hits = 0
        var calls = 0
        var full = 0

        StreamBuffer(movie).use { stream ->
            StreamLink(stream, network).use { link ->
                fun read(at: Long, length: Int): Long {
                    check(stream.read(at, length, chunk) == length)
                    val done = System.nanoTime()
                    check(chunk.first() == (at % 251).toByte() && chunk[length - 1] == ((at + length - 1) % 251).toByte())
                    return done
                }
                val start = System.nanoTime()
                val blocks = if (mbps >= 100) 256 else 96
                var steady = start
                repeat(blocks) {
                    if (it == blocks / 2) steady = System.nanoTime()
                    read(it.toLong() * chunk.size, chunk.size)
                }
                val end = System.nanoTime()
                val goodput = 8000.0 * blocks * chunk.size / (end - start)
                val sustained = 4000.0 * blocks * chunk.size / (end - steady)
                val linear = link.frames.size
                repeat(trials) { sample ->
                    val base = (sample + 1L) shl 27
                    val reads = 12 + sample % 6
                    val target = base + (32L shl 30)
                    val count = link.frames.size
                    repeat(reads) { read(base + it.toLong() * chunk.size, chunk.size) }
                    LockSupport.parkNanos(8000L * STREAM_BLOCK / mbps / 8)
                    val before = System.nanoTime()
                    val returned = read(target, 32 * 1024)
                    val frames = link.frames.drop(count)
                    val goal = frames.first { it.contains(target) }
                    seek.add(returned - before)
                    wait.add(goal.sent - before)
                    first.add(goal.arrival((target - goal.offset).toInt()) - before)
                    complete.add(goal.end - before)
                    val old = frames.takeWhile { it !== goal }
                    val unused = old.sumOf { it.size.toLong() } - reads.toLong() * chunk.size
                    val remaining = old.sumOf { it.remaining(before).toLong() }
                    check(unused >= remaining)
                    wastedBefore += unused - remaining
                    wastedAfter += remaining
                    if (old.count { it.end > before } == 8) full++

                    val after = link.frames.size
                    repeat(10) {
                        val now = System.nanoTime()
                        hot.add(read(target + 19, 4096) - now)
                        calls++
                    }
                    hits += 10 - (link.frames.size - after)
                }
                val mark = link.frames.size
                repeat(trials) {
                    val at = (60L shl 30) + it * 3L * STREAM_BLOCK + 11
                    val before = System.nanoTime()
                    scrub.add(read(at, 1024) - before)
                }
                val frames = link.frames
                val scrubBytes = frames.drop(mark).sumOf { it.size.toLong() }
                return listOf(rtt, mbps, trials, seek.ms(50), seek.ms(95), seek.ms(99), seek.ms(100),
                    wait.ms(95), first.ms(95), complete.ms(95), wastedBefore / trials, wastedAfter / trials,
                    hot.ms(95), hits, calls, scrub.ms(95), scrubBytes, "%.3f".format(Locale.ROOT, goodput),
                    "%.3f".format(Locale.ROOT, sustained), linear, frames.size, link.peakBytes, link.peakRanges,
                    link.arrays, full).joinToString(",")
            }
        }
    }

    @Test fun seekWithImpairments() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val modes = listOf("control", "jitter", "storage", "blocked", "outage")
        val pool = Executors.newFixedThreadPool(modes.size)
        println("scenario,$columns")
        try {
            val runs = modes.map { mode ->
                pool.submit<String> {
                    val link = StreamNetwork(20, 50) { index, offset ->
                        when (mode) {
                            "jitter" -> StreamNetwork.Conditions(jitterMs = index * 7 % 9)
                            "storage" -> StreamNetwork.Conditions(storageMs = 15)
                            "blocked" -> StreamNetwork.Conditions(blockedMs = if (index % 4 == 0) 25 else 0)
                            "outage" -> StreamNetwork.Conditions(
                                outageMs = if (offset in (32L shl 30)..(59L shl 30)) 150 else 0)
                            else -> StreamNetwork.Conditions()
                        }
                    }
                    mode + "," + profile(20, 50, link, minOf(samples, 20))
                }
            }
            runs.forEach { println(it.get()) }
        } finally { pool.shutdownNow() }
    }

    @Test fun seekAndPlayback() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val profiles = listOf(1 to 500, 5 to 100, 20 to 50, 50 to 20, 100 to 10, 200 to 5, 100 to 100)
        val pool = Executors.newFixedThreadPool(profiles.size)
        val os = ManagementFactory.getOperatingSystemMXBean() as com.sun.management.OperatingSystemMXBean
        val cpu = os.processCpuTime
        val start = System.nanoTime()
        println(columns)
        try {
            val runs = profiles.map { (rtt, mbps) -> pool.submit<String> { profile(rtt, mbps) } }
            runs.forEach { println(it.get()) }
        } finally { pool.shutdownNow() }
        println("JVM incl. simulator: wall_ms=${(System.nanoTime() - start) / 1e6}, cpu_ms=${(os.processCpuTime - cpu) / 1e6}")
    }

    @Test fun suddenDropWithFullPipeline() = drop(100)

    @Test fun saturatedWindowAfterDrop() = drop(200)

    @Test fun stalledConnectionRecoversWithTheOriginalReadStillWaiting() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        runBlocking {
            val stream = StreamBuffer(movie)
            val issued = CompletableDeferred<Long>()
            val monitor = launch(Dispatchers.Default) { stream.watchStalls() }
            val offset = (5L shl 30) + 17
            val data = ByteArray(32 * 1024)
            val read = async(Dispatchers.IO) { stream.read(offset, data.size, data) }
            try {
                val paused = StreamNetwork(1, 500) { _, _ ->
                    issued.complete(System.nanoTime())
                    StreamNetwork.Conditions(outageMs = 60_000)
                }
                val interrupted = StreamLink(stream, paused).use { broken ->
                    val start = withTimeout(3000) { issued.await() }
                    withTimeout(10_000) { stream.awaitDemand() }
                    broken.awaitExit()
                    check(!read.isCompleted)
                    System.nanoTime() - start
                }
                StreamLink(stream, StreamNetwork(1, 500)).use { fresh ->
                    check(withTimeout(3000) { read.await() } == data.size)
                    check(data.indices.all { data[it] == ((offset + it) % 251).toByte() })
                    check(fresh.frames.single().contains(offset))
                    println("stall: disconnect_ms=${interrupted / 1e6} reconnects=1")
                }
            } finally {
                stream.close()
                withTimeout(3000) { monitor.cancelAndJoin() }
            }
        }
    }

    private fun drop(warmMbps: Int) {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val cut = 12 shl 20
        val target = 16L shl 30
        val data = ByteArray(128 * 1024)
        repeat(minOf(samples, 10)) {
            val network = StreamNetwork(100, warmMbps) { _, at ->
                StreamNetwork.Conditions(rate = if (at >= cut) 5 else warmMbps)
            }
            StreamBuffer(movie).use { stream ->
                StreamLink(stream, network).use { link ->
                    repeat(cut / data.size) { check(stream.read(it.toLong() * data.size, data.size, data) == data.size) }
                    LockSupport.parkNanos(5_000_000)
                    val before = System.nanoTime()
                    check(stream.read(target, 32 * 1024, data) == 32 * 1024)
                    val elapsed = System.nanoTime() - before
                    val frames = link.frames
                    val old = frames.filter { it.end > before && !it.contains(target) }
                    val send = frames.single { it.contains(target) }.sent - before
                    println("drop: warm=${warmMbps}Mbps pending=${old.size} old_B=${old.sumOf { it.remaining(before) }} " +
                        "send_ms=${send / 1e6} seek_ms=${elapsed / 1e6}")
                }
            }
        }
    }

    @Test fun revisitSeekPointsAfterPlayingMoreThanTheCacheHolds() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val chunk = ByteArray(128 * 1024)
        val timed = mutableListOf<Long>()
        val tail = movie.size - 4096L
        var hits = 0
        var fetched = 0L
        StreamBuffer(movie).use { stream ->
            StreamLink(stream, StreamNetwork(5, 100)).use { link ->
                fun read(at: Long, length: Int = 4096) {
                    check(stream.read(at, length, chunk) == length)
                    check(chunk.first() == (at % 251).toByte() && chunk[length - 1] == ((at + length - 1) % 251).toByte())
                }
                read(0)
                read(tail)
                repeat(minOf(samples, 20)) { i ->
                    val a = (i + 1L) shl 28
                    val b = a + (80L shl 20)
                    read(a)
                    repeat(192) { read(b + it.toLong() * chunk.size, chunk.size) }
                    for (at in listOf(b, a, b, 0L, tail, (32L shl 30) + (i.toLong() shl 20))) {
                        val mark = link.frames.size
                        val before = System.nanoTime()
                        read(at)
                        timed.add(System.nanoTime() - before)
                        val requests = link.frames.drop(mark).filter { it.contains(at) }
                        check(requests.size <= 1)
                        if (requests.isEmpty()) hits++ else fetched += requests.single().size
                    }
                }
                println("rewind: n=${timed.size} hits=$hits fetched_B=$fetched p50_ms=${timed.ms(50)} " +
                    "p95_ms=${timed.ms(95)} p99_ms=${timed.ms(99)} max_ms=${timed.ms(100)} arrays=${link.arrays}")
            }
        }
    }

    @Test fun repeatedCacheHits() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val os = ManagementFactory.getOperatingSystemMXBean() as com.sun.management.OperatingSystemMXBean
        val thread = ManagementFactory.getThreadMXBean() as com.sun.management.ThreadMXBean
        val data = ByteArray(4096)
        val times = LongArray(100_000)
        StreamBuffer(movie, 8).use { stream ->
            StreamLink(stream, StreamNetwork(1, 500)).use { link ->
                fun hot(i: Int) {
                    val offset = if (i % 2 == 0) 11L else (4L shl 30) + 19
                    check(stream.read(offset, data.size, data) == data.size && data[0] == (offset % 251).toByte())
                }
                repeat(10_000, ::hot)
                val start = os.processCpuTime
                val allocated = thread.currentThreadAllocatedBytes
                repeat(times.size) {
                    val before = System.nanoTime()
                    hot(it)
                    times[it] = System.nanoTime() - before
                }
                val bytes = thread.currentThreadAllocatedBytes - allocated
                val cpu = os.processCpuTime - start
                val ms = times.asList()
                check(link.frames.size == 2)
                println("hot: n=${times.size} p50=${ms.ms(50)} p95=${ms.ms(95)} p99=${ms.ms(99)} max=${ms.ms(100)} ms " +
                    "JVM_cpu_ms=${cpu / 1e6} reader_alloc_B=${bytes} requests=${link.frames.size}")
            }
        }
    }

    @Test fun initialDataAfterRepeatedJumps() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val chunk = ByteArray(128 * 1024)
        for (rate in listOf(10, 100)) {
            val seek = mutableListOf<Long>()
            val resume = mutableListOf<Long>()
            StreamBuffer(movie).use { stream ->
                StreamLink(stream, StreamNetwork(100, rate)).use { wire ->
                    repeat(minOf(samples, 20)) { i ->
                        val at = ((i + 1L) shl 29) + 11
                        val start = System.nanoTime()
                        repeat(8) { j ->
                            val offset = at + j.toLong() * chunk.size
                            check(stream.read(offset, chunk.size, chunk) == chunk.size)
                            check(chunk[0] == (offset % 251).toByte())
                            if (j == 0) seek.add(System.nanoTime() - start)
                        }
                        resume.add(System.nanoTime() - start)
                    }
                    println("restart: 100ms/${rate}Mbps n=${seek.size} 128KiB_p95_ms=${seek.ms(95)} " +
                        "1MiB_p50_ms=${resume.ms(50)} 1MiB_p95_ms=${resume.ms(95)} requests=${wire.frames.size}")
                }
            }
        }
    }

    @Test fun shortProxyReadsBetweenSeeks() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val patterns = listOf(
            intArrayOf(40, 52, 104, 128, 128),
            intArrayOf(48, 60, 120, 128, 128),
            intArrayOf(68, 128, 128, 128),
        )
        val chunk = ByteArray(128 * 1024)
        val first = mutableListOf<Long>()
        val burst = mutableListOf<Long>()
        var consumed = 0L
        StreamBuffer(movie).use { stream ->
            StreamLink(stream, StreamNetwork(5, 150)).use { wire ->
                repeat(samples) { i ->
                    var at = ((i + 1L) shl 28) + (i * 17L % 64) * 4096
                    val start = System.nanoTime()
                    val sizes = patterns[i % patterns.size]
                    sizes.forEachIndexed { j, kib ->
                        val n = kib * 1024
                        check(stream.read(at, n, chunk) == n)
                        check(chunk.first() == (at % 251).toByte() && chunk[n - 1] == ((at + n - 1) % 251).toByte())
                        if (j == 0) first.add(System.nanoTime() - start)
                        consumed += n
                        at += n
                        if (j != sizes.lastIndex) LockSupport.parkNanos(4_000_000L)
                    }
                    burst.add(System.nanoTime() - start)
                }
                val frames = wire.frames
                println("proxy bursts: 5ms/150Mbps n=$samples first_p50_ms=${first.ms(50)} " +
                    "first_p95_ms=${first.ms(95)} burst_p50_ms=${burst.ms(50)} burst_p95_ms=${burst.ms(95)} " +
                    "requests=${frames.size} excess_B=${frames.sumOf { it.size.toLong() } - consumed}")
            }
        }
    }

    @Test fun decoderBurstsAfterUnalignedSeeks() {
        assumeTrue(System.getenv("FLITKIN_SEEK_BENCH") == "1")
        val chunk = ByteArray(128 * 1024)
        val first = mutableListOf<Long>()
        val second = mutableListOf<Long>()
        val elapsed = mutableListOf<Long>()
        var consumed = 0L
        StreamBuffer(movie).use { stream ->
            StreamLink(stream, StreamNetwork(20, 100)).use { wire ->
                repeat(samples) { i ->
                    val start = System.nanoTime()
                    val base = ((i + 1L) shl 28) + (i * 7919L % STREAM_BLOCK) + 17
                    val reads = 4 + i * 17 % 45
                    repeat(reads) { j ->
                        val at = base + j.toLong() * chunk.size
                        check(stream.read(at, chunk.size, chunk) == chunk.size)
                        check(chunk.first() == (at % 251).toByte() &&
                            chunk.last() == ((at + chunk.size - 1) % 251).toByte())
                        consumed += chunk.size
                        if (j == 0) first.add(System.nanoTime() - start)
                        if (j == 1) second.add(System.nanoTime() - start)
                        if (j + 1 < reads) LockSupport.parkNanos(8_000_000L)
                    }
                    elapsed.add(System.nanoTime() - start)
                }
                val frames = wire.frames
                val scrub = 60L shl 30
                repeat(samples) { i ->
                    val at = scrub + i * 3L * STREAM_BLOCK + 11
                    check(stream.read(at, 4096, chunk) == 4096 && chunk[0] == (at % 251).toByte())
                }
                val probes = wire.frames.filter { it.offset >= scrub }
                check(probes.size == samples && probes.all { it.size == 16 * 1024 })
                println("decoder bursts: 20ms/100Mbps n=$samples first_p95_ms=${first.ms(95)} " +
                    "two_p95_ms=${second.ms(95)} burst_p50_ms=${elapsed.ms(50)} burst_p95_ms=${elapsed.ms(95)} " +
                    "requests=${frames.size} excess_B=${frames.sumOf { it.size.toLong() } - consumed} " +
                    "scrub_B=${probes.sumOf { it.size.toLong() }} peak_B=${wire.peakBytes}")
            }
        }
    }
}
