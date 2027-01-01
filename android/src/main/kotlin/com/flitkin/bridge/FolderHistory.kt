package com.flitkin.bridge

import androidx.compose.runtime.*

// The path includes unvisited ancestors. Only descendants of the result belong to Back.
internal class FolderHistory<P, S : BrowserSearch<*>>(externalDepth: Int = 0) {
    private class Frame<P, S>(val path: List<P>, val search: S, val previousDepth: Int)
    private val frames = mutableStateListOf<Frame<P, S>>()
    private var depth by mutableIntStateOf(externalDepth)
    val search get() = frames.lastOrNull()?.search
    val origin get() = frames.last().path
    val searching get() = depth == 0 && frames.isNotEmpty()
    val fromResult get() = depth > 0

    fun begin(path: List<P>, view: S) {
        search?.invalidate()
        frames.add(Frame(path, view, depth))
        depth = 0
    }

    fun exitSearch() {
        depth = frames.removeAt(frames.lastIndex).previousDepth
    }

    fun enter(size: Int) { depth = size }
    fun up(size: Int) { depth = minOf(depth, size) }
    fun atResult(size: Int) = depth > 0 && size == depth
    fun resume(): List<P> {
        depth = 0
        return origin
    }
}
