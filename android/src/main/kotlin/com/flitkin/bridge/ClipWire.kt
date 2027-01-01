package com.flitkin.bridge

import java.io.DataInputStream
import java.io.DataOutputStream
import java.security.MessageDigest

internal object ClipWire {
    const val CHANNEL = 0x43
    const val STATE = 1
    const val PROBE = 2
    const val MANUAL = 3
    const val NOTIFY = 4
    const val REPLY = 5
    const val SELECTED = 6
    const val DIRECT = 7
    const val FETCH = 8
    const val DATA = 9
    const val ACK = 10
    const val MISS = 11
    const val TEXT = 1
    const val IMAGE = 2
    const val PRIVATE = 4
    const val UTF8 = 1
    const val PNG = 2 // 3 and 4 are reserved for WebP and AVIF.
    const val AUTO = 16
    const val ACTIVE = 32
    const val LIMIT = 5 shl 20
    const val INLINE = 64 shl 10
    const val TTL = 120_000L
    const val RETAIN = 600_000L
    const val LEASE = 75_000L

    fun encoding(type: Int) = when (type and PRIVATE.inv()) {
        TEXT -> UTF8
        IMAGE -> PNG
        else -> 0
    }

    fun digest(data: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(data)
    fun valid(type: Int, data: ByteArray): Boolean {
        if (data.size !in 1..LIMIT) return false
        return when (type and 3) {
            TEXT -> runCatching { data.decodeToString(throwOnInvalidSequence = true).let {
                it.isNotBlank() && '\u0000' !in it
            } }.getOrDefault(false)
            IMAGE -> data.size >= 8 && data.copyOfRange(0, 8).contentEquals(
                byteArrayOf(-119, 80, 78, 71, 13, 10, 26, 10))
            else -> false
        }
    }

    fun read(input: DataInputStream, op: Int): ClipFrame {
        val type = input.readUnsignedByte()
        val encoding = input.readUnsignedByte()
        val f = ClipFrame(op, type, input.readLong(), input.readLong(),
            input.readLong(), input.readLong(), input.readInt(), ByteArray(32).also(input::readFully), encoding = encoding)
        val n = input.readInt()
        require(f.validLength(n))
        if (n == 0) return f
        val data = ByteArray(n).also(input::readFully)
        require(valid(f.type, data) && digest(data).contentEquals(f.hash))
        return f.copy(data = data)
    }
}

internal fun Int.shares(type: Int) = this and type and 3 != 0
internal fun Int.receives(type: Int) = (this shr 2).shares(type)

internal data class ClipFrame(
    val op: Int, val type: Int = 0, val id: Long = 0, val epoch: Long = 0, val seq: Long = 0,
    val age: Long = 0, val size: Int = 0, val hash: ByteArray = ByteArray(32), val data: ByteArray? = null,
    val encoding: Int = if (op in ClipWire.NOTIFY..ClipWire.DATA) ClipWire.encoding(type) else 0
) {
    val privateOffer get() = type and ClipWire.PRIVATE != 0
    val lifetime get() = if (privateOffer) 300_000L else ClipWire.RETAIN
    fun matches(other: ClipFrame) = epoch == other.epoch && seq == other.seq && type == other.type &&
        encoding == other.encoding && size == other.size && hash.contentEquals(other.hash)
    fun validLength(n: Int): Boolean = with(ClipWire) {
        if (op !in STATE..MISS) return false
        if (op <= MANUAL || op >= ACK) return n == 0 && encoding == 0
        if (epoch == 0L || seq == 0L || size !in 1..LIMIT || age !in 0 until lifetime ||
            encoding == 0 || encoding != ClipWire.encoding(type)) return false
        if (op <= DIRECT && (op == DIRECT) != privateOffer) return false
        if (op == DATA) n == size
        else n == 0 || (op == NOTIFY || op == REPLY) && type == TEXT && n == size && n < INLINE
    }
    fun write(out: DataOutputStream) {
        require(validLength(data?.size ?: 0))
        out.writeByte(op)
        out.writeByte(type)
        out.writeByte(encoding)
        out.writeLong(id)
        out.writeLong(epoch)
        out.writeLong(seq)
        out.writeLong(age)
        out.writeInt(size)
        out.write(hash)
        out.writeInt(data?.size ?: 0)
        data?.let(out::write)
        out.flush()
    }
}

internal class ClipCandidate(val pin: String, val frame: ClipFrame, val born: Long, val canWrite: Boolean)

internal class ClipLedger {
    private val seen = mutableMapOf<String, Pair<Long, Long>>()
    private var latest = Long.MIN_VALUE
    fun forget(pin: String) { seen.remove(pin) }
    fun observe(at: Long) { latest = maxOf(latest, at) }

    fun choose(items: Collection<ClipCandidate>, now: Long, manual: Boolean): ClipCandidate? {
        val valid = items.filter { c ->
            val f = c.frame
            val cursor = seen[c.pin]
            val age = now - c.born
            age in 0 until f.lifetime && f.seq != 0L && (manual || age < ClipWire.TTL &&
                (cursor == null || cursor.first != f.epoch || java.lang.Long.compareUnsigned(f.seq, cursor.second) > 0))
        }
        val newest = valid.maxOfOrNull { it.born } ?: return null
        for (c in valid) {
            val f = c.frame
            val old = seen[c.pin]
            if (old == null || old.first != f.epoch || java.lang.Long.compareUnsigned(f.seq, old.second) > 0)
                seen[c.pin] = f.epoch to f.seq
        }
        val winner = valid.filter { (manual || it.born > latest) && newest - it.born < 100 }
            .minWithOrNull(compareBy<ClipCandidate> { it.pin }.thenByDescending { it.frame.seq }) ?: return null
        observe(newest)
        return winner
    }
}

internal fun clipboardParts(text: String): List<String> = buildList {
    var start = 0
    while (start < text.length) {
        var end = start
        var remaining = SYSTEM_TEXT_LIMIT
        while (end < text.length) {
            val point = text.codePointAt(end)
            remaining -= when {
                point <= 0x7f -> 1
                point <= 0x7ff -> 2
                point <= 0xffff -> 3
                else -> 4
            }
            if (remaining < 0) break
            end += Character.charCount(point)
        }
        if (end < text.length && text[end - 1] == '\r' && text[end] == '\n') end--
        add(text.substring(start, end))
        start = end
    }
}
