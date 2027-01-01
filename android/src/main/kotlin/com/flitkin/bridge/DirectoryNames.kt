package com.flitkin.bridge

import android.content.ContentResolver
import android.net.Uri
import android.provider.DocumentsContract.Document
import java.io.IOException
import java.util.BitSet

private const val CACHE_ROWS = 4096
private const val CACHE_CHARS = 256 * 1024
private const val WINDOW = 10000

private class Choices(private val original: String, private val shared: Boolean) {
    private val extension = original.lastIndexOf('.').takeIf { it > 0 }
        ?.let { original.substring(it) }?.takeIf { !shared || it.encodeToByteArray().size <= 80 }.orEmpty()
    private val stem = original.removeSuffix(extension)
    private val folded = original.lowercase()
    private val suffixLength = extension.lowercase().length

    fun candidate(index: Int, deposit: Boolean = false): String {
        val suffix = when {
            deposit -> "-" + folderId().take(12)
            index == 0 -> ""
            else -> " ($index)"
        }
        var base = stem
        if (shared) {
            while ((base + suffix + extension).encodeToByteArray().size > MAX_FILE_NAME_BYTES)
                base = base.substring(0, base.offsetByCodePoints(base.length, -1))
        }
        return base + suffix + extension
    }

    fun validate(name: String) = if (shared) validFileName(name.encodeToByteArray()) else name

    fun firstUnused(existing: Set<String>, deposit: Boolean = false): String {
        for (index in 0 until if (shared) WINDOW else Int.MAX_VALUE) {
            val value = candidate(index, deposit)
            if (value.lowercase() !in existing) return validate(value)
        }
        throw IOException("Too many filename collisions")
    }

    fun match(value: String): Int {
        if (value == folded) return 0
        val end = value.length - suffixLength - 1
        if (end < 3 || value[end] != ')') return -1
        val start = value.lastIndexOf(" (", end)
        if (start < 0 || end - start !in 3..12) return -1
        val index = value.substring(start + 2, end).toIntOrNull() ?: return -1
        return if (index > 0 && candidate(index).lowercase() == value) index else -1
    }
}

internal fun uniqueName(name: String, existing: Set<String>) = Choices(name, false).firstUnused(existing)

internal fun folderFileName(name: String, existing: Set<String>, deposit: Boolean) =
    Choices(name, true).firstUnused(existing, deposit)

internal class DirectoryNames {
    private var directory: Uri? = null
    private var entries: MutableSet<String>? = null
    private var chars = 0

    fun published(name: String) = remember(name.lowercase())

    private fun remember(value: String) {
        val set = entries ?: return
        if (set.size == CACHE_ROWS || value.length > CACHE_CHARS - chars) {
            entries = null
        } else if (set.add(value)) chars += value.length
    }

    fun next(resolver: ContentResolver, children: Uri, name: String, shared: Boolean): String {
        val local = children.authority == "com.android.externalstorage.documents"
        return choose(children, name, shared, shared || local) { accept ->
            resolver.query(children, arrayOf(Document.COLUMN_DISPLAY_NAME), null, null, null)?.use { rows ->
                while (rows.moveToNext()) accept(rows.getString(0) ?: throw IOException("Missing document name"))
            } ?: throw IOException("Cannot list directory")
        }
    }

    internal fun choose(children: Uri, name: String, shared: Boolean, cache: Boolean,
                        scan: ((String) -> Unit) -> Unit): String {
        val choices = Choices(name, shared)
        if (cache && directory == children) entries?.let { return choices.firstUnused(it) }
        directory = null
        entries = if (cache) mutableSetOf() else null
        chars = 0
        val occupied = BitSet(WINDOW)
        for (base in 0 until Int.MAX_VALUE step WINDOW) {
            occupied.clear()
            scan { row ->
                val value = row.lowercase()
                remember(value)
                val offset = choices.match(value) - base
                if (offset in 0 until WINDOW) occupied.set(offset)
            }
            val free = occupied.nextClearBit(0)
            if (free < WINDOW && free <= Int.MAX_VALUE - base) {
                directory = children
                return choices.validate(choices.candidate(base + free))
            }
            if (shared) break
        }
        throw IOException("Too many filename collisions")
    }
}
