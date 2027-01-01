package com.flitkin.bridge

import org.junit.Assert.*
import org.junit.Test

class HistoryFileNameTest {
    @Test fun narrowHistoryKeepsDuplicateNumberAndZipExtension() {
        val name = "海边旅行照片与视频备份_2026-12-17_日落原片 (1).zip"
        for (width in listOf(12, 18, 26)) {
            fun fits(value: String) = value.length + value.count { it.code > 127 } <= width
            val lines = wrapHistoryName(name, ::fits).lines()
            assertEquals(2, lines.size)
            assertTrue(lines.all(::fits))
            assertTrue(lines.first().startsWith("海边"))
            assertTrue(lines.last().endsWith(" (1).zip"))
        }
    }

    private fun layout(device: String, size: String, date: String, width: Int,
                       prefix: String = "", compact: Boolean = true, arrowWidth: Int = 0) =
        wrapHistoryMetadata(device, size, prefix, compact, join = { a, b -> "$a · $b" },
            fitsLine = { arrowWidth + it.length <= width },
            fitsBesideTime = { arrowWidth + it.length + 1 + date.length <= width },
            timeBelow = size.length + 1 + date.length > width)

    @Test fun arrowReservesSpaceOnlyOnTheLineWithTheDevice() {
        val size = "1 GB"
        val time = "17:45"
        val width = size.length + 1 + time.length
        val row = layout("Tablet Pro", size, time, width, arrowWidth = 2)
        assertEquals(HistoryMetadataLines("Tablet …", size), row)
        assertEquals(HistoryMetadataLines("Desk", size), layout("Desk", size, time, width, compact = false, arrowWidth = 2))
    }

    @Test fun historyKeepsDeviceOnItsOwnLineAndOnlyStacksTimeIfNecessary() {
        val size = "123.5 MB"
        val date = "2026-12-17 17:45"
        val width = size.length + 1 + date.length
        for (prefix in listOf("来自 ", "发给 ")) {
            for (device in listOf("Mac", "办公室的电脑".repeat(6))) {
                fun row(space: Int) = layout(device, size, date, space, prefix, compact = false)
                val expected = HistoryMetadataLines(prefix + device, size)
                assertEquals(expected, row(100))
                assertEquals(expected, row(width))
                assertEquals(expected.copy(timeBelow = true), row(width - 1))
            }
        }
    }

    @Test fun compactMetadataYieldsDeviceWidthBeforeSizeAndTime() {
        val size = "123.5 MB"
        val time = "17:45"
        val factsWidth = size.length + 1 + time.length
        val device = "办公室的电脑".repeat(6)
        fun row(peer: String, width: Int) = layout(peer, size, time, width)
        assertEquals(HistoryMetadataLines(null, "Mac · $size"), row("Mac", 30))
        assertEquals(HistoryMetadataLines(null, "办公室… · $size"), row(device, factsWidth + 7))
        assertEquals(HistoryMetadataLines("Mac", size), row("Mac", factsWidth))
        assertEquals(HistoryMetadataLines("Mac", size, timeBelow = true), row("Mac", factsWidth - 1))
        for (width in size.length..40) {
            val lines = row(device, width)
            val left = listOfNotNull(lines.deviceLine, lines.left).joinToString("\n")
            assertTrue(left.startsWith("办公室"))
            assertTrue(left.lines().all { it.length <= width })
            assertTrue(left.endsWith(size))
            if (!lines.timeBelow) assertTrue(lines.left.length + 1 + time.length <= width)
        }
    }

    @Test fun directionAloneDoesNotCountAsADeviceName() {
        for (prefix in listOf("来自 ", "发给 ")) {
            fun row(width: Int) = layout("MacBook Pro", "1 GB", "16:28", width, prefix)
            assertEquals(HistoryMetadataLines("${prefix}MacBook Pro", "1 GB"),
                row("${prefix}… · 1 GB 16:28".length))
            assertEquals(HistoryMetadataLines(null, "${prefix}Mac… · 1 GB"),
                row("${prefix}Mac… · 1 GB 16:28".length))
        }
    }

    @Test fun olderDatesAndCombinedGlyphsStayIntactAtLargeScale() {
        val device = "a\u0301".repeat(32)
        val date = "2026-12-17 17:45"
        val lines = layout(device, "8 KB", date, 16)
        assertEquals(HistoryMetadataLines("a\u0301".repeat(7) + "…", "8 KB", timeBelow = true), lines)
    }

