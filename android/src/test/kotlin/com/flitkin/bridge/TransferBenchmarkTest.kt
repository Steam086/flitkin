package com.flitkin.bridge

import java.io.*
import java.security.MessageDigest
import java.util.UUID
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assume.assumeTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder

class TransferBenchmarkTest {
    @get:Rule val files = TemporaryFolder()

    @Test fun streamFiles() {
        assumeTrue(System.getenv("FLITKIN_BENCH") == "1")
        val sink = DataOutputStream(OutputStream.nullOutputStream())
        for ((size, count) in listOf(4096 to 1000, (1 shl 20) to 100, (32 shl 20) to 4)) {
            val source = files.newFile()
            val wire = files.newFile()
            val dest = files.newFile()
            val hash = MessageDigest.getInstance("SHA-256")
            source.outputStream().use { out ->
                val buf = ByteArray(minOf(DISK_BLOCK, size)) { it.toByte() }
                repeat(size / buf.size) { out.write(buf); hash.update(buf) }
            }
            val digest = hash.digest()
            val response = ByteArrayOutputStream()
            val large = size >= RESUME_MIN
            DataOutputStream(response).use {
                it.writeByte(1)
                if (large) it.writeLong(0)
                sendReceipt(it, digest, "bench.bin")
            }
            val ack = response.toByteArray()
            val id = UUID.randomUUID()
            val items = List(count) { FileMetadata("bench.bin", size.toLong()) }
            val start = System.nanoTime()
            wire.outputStream().buffered().use { stream ->
                val output = DataOutputStream(stream)
                repeat(count) { i ->
                    source.inputStream().use { data ->
                        assertEquals("bench.bin", sendDocument(DataInputStream(ack.inputStream()), output, data,
                            "bench.bin", size.toLong(), manifest = Manifest(id, count, i, items),
                            extended = true, resume = large) {})
                    }
                }
            }
            val sent = System.nanoTime()
            DataInputStream(wire.inputStream().buffered()).use { input ->
                repeat(count) { i ->
                    val offer = readManifest(input, sink, firstKind = input.offerKind())
                    assertEquals(i, offer.index)
                    input.token()
                    assertArrayEquals(digest, readPayload(input, sink, size.toLong(), dest.outputStream(), large) {})
                }
                assertEquals(-1, input.read())
            }
            val end = System.nanoTime()
            println("FlitKin JVM $count x $size B: encode ${(sent - start) / 1_000_000} ms, decode ${(end - sent) / 1_000_000} ms")
            assertEquals(size.toLong(), dest.length())
            wire.delete()
        }
    }
}
