package com.flitkin.bridge

import androidx.compose.ui.unit.dp
import org.junit.Assert.*
import org.junit.Test

class FolderGridTest {
    @Test fun automaticUsesAvailableWidthAndFontScale() {
        fun columns(width: Int, font: Float = 1f) = folderGrid(width.dp, font, FolderDensity.AUTO).columns
        assertEquals(3, columns(320))
        for (width in listOf(360, 390, 412)) assertEquals(4, columns(width))
        assertEquals(5, columns(740))
        assertEquals(2, columns(390, 1.5f))
        assertEquals(2, columns(320, 2f))
        assertEquals(1, columns(260, 2f))
    }

    @Test fun shortWindowsUseMoreOfTheViewportForNamesAndActions() {
        val normal = folderGrid(740.dp, 1f, FolderDensity.AUTO)
        val short = folderGrid(740.dp, 1f, FolderDensity.AUTO, short = true)
        assertTrue(short.artHeight < normal.artHeight)
        val dense = folderGrid(390.dp, 1f, FolderDensity.FIVE)
        assertTrue(dense.compact)
        assertTrue(dense.artHeight >= 68.dp)
        assertTrue(dense.artHeight <= dense.cellWidth)
        val four = folderGrid(390.dp, 1f, FolderDensity.FOUR)
        assertFalse(four.compact)
        assertTrue(four.artHeight >= 68.dp)
        assertTrue(four.artHeight <= four.cellWidth)
    }

    @Test fun manualPreferenceRecoversWhenSpaceReturns() {
        val preference = FolderDensity.FIVE
        assertEquals(4, folderGrid(320.dp, 1f, preference).columns)
        assertEquals(2, folderGrid(390.dp, 2f, preference).columns)
        assertEquals(5, folderGrid(740.dp, 2f, preference).columns)
        for (width in 160..1080 step 5) for (scale in listOf(1f, 1.25f, 1.6f, 2f)) {
            for (density in FolderDensity.entries) {
                val grid = folderGrid(width.dp, scale, density)
                assertTrue(grid.columns in 1..5)
                if (density != FolderDensity.AUTO) assertTrue(grid.columns <= density.columns)
                assertTrue(grid.columns == 1 || grid.cellWidth >= 68.dp * scale)
            }
        }
    }
}
