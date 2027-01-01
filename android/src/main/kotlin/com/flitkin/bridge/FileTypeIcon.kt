package com.flitkin.bridge

import android.webkit.MimeTypeMap
import androidx.annotation.DrawableRes
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.unit.dp

internal enum class HistoryFileKind(
    @param:DrawableRes val icon: Int,
    @param:DrawableRes val gridIcon: Int,
    val palette: FolderPalette
) {
    Image(R.drawable.ic_photo, R.drawable.ic_grid_photo, FolderPalette.TEAL),
    Video(R.drawable.ic_video, R.drawable.ic_grid_video, FolderPalette.PLUM),
    Audio(R.drawable.ic_file_audio, R.drawable.ic_grid_audio, FolderPalette.AMBER),
    Pdf(R.drawable.ic_file_pdf, R.drawable.ic_grid_pdf, FolderPalette.CLAY),
    Sheet(R.drawable.ic_file_sheet, R.drawable.ic_grid_sheet, FolderPalette.TEAL),
    Archive(R.drawable.ic_file_archive, R.drawable.ic_grid_archive, FolderPalette.AMBER),
    App(R.drawable.ic_file_app, R.drawable.ic_grid_app, FolderPalette.SLATE),
    Code(R.drawable.ic_file_code, R.drawable.ic_grid_code, FolderPalette.SLATE),
    Document(R.drawable.ic_document, R.drawable.ic_grid_document, FolderPalette.SLATE),
    Other(R.drawable.ic_document, R.drawable.ic_grid_document, FolderPalette.GRAPHITE)
}

private val imageExtensions = setOf(
    "jpg", "jpeg", "jfif", "png", "webp", "gif", "heic", "heif", "avif",
    "bmp", "svg", "tif", "tiff", "ico", "dng", "raw", "cr2", "nef", "arw"
)
private val videoExtensions = setOf(
    "mp4", "mov", "mkv", "webm", "avi", "m4v", "3gp", "3g2", "ts", "m2ts",
    "flv", "wmv", "mpg", "mpeg", "ogv"
)
private val audioExtensions = setOf(
    "mp3", "m4a", "flac", "wav", "ogg", "opus", "aac", "wma", "amr", "mid",
    "midi", "aif", "aiff", "alac"
)
private val sheetExtensions = setOf("xls", "xlsx", "ods", "csv", "tsv", "numbers")
private val archiveExtensions = setOf(
    "zip", "rar", "7z", "tar", "gz", "tgz", "bz2", "xz", "zst", "iso", "dmg", "cab"
)
private val appExtensions = setOf(
    "apk", "apks", "xapk", "aab", "exe", "msi", "pkg", "deb", "rpm", "appimage"
)
private val codeExtensions = setOf(
    "kt", "kts", "java", "py", "js", "mjs", "cjs", "ts", "tsx", "jsx", "go", "rs",
    "c", "cc", "cpp", "cxx", "h", "hpp", "swift", "m", "mm", "cs", "rb", "php",
    "sh", "bash", "zsh", "fish", "ps1", "bat", "json", "jsonc", "xml", "yaml", "yml",
    "toml", "html", "htm", "css", "scss", "less", "sql", "ini", "conf", "cfg",
    "properties", "gradle", "cmake", "dockerfile"
)
private val documentExtensions = setOf(
    "doc", "docx", "odt", "pages", "ppt", "pptx", "odp", "key",
    "txt", "md", "markdown", "rtf", "log", "epub"
)

internal fun historyFileExtension(name: String): String {
    val dot = name.lastIndexOf('.')
    if (dot <= 0 || dot == name.lastIndex) return ""
    return name.substring(dot + 1).lowercase()
}

internal fun historyFileKind(name: String, mimeLookup: (String) -> String? = {
    MimeTypeMap.getSingleton()?.getMimeTypeFromExtension(it)
}): HistoryFileKind {
    val ext = historyFileExtension(name)
    if (ext.isEmpty()) return HistoryFileKind.Other
    return when (ext) {
        in imageExtensions -> HistoryFileKind.Image
        in videoExtensions -> HistoryFileKind.Video
        in audioExtensions -> HistoryFileKind.Audio
        "pdf" -> HistoryFileKind.Pdf
        in sheetExtensions -> HistoryFileKind.Sheet
        in archiveExtensions -> HistoryFileKind.Archive
        in appExtensions -> HistoryFileKind.App
        in codeExtensions -> HistoryFileKind.Code
        in documentExtensions -> HistoryFileKind.Document
        else -> {
            val mime = mimeLookup(ext).orEmpty()
            when {
                mime.startsWith("image/") -> HistoryFileKind.Image
                mime.startsWith("video/") -> HistoryFileKind.Video
                mime.startsWith("audio/") -> HistoryFileKind.Audio
                mime == "application/pdf" -> HistoryFileKind.Pdf
                mime.startsWith("text/") -> HistoryFileKind.Document
                else -> HistoryFileKind.Other
            }
        }
    }
}

@Composable
internal fun FileTypeIcon(name: String) {
    val kind = remember(name) { historyFileKind(name) }
    LeadingIcon(kind.icon, kind.palette.icon(LocalAppearance.current.isDark()), 22.dp)
}
