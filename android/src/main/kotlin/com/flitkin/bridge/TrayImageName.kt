package com.flitkin.bridge

import java.time.DateTimeException
import java.time.LocalDateTime
import java.util.Locale

private val imageTypes = setOf("jpg", "jpeg", "jfif", "png", "webp", "heic", "heif", "avif", "gif", "bmp")

internal val TrayItem.imageFormat: String? get() = name.imageFormat

internal val String.imageFormat: String?
    get() = substringAfterLast('.', "").lowercase(Locale.ROOT)
        .takeIf { it in imageTypes }?.uppercase(Locale.ROOT)

private val cameraName = Regex(
    """^(Screenshot(?:_?capture)?|截屏|屏幕截图|IMG|PXL|MVIMG|DSC|Camera)[_ -]?(20\d{2})[-_]?(\d{2})[-_]?(\d{2})[T_ -]?(\d{2})[-_:]?(\d{2})[-_:]?(\d{2})""",
    RegexOption.IGNORE_CASE
)
private val opaqueName = Regex("""(?:mmexport|wx_camera_|IMG[_-]?)?\d{12,}|[0-9a-f-]{24,}""", RegexOption.IGNORE_CASE)

internal fun TrayItem.imageTitle(compact: Boolean = false): String {
    if (imageFormat == null) return name
    val base = name.substringBeforeLast('.')
    val parts = cameraName.find(base)?.groupValues
    if (parts != null) {
        val date = try {
            LocalDateTime.of(parts[2].toInt(), parts[3].toInt(), parts[4].toInt(),
                parts[5].toInt(), parts[6].toInt(), parts[7].toInt())
        } catch (_: DateTimeException) { return name }
        val kind = if (parts[1].startsWith("Screenshot", ignoreCase = true) || parts[1] in listOf("截屏", "屏幕截图"))
            tr(R.string.screenshot) else tr(R.string.photo)
        return if (compact) tr(R.string.photo_compact, kind, DisplayDate.TIME.format(date), DisplayDate.DATE.format(date))
            else tr(R.string.detail_pair, kind, DisplayDate.DATE_TIME.format(date))
    }
    return if (opaqueName.matches(base)) tr(R.string.image_short, base.takeLast(6)) else name
}