    @Test fun completeNamesKeepAllCharacters() {
        assertEquals("README.md", wrapHistoryName("README.md") { it.length <= 10 })
        val name = "超" + "2".repeat(12) + ".png"
        val display = wrapHistoryName(name) { it.length <= 10 }
        assertEquals(name, display.replace("\n", ""))
        assertEquals(2, display.lines().size)
    }

    @Test fun longestSuffixIncludesTimestampAndDuplicateNumber() {
        for (ending in listOf("00.20.17.png", "00.20.17 (1).png")) {
            val name = "超" + "2".repeat(90) + "长文件名测试截图 2026-12-17 " + ending
            for (width in listOf(16, 30)) {
                val lines = wrapHistoryName(name) { it.length <= width }.lines()
                assertEquals(2, lines.size)
                assertTrue(lines.all { it.length <= width })
                assertEquals("超" + "2".repeat(width - 2) + "…", lines.first())
                assertEquals(name.takeLast(width), lines.last())
                assertTrue(lines.last().endsWith(ending))
            }
        }
    }

    @Test fun equalLengthNamesFitDifferentNumbersOfGlyphs() {
        fun display(glyph: String) = wrapHistoryName(glyph.repeat(40) + ".pdf") { text ->
            text.length + text.count { it == '宽' } <= 12
        }
        assertEquals("i".repeat(11) + "…\n" + "i".repeat(8) + ".pdf", display("i"))
        assertEquals("宽".repeat(5) + "…\n" + "宽".repeat(4) + ".pdf", display("宽"))
    }

    @Test fun truncationNeverSplitsAGraphemeOnEitherSide() {
        for (cluster in listOf("a\u0301", "👍🏽", "🇨🇳", "👩‍💻", "👨‍👩‍👧‍👦")) {
            val name = cluster.repeat(30) + ".png"
            for (width in 14..25) {
                val (head, tail) = wrapHistoryName(name) { it.length <= width }.lines()
                assertEquals(cluster.repeat((width - 1) / cluster.length) + "…", head)
                assertEquals(cluster.repeat((width - 4) / cluster.length) + ".png", tail)
            }
        }
    }

    @Test fun historyFileKindClassifiesCommonExtensionsAndHandlesEdgeCases() {
        val noMime: (String) -> String? = { null }
        assertEquals(HistoryFileKind.Image, historyFileKind("IMG_2026 (1).HEIC", noMime))
        assertEquals(HistoryFileKind.Video, historyFileKind("clip.mp4", noMime))
        assertEquals(HistoryFileKind.Audio, historyFileKind("podcast.flac", noMime))
        assertEquals(HistoryFileKind.Pdf, historyFileKind("报告.PDF", noMime))
        assertEquals(HistoryFileKind.Sheet, historyFileKind("budget.xlsx", noMime))
        assertEquals(HistoryFileKind.Archive, historyFileKind("backup.tar.gz", noMime))
        assertEquals(HistoryFileKind.App, historyFileKind("FlitKin.apk", noMime))
        assertEquals(HistoryFileKind.Code, historyFileKind("BridgeLayout.kt", noMime))
        assertEquals(HistoryFileKind.Document, historyFileKind("分享文本 (1).txt", noMime))
        assertEquals(HistoryFileKind.Other, historyFileKind("README", noMime))
        assertEquals(HistoryFileKind.Other, historyFileKind(".gitignore", noMime))
        assertEquals(HistoryFileKind.Other, historyFileKind("trailing.", noMime))
        assertEquals(HistoryFileKind.Image, historyFileKind("custom.imgx") { "image/x-custom" })
        assertEquals(HistoryFileKind.Audio, historyFileKind("voice.audx") { "audio/x-custom" })
    }

    @Test fun slidingPillStretchesInMotionAndStaysWithinTrackBounds() {
        val rest = slidingPillBounds(0f, 1f, slots = 3, width = 300f, height = 60f)
        assertEquals(0f, rest.left, 0.01f)
        assertEquals(100f, rest.right, 0.01f)
        assertEquals(0f, rest.verticalShrink, 0.01f)

        val stretched = slidingPillBounds(0.6f, 2.2f, slots = 3, width = 300f, height = 60f)
        assertTrue(stretched.right - stretched.left > 100f)
        assertTrue(stretched.verticalShrink > 0f)
        assertTrue(stretched.left >= 0f && stretched.right <= 300f)

        val overshoot = slidingPillBounds(2.02f, 3.12f, slots = 3, width = 300f, height = 60f)
        assertTrue(overshoot.left >= 0f)
        assertTrue(overshoot.right <= 300f)
    }
}
