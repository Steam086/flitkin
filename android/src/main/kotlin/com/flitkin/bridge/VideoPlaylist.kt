package com.flitkin.bridge

import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.media.MediaPlayer

private val playlistPlayers = setOf("com.mxtech.videoplayer.ad", "com.mxtech.videoplayer.pro",
    "com.cxinventor.file.explorer")

internal fun Context.playlistTarget(view: Intent) =
    (view.component ?: view.resolveActivity(packageManager))?.takeIf { it.packageName in playlistPlayers }

internal fun FolderWindow.videoNeighbors(item: FolderItem): List<FolderItem> {
    if (item.videoType == null) return emptyList()
    if (localItems != null) {
        val index = localItems.indexOf(item)
        if (index < 0) return emptyList()
        return localItems.subList(maxOf(0, index - FOLDER_PAGE_SIZE), minOf(total, index + FOLDER_PAGE_SIZE + 1))
    }
    val batches = starts.associateWith { batch(it).orEmpty() }.toMutableMap()
    previewStrip?.takeIf { item in it.items }?.let { batches[it.start] = it.items }
    val start = batches.entries.firstOrNull { item in it.value }?.key ?: return emptyList()
    var first = start
    while (first - FOLDER_PAGE_SIZE in batches) first -= FOLDER_PAGE_SIZE
    return buildList {
        var offset = first
        while (true) {
            addAll(batches[offset] ?: break)
            offset += FOLDER_PAGE_SIZE
        }
    }
}

internal fun videoPlaylist(item: FolderItem, neighbors: List<FolderItem>): List<FolderItem> {
    if (neighbors.isEmpty() || item.videoType == null) return listOf(item)
    val videos = neighbors.filter { it.playableVideo }.distinctBy { it.id }
    val index = videos.indexOf(item)
    if (index < 0) return listOf(item)
    var first = index
    var last = index
    var budget = 192 * 1024
    while (last - first + 1 < FOLDER_PAGE_SIZE && (first > 0 || last < videos.lastIndex)) {
        val back = first > 0 && (last == videos.lastIndex || index - first < last - index)
        val name = videos[if (back) first - 1 else last + 1].name
        budget -= 1024 + 4 * Uri.encode(name).length + 2 * name.length
        if (budget < 0) break
        if (back) first-- else last++
    }
    return videos.subList(first, last + 1).toList()
}

internal class VideoSession(val queue: VideoQueue, override val item: FolderItem, val uri: Uri) : MovieSession {
    override val ended get() = queue.ended
    override val canAdvance get() = !ended.isCompleted && VideoPlayback.find(uri) === this
    override val saveChoice get() = queue.inlineChoice?.save == true
    override fun checkpoint(stage: LanStage) = queue.checkpoint(stage)
    override fun markStarted() = queue.markStarted()
    override fun bind(player: MediaPlayer) = openDataSource().also { source ->
        try { player.setDataSource(source) } catch (e: Exception) { source.close(); throw e }
    }
    val peer get() = queue.peer
    val video = item.videoType != null
    val mime = requireNotNull(item.externalType)
    fun acquire() = queue.acquire(this)
    fun openDataSource() = queue.openDataSource(this)
    fun trimMemory() = queue.trimMemory()
    override fun close() = queue.close()
}

internal fun Intent.setVideoPlaylist(entries: List<VideoSession>) {
    val clips = ClipData.newRawUri(entries.first().item.name, entries.first().uri)
    for (entry in entries.drop(1)) clips.addItem(ClipData.Item(entry.uri))
    clipData = clips
    putExtra("video_list", entries.map { it.uri }.toTypedArray())
    putExtra("video_list.name", entries.map { it.item.name }.toTypedArray())
    putExtra("video_list_is_explicit", true)
}
