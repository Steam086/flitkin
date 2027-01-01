package com.flitkin.bridge

import java.io.DataInputStream
import java.io.DataOutputStream
import java.io.IOException
import java.text.Normalizer

internal const val SORT_PREFIX = "FKS1"
internal const val SORTED_LIST = 8
internal const val DIRECTORY_LIMIT = 10_000
internal const val SORT_EXPIRED = 1
internal const val SORT_LIMIT = 2
internal class DirectoryUnavailable(val status: Int) : IOException()

internal enum class SortField(@param:androidx.annotation.StringRes private val labelId: Int, val code: Int) {
    NAME(R.string.name, 0), SIZE(R.string.size, 1), MODIFIED(R.string.modified, 2);

    val label get() = tr(labelId)
}

internal data class FolderOrder(
    val field: SortField = SortField.NAME, val descending: Boolean = false, val foldersFirst: Boolean = true
) {
    val flags get() = field.code + (if (descending) 4 else 0) + (if (foldersFirst) 8 else 0)
    val label get() = tr(if (foldersFirst) R.string.sort_folders_first else R.string.sort_summary,
        field.label, tr(if (descending) R.string.descending else R.string.ascending))
}

internal data class SortedQuery(val order: FolderOrder, val token: String = "") {
    fun write(out: DataOutputStream, offset: Int) {
        validate(offset)
        out.writeByte(order.flags)
        out.writeByte(token.length)
        out.writeBytes(token)
    }

    private fun validate(offset: Int) {
        require(offset in 0 until DIRECTORY_LIMIT && offset % FOLDER_PAGE_SIZE == 0)
        require(token.isFolderHandle() || (offset == 0 && token.isEmpty()))
    }

    fun readPage(input: DataInputStream, route: String, offset: Int): FolderPage {
        when (val status = input.readUnsignedByte()) {
            SORT_LIMIT, SORT_EXPIRED -> throw DirectoryUnavailable(status)
            else -> require(status == 0)
        }
        val version = input.readToken()
        require(version.isFolderHandle() && (token.isEmpty() || version == token))
        val total = input.readInt()
        require(total in 0..DIRECTORY_LIMIT && (offset == 0 || offset < total))
        require(input.readUnsignedByte() == 2)
        val page = readFolderPage(input, route, sorted = true)
        require(page.items.size == minOf(total - offset, FOLDER_PAGE_SIZE))
        require(page.more == (offset + page.items.size < total))
        return page.copy(token = version, total = total)
    }

    companion object {
        fun read(input: DataInputStream, offset: Int): SortedQuery {
            val flags = input.readUnsignedByte()
            require(flags < 16 && (flags and 3) != 3)
            val field = SortField.entries.first { it.code == (flags and 3) }
            return SortedQuery(FolderOrder(field, flags and 4 != 0, flags and 8 != 0), input.readToken())
                .also { it.validate(offset) }
        }

        private fun DataInputStream.readToken(): String {
            val length = readUnsignedByte()
            require(length <= 64)
            return ByteArray(length).also(::readFully).decodeToString()
        }
    }
}

private fun compareNames(a: String, b: String, natural: Boolean): Int {
    var i = 0
    var j = 0
    while (i < a.length && j < b.length) {
        if (natural && a[i] in '0'..'9' && b[j] in '0'..'9') {
            val startA = i
            val startB = j
            while (i < a.length && a[i] == '0') i++
            while (j < b.length && b[j] == '0') j++
            val zeros = (i - startA) - (j - startB)
            var digit = 0
            while (i < a.length && a[i] in '0'..'9' && j < b.length && b[j] in '0'..'9') {
                if (digit == 0) digit = a[i] - b[j]
                i++
                j++
            }
            if (i < a.length && a[i] in '0'..'9') return 1
            if (j < b.length && b[j] in '0'..'9') return -1
            if (digit != 0) return digit
            if (zeros != 0) return zeros
        } else {
            val x = a.codePointAt(i)
            val y = b.codePointAt(j)
            val diff = if (natural) Character.toLowerCase(x) - Character.toLowerCase(y) else x - y
            if (diff != 0) return diff
            i += Character.charCount(x)
            j += Character.charCount(y)
        }
    }
    return (a.length - i) - (b.length - j)
}

internal class SortRow(val item: FolderItem, val source: String) {
    private val name = Normalizer.normalize(item.name, Normalizer.Form.NFC)

    fun compare(other: SortRow, order: FolderOrder): Int {
        val a = item
        val b = other.item
        if (order.foldersFirst && a.directory != b.directory) return if (a.directory) -1 else 1
        val primary = when (order.field) {
            SortField.NAME -> compareNames(name, other.name, true)
            SortField.SIZE -> {
                if (a.directory != b.directory) return if (a.directory) 1 else -1
                a.size.compareTo(b.size)
            }
            SortField.MODIFIED -> {
                if ((a.modified > 0) != (b.modified > 0)) return if (a.modified > 0) -1 else 1
                if (a.modified > 0) a.modified.compareTo(b.modified) else 0
            }
        }
        if (primary != 0) return if (order.descending) -primary else primary
        if (order.field != SortField.NAME) {
            val secondary = compareNames(name, other.name, true)
            if (secondary != 0) return secondary
        }
        val exact = compareNames(name, other.name, false)
        return if (exact != 0) exact else compareNames(source, other.source, false)
    }
}

internal fun FolderPage.sortedLocally(order: FolderOrder): FolderPage {
    require(!more && token.isEmpty())
    return copy(items = items.map { SortRow(it, it.name) }.sortedWith { a, b -> a.compare(b, order) }.map { it.item })
}
