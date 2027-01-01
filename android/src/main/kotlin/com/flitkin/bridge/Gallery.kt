package com.flitkin.bridge

import android.net.Uri
import android.os.Environment
import android.provider.MediaStore
import androidx.core.net.toUri

internal data class GalleryTarget(val collection: Uri, val directory: String, val mime: String)

private val pictures = "${Environment.DIRECTORY_PICTURES}/FlitKin/"
private val movies = "${Environment.DIRECTORY_MOVIES}/FlitKin/"

internal fun galleryTarget(name: String): GalleryTarget? {
    val image = when (name.substringAfterLast('.', "").lowercase()) {
        "jpg", "jpeg" -> "image/jpeg"
        "png" -> "image/png"
        "webp" -> "image/webp"
        "heic" -> "image/heic"
        "heif" -> "image/heif"
        "gif" -> "image/gif"
        "avif" -> "image/avif"
        else -> fileMime(name).takeIf { it.startsWith("image/") && it != "image/svg+xml" }
    }
    if (image != null) return GalleryTarget(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, pictures, image)
    val video = videoMime(name) ?: return null
    return GalleryTarget(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, movies, video)
}

internal val Uri.receiptDirectory: String
    get() {
        if (authority != MediaStore.AUTHORITY) return Inbox.directory
        val parts = pathSegments
        if (parts.size != 4 || parts[2] != "media") return Inbox.directory
        return when (parts[1]) {
            "images" -> pictures
            "video" -> movies
            else -> Inbox.directory
        }
    }

internal val TransferRecord.canSaveToGallery: Boolean
    get() = !sent && size > 0 && uri.toUri().receiptDirectory == Inbox.directory && galleryTarget(name) != null

internal val FolderItem.canSaveToGallery: Boolean
    get() = size > 0 && galleryTarget(name) != null
