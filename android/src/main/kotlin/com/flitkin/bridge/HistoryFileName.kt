package com.flitkin.bridge

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.material3.LocalTextStyle
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.text
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
internal fun HistoryFileName(name: String, style: TextStyle = LocalTextStyle.current.copy(fontWeight = FontWeight.Medium)) {
    val measurer = rememberTextMeasurer()
    BoxWithConstraints {
        val width = constraints.maxWidth
        val display = remember(name, width, style, measurer) {
            val bounds = Constraints(maxWidth = width)
            val full = measurer.measure(name, style, maxLines = 2, constraints = bounds)
            val dot = name.lastIndexOf('.')
            val split = dot > 0 && full.lineCount == 2 && full.getLineStart(1) > dot
            fun fits(line: String) = measurer.measure(line, style, softWrap = false).size.width <= width
            when {
                !full.hasVisualOverflow && !split -> name
                split && fits(name.take(dot)) && fits(name.drop(dot)) -> name.take(dot) + "\n" + name.drop(dot)
                else -> wrapHistoryName(name, ::fits)
            }
        }
        Text(display, Modifier.semantics { text = AnnotatedString(name) }, style = style, maxLines = 2)
    }
}

private fun Modifier.fullText(value: String) = clearAndSetSemantics { text = AnnotatedString(value) }

@Composable
internal fun HistoryMetadata(device: String, size: String, date: String, sent: Boolean,
                             compact: Boolean = false, missing: Boolean = false) {
    val direction = tr(if (sent) R.string.to_device else R.string.from_device)
    val showArrow = showRowIcons
    val prefix = if (showArrow) "" else tr(R.string.history_peer, direction, "")
    val colors = MaterialTheme.colorScheme
    val style = MaterialTheme.typography.bodySmall.copy(fontSize = if (compact) 12.sp else 13.sp,
        lineHeight = if (compact) 16.sp else 18.sp, letterSpacing = 0.sp,
        color = colors.onSurfaceVariant)
    val timeStyle = style.copy(fontFeatureSettings = "'tnum' 1")
    val measurer = rememberTextMeasurer()
    val gap = 8.dp
    val gapPx = with(LocalDensity.current) { gap.roundToPx() }
    val arrowSize = 14.dp
    val arrowGap = 3.dp
    val arrowPx = if (showArrow) with(LocalDensity.current) { arrowSize.roundToPx() + arrowGap.roundToPx() } else 0
    @Composable fun DirectionArrow() {
        if (showArrow) Icon(painterResource(if (sent) R.drawable.ic_dir_sent else R.drawable.ic_dir_received),
            null, Modifier.padding(end = arrowGap).size(arrowSize),
            tint = if (sent) bridgeBadges.sent.icon else bridgeBadges.received.icon)
    }
    val facts = tr(R.string.history_facts, direction, device, size, date)
    BoxWithConstraints(Modifier.fillMaxWidth().fullText(if (missing) tr(R.string.detail_pair, missingFile, facts) else facts)) {
        val width = constraints.maxWidth
        val lines = remember(device, size, date, prefix, compact, width, gapPx, arrowPx, timeStyle, measurer, AppText.locale) {
            fun measure(text: String) = measurer.measure(text, style, softWrap = false).size.width
            val remaining = width - measurer.measure(date, timeStyle, softWrap = false).size.width - gapPx
            wrapHistoryMetadata(device, size, prefix, compact, join = { a, b -> tr(R.string.detail_pair, a, b) },
                fitsLine = { measure(it) + arrowPx <= width },
                fitsBesideTime = { measure(it) + arrowPx <= remaining },
                timeBelow = measure(size) > remaining)
        }
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            lines.deviceLine?.let { label ->
                Row(verticalAlignment = Alignment.CenterVertically) {
                    DirectionArrow()
                    if (compact) Text(label, style = style)
                    else if (missing) Text(tr(R.string.detail_pair, missingFile, label), maxLines = 1, overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.bodyMedium, color = colors.error)
                    else Text(buildAnnotatedString {
                        append(label)
                        addStyle(SpanStyle(color = colors.onSurfaceVariant), 0, prefix.length)
                    }, maxLines = 1, overflow = TextOverflow.Ellipsis,
                        style = MaterialTheme.typography.bodyMedium, color = historyDeviceColor)
                }
            }
            if (lines.timeBelow) {
                Text(lines.left, style = style)
                Text(date, Modifier.fillMaxWidth(), style = timeStyle, textAlign = TextAlign.Right)
            } else Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                if (lines.deviceLine == null) DirectionArrow()
                Text(lines.left, Modifier.weight(1f).padding(end = gap).alignByBaseline(), style = style)
                Text(date, Modifier.alignByBaseline(), style = timeStyle, textAlign = TextAlign.Right)
            }
        }
    }
}

private val grapheme = Regex("""\X""")

private fun longest(limit: Int, fitsLine: (String) -> Boolean, candidate: (Int) -> String): String {
    var low = 0
    var high = limit
    while (low < high) {
        val mid = (low + high + 1) / 2
        if (fitsLine(candidate(mid))) low = mid else high = mid - 1
    }
    return candidate(low)
}

internal data class HistoryMetadataLines(val deviceLine: String?, val left: String, val timeBelow: Boolean = false)

internal fun wrapHistoryMetadata(
    device: String, size: String, prefix: String, compact: Boolean,
    join: (String, String) -> String, fitsLine: (String) -> Boolean, fitsBesideTime: (String) -> Boolean,
    timeBelow: Boolean
): HistoryMetadataLines {
    val label = prefix + device
    if (!compact) return HistoryMetadataLines(label, size, timeBelow)
    val full = join(label, size)
    if (fitsBesideTime(full)) return HistoryMetadataLines(null, full)

    val starts = grapheme.findAll(device).map { it.range.first }.toList()
    fun shortened(count: Int) = prefix + device.substring(0, starts[count]) + "…"
    if (starts.size > 3 && fitsBesideTime(join(shortened(3), size))) {
        return HistoryMetadataLines(null, longest(starts.lastIndex, fitsBesideTime) { join(shortened(it), size) })
    }
    val peer = if (device.isEmpty() || fitsLine(label)) label else longest(starts.lastIndex, fitsLine, ::shortened)
    return HistoryMetadataLines(peer, size, timeBelow)
}

internal fun wrapHistoryName(name: String, fitsLine: (String) -> Boolean): String {
    val boundaries = grapheme.findAll(name).map { it.range.first }.toList() + name.length
    val count = boundaries.lastIndex

    val tail = longest(count, fitsLine) { name.substring(boundaries[count - it]) }
    if (tail == name) return name

    val rest = name.dropLast(tail.length)
    if (fitsLine(rest)) return "$rest\n$tail"

    val head = longest(count, fitsLine) { name.substring(0, boundaries[it]) + "…" }
    return "$head\n$tail"
}
