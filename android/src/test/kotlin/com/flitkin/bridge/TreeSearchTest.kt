package com.flitkin.bridge

import android.icu.lang.UCharacter
import java.io.*
import java.security.MessageDigest
import java.text.Normalizer
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class TreeSearchTest {
    @Test fun goReference() {
        var seed = 71
        fun next(n: Int): Int {
            seed = seed * 1664525 + 1013904223
            return (seed ushr 8) % n
        }
        val digest = MessageDigest.getInstance("SHA-256")
        fun fold(data: IntArray): IntArray {
            val name = Normalizer.normalize(String(data, 0, data.size), Normalizer.Form.NFC)
            return UCharacter.foldCase(name, true).codePoints().toArray()
        }
        val scratch = FzfScratch()
        repeat(6000) { i ->
            val alphabet = (if (i % 2 == 0) "ab年报ß💡É年11_-中文" else "aababc-_ 123").codePoints().toArray()
            var text = IntArray(1 + next(55)) { alphabet[next(alphabet.size)] }
            var pattern = IntArray(1 + next(7)) { text[next(text.size)] }
            if (i % 3 == 0) pattern = text.copyOf(minOf(text.size, pattern.size))
            if (i % 100 == 0) {
                text = "ab".repeat(100).codePoints().toArray()
                pattern = "ba".repeat(45).codePoints().toArray()
            }
            val q = fold(pattern)
            val chars = fold(text)
            val positions = IntArray(q.size)
            val score = fzfScore(chars, q, positions, scratch)
            assertEquals(score, fzfScore(chars, q, scratch = scratch))
            val line = if (score == null) "-\n" else "$score [${positions.joinToString(" ")}]\n"
            digest.update(line.encodeToByteArray())
        }
        assertEquals("2ff20f1c6a7d4e9bae4d5239d0af4316bb92a379333d02252065b03658c56a2f",
            digest.digest().joinToString("") { "%02x".format(it) })
    }

    @Test fun highlights() = runBlocking {
        for ((name, q, expected) in listOf(Triple("Maße", "ss", "ß"), Triple("💡e\u0301", "💡É", "💡e\u0301"),
            Triple("年度报告.pdf", "年报", "年报"), Triple("FlitKin.apk", "fkapk", "FKapk"))) {
            val item = SearchName("/$name", false)
            val hits = rankNames(listOf(item), q)
            assertEquals(expected, item.highlights(hits.pattern).joinToString("") { name.substring(it) })
        }
    }

    @Test fun wireAndScale() = runBlocking {
        val sizes = mutableListOf(1000, 10000, 50000, 100000)
        if (System.getenv("FLITKIN_SEARCH_LARGE") == "1") sizes.add(500000)
        for (size in sizes) {
            val index = NameIndex()
            val runtime = Runtime.getRuntime()
            fun heap() = runtime.totalMemory() - runtime.freeMemory()
            System.gc()
            val base = heap()
            var peak = base
            val pipe = PipedInputStream(64 * 1024)
            val output = DataOutputStream(PipedOutputStream(pipe))
            val start = System.nanoTime()
            val sender = launch(Dispatchers.IO) {
                output.use {
                    val frames = TreeFrames(output) {}
                    for (i in 1..size) {
                        val name = if (i == size) "年报.pdf" else "Project-${i.toString().padStart(6, '0')}-年度报告💡.pdf"
                        frames.add(0, FolderItem("", name, 0, 0))
                    }
                    frames.finish(true)
                }
            }
            var first = 0L
            readTree(DataInputStream(pipe), STREAM_TREE, {}) {
                index.append(it)
                if (first == 0L) {
                    assertTrue(runBlocking { rankNames(it, "年报").total > 0 })
                    first = System.nanoTime() - start
                }
                peak = maxOf(peak, heap())
            }
            sender.join()
            index.finish()
            val cold = System.nanoTime() - start
            val state = index.state.value
            assertEquals(size, state.scanned)
            System.gc()
            val live = heap() - base
            suspend fun rank(q: String): SearchResults {
                val rank = NameRanking(q)
                repeat(state.blocks) { rank.append(index.block(it)) }
                return rank.result()
            }
            suspend fun bench(q: String) = List(5) {
                val t = System.nanoTime()
                rank(q)
                (System.nanoTime() - t) / 1e6
            }.sorted()[2]
            val hits = rank("年报")
            assertEquals(size, hits.total)
            assertEquals("年报.pdf", hits.rows.first().name)
            assertEquals(256, hits.rows.size)
            for (i in listOf(2049, 10001, 65536, 499999).filter { it < size }) {
                val q = i.toString().padStart(6, '0')
                assertTrue(rank(q).rows.single().name.contains(q))
            }
            println("rows=$size firstMs=${first/1e6} coldMs=${cold/1e6} bytes=${output.size()} " +
                "liveMiB=${live/1048576.0} peakMiB=${(peak-base)/1048576.0} rareMs=${bench("999999")} allMs=${bench("年报")}")
        }
    }

    @Test fun narrowerQueriesScoreAllPriorHitsAndNewRowsOnly() = runBlocking {
        val index = NameIndex()
        var reads = 0
        val rows = List(300) { SearchName("/a$it", false) } +
            List(300) { SearchName("/b$it", false) } + SearchName("/a---z", false)
        index.append(object : AbstractList<SearchName>() {
            override val size = rows.size
            override fun get(index: Int) = rows[index].also { reads++ }
        })
        suspend fun match(query: String): SearchResults {
            reads = 0
            lateinit var result: SearchResults
            launch(start = CoroutineStart.UNDISPATCHED) {
                index.match(query) { _, hits -> result = hits }
            }.cancelAndJoin()
            return result
        }
        val first = match("A")
        assertEquals(301, first.total)
        assertFalse(rows.last() in first.rows)
        val more = listOf(SearchName("/az", false), SearchName("/é", false))
        index.append(more)
        index.finish()
        val next = match("?az")
        assertEquals(301, reads)
        assertEquals(2, next.total)
        assertEquals(listOf(more.first(), rows.last()), next.rows)
        for (query in listOf("a", "b", "e", "e\u0301", "", "a", "a2", "a29", "az")) {
            val expected = rankNames(rows + more, query)
            val actual = match(query)
            assertEquals(query, expected.total, actual.total)
            assertEquals(query, expected.rows, actual.rows)
            assertArrayEquals(expected.pattern, actual.pattern)
        }
    }

    @Test fun cancelledPrefixLeavesUnseenRowsEligible() = runBlocking {
        val index = NameIndex()
        val rows = listOf("skip", "also", "az", "after-z").map { SearchName("/$it", false) }
        val reads = mutableListOf<Int>()
        val prefix = launch(start = CoroutineStart.LAZY) {
            index.match("a") { _, _ -> fail("cancelled query was published") }
        }
        index.append(object : AbstractList<SearchName>() {
            override val size = rows.size
            override fun get(index: Int): SearchName {
                reads.add(index)
                if (index == 1 && prefix.isActive) prefix.cancel()
                return rows[index]
            }
        })
        index.finish()
        reads.clear()
        prefix.join()
        assertTrue(prefix.isCancelled)
        assertEquals(listOf(0, 1), reads)
        reads.clear()
        val expected = rankNames(rows, "az")
        launch(start = CoroutineStart.UNDISPATCHED) {
            index.match("az") { _, actual -> assertEquals(expected.rows, actual.rows) }
        }.cancelAndJoin()
        assertEquals(listOf(1, 2, 3), reads)
    }

    @Test fun changingQueriesDoesNotOwnProducer() = runBlocking {
        val release = CompletableDeferred<Unit>()
        var requests = 0
        val search = FolderSearch("grant", "LAN", stream = { sink, accepted ->
            accepted(STREAM_TREE)
            requests++
            sink(listOf(SearchName("/年度报告", false)))
            release.await()
            sink(listOf(SearchName("/新年度报告", false)))
            FolderPage("LAN", treeOp = STREAM_TREE)
        }, verify = {}) { _, _ -> error("no pagination") }
        lateinit var index: NameIndex
        val job = launch(start = CoroutineStart.UNDISPATCHED) { search.build { index = it } }
        for (q in listOf("年", "年度", "", "年度报", "年度报告")) {
            val subscriber = launch(start = CoroutineStart.UNDISPATCHED) {
                index.match(q) { state, hits ->
                    assertFalse(state.done)
                    assertEquals(if (q.isEmpty()) 0 else 1, hits.total)
                }
            }
            subscriber.cancelAndJoin()
            assertTrue(job.isActive)
        }
        release.complete(Unit)
        job.join()
        assertEquals(2, search.search("年报") {}.total)
        assertEquals(1, requests)
    }

    @Test fun earlyHitUsesNegotiatedLookupBeforeEndOfScan() = runBlocking {
        val search = FolderSearch("grant", "LAN", stream = { sink, accepted ->
            accepted(STREAM_TREE)
            sink(listOf(SearchName("/资料", true)))
            awaitCancellation()
        }, find = { id, name ->
            assertEquals("grant", id)
            FolderPage("LAN", listOf(FolderItem("fresh", name, -1, 0)))
        }) { _, _ -> error("early hit forced pagination") }
        lateinit var index: NameIndex
        val producer = launch(start = CoroutineStart.UNDISPATCHED) { search.build { index = it } }
        assertFalse(index.state.value.done)
        val row = index.block(0).single()
        producer.cancelAndJoin()
        assertEquals("fresh", search.locate(row, FolderOrder()).directories.single().id)
    }

    @Test fun incompleteAndDeniedAreNotSuccessfulSnapshots() = runBlocking {
        var checks = 0
        var requests = 0
        val search = FolderSearch("g", "LAN", stream = { sink, accepted ->
            accepted(STREAM_TREE)
            requests++
            sink(listOf(SearchName("/first", false)))
            throw IncompleteTree()
        }, verify = { if (++checks > 1) throw FolderError(UiMessage { "revoked" }) }) { _, _ -> error("unexpected downgrade") }
        lateinit var index: NameIndex
        search.build { index = it }
        assertNotNull(index.state.value.failure)
        assertEquals(1, index.state.value.scanned)
        assertTrue(runCatching { search.build {} }.exceptionOrNull() is FolderError)
        assertEquals(2, requests)
    }

    @Test fun legacyTreeAndInvalidParents() {
        fun wire(parent: Int): ByteArray {
            val data = ByteArrayOutputStream()
            DataOutputStream(data).use {
                it.writeByte(0)
                it.writeShort(2)
                for (i in 0..1) {
                    it.writeShort(if (i == 0) 0 else parent)
                    it.writeByte(1)
                    it.writeByte(97 + i)
                    it.writeLong(if (i == 0) -1 else 0)
                    it.writeLong(0)
                }
            }
            return data.toByteArray()
        }
        readTree(DataInputStream(wire(1).inputStream()), NAME_TREE, {}) { assertEquals("/a/b", it.last().path) }
        assertTrue(runCatching { readTree(DataInputStream(wire(2).inputStream()), NAME_TREE, {}) {} }.isFailure)
    }

    @Test fun rejectBadFrames() {
        for (data in listOf(byteArrayOf(0), byteArrayOf(-1, -1), byteArrayOf(100, 0),
            byteArrayOf(0, 2, 0, 0), byteArrayOf(0, 3, 0, 1, 1))) {
            assertTrue(runCatching { readTree(DataInputStream(data.inputStream()), STREAM_TREE, {}) {} }.isFailure)
        }
    }

    @Test fun tieOrdering() = runBlocking {
        val rows = List(4096) { n ->
            val parent = listOf("💡", "资料", "\ue001", "a", "a-")[n % 5]
            val name = listOf("年度报告", "年报", "年报表", "上半年报表", "年 报", "报告", "年报💡", "💡年度报告")[(n * 79 + n / 11) % 8]
            SearchName("/$parent/$n/$name", false)
        }
        val hits = rankNames(rows, "年报")
        assertTrue(hits.more)
        assertEquals(256, hits.rows.size)
        val digest = MessageDigest.getInstance("SHA-256")
        hits.rows.forEach { digest.update((it.path + "\n").encodeToByteArray()) }
        assertEquals("3692686b7cca65059fedc3301553f138ba76ca5a274d20c522344a27ecf63d41",
            digest.digest().joinToString("") { "%02x".format(it) })
    }
}
