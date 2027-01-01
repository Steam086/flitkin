package com.flitkin.bridge

import android.text.format.Formatter
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.temporal.TemporalAccessor
import java.util.Locale

internal fun formatSize(bytes: Long): String = Formatter.formatFileSize(AppText.context, bytes)
internal fun formatShortSize(bytes: Long): String = Formatter.formatShortFileSize(AppText.context, bytes)

internal enum class DisplayDate(english: String, chinese: String) {
    TIME("HH:mm", "HH:mm"),
    DAY("MMM d", "MM-dd"),
    DATE("MMM d, yyyy", "yyyy-MM-dd"),
    MONTH_TIME("MMM d, HH:mm", "MM-dd HH:mm"),
    DATE_TIME("MMM d, yyyy, HH:mm", "yyyy-MM-dd HH:mm"),
    EXPIRES("MMM d, HH:mm", "MM/dd HH:mm"),
    EVENT("MMM d, HH:mm:ss", "MM/dd HH:mm:ss"),
    MODIFIED("MMM d, yyyy", "yyyy/MM/dd"),
    MODIFIED_TIME("MMM d, yyyy, HH:mm", "yyyy/MM/dd HH:mm");

    private val en = DateTimeFormatter.ofPattern(english, Locale.ENGLISH)
    private val zh = DateTimeFormatter.ofPattern(chinese, Locale.SIMPLIFIED_CHINESE)
    fun format(value: TemporalAccessor): String =
        (if (AppText.locale == Locale.SIMPLIFIED_CHINESE) zh else en).format(value)

    fun format(millis: Long) = format(Instant.ofEpochMilli(millis).atZone(ZoneId.systemDefault()))
}
