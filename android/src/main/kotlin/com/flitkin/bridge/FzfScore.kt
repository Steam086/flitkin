package com.flitkin.bridge

// Ported from junegunn/fzf v0.75.0 src/algo/algo.go (MIT, see assets/fzf-license.txt).
private enum class Kind { SPACE, OTHER, DELIMITER, LOWER, UPPER, LETTER, NUMBER }

private fun kind(c: Int) = when {
    Character.isSpaceChar(c) || c in 9..13 || c == 0x85 -> Kind.SPACE
    c < 128 && c.toChar() in "/,:;|" -> Kind.DELIMITER
    else -> when (Character.getType(c).toByte()) {
        Character.LOWERCASE_LETTER -> Kind.LOWER
        Character.UPPERCASE_LETTER -> Kind.UPPER
        Character.DECIMAL_DIGIT_NUMBER, Character.LETTER_NUMBER, Character.OTHER_NUMBER -> Kind.NUMBER
        else -> if (Character.isLetter(c)) Kind.LETTER else Kind.OTHER
    }
}

private fun bonus(prev: Kind, cur: Kind) = when {
    cur == Kind.SPACE || prev == Kind.SPACE -> 10
    prev == Kind.DELIMITER -> 9
    prev == Kind.OTHER -> 8
    prev == Kind.LOWER && cur == Kind.UPPER || prev != Kind.NUMBER && cur == Kind.NUMBER -> 7
    cur == Kind.OTHER || cur == Kind.DELIMITER -> 8
    else -> 0
}

internal class FzfScratch {
    var first = IntArray(0)
    var bonuses = IntArray(0)
    var scores = IntArray(0)
    var runs = IntArray(0)
    fun reserve(n: Int, m: Int) {
        if (first.size < m) first = IntArray(m)
        if (scores.size < n) {
            bonuses = IntArray(n)
            scores = IntArray(n)
            runs = IntArray(n)
        }
    }
}

internal fun fzfScore(text: IntArray, pattern: IntArray, positions: IntArray? = null,
                      scratch: FzfScratch = FzfScratch()): Int? {
    if (pattern.isEmpty() || pattern.size > text.size) return null
    scratch.reserve(text.size, pattern.size)
    val first = scratch.first
    var matched = 0
    for (i in text.indices) if (text[i] == pattern[matched]) {
        first[matched++] = i
        if (matched == pattern.size) break
    }
    if (matched != pattern.size) return null
    var prev = Kind.SPACE
    val bonuses = scratch.bonuses
    for (i in text.indices) {
        val cur = kind(text[i])
        bonuses[i] = bonus(prev, cur)
        prev = cur
    }
    if (text.size.toLong() * pattern.size > 16 * 1024 || pattern.size > 1000)
        return greedyScore(text, pattern, first[pattern.lastIndex], bonuses, positions)

    val scores = scratch.scores
    val runs = scratch.runs
    val history = positions?.let { IntArray(pattern.size * text.size) }
    val lengths = positions?.let { IntArray(pattern.size * text.size) }
    var best = 0
    var column = 0
    for (row in pattern.indices) {
        var gap = false
        var left = 0
        var diagonal = scores.getOrElse(first[row] - 1) { 0 }
        var run = runs.getOrElse(first[row] - 1) { 0 }
        for (i in first[row] until text.size) {
            val skip = left - if (gap) 1 else 3
            var hit = 0
            var length = 0
            if (text[i] == pattern[row]) {
                var b = bonuses[i]
                if (row == 0) {
                    hit = 16 + 2 * b
                    length = 1
                    if (pattern.size == 1 && b >= 8) {
                        positions?.set(0, i)
                        return hit
                    }
                } else {
                    hit = diagonal + 16
                    length = run + 1
                    if (run > 0) {
                        val start = bonuses[i - run]
                        if (b >= 8 && b > start) length = 1 else b = maxOf(b, 4, start)
                    }
                    if (hit + b < skip) {
                        b = bonuses[i]
                        length = 0
                    }
                    hit += b
                }
            }
            diagonal = scores[i]
            run = runs[i]
            gap = if (row == 0) hit == 0 else hit < skip
            left = if (row == 0 && hit > 0) hit else maxOf(hit, skip, 0)
            scores[i] = left
            runs[i] = length
            if (history != null && lengths != null) {
                history[row * text.size + i] = left
                lengths[row * text.size + i] = length
            }
            if (row == pattern.lastIndex && left > best) {
                best = left
                column = i
            }
        }
    }
    if (positions != null && history != null && lengths != null) {
        var row = pattern.lastIndex
        var preferMatch = true
        while (row >= 0) {
            val at = row * text.size + column
            val diagonal = if (row > 0 && column >= first[row]) history[at - text.size - 1] else 0
            val left = if (column > first[row]) history[at - 1] else 0
            val value = history[at]
            val take = value > diagonal && (value > left || value == left && preferMatch)
            preferMatch = lengths[at] > 1 || row < pattern.lastIndex && column < text.lastIndex &&
                column + 1 >= first[row + 1] && lengths[at + text.size + 1] > 0
            if (take) positions[row--] = column
            column--
        }
    }
    return best
}

private fun greedyScore(text: IntArray, pattern: IntArray, end: Int, bonuses: IntArray, positions: IntArray?): Int {
    var p = pattern.lastIndex
    var start = end
    while (true) {
        if (text[start] == pattern[p] && --p < 0) break
        start--
    }
    p = 0
    var score = 0
    var gap = false
    var initial = 0
    for (i in start..end) {
        if (text[i] == pattern[p]) {
            positions?.set(p, i)
            val b = bonuses[i]
            if (gap || p == 0 || b >= 8 && b > initial) initial = b
            score += 16 + when {
                p == 0 -> 2 * b
                gap -> b
                else -> maxOf(b, initial, 4)
            }
            gap = false
            p++
        } else {
            score -= if (gap) 1 else 3
            gap = true
        }
    }
    return score
}
