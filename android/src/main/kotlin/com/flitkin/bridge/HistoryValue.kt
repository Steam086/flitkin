package com.flitkin.bridge

import androidx.annotation.StringRes

internal enum class HistoryValue(val stored: String, @param:StringRes val label: Int) {
    LAN("lan", R.string.lan),
    HOTSPOT("hotspot", R.string.mobile_hotspot),
    INBOUND("inbound", R.string.verified_inbound),
    ANNOUNCEMENT("announcement", R.string.active_notice),
    CACHE("cache", R.string.verified_cache),
    BROADCAST("broadcast", R.string.udp_broadcast),
    UNICAST("unicast", R.string.udp_unicast),
    BROWSE("browse", R.string.browse),
    PREVIEW("preview", R.string.preview),
    THUMBNAIL("thumbnail", R.string.thumbnails),
    STREAM("stream", R.string.stream),
    DOWNLOAD("download", R.string.download),
    CREATE_FOLDER("create_folder", R.string.create_folder),
    UPLOAD("upload", R.string.upload)
}

internal fun String.historyLabel(): String =
    HistoryValue.entries.firstOrNull { it.stored == this }?.let { tr(it.label) } ?: this
