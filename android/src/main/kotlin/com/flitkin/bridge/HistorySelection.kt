package com.flitkin.bridge

import androidx.compose.runtime.*

internal class HistorySelection {
    private val checked = mutableStateSetOf<TransferRecord>()
    private var range by mutableStateOf<HistoryRange?>(null)
    private val excluded = mutableStateSetOf<Long>()
    private var generation: Long? = null
    val size get() = checked.size + (range?.count ?: 0) - excluded.size
    private fun inRange(file: TransferRecord) = range?.let { file.id <= it.lastId } == true
    operator fun contains(file: TransferRecord) = if (inRange(file)) file.id !in excluded else file in checked

    fun toggle(file: TransferRecord) {
        if (inRange(file)) {
            if (!excluded.remove(file.id)) excluded.add(file.id)
        } else if (!checked.remove(file)) checked.add(file)
        if (size == 0) clear()
    }

    fun toggleAll(files: List<TransferRecord>, all: HistoryRange? = null) {
        if (all == null || (range == null && all.count <= files.size)) {
            if (checked.containsAll(files)) clear() else checked.addAll(files)
        } else {
            val alreadySelected = size == all.count
            clear()
            if (!alreadySelected) range = all
        }
    }

    fun refresh(files: List<TransferRecord>, all: HistoryRange? = null) {
        if (all != null) {
            if (generation != null && generation != all.generation) clear()
            generation = all.generation
            if (all.count > files.size) return
        }
        if (checked.isNotEmpty()) checked.retainAll(files.toSet())
    }

    fun snapshot() = checked.toList()
    val mayContainReceived get() = range?.let { it.query.direction != 1 } == true || checked.any { !it.sent }
    val mayContainMedia get() = range?.let { it.query.direction != 1 } == true || checked.any { it.canSaveToGallery }
    fun freeze() = HistoryBatch(snapshot(), range, excluded.toSet())
    fun clear() {
        checked.clear()
        excluded.clear()
        range = null
    }
}
