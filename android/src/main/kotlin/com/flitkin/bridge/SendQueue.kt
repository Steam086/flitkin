package com.flitkin.bridge

internal data class Delivery(
    val pin: String, val name: String, val total: Int, val confirmed: Int = 0, val outcome: UiMessage? = null
) {
    val message get() = outcome?.render()
}

internal data class PendingDelivery(val row: IncompleteSend, val files: List<FileMetadata>)

internal class SendQueue(private val original: SendBatch, targets: List<Computer>) {
    init {
        require(!original.clipboard && targets.isNotEmpty() && targets.first() == original.computer)
        require(targets.distinctBy { it.pin }.size == targets.size)
    }

    val id = original.id
    val files = original.files
    val reviewedDocuments = original.reviewed?.takeIf { files.all { it is SendSource.Document } }
    private val peers = targets.toMutableList()
    var deliveries = peers.map { peer ->
        val label = if (peers.count { it.name == peer.name } == 1) peer.name else {
            val shared = peers.maxOf { if (it == peer) 0 else it.pin.commonSuffixWith(peer.pin).length }
            "${peer.name} #${peer.pin.takeLast(maxOf(4, shared + 1))}"
        }
        Delivery(peer.pin, label, files.size)
    }
        private set
    val completed get() = deliveries.count { it.confirmed == files.size }
    val allDelivered get() = completed == peers.size
    private var position = 0
    private var retrying = false

    fun summary() = msg(if (!allDelivered && deliveries.any { it.confirmed > 0 }) R.string.partial_delivery
        else R.string.devices_delivered, completed, deliveries.size)

    fun incomplete(attempt: String): List<IncompleteSend> {
        val time = System.currentTimeMillis()
        return deliveries.filter { it.confirmed < it.total }.map { row ->
            val index = row.confirmed
            val name = original.reviewed?.get(index)?.name ?: when (val file = files[index]) {
                is TraySource -> file.item.name
                is SendSource.Text -> file.metadata.name
                is SendSource.Document -> ""
            }
            IncompleteSend(id, attempt, row.pin, row.name, name, row.confirmed, row.total,
                storeSendReason(row.outcome), time)
        }
    }

    fun canRetire(index: Int): Boolean {
        val fileIndex = deliveries[position].confirmed + index
        return deliveries.indices.all { it == position || deliveries[it].confirmed > fileIndex }
    }

    fun finish(job: SendBatch, result: UiMessage, failed: Boolean, stopAll: Boolean): SendBatch? {
        val target = deliveries[position]
        check(job.computer.pin == target.pin)
        val count = target.confirmed + job.index + if (failed) 0 else 1
        deliveries = deliveries.mapIndexed { i, row ->
            when {
                i == position -> row.copy(confirmed = count, outcome = job.summary(result, failed, row.confirmed))
                stopAll && row.outcome == null -> row.copy(outcome = msg(R.string.cancelled))
                else -> row
            }
        }
        if (stopAll || retrying || position == peers.lastIndex) return null
        position++
        return SendBatch(peers[position], files, id, reviewed = original.reviewed)
    }

    fun removeRecipient(pin: String) {
        val i = deliveries.indexOfFirst { it.pin == pin && it.confirmed < it.total && it.outcome != null }
        require(i >= 0)
        peers.removeAt(i)
        deliveries = deliveries.filterNot { it.pin == pin }
    }

    fun retry(peer: Computer): SendBatch {
        val i = deliveries.indexOfFirst { it.pin == peer.pin }
        require(i >= 0)
        val target = deliveries[i]
        require(target.outcome != null && target.confirmed < files.size)
        position = i
        retrying = true
        deliveries = deliveries.mapIndexed { j, row -> if (i == j) row.copy(outcome = null) else row }
        return SendBatch(peer, files.drop(target.confirmed),
            reviewed = original.reviewed?.drop(target.confirmed))
    }
}
