package com.flitkin.bridge

import java.io.DataInputStream
import java.io.DataOutputStream
import java.text.Normalizer

internal const val PROVIDER_SEARCH = 13

internal class ProviderQuery(val text: String, val refresh: Boolean) {
    fun write(output: DataOutputStream) {
        val raw = text.trim().removePrefix("?").trim().encodeToByteArray()
        require(raw.size in 1..SEARCH_QUERY_BYTES)
        output.writeBoolean(refresh)
        output.writeByte(raw.size)
        output.write(raw)
    }
}

internal class ProviderMatches(val query: String, val progress: ScanState, val results: SearchResults)

internal fun readProviderMatches(input: DataInputStream, query: String): ProviderMatches {
    val status = input.readUnsignedByte()
    val scanned = input.readInt()
    val total = input.readInt()
    val count = input.readUnsignedShort()
    require(status <= 1 && total in 0..scanned && count == minOf(total, SEARCH_RESULT_LIMIT))
    val seen = hashSetOf<String>()
    val rows = List(count) {
        val length = input.readUnsignedShort()
        require(length in 2..TREE_PATH_BYTES)
        val path = ByteArray(length).also(input::readFully).decodeToString(throwOnInvalidSequence = true)
        require(path.startsWith('/') && seen.add(path) && Normalizer.isNormalized(path, Normalizer.Form.NFC))
        val parts = path.substring(1).split('/')
        require(parts.size <= TREE_DEPTH + 1)
        parts.forEach { validFileName(it.encodeToByteArray()) }
        val size = input.readLong()
        require(size in -1L..MAX_FILE_BYTES)
        SearchName(path.substringBeforeLast('/'), parts.last(), size < 0, size, input.readLong())
    }
    val progress = ScanState(scanned = scanned, done = true, failure = if (status == 1) msg(R.string.scan_incomplete) else null)
    return ProviderMatches(query, progress, SearchResults(rows, total, query.searchPattern()))
}
