package com.flitkin.bridge

import android.app.Service
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.os.IBinder
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.first

// Activity grants end at finish(), before a queued file may be opened.
internal fun Context.keepShareAccess(files: List<SendSource>, batchId: String) {
    val request = Intent(this, ShareReadAccess::class.java).putExtra("batch", batchId)
        .grantShareRead(files)
    if (request.clipData == null) return
    checkNotNull(startService(request))
}

internal fun Intent.grantShareRead(files: List<SendSource>) = apply {
    val uris = files.filterIsInstance<SendSource.Document>().map { it.uri }
    if (uris.isNotEmpty()) {
        clipData = ClipData.newRawUri(null, uris.first()).apply {
            for (i in 1 until uris.size) addItem(ClipData.Item(uris[i]))
        }
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
}

class ShareReadAccess : Service() {
    private val scope = CoroutineScope(Dispatchers.Main)

    private var pending = 0
    private var latest = 0

    override fun onBind(intent: Intent): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val id = intent?.getStringExtra("batch")
        pending++
        latest = startId
        scope.launch {
            if (id != null) combine(Outbox.state, FolderUploads.active) { send, uploads ->
                (send?.queueId == id && send.holdsAccess) || uploads.any { it.id == id }
            }.first { !it }
            if (--pending == 0) stopSelf(latest)
        }
        return START_REDELIVER_INTENT
    }

    override fun onDestroy() {
        scope.cancel()
        super.onDestroy()
    }
}
