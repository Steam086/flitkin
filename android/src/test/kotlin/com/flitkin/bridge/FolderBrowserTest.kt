package com.flitkin.bridge

import android.app.Application
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.LinearGradient
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Shader
import androidx.annotation.StringRes
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.core.view.drawToBitmap
import org.robolectric.shadows.ShadowDialog
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.core.graphics.createBitmap
import androidx.test.core.app.ApplicationProvider
import java.io.File
import java.net.Inet6Address
import java.net.InetAddress
import java.time.Duration
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.withContext
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowSystemClock

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "zh-rCN-w390dp-h844dp-mdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FolderBrowserTest {
    @get:Rule val rule = createComposeRule()
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val peer = Computer("desktop", "MacBook Air")
    private val root = FolderItem("root", "共享资料", -1, 0)
    private val names = listOf("项目归档", "旅行视频", "日落与海岸.mp4", "相机原片 02.jpg",
        "年度报告（修订版）.pdf", "Workshop 现场录制 4K UHD.mkv", "工作笔记.txt", "相机原片 03.jpg")
    private val files = List(FOLDER_PAGE_SIZE) { i ->
        FolderItem("FKT1file$i", names.getOrElse(i) { "海边旅行 $i.jpg" },
            if (i < 2) -1 else if (i == 2 || i == 5) 6L shl 30 else 1_720_000L, 1785666029000L)
    }
    private val pages = mutableListOf<Pair<String, Int>>()
    private val batches = mutableListOf<List<FolderItem>>()
    private val samples by lazy {
        listOf(
            intArrayOf(0x344963, 0xf99d72, 0x753e51, 0x302d4b),
            intArrayOf(0x5f9fa8, 0xffe3a8, 0x427d75, 0x1b4e51),
            intArrayOf(0x416eb2, 0xffdae5, 0x806aaf, 0x373463),
            intArrayOf(0x283649, 0x668cb6, 0x3e526c, 0x182335),
            intArrayOf(0xdb8058, 0xffd788, 0xac5c46, 0x592f36)
        ).mapIndexed { index, colors ->
            val bitmap = if (index == 1) createBitmap(180, 320) else createBitmap(320, 180)
            val canvas = Canvas(bitmap)
            if (bitmap.height > 180) canvas.translate(-70f, 70f)
            val paint = Paint(Paint.ANTI_ALIAS_FLAG)
            paint.shader = LinearGradient(0f, 0f, 0f, 122f, colors[0] or Color.BLACK,
                colors[1] or Color.BLACK, Shader.TileMode.CLAMP)
            canvas.drawPaint(paint)
            paint.shader = null
            paint.color = Color.rgb(255, 239, 192)
            canvas.drawCircle(95f + index * 35f, 70f, 19f, paint)
            for (layer in 0..1) {
                paint.color = colors[layer + 2] or Color.BLACK
                val y = 86f + 36f * layer
                canvas.drawPath(Path().apply {
                    moveTo(-2f, y)
                    quadTo(56f, y - 46f, 136f, y + 7f)
                    cubicTo(204f, y + 54f, 260f, y - 64f, 322f, y - 25f)
                    lineTo(322f, 272f)
                    lineTo(-2f, 272f)
                    close()
                }, paint)
            }
            bitmap
        }
    }
    private fun show(
        route: String = HistoryValue.LAN.stored, writable: Boolean = false,
        load: ThumbnailLoader = { items, display ->
            batches += items
            items.forEach { display(it, samples[(files.indexOf(it) - 2).mod(samples.size)]) }
        }
    ) {
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, if (writable) root.copy(access = FolderAccess.ADD) else root, {},
                    readPage = { id, offset ->
                        pages += id to offset
                        if (id == root.id && offset == 0) FolderPage(route, files, more = true)
                        else FolderPage(route, listOf(FolderItem("inside", "子目录中的文档.txt", 83, 0)))
                    }, loadArtwork = load) {}
            }
        }
        settle()
    }
    private fun settle() {
        rule.waitForIdle()
        rule.mainClock.advanceTimeBy(350)
        rule.waitForIdle()
    }

    private lateinit var settings: android.view.View

    private fun screen(dialog: Boolean = true) = rule.runOnIdle {
        val view = if (dialog) ShadowDialog.getShownDialogs().last { it.isShowing }.window!!.decorView else settings
        view.drawToBitmap()
    }

    private fun snapshot(name: String, dialog: Boolean = true) {
        val dir = System.getenv("FLITKIN_UI_OUTPUT") ?: return
        val screenshot = screen(dialog)
        File(dir, "$name.png").outputStream().use { screenshot.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    private fun chooseView(@StringRes vararg options: Int) {
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        for (option in options) rule.onNodeWithText(tr(option)).performScrollTo().performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        settle()
    }

    private fun assertColumns(count: Int) {
        val tiles = files.take(count + 1).map {
            rule.onNodeWithText(it.name).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        }
        val first = tiles.first()
        assertTrue(tiles.take(count).all { it.top == first.top })
        assertTrue(tiles.take(count).zipWithNext().all { (a, b) -> a.right < b.left })
        assertEquals(first.left, tiles.last().left)
        assertTrue(tiles.last().top > first.bottom)
    }

    @After fun reset() {
        Bridge.stopped()
        if (Computers.all.value.any { it.pin == peer.pin }) Computers.remove(app, peer.pin)
        FolderDisplay().save(app)
        app.setAppearance(Appearance.SYSTEM)
    }

    @Test @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.3f)
    fun pathMenuKeepsRowsStillAndRestoresEachAncestor() {
        val dirs = listOf("A", "B", "C")
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(name = "Home"), {}, readPage = { id, _ ->
                    val depth = dirs.indexOf(id) + 1
                    FolderPage("LAN", List(40) { index ->
                        if (index == 17 && depth < dirs.size) FolderItem(dirs[depth], dirs[depth], -1, 0)
                        else FolderItem("$id-$index", "$id item $index.txt", 123, 0)
                    }, more = true)
                }) {}
            }
        }
        val items = rule.onNodeWithTag("folder-items")
        val top = items.fetchSemanticsNode().boundsInRoot.top
        for (name in dirs) {
            items.performScrollToIndex(17)
            rule.onNodeWithText(name).performClick()
            settle()
            assertEquals(top, items.fetchSemanticsNode().boundsInRoot.top)
        }
        rule.onNodeWithText("C").assertIsDisplayed().performClick()
        rule.onNodeWithText("A").performScrollTo().assertHasClickAction().performClick()
        settle()
        assertEquals(top + 4, rule.onNodeWithText("B").fetchSemanticsNode().boundsInRoot.top)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals(top + 4, rule.onNodeWithText("A").fetchSemanticsNode().boundsInRoot.top)
    }

    @Test @Config(qualifiers = "zh-rCN-w390dp-h844dp-mdpi", fontScale = 1f)
    fun denseGridPreservesTheWholeExtensionAndOriginalAccessibleName() {
        val documents = listOf("设计文稿最终版.2026.12.27.pdf", "Ocean.2026.album.summer.zip", "abcde.PDF", "海上旅行.zip")
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ ->
                    FolderPage("LAN", documents.mapIndexed { index, name -> FolderItem("doc$index", name, 42, 0) })
                }) {}
            }
        }
        for (columns in listOf(R.string.columns_two, R.string.columns_four, R.string.columns_five)) {
            chooseView(R.string.grid_view, columns)
            snapshot("documents-$columns")
            for (name in documents) {
                val results = mutableListOf<androidx.compose.ui.text.TextLayoutResult>()
                rule.onNodeWithText(name, useUnmergedTree = true)
                    .performSemanticsAction(androidx.compose.ui.semantics.SemanticsActions.GetTextLayoutResult) { it(results) }
                val layout = results.single()
                val text = layout.layoutInput.text.text
                val suffix = "." + name.substringAfterLast('.')
                assertTrue(text, layout.lineCount in 1..2 && text.endsWith(suffix))
                assertEquals(text.length, layout.getLineEnd(layout.lineCount - 1))
                for (line in 0 until layout.lineCount) {
                    assertFalse(text, layout.isLineEllipsized(line))
                    assertTrue(text, layout.getLineRight(line) - layout.getLineLeft(line) <= layout.size.width + 1f)
                }
                assertTrue(text, layout.getLineStart(layout.lineCount - 1) <= text.length - suffix.length)
            }
        }
    }

    @Test fun browserBarsFollowTheAppThemeAndDoNotDimTheStatusBarArea() {
        app.setAppearance(Appearance.LIGHT)
        show()
        for (mode in listOf(Appearance.LIGHT, Appearance.DARK, Appearance.LIGHT)) {
            rule.runOnIdle { app.setAppearance(mode) }
            rule.runOnIdle {
                val window = ShadowDialog.getLatestDialog().window!!
                val bars = androidx.core.view.WindowCompat.getInsetsController(window, window.decorView)
                assertEquals(mode == Appearance.LIGHT, bars.isAppearanceLightStatusBars)
                assertEquals(mode == Appearance.LIGHT, bars.isAppearanceLightNavigationBars)
                assertEquals(0f, window.attributes.dimAmount, 0f)
            }
        }
    }

    @Test fun listWithoutThumbnailsKeepsOnlyTheFileAndFolderStrokes() {
        FolderDisplay(thumbnails = false).save(app)
        show()
        for (dark in listOf(false, true)) {
            rule.runOnIdle { app.setAppearance(if (dark) Appearance.DARK else Appearance.LIGHT) }
            settle()
            val image = screen()
            for ((index, palette) in listOf(0 to peer.folderPalette, 2 to FolderPalette.PLUM, 3 to FolderPalette.TEAL)) {
                val row = rule.onNodeWithText(names[index]).assertIsDisplayed().fetchSemanticsNode().boundsInRoot
                val pixels = IntArray(48 * 48)
                image.getPixels(pixels, 0, 48, row.left.toInt() + 12, row.center.y.toInt() - 24, 48, 48)
                assertTrue(names[index], palette.icon(dark).toArgb() in pixels)
                assertFalse(names[index], palette.container(dark).toArgb() in pixels)
            }
        }
    }

    @Test fun gridKeepsTheFolderAccentSeparateFromMediaWithoutCovers() {
        val accent = FolderPalette.AMBER
        val items = listOf(files[0], files[2], files[3])
        FolderDisplay(grid = true).save(app)
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer.copy(folderPalette = accent), true, root, {}, readPage = { _, _ ->
                    FolderPage("Tailscale", items)
                }) {}
            }
        }
        for (dark in listOf(false, true)) {
            rule.runOnIdle { app.setAppearance(if (dark) Appearance.DARK else Appearance.LIGHT) }
            settle()
            snapshot(if (dark) "folder-palette-dark" else "folder-palette-light")
            val image = screen()
            val surface = if (dark) nightColors.surface else dayColors.surface
            for ((item, palette) in items.zip(listOf(accent, FolderPalette.PLUM, FolderPalette.TEAL))) {
                val tile = rule.onNodeWithText(item.name).fetchSemanticsNode().boundsInRoot
                val top = tile.top.toInt()
                assertEquals(item.name, surface.toArgb(), image.getPixel(tile.left.toInt() + 6, top + 12))
                if (!item.directory) assertEquals(item.name, surface.toArgb(), image.getPixel(tile.right.toInt() - 24, top + 18))
                val pixels = IntArray(56 * 56)
                image.getPixels(pixels, 0, 56, tile.center.x.toInt() - 28, top + 22, 56, 56)
                val color = if (item.directory && !dark) accent.dayGridFolderIcon else palette.icon(dark)
                assertTrue(item.name, color.toArgb() in pixels)
            }
        }
    }

    @Test @Config(qualifiers = "zh-rCN-w390dp-h844dp-mdpi", fontScale = 1f)
    fun gridCentersNamesAndKeepsOnlyEssentialDetails() {
        FolderDisplay(grid = true).save(app)
        show(route = "Tailscale")
        assertColumns(4)
        rule.onNodeWithText(tr(R.string.folder)).assertDoesNotExist()
        rule.onNodeWithText(DisplayDate.MODIFIED.format(files[0].modified)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.details_named, names[0])).assertDoesNotExist()
        val size = formatSize(files[2].size)
        rule.onAllNodesWithText(size).onFirst().assertIsDisplayed()
        fun checkCentered(index: Int) {
            val tile = rule.onNodeWithText(names[index]).fetchSemanticsNode().boundsInRoot
            val title = rule.onNodeWithText(names[index], useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            assertEquals(tile.center.x, title.center.x, 1f)
        }
        checkCentered(0)
        checkCentered(6)
        val first = rule.onNodeWithText(names[0]).fetchSemanticsNode().boundsInRoot
        val next = rule.onNodeWithText(names[1]).fetchSemanticsNode().boundsInRoot
        assertEquals(dayColors.surface.toArgb(), screen().getPixel(((first.right + next.left) / 2).toInt(), first.center.y.toInt()))
        chooseView(R.string.columns_five)
        assertColumns(5)
        checkCentered(0)
        rule.onNodeWithText(size).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, names[2])).performClick()
        rule.onNodeWithText(tr(R.string.download_to_phone)).assertIsDisplayed()
    }

    @Test fun denseGridMenuDoesNotInterceptTapsOnTheCenterOfTheIcon() {
        show(route = "Tailscale")
        val name = names[6]
        for (columns in listOf(R.string.columns_four, R.string.columns_five)) {
            chooseView(R.string.grid_view, columns)
            val tile = rule.onNodeWithText(name)
            val top = tile.fetchSemanticsNode().boundsInRoot.top
            val caption = rule.onNodeWithText(name, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            tile.performTouchInput { click(androidx.compose.ui.geometry.Offset(center.x, (caption.top - top) / 2)) }
            rule.onNodeWithContentDescription(tr(R.string.select_named, name)).assertIsOn().performClick()
            rule.onNodeWithContentDescription(tr(R.string.more_actions, name)).assertIsDisplayed()
        }
    }

    @Test fun gridUsesOneConsistentCornerActionAndLongPressAcrossDensities() {
        show()
        for (columns in listOf(R.string.columns_two, R.string.columns_three, R.string.columns_four)) {
            chooseView(R.string.grid_view, columns)
            val more = rule.onNodeWithContentDescription(tr(R.string.more_actions, names[2]))
            val select = rule.onNodeWithContentDescription(tr(R.string.select_named, names[2]))
            select.assertDoesNotExist()
            val file = rule.onNodeWithText(names[2])
            val menuBounds = more.fetchSemanticsNode().boundsInRoot
            assertEquals(file.fetchSemanticsNode().boundsInRoot.top, menuBounds.top)
            more.performClick()
            rule.onNodeWithText(tr(R.string.select_download)).assertIsDisplayed()
            rule.onNodeWithText(tr(R.string.select_download)).performClick()
            select.assertIsOn().performClick()
            file.performSemanticsAction(androidx.compose.ui.semantics.SemanticsActions.OnLongClick)
            more.assertDoesNotExist()
            select.assertIsOn()
            assertEquals(menuBounds, select.fetchSemanticsNode().boundsInRoot)
            file.performClick()
            more.assertIsDisplayed()
        }
    }

    @Test fun idleArtworkPrefetchFollowsOnlyTheMostRecentVisibleRange() {
        show()
        rule.onNodeWithTag("folder-items").performScrollToIndex(72)
        settle()
        val visible = batches.flatten().filter { files.indexOf(it) >= 72 }
        assertTrue(visible.isNotEmpty())
        assertTrue(visible.all { rule.onAllNodesWithText(it.name).fetchSemanticsNodes().isNotEmpty() })
        rule.mainClock.advanceTimeBy(900)
        rule.waitForIdle()
        val all = batches.flatten()
        val last = files.indexOf(visible.last())
        assertTrue(all.toString(), files[last + 1] in all)
        assertTrue(files[71] in all)
        assertFalse(all.any { files.indexOf(it) in 18..64 })
        assertEquals(all.distinct(), all)
    }

    @Test @Config(qualifiers = "zh-rCN-w360dp-h740dp-mdpi", fontScale = 1f)
    fun writableHeaderPreservesTheReadOnlyGridAndShowsSource() {
        FolderDisplay(grid = true, thumbnails = false).save(app)
        val laptop = Computer("desktop", "Studio-Notebook-2026")
        var writable by mutableStateOf(false)
        rule.setContent {
            BridgeTheme {
                val folder = if (writable) root.copy(access = FolderAccess.ADD) else root
                FolderBrowser(laptop, true, folder, {}, readPage = { _, _ -> FolderPage("Tailscale", files) }) {}
            }
        }
        settle()
        val first = rule.onNodeWithText(names.first())
        val before = first.fetchSemanticsNode().boundsInRoot
        rule.onNodeWithContentDescription(tr(R.string.add)).assertDoesNotExist()
        rule.runOnIdle { writable = true }
        settle()
        assertEquals(before, first.fetchSemanticsNode().boundsInRoot)
        snapshot("add-toolbar")
        for (label in listOf(laptop.name, tr(R.string.detail_pair, tr(R.string.allow_add), "Tailscale"))) {
            val layout = mutableListOf<TextLayoutResult>()
            rule.onNodeWithText(label, useUnmergedTree = true).performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(layout) }
            assertFalse("$label: ${layout.single().size}", layout.single().isLineEllipsized(0))
        }
        rule.onNodeWithContentDescription(tr(R.string.parent_folder)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.upload_files)).assertDoesNotExist()
        val add = rule.onNodeWithContentDescription(tr(R.string.add))
        rule.onNodeWithContentDescription(tr(R.string.add), useUnmergedTree = true)
            .assertWidthIsEqualTo(22.dp).assertHeightIsEqualTo(22.dp)
        val target = add.fetchSemanticsNode().touchBoundsInRoot
        assertTrue(target.width >= 48f && target.height >= 48f)
        add.performClick()
        rule.onNodeWithText(tr(R.string.upload_files)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.create_folder)).performClick()
        rule.onNodeWithText(tr(R.string.folder_name)).assertIsDisplayed()
        val create = rule.onNodeWithText(tr(R.string.create))
        create.assertIsNotEnabled()
        rule.onNode(hasSetTextAction()).performTextInput("Projects")
        create.assertIsEnabled()
        rule.onNodeWithText(tr(R.string.cancel)).performClick()
        assertEquals(before, first.fetchSemanticsNode().boundsInRoot)
    }

    @Test fun exitClosesTheWholeBrowserWhileBackAndSelectionKeepTheirOwnScope() {
        val child = files[0]
        val nested = files[1]
        var open by mutableStateOf(true)
        rule.setContent {
            BridgeTheme {
                if (open) FolderBrowser(peer, true, root, {}, readPage = { id, offset ->
                    pages += id to offset
                    FolderPage(HistoryValue.LAN.stored, listOf(when (id) {
                        root.id -> child
                        child.id -> nested
                        else -> files[6]
                    }))
                }) { open = false }
            }
        }
        val menu = rule.onNodeWithContentDescription(tr(R.string.folder_actions))
        menu.assertIsDisplayed()
        rule.onNodeWithText(child.name).performClick()
        rule.onNodeWithText(nested.name).performClick()
        settle()
        snapshot("nested-folder")
        val bounds = menu.assertIsDisplayed().fetchSemanticsNode().boundsInRoot
        val view = rule.onNodeWithContentDescription(tr(R.string.view_sort)).fetchSemanticsNode().boundsInRoot
        assertFalse(bounds.overlaps(view))
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithText(nested.name).performClick()
        rule.onNode(isToggleable()).performClick()
        menu.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.exit_selection)).performClick()
        assertEquals(bounds, menu.fetchSemanticsNode().boundsInRoot)
        val reads = pages.toList()
        menu.performClick()
        rule.onNodeWithText(tr(R.string.exit_shared_folder)).assertIsEnabled().performClick()
        rule.onNodeWithTag("folder-items").assertDoesNotExist()
        assertFalse(open)
        assertEquals(reads, pages)
    }

    @Test @Config(qualifiers = "en-rUS-w320dp-h640dp-mdpi", fontScale = 1.6f)
    fun narrowHeaderKeepsExitReachableDuringDirectoryLoadAndCancelsTheRead() {
        val root = this.root.copy(name = "Long directory name ".repeat(6))
        val child = files[0]
        var cancelled = false
        var open by mutableStateOf(true)
        rule.setContent {
            BridgeTheme {
                if (open) FolderBrowser(peer, true, root, {}, readPage = { id, _ ->
                    if (id == root.id) FolderPage("LAN", listOf(child))
                    else try { awaitCancellation() } finally { cancelled = true }
                }) { open = false }
            }
        }
        rule.onNodeWithText(child.name).performClick()
        settle()
        snapshot("nested-folder-large")
        val menu = rule.onNodeWithContentDescription(tr(R.string.folder_actions)).assertIsDisplayed().assertIsEnabled()
        val bounds = menu.fetchSemanticsNode().touchBoundsInRoot
        assertEquals(48f, bounds.width)
        assertTrue(bounds.right <= 320 && bounds.left >= rule.onNodeWithText(root.name).fetchSemanticsNode().boundsInRoot.right)
        assertTrue(bounds.bottom <= rule.onNodeWithContentDescription(tr(R.string.view_sort)).fetchSemanticsNode().boundsInRoot.top)
        menu.performClick()
        rule.onNodeWithText(tr(R.string.exit_shared_folder)).assertIsEnabled().performClick()
        settle()
        assertFalse(open)
        assertTrue(cancelled)
    }

    @Test fun aSingleTapOnTheUpperLeftOfADocumentAfterBackSelectsIt() {
        FolderDisplay(grid = true, density = FolderDensity.FOUR).save(app)
        val child = FolderItem("child", "Work", -1, 1)
        val document = FolderItem("doc", "Notes.md", 2048, 1)
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ ->
                    FolderPage("LAN", if (id == root.id) listOf(child, document) else emptyList())
                }) {}
            }
        }
        rule.onNodeWithText(child.name).performClick()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        rule.onNodeWithText(document.name).performTouchInput { click(androidx.compose.ui.geometry.Offset(12f, 16f)) }
        rule.onNodeWithContentDescription(tr(R.string.select_named, document.name)).assertIsOn()
    }

    @Test fun deniedChildDropsTheRetainedGridAndDoesNotAllowSearch() {
        val ready = CompletableDeferred<FolderPage>()
        val child = FolderItem("child", "Work", -1, 1)
        val other = FolderItem("other", "Archive", -1, 1)
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ ->
                    if (id == root.id) FolderPage("Tailscale", listOf(child, other)) else ready.await()
                }) {}
            }
        }
        rule.onNodeWithText(child.name).performClick()
        val label = rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.read_only), "Tailscale"))
        label.assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).assertIsNotEnabled()
        rule.runOnIdle { ready.completeExceptionally(FolderError(msg(R.string.route_changed), invalidated = true)) }
        rule.onNodeWithText(tr(R.string.route_changed)).assertIsDisplayed()
        rule.onNodeWithText(other.name).assertDoesNotExist()
        label.assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).assertDoesNotExist()
    }

    @Test fun enteringDirectoryKeepsTheToolbarAndGridUntilTheChildIsReady() {
        FolderDisplay(grid = true, density = FolderDensity.FOUR).save(app)
        val ready = CompletableDeferred<FolderPage>()
        val child = FolderItem("child", "Work", -1, 1)
        val other = FolderItem("other", "Archive", -1, 1)
        val route = HistoryValue.LAN.stored
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(access = FolderAccess.ADD), {}, readPage = { id, _ ->
                    if (id == root.id) FolderPage(route, listOf(child, other)) else ready.await()
                }) {}
            }
        }
        settle()
        val label = rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.allow_add), route.historyLabel()))
        val search = rule.onNodeWithContentDescription(tr(R.string.search_files))
        val menu = rule.onNodeWithContentDescription(tr(R.string.folder_actions))
        val add = rule.onNodeWithContentDescription(tr(R.string.add))
        val controls = listOf(label, search, menu, add)
        fun bounds() = controls.map { it.fetchSemanticsNode().boundsInRoot }
        val before = bounds()
        fun toolbar(): Bitmap {
            val top = before[1].top.toInt()
            val image = screen()
            return Bitmap.createBitmap(image, 0, top, image.width, before.last().bottom.toInt() - top)
        }
        val image = toolbar()
        val previous = rule.onNodeWithText(other.name)
        val tile = previous.fetchSemanticsNode().boundsInRoot
        fun otherTile() = Bitmap.createBitmap(screen(), tile.left.toInt(), tile.top.toInt(), tile.width.toInt(), tile.height.toInt())
        val beforeTile = otherTile()
        rule.mainClock.autoAdvance = false
        rule.onNodeWithText(child.name).performClick()
        repeat(5) { frame ->
            rule.mainClock.advanceTimeByFrame()
            assertEquals(before, bounds())
            assertTrue("toolbar flashed at frame $frame", image.sameAs(toolbar()))
            rule.onNode(hasText(child.name) and SemanticsMatcher.keyIsDefined(SemanticsProperties.Heading)).assertDoesNotExist()
            rule.onNode(hasText(root.name) and SemanticsMatcher.keyIsDefined(SemanticsProperties.Heading)).assertIsDisplayed()
            assertTrue("grid flashed at frame $frame", beforeTile.sameAs(otherTile()))
        }
        rule.mainClock.autoAdvance = true
        previous.assertDoesNotExist()
        menu.assertIsEnabled()
        listOf(search, add).forEach { it.assertIsNotEnabled() }
        rule.mainClock.advanceTimeBy(350)
        rule.onNode(hasProgressBarRangeInfo(ProgressBarRangeInfo.Indeterminate)).assertExists()
        rule.runOnIdle { ready.complete(FolderPage(route, listOf(FolderItem("new", "Notes.txt", 30, 1)))) }
        rule.onNodeWithText("Notes.txt").assertIsDisplayed()
        previous.assertDoesNotExist()
        assertEquals(before, bounds())
        controls.drop(1).forEach { it.assertIsEnabled() }
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        assertEquals(before, bounds())
        previous.assertIsEnabled()
    }

    @Test fun returnedFolderCountsSurviveRepeatedParentHandleRenewal() {
        FolderDisplay(grid = true, density = FolderDensity.FOUR).save(app)
        var version = 0
        val reads = mutableListOf<String>()
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ ->
                    if (id == root.id) {
                        version++
                        FolderPage("Tailscale", List(3) { FolderItem("dir-$version-$it", "Folder $it", -1, 1) })
                    } else {
                        reads += id
                        if (reads.size > 3) awaitCancellation()
                        FolderPage("Tailscale", List(id.last().digitToInt() + 1) { FolderItem("doc$it", "Note $it.txt", 1, 1) })
                    }
                }) {}
            }
        }
        repeat(3) { index ->
            rule.onNodeWithText("Folder $index").performClick()
            rule.onNodeWithText("Note 0.txt").assertIsDisplayed()
            rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
            settle()
            for (n in 1..index + 1) {
                assertTrue("Missing count $n after $reads", rule.onNodeWithText(qty(R.plurals.items_count, n)).isDisplayed())
            }
        }
        assertEquals(listOf("dir-1-0", "dir-2-1", "dir-3-2"), reads)
        val count = rule.onNodeWithText(qty(R.plurals.items_count, 2), useUnmergedTree = true)
            .fetchSemanticsNode().boundsInRoot
        fun countImage() = Bitmap.createBitmap(screen(), count.left.toInt(), count.top.toInt(),
            count.width.toInt(), count.height.toInt())
        val before = countImage()
        rule.onNodeWithText("Folder 1").performClick()
        rule.waitForIdle()
        assertEquals("dir-4-1", reads.last())
        assertTrue(before.sameAs(countImage()))
    }

    @Test
    @Config(qualifiers = "en-rUS-w360dp-h800dp-mdpi", fontScale = 1.3f)
    fun refreshingKeepsTheRouteAndSearchInPlace() {
        val refreshed = CompletableDeferred<FolderPage>()
        val first = FolderPage("Tailscale", listOf(FolderItem("doc", "Notes.txt", 30, 1)))
        var reads = 0
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ ->
                    if (++reads == 1) first else refreshed.await()
                }) {}
            }
        }
        val route = rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.read_only), "Tailscale"))
        val search = rule.onNodeWithContentDescription(tr(R.string.search_files))
        fun bounds() = listOf(route, search).map { it.fetchSemanticsNode().boundsInRoot }
        val before = bounds()
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.refresh)).performClick()
        search.assertIsNotEnabled()
        assertEquals(before, bounds())
        rule.runOnIdle { refreshed.complete(first) }
        search.assertIsEnabled()
        assertEquals(before, bounds())
    }

    @Test fun pullingAtTheTopRefreshesOnlyOnceAndKeepsTheGridInPlace() {
        val refreshed = CompletableDeferred<FolderPage>()
        val page = FolderPage("LAN", files)
        var reads = 0
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ ->
                    if (++reads == 1) page else refreshed.await()
                }) {}
            }
        }
        settle()
        val grid = rule.onNodeWithTag("folder-items")
        val bounds = grid.fetchSemanticsNode().boundsInRoot
        grid.performTouchInput { swipeDown() }
        settle()
        assertEquals(2, reads)
        rule.onNodeWithContentDescription(tr(R.string.search_files)).assertIsNotEnabled()
        rule.runOnIdle { refreshed.complete(page) }
        settle()
        assertEquals(2, reads)
        assertEquals(bounds, grid.fetchSemanticsNode().boundsInRoot)
    }

    @Test fun directoryReadsOnlyShowProgressWhenSlowAndDoNotShiftTheControls() {
        val page = CompletableDeferred<FolderPage>()
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(access = FolderAccess.ADD), {}, readPage = { _, _ -> page.await() },
                    initialRoute = HistoryValue.LAN.stored) {}
            }
        }
        val progress = rule.onNode(hasProgressBarRangeInfo(ProgressBarRangeInfo.Indeterminate))
        val add = rule.onNodeWithContentDescription(tr(R.string.add))
        val initial = add.fetchSemanticsNode().boundsInRoot
        val route = rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.allow_add), tr(R.string.lan)))
        val subtitle = route.fetchSemanticsNode().boundsInRoot
        progress.assertDoesNotExist()
        rule.mainClock.advanceTimeBy(400)
        progress.assertExists()
        assertEquals(initial, add.fetchSemanticsNode().boundsInRoot)
        rule.runOnIdle { page.complete(FolderPage(HistoryValue.LAN.stored, listOf(FolderItem("doc", "资料.pdf", 30, 1)))) }
        progress.assertDoesNotExist()
        rule.onNodeWithText("资料.pdf").assertIsDisplayed()
        assertEquals(subtitle, route.fetchSemanticsNode().boundsInRoot)
        assertEquals(initial, add.fetchSemanticsNode().boundsInRoot)
    }

    @Test fun tappingVideoSearchResultPlaysTheVerifiedFileWithoutOpeningPreview() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        val player = app.installPlayer("viewer", "Viewer")
        app.folderDisplay.edit().putString("videoPlayer", player.flattenToString()).apply()
        val video = FolderItem("selected", "Ocean.mp4", 1000, 42)
        val page = FolderPage("LAN", listOf(video))
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ -> page },
                    readSearch = { _, _, _ -> page.copy(items = listOf(video.copy(id = "fresh"))) }) {}
            }
        }
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("Ocean")
        val label = tr(R.string.play_named, video.name)
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(label).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(video.name).performClick()
        rule.waitUntil(5000) { shadowOf(app).peekNextStartedActivity() != null }
        val view = shadowOf(app).nextStartedActivity
        assertEquals(player, view.component)
        assertEquals(video.copy(id = "fresh"), VideoPlayback.find(checkNotNull(view.data))?.item)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
    }

    @Test fun searchReusesFiveOceanCoversForPreviewAndShowsTheRoot() {
        val photos = List(5) { i -> FolderItem("FKT1image$i", "Ocean $i.jpg", 1000 + i.toLong(), 40L) }
        val page = FolderPage("LAN", photos)
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ -> page },
                    loadArtwork = { items, publish ->
                        batches += items
                        items.forEach { publish(it, samples[photos.indexOf(it)]) }
                    }, readSearch = { _, _, _ -> page.copy(items = photos.map { it.copy(id = it.id + "fresh") }) }) {}
            }
        }
        settle()
        assertEquals(photos, batches.flatten())
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("Ocean")
        rule.waitUntil(5000) { rule.onAllNodesWithText(photos.last().name).fetchSemanticsNodes().isNotEmpty() }
        rule.onAllNodesWithText(tr(R.string.root_directory)).assertCountEquals(5)
        val rendered = screen()
        val covers = photos.map { photo ->
            rule.onNodeWithContentDescription(tr(R.string.preview_named, photo.name)).assertHasClickAction().assertIsDisplayed()
            val bounds = rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, photo.name), useUnmergedTree = true)
                .assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            rendered.getPixel(bounds.center.x.toInt(), bounds.bottom.toInt() - 5)
        }
        assertEquals(photos.size, covers.distinct().size)
        assertEquals(samples.map { it.getPixel(it.width / 2, it.height / 2 + 70) }, covers)
        snapshot("search-ocean")
        val first = photos.first()
        rule.onNodeWithContentDescription(tr(R.string.preview_named, first.name)).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(first.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(first.name).assertIsDisplayed()
        assertEquals(photos, batches.flatten())
    }

    @Test fun uncachedVisibleSearchCoversAreFetchedTogetherOnlyAfterTheScan() {
        val photos = List(5) { i -> FolderItem("FKT1image$i", "Ocean $i.jpg", 1024, 42L) }
        val child = FolderItem("sub", "Trips", -1, 0)
        val first = FolderPage("LAN", listOf(child))
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ -> first },
                    loadArtwork = { items, publish ->
                        batches += items
                        items.forEach { publish(it, samples.first()) }
                    }, readSearch = { id, _, _ -> if (id == root.id) first else FolderPage("LAN", photos) }) {}
            }
        }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("Ocean")
        rule.waitUntil(5000) { rule.onAllNodesWithText(photos.last().name).fetchSemanticsNodes().isNotEmpty() }
        settle()
        val thumbnail = rule.onNodeWithContentDescription(tr(R.string.thumbnail_named, photos.last().name))
        rule.waitUntil(5000) { thumbnail.isDisplayed() }
        assertEquals(listOf(photos), batches)
        thumbnail.assertIsDisplayed()
        rule.onNodeWithText(photos.last().name).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(tr(R.string.close_preview)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        rule.onNode(hasSetTextAction()).assertTextContains("Ocean").assertIsNotFocused()
        settle()
        assertEquals(listOf(photos), batches)
    }

    @Test fun locatedResultsRemainVisibleWithoutFocusWhileRevalidating() {
        val files = List(35) { FolderItem("entry$it", "Ocean $it.txt", 30, 123L) }
        val page = FolderPage("LAN", files)
        val hold = CompletableDeferred<Unit>()
        val checking = CompletableDeferred<Unit>()
        var delayed = false
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ -> page }, readSearch = { _, _, _ ->
                    if (delayed) {
                        checking.complete(Unit)
                        hold.await()
                    }
                    page
                }) {}
            }
        }
        settle()
        try {
            rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
            rule.onNode(hasSetTextAction()).performTextInput("Ocean")
            val name = files.last().name
            rule.waitUntil(5000) { rule.onAllNodesWithText(files[0].name).fetchSemanticsNodes().isNotEmpty() }
            rule.onNode(hasScrollToIndexAction()).performScrollToIndex(32)
            rule.onNodeWithText(name).performScrollTo().assertIsDisplayed()
            val pos = rule.onNodeWithText(name).fetchSemanticsNode().boundsInRoot.top
            rule.onNodeWithText(name).performClick()
            rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.located, name)).fetchSemanticsNodes().isNotEmpty() }
            rule.runOnIdle { delayed = true }
            rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
            rule.waitUntil(5000) { checking.isCompleted }
            rule.onNode(hasSetTextAction()).assertTextContains("Ocean").assertIsNotFocused()
            rule.onNodeWithText(tr(R.string.indexing), substring = true).assertDoesNotExist()
            assertEquals(pos, rule.onNodeWithText(name).assertIsDisplayed().assertIsNotEnabled().fetchSemanticsNode().boundsInRoot.top)
        } finally { hold.complete(Unit) }
    }

    @Test @Config(qualifiers = "en-rUS-w320dp-h720dp-mdpi", fontScale = 1.3f)
    fun searchHeaderKeepsTheHintOnOneLineBesideRefresh() {
        show()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        val hint = mutableListOf<TextLayoutResult>()
        rule.onNodeWithText(tr(R.string.search_files), useUnmergedTree = true)
            .performSemanticsAction(SemanticsActions.GetTextLayoutResult) { it(hint) }
        assertEquals(1, hint.single().lineCount)
        val exit = rule.onNodeWithContentDescription(tr(R.string.exit_search)).getUnclippedBoundsInRoot()
        val refresh = rule.onNodeWithContentDescription(tr(R.string.refresh_index)).getUnclippedBoundsInRoot()
        val field = rule.onNode(hasSetTextAction()).assertIsFocused()
        val bounds = field.getUnclippedBoundsInRoot()
        assertEquals(rowInset + 48.dp, bounds.left)
        assertTrue(exit.right <= bounds.left && bounds.right <= refresh.left)
        field.performTextInput("doc")
        rule.onNodeWithContentDescription(tr(R.string.clear_search)).assertIsDisplayed().performClick()
        assertEquals(bounds, field.assertIsFocused().getUnclippedBoundsInRoot())
    }

    @Test fun searchHighlightsOnlyMatchingRunsInBothThemes() {
        val name = "年度报告.pdf"
        val search = FolderSearch(root.id, "LAN") { _, _ -> FolderPage("LAN", listOf(FolderItem("doc", name, 42, 0))) }
        val view = SearchView(search, ThumbnailDirectory("LAN", ""), FolderThumbnailPool(), peer, root.id, null)
        var colors by mutableStateOf(dayColors)
        rule.setContent {
            settings = LocalView.current
            MaterialTheme(colorScheme = colors) {
                Surface {
                    FolderSearchPanel(view, root.name, FolderOrder(), false, {}) { _, _, _ -> fail("unexpected action") }
                }
            }
        }
        rule.onNode(hasSetTextAction()).performTextInput("年报告")
        fun spans() = rule.onAllNodesWithText(name, useUnmergedTree = true).fetchSemanticsNodes()
            .singleOrNull()?.config?.get(SemanticsProperties.Text)?.single()?.spanStyles.orEmpty()
        rule.waitUntil(5000) { spans().isNotEmpty() }
        for (scheme in listOf(dayColors, nightColors)) {
            rule.runOnIdle { colors = scheme }
            val marks = spans()
            assertEquals(listOf("年", "报告"), marks.map { name.substring(it.start, it.end) })
            for (mark in marks) {
                assertEquals(scheme.tertiaryContainer, mark.item.background)
                assertEquals(scheme.onTertiaryContainer, mark.item.color)
                assertEquals(FontWeight.SemiBold, mark.item.fontWeight)
            }
            snapshot(if (scheme == dayColors) "search-day" else "search-night", dialog = false)
        }
    }

    @Test fun returningToProviderResultsRechecksAccessWithoutRepeatingTheQuery() {
        val hit = SearchName("", "Project", true)
        val requests = mutableListOf<String>()
        val allowed = AtomicBoolean(true)
        val validated = CompletableDeferred<Unit>()
        val search = FolderSearch(root.id, "LAN", verify = {
            if (!allowed.get()) throw FolderError(msg(R.string.share_unavailable), invalidated = true)
            validated.complete(Unit)
        }, provider = { q ->
            requests.add(q.text)
            ProviderMatches(q.text, ScanState(done = true), SearchResults(listOf(hit), 1, q.text.searchPattern()))
        }) { _, _ -> error("unexpected directory request") }
        val view = SearchView(search, ThumbnailDirectory("LAN", ""), FolderThumbnailPool(), peer, root.id, null)
        var showing by mutableStateOf(true)
        rule.setContent {
            BridgeTheme {
                if (showing) FolderSearchPanel(view, root.name, FolderOrder(), false, {}) { _, _, _ -> fail("unexpected action") }
            }
        }
        rule.onNode(hasSetTextAction()).performTextInput("Proj")
        rule.waitUntil(5000) { rule.onAllNodesWithText(hit.name).fetchSemanticsNodes().isNotEmpty() }
        fun resume() {
            rule.runOnIdle { showing = false }
            rule.onNodeWithText(hit.name).assertDoesNotExist()
            rule.runOnIdle { showing = true }
        }
        resume()
        rule.waitUntil(5000) { rule.onAllNodes(hasText(hit.name) and isEnabled()).fetchSemanticsNodes().isNotEmpty() }
        assertTrue(validated.isCompleted)
        rule.onNode(hasSetTextAction()).assertIsNotFocused()
        allowed.set(false)
        resume()
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.share_unavailable)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(hit.name).assertDoesNotExist()
        assertEquals(listOf("Proj"), requests)
    }

    @Test fun pendingQueryKeepsRowsButBlocksTheirActions() {
        val rows = listOf(SearchName("", "doc-one.pdf", false, 42), SearchName("", "doc-two.pdf", false, 42))
        val pause = AtomicBoolean()
        val entered = CountDownLatch(1)
        val resume = CountDownLatch(1)
        val search = FolderSearch("root", "LAN", stream = { sink, accepted ->
            accepted(STREAM_TREE)
            sink(object : AbstractList<SearchName>() {
                override val size = rows.size
                override fun get(index: Int): SearchName {
                    if (pause.compareAndSet(true, false)) {
                        entered.countDown()
                        check(resume.await(10, TimeUnit.SECONDS))
                    }
                    return rows[index]
                }
            })
            FolderPage("LAN", treeOp = STREAM_TREE)
        }, verify = {}) { _, _ -> error("pending row was opened") }
        val view = SearchView(search, ThumbnailDirectory("LAN", ""), FolderThumbnailPool(), peer, root.id, null)
        rule.setContent {
            BridgeTheme {
                FolderSearchPanel(view, root.name, FolderOrder(), false, {}) { _, _, _ -> fail("unexpected action") }
            }
        }
        val field = rule.onNode(hasSetTextAction())
        field.performTextInput("doc")
        val old = rows.first().name
        rule.waitUntil(5000) { rule.onAllNodesWithText(old).fetchSemanticsNodes().isNotEmpty() }
        try {
            pause.set(true)
            field.performTextInput("-t")
            rule.waitUntil(5000) { entered.count == 0L }
            rule.mainClock.advanceTimeByFrame()
            rule.onNodeWithText(old).assertIsDisplayed().assertIsNotEnabled()
            rule.onNodeWithContentDescription(tr(R.string.preview_named, old)).assertIsNotEnabled()
            rule.onNodeWithContentDescription(tr(R.string.more_actions, old)).assertIsNotEnabled()
            rule.onNodeWithText(old).performTouchInput { click() }
        } finally { resume.countDown() }
        rule.waitUntil(5000) { rule.onAllNodesWithText(old).fetchSemanticsNodes().isEmpty() }
        rule.onNodeWithText(rows.last().name).assertIsDisplayed().assertIsEnabled()
        rule.onNodeWithContentDescription(tr(R.string.preview_named, rows.last().name)).assertIsEnabled()
        field.performTextInput("x")
        rule.waitUntil(5000) { rule.onAllNodesWithText(rows.last().name).fetchSemanticsNodes().isEmpty() }
    }

    @Test fun idleSearchWaitsForDemandAndStillClearsRevokedResults() {
        val entered = CompletableDeferred<Unit>()
        val resume = CompletableDeferred<Unit>()
        val denied = AtomicBoolean()
        var requests = 0
        val search = FolderSearch("root", "LAN", stream = { sink, accepted ->
            accepted(STREAM_TREE)
            requests++
            sink(listOf(SearchName("/doc-$requests.pdf", false)))
            if (requests == 2) {
                entered.complete(Unit)
                resume.await()
            }
            FolderPage("LAN", treeOp = STREAM_TREE)
        }, verify = {
            if (denied.get()) throw FolderError(msg(R.string.refresh_share_route))
        }) { _, _ -> error("unexpected read") }
        val view = SearchView(search, ThumbnailDirectory("LAN", ""), FolderThumbnailPool(), peer, root.id, null)
        rule.setContent {
            BridgeTheme {
                FolderSearchPanel(view, root.name, FolderOrder(), false, {}) { _, _, _ -> fail("unexpected action") }
            }
        }
        rule.mainClock.advanceTimeBy(6000)
        assertEquals(0, requests)
        rule.onNode(hasSetTextAction()).performTextInput("doc")
        rule.waitUntil(5000) { rule.onAllNodesWithText("doc-1.pdf").fetchSemanticsNodes().isNotEmpty() }
        try {
            ShadowSystemClock.advanceBy(Duration.ofMinutes(2))
            rule.mainClock.advanceTimeBy(5100)
            rule.runOnIdle { assertEquals(1, requests) }
            rule.onNode(hasSetTextAction()).performTextInput("-")
            rule.waitUntil(5000) { entered.isCompleted }
            rule.onNodeWithText("doc-1.pdf").assertIsDisplayed().assertIsNotEnabled()
            rule.onNodeWithText("doc-2.pdf").assertDoesNotExist()
        } finally { resume.complete(Unit) }
        rule.waitUntil(5000) { rule.onAllNodesWithText("doc-2.pdf").fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("doc-1.pdf").assertDoesNotExist()
        rule.onNodeWithText("doc-2.pdf").assertIsEnabled()
        denied.set(true)
        rule.mainClock.advanceTimeBy(5100)
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.refresh_share_route)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("doc-2.pdf").assertDoesNotExist()
        assertEquals(2, requests)
    }

    @Test fun locatingPartialResultWaitsForScanChannelRelease() {
        val subfolder = FolderItem("child", "nested", -1, 0)
        val report = FolderItem("report", "example.pdf", 0, 0)
        val page = FolderPage(HistoryValue.LAN.stored, listOf(report, subfolder))
        val scanning = CompletableDeferred<Unit>()
        val retiring = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        val released = CompletableDeferred<Unit>()
        val overlap = CompletableDeferred<Unit>()
        rule.setContent {
            LaunchedEffect(Unit) {
                val uiThread = Thread.currentThread()
                released.await()
                assertSame("scan completion resumed UI work off thread", uiThread, Thread.currentThread())
            }
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { _, _ -> page },
                    readSearch = { id, _, _ ->
                        if (id == subfolder.id) {
                            scanning.complete(Unit)
                            try { awaitCancellation() } finally {
                                retiring.complete(Unit)
                                withContext(NonCancellable) { release.await() }
                                released.complete(Unit)
                            }
                        }
                        if (scanning.isCompleted && !released.isCompleted) overlap.complete(Unit)
                        page
                    }) {}
            }
        }
        try {
            settle()
            rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
            rule.onNode(hasSetTextAction()).performTextInput("example")
            rule.waitUntil(5000) {
                scanning.isCompleted && rule.onAllNodesWithText(report.name).fetchSemanticsNodes().isNotEmpty()
            }
            rule.onNodeWithText(report.name).performClick()
            rule.waitUntil(5000) { retiring.isCompleted }
            settle()
        } finally { release.complete(Unit) }
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.located, report.name)).fetchSemanticsNodes().isNotEmpty() }
        assertFalse("locate reused a channel still owned by the scan", overlap.isCompleted)
    }

    @Test fun repeatedLocationsKeepTheirOwnPageAndNotice() {
        val children = listOf(FolderItem("left", "甲", -1, 0), FolderItem("right", "乙", -1, 0))
        val reports = listOf(FolderItem("first", "sample-one.pdf", 0, 0),
            FolderItem("second", "sample-two.pdf", 42, 0))
        val pagesRead = mutableListOf<String>()
        fun page(id: String) = FolderPage(HistoryValue.LAN.stored, when (id) {
            root.id -> children
            else -> listOf(reports[children.indexOfFirst { it.id == id }])
        })
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ -> pagesRead += id; page(id) },
                    readSearch = { id, _, _ -> page(id) }) {}
            }
        }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("sample")
        for (index in listOf(0, 1, 0)) {
            val item = reports[index]
            val path = hasText("/" + children[index].name) and hasClickAction() and isEnabled()
            rule.waitUntil(5000) { rule.onAllNodes(path).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(item.name).assertIsDisplayed()
            rule.onNode(path).performClick()
            settle()
            val notice = tr(R.string.located, item.name)
            rule.waitUntil(5000) { rule.onAllNodesWithText(notice).fetchSemanticsNodes().isNotEmpty() }
            settle()
            rule.onNodeWithText(notice).assertIsDisplayed()
            rule.onNodeWithText(item.name).assertIsDisplayed()
            rule.onNodeWithText(reports[1 - index].name).assertDoesNotExist()
            rule.onNodeWithContentDescription(tr(R.string.folder_actions)).assertIsDisplayed()
            rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
            settle()
            rule.onNode(hasSetTextAction()).assertTextContains("sample").assertIsNotFocused()
        }
        assertEquals(listOf(root.id), pagesRead)
    }

    @Test fun backFromSearchDescendantStopsAtResultDirectory() {
        val hit = FolderItem("hit", "Project", -1, 0)
        val child = FolderItem("child", "Design", -1, 0)
        fun page(id: String) = FolderPage("LAN", when (id) {
            root.id -> listOf(hit)
            hit.id -> listOf(child)
            else -> emptyList()
        })
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ -> page(id) },
                    readSearch = { id, _, _ -> page(id) }) {}
            }
        }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNode(hasSetTextAction()).performTextInput("Proj")
        rule.waitUntil(5000) { rule.onAllNodesWithText(hit.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(hit.name).performClick()
        rule.waitUntil(5000) { rule.onAllNodesWithText(child.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(child.name).performClick()
        settle()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        rule.onNodeWithText(child.name).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNode(hasSetTextAction()).assertTextContains("Proj")
    }

    @Test fun movingAboveANestedResultReplacesOnlyItsOwnBoundary() {
        val project = FolderItem("p", "Project", -1, 0)
        val design = FolderItem("d", "Design", -1, 0)
        val icons = FolderItem("i", "Icons", -1, 0)
        fun page(id: String) = FolderPage("LAN", when (id) {
            root.id -> listOf(project)
            project.id -> listOf(design)
            design.id -> listOf(icons)
            else -> emptyList()
        })
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ -> page(id) },
                    readSearch = { id, _, _ -> page(id) }) {}
            }
        }
        settle()
        fun search(query: String, name: String) {
            rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
            rule.onNode(hasSetTextAction()).performTextInput(query)
            rule.waitUntil(5000) { rule.onAllNodes(hasText(name) and isEnabled()).fetchSemanticsNodes().isNotEmpty() }
            rule.onNodeWithText(name).performClick()
            rule.waitUntil(5000) { rule.onAllNodesWithContentDescription(tr(R.string.folder_actions)).fetchSemanticsNodes().isNotEmpty() }
            settle()
        }
        val back = rule.onNodeWithContentDescription(tr(R.string.back))
        rule.onNodeWithText(root.name).assertIsDisplayed()
        search("Proj", project.name)
        search("Ico", icons.name)
        rule.onNodeWithText(icons.name).performClick()
        rule.onNodeWithText(design.name).performClick()
        settle()
        rule.onNodeWithText(icons.name).assertHasClickAction().performClick()
        settle()
        back.performClick()
        settle()
        rule.onNodeWithText(icons.name).assertHasClickAction()
        rule.onNodeWithText(design.name).performClick()
        rule.onNodeWithText(root.name).performScrollTo().performClick()
        settle()
        rule.onNodeWithText(root.name).assertIsDisplayed()
        back.performClick()
        rule.onNode(hasSetTextAction()).assertTextContains("Ico").assertIsNotFocused()
        rule.onNodeWithContentDescription(tr(R.string.exit_search)).performClick()
        settle()
        rule.onNodeWithText(design.name).assertHasClickAction()
        back.performClick()
        rule.onNode(hasSetTextAction()).assertTextContains("Proj").assertIsNotFocused()
    }

    @Test fun fuzzySearchLocatesNestedFile() {
        val child = FolderItem("child", "资料", -1, 0)
        val report = FolderItem("report", "年度报告.pdf", 32, 0)
        fun page(id: String) = FolderPage(HistoryValue.LAN.stored, listOf(if (id == root.id) child else report))
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, _ -> page(id) },
                    readSearch = { id, _, _ -> page(id) }) {}
            }
        }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.search_files)).performClick()
        rule.onNodeWithText("fzf 模糊").assertDoesNotExist()
        rule.onNode(hasSetTextAction()).performTextInput("年报")
        settle()
        rule.waitUntil(5000) { rule.onAllNodesWithText(report.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText("/资料").performClick()
        settle()
        rule.waitUntil(5000) { rule.onAllNodesWithText(tr(R.string.located, report.name)).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithText(report.name).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        rule.waitUntil(5000) { rule.onAllNodesWithText("/资料").fetchSemanticsNodes().isNotEmpty() }
        rule.onNode(hasSetTextAction()).assertTextContains("年报")
        rule.runOnIdle { app.onTrimMemory(80) }
        settle()
        rule.onNodeWithText(report.name).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.memory_index_cleared)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.refresh_index)).performClick()
        settle()
        rule.waitUntil(5000) { rule.onAllNodesWithText(report.name).fetchSemanticsNodes().isNotEmpty() }
        rule.onNodeWithContentDescription(tr(R.string.clear_search)).performClick()
        settle()
        rule.onNodeWithText(report.name).assertDoesNotExist()
    }

    @Test fun explicitDetailsWarmOneDirectoryAndBackDoesNotWaitForValidation() {
        val rows = List(90) { FolderItem("dir$it", "资料 $it", -1, 0) }
        val child = rows[43]
        val requests = mutableListOf<Pair<String, String>>()
        var cancelled = false
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { id, start, query, tail ->
                    requests += id to query.token
                    assertEquals(0, start)
                    when {
                        id == child.id -> {
                            assertEquals(true, tail)
                            FolderPage("Tailscale", files, more = true, token = "child", total = 4321)
                        }
                        query.token.isNotEmpty() -> {
                            assertEquals(true, tail)
                            try { awaitCancellation() } finally { cancelled = true }
                        }
                        else -> FolderPage("Tailscale", rows, token = "parent")
                    }
                }) {}
            }
        }
        settle()
        rule.onNodeWithTag("folder-items").performScrollToIndex(41)
        settle()
        val before = rule.onNodeWithText(child.name).fetchSemanticsNode().boundsInRoot.top
        assertEquals(listOf("FKS1root" to ""), requests)
        rule.onNodeWithContentDescription(tr(R.string.details_named, child.name)).performClick()
        settle()
        rule.onNodeWithText(tr(R.string.folder_details)).assertIsDisplayed()
        rule.onAllNodesWithText(qty(R.plurals.items_count, 4321)).onLast().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.open_folder)).performClick()
        settle()
        rule.onNodeWithText(names.first()).assertIsDisplayed()
        assertEquals(listOf("FKS1root" to "", child.id to ""), requests)

        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals("FKS1root" to "parent", requests.last())
        assertEquals(before, rule.onNodeWithText(child.name).fetchSemanticsNode().boundsInRoot.top)
        rule.onNodeWithText(qty(R.plurals.items_count, 4321)).assertIsDisplayed()
        rule.onNodeWithText(child.name).performClick()
        settle()
        assertTrue(cancelled)
        rule.onNodeWithText(names.first()).assertIsDisplayed()
        assertEquals(3, requests.size)
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.refresh)).performClick()
        settle()
        assertEquals(4, requests.size)
        assertEquals(child.id to "", requests.last())
    }

    @Test fun gridDetailsCancelOnDismissAndNeverCountAPartialLegacyPage() {
        FolderDisplay(grid = true, density = FolderDensity.FOUR).save(app)
        var cancelled = false
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, start ->
                    pages += id to start
                    if (id == files[1].id) {
                        try { awaitCancellation() } finally { cancelled = true }
                    }
                    FolderPage("Tailscale", files, more = true)
                }) {}
            }
        }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.details_named, names[1])).assertDoesNotExist()
        rule.onNodeWithText(names[1]).performSemanticsAction(SemanticsActions.OnLongClick)
        settle()
        rule.onNodeWithText(tr(R.string.counting)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        settle()
        assertTrue(cancelled)
        rule.onNodeWithText(names[0]).performTouchInput { longClick() }
        settle()
        rule.onNodeWithText(tr(R.string.count_paging)).assertIsDisplayed()
        rule.onNodeWithText(qty(R.plurals.items_count, 128)).assertDoesNotExist()
        assertEquals(listOf(root.id to 0, files[1].id to 0, files[0].id to 0), pages)
    }

    @Test fun backAndFreshListingsReuseOnlyMatchingThumbnailVersions() {
        show()
        rule.mainClock.advanceTimeBy(900)
        rule.waitForIdle()
        val first = batches.flatten()
        assertTrue(first.isNotEmpty())
        rule.onNodeWithText(names[0]).performClick()
        settle()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals(first, batches.flatten())
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).performClick()
        rule.onNodeWithText(tr(R.string.refresh)).performClick()
        settle()
        assertEquals(first, batches.flatten())
        assertEquals(root.id to 0, pages.last())
    }

    @Test fun backKeepsRowsVisibleUntilExpiredSnapshotIsReplaced() {
        val replacement = CompletableDeferred<FolderPage>()
        val requests = mutableListOf<String>()
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { id, _, query, tail ->
                    if (id != "FKS1root") FolderPage("Tailscale", token = "child") else {
                        requests += query.token
                        if (requests.size > 1) assertEquals(true, tail)
                        when {
                            requests.size == 1 -> FolderPage("Tailscale", files.take(2), token = "old")
                            query.token == "old" -> throw DirectoryUnavailable(SORT_EXPIRED)
                            else -> replacement.await()
                        }
                    }
                }) {}
            }
        }
        settle()
        rule.onNodeWithText(names[0]).performClick()
        settle()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals(listOf("", "old", ""), requests)
        rule.onNodeWithText(names[1]).assertIsDisplayed()
        rule.onNodeWithText("目录索引已失效", substring = true).assertDoesNotExist()
        rule.onNode(hasProgressBarRangeInfo(ProgressBarRangeInfo.Indeterminate)).assertDoesNotExist()
        rule.runOnIdle {
            replacement.complete(FolderPage("Tailscale", listOf(FolderItem("new-dir", "新目录", -1, 0)), token = "new"))
        }
        settle()
        rule.onNodeWithText("新目录").assertIsDisplayed()
        rule.onNodeWithText(names[1]).assertDoesNotExist()
    }

    @Test fun unchangedReturnRenewsHandlesWithoutReplacingTilesOrReloadingArtwork() {
        val replacement = CompletableDeferred<FolderPage>()
        val requests = mutableListOf<Pair<String, String>>()
        fun parent(token: String) = FolderPage(HistoryValue.LAN.stored, files.take(8).mapIndexed { i, file ->
            file.copy(id = "FKT1$token$i")
        }, token = token)
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, loadArtwork = { items, show ->
                    batches += items
                    items.forEach { show(it, samples.first()) }
                }, readSorted = { id, _, query, _ ->
                    requests += id to query.token
                    when {
                        id != "FKS1root" -> FolderPage(HistoryValue.LAN.stored, token = "child")
                        requests.size == 1 -> parent("old")
                        query.token == "old" -> throw DirectoryUnavailable(SORT_EXPIRED)
                        else -> replacement.await()
                    }
                }) {}
            }
        }
        settle()
        val initial = batches.toList()
        assertTrue(initial.isNotEmpty())
        rule.onNodeWithText(names[0]).performClick()
        settle()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals("FKS1root" to "", requests.last())
        val tile = rule.onNodeWithText(names[2]).fetchSemanticsNode()
        val before = screen()
        rule.runOnIdle { replacement.complete(parent("new")) }
        settle()
        val after = rule.onNodeWithText(names[2]).fetchSemanticsNode()
        assertEquals(tile.id, after.id)
        assertEquals(tile.boundsInRoot, after.boundsInRoot)
        assertTrue(before.sameAs(screen()))
        assertEquals(initial, batches)
        rule.onNodeWithText(names[0]).performClick()
        settle()
        assertEquals("FKT1new0" to "", requests.last())
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals("FKS1root" to "new", requests.last())
    }

    @Test fun backAfterMemoryTrimRebuildsAtSavedPositionWithoutManualReload() {
        val requests = mutableListOf<Pair<Int, String>>()
        var returning = false
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { id, start, query, tail ->
                    if (id != "FKS1root") FolderPage("Tailscale", token = "child") else {
                        if (returning) {
                            assertEquals(true, tail)
                            requests += start to query.token
                            if (query.token == "old") throw DirectoryUnavailable(SORT_EXPIRED)
                        }
                        val token = if (returning) "new" else "old"
                        val rows = List(128) { FolderItem("$token-${start + it}", "$token 目录 ${start + it}", -1, 0) }
                        FolderPage("Tailscale", rows, more = start == 0, token = token, total = 256)
                    }
                }) {}
            }
        }
        settle()
        rule.onNodeWithTag("folder-items").performScrollToIndex(140)
        settle()
        val top = rule.onNodeWithText("old 目录 142").fetchSemanticsNode().boundsInRoot.top
        rule.onNodeWithText("old 目录 142").performClick()
        settle()
        rule.runOnIdle {
            app.onTrimMemory(80)
            returning = true
        }
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertEquals(listOf(0 to "", 128 to "new"), requests)
        assertEquals(top, rule.onNodeWithText("new 目录 142").fetchSemanticsNode().boundsInRoot.top)
        rule.onNodeWithText("目录索引已失效", substring = true).assertDoesNotExist()
    }

    @Test fun deniedReturnCheckClearsCachedListing() {
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { id, _, query, _ ->
                    if (query.token.isNotEmpty()) throw FolderError(UiMessage { "共享已撤销" }, invalidated = true)
                    FolderPage("Tailscale", if (id == "FKS1root") files.take(2) else emptyList(), token = id)
                }) {}
            }
        }
        settle()
        rule.onNodeWithText(names[0]).performClick()
        settle()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        rule.onNodeWithText("共享已撤销").assertIsDisplayed()
        rule.onNodeWithText(names[0]).assertDoesNotExist()
        rule.onNodeWithText(names[1]).assertDoesNotExist()
    }

    @Test fun backCancelsPendingWindowRead() {
        var cancelled = false
        var started = false
        rule.setContent {
            var open by remember { mutableStateOf(true) }
            if (open) BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { _, start, _, _ ->
                    if (start != 0) {
                        started = true
                        try { awaitCancellation() } finally { cancelled = true }
                    }
                    FolderPage("Tailscale", files, more = true, token = "T", total = 300)
                }) { open = false }
            }
        }
        settle()
        rule.onNodeWithTag("folder-items").performScrollToIndex(130)
        settle()
        assertTrue(started)
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        settle()
        assertTrue(cancelled)
    }

    @Test fun legacySinglePageCanSortWithoutNetworkOrLosingDisplaySettings() {
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root, {}, readPage = { id, start ->
                    pages.add(id to start)
                    FolderPage("Tailscale", listOf(FolderItem("A", "文件2", 5, 20), FolderItem("B", "文件10", 10, 10)))
                }) {}
            }
        }
        settle()
        chooseView(R.string.size, R.string.largest_first)
        val top = rule.onNodeWithText("文件10").fetchSemanticsNode().boundsInRoot.top
        assertTrue(top < rule.onNodeWithText("文件2").fetchSemanticsNode().boundsInRoot.top)
        assertEquals(listOf(root.id to 0), pages)
    }

    @Test fun expiredIndexWhilePagingRebuildsWithoutMixingRows() {
        val requests = mutableListOf<Pair<Int, String>>()
        var version = 0
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { _, start, query, tail ->
                    if (requests.isNotEmpty()) assertEquals(true, tail)
                    requests += start to query.token
                    if (query.token == "T1") throw DirectoryUnavailable(SORT_EXPIRED)
                    if (start == 0) version++
                    val items = List(128) { FolderItem("$version-${start + it}", "版本$version 条目${start + it}", 1, 0) }
                    FolderPage("Tailscale", items, more = start == 0, token = "T$version", total = 256)
                }) {}
            }
        }
        settle()
        rule.onNodeWithTag("folder-items").performScrollToIndex(129)
        settle()
        rule.onNodeWithText("版本2 条目129").assertIsDisplayed()
        rule.onNodeWithTag("folder-items").performScrollToIndex(0)
        settle()
        rule.onNodeWithText("版本2 条目0").assertIsDisplayed()
        assertEquals(listOf(0 to "", 128 to "T1", 0 to "", 128 to "T2"), requests)
    }

    @Test fun expiredIndexWaitsForDeselectAndStopsIfReplacementAlsoExpires() {
        val requests = mutableListOf<Pair<Int, String>>()
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { _, start, query, _ ->
                    requests += start to query.token
                    if (start != 0) throw DirectoryUnavailable(SORT_EXPIRED)
                    FolderPage("Tailscale", files, more = true, token = "T${requests.size}", total = 257)
                }) {}
            }
        }
        settle()
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[2])).performClick()
        rule.onNodeWithTag("folder-items").performScrollToIndex(125)
        settle()
        rule.onNodeWithText(tr(R.string.refresh_after_selection)).assertIsDisplayed()
        assertEquals(listOf(0 to "", 128 to "T1"), requests)
        rule.onNodeWithText(tr(R.string.deselect)).performClick()
        settle()
        rule.onNodeWithText(tr(R.string.cached_directory)).assertIsDisplayed()
        rule.mainClock.advanceTimeBy(2000)
        assertEquals(listOf(0 to "", 128 to "T1", 0 to "", 128 to "T3"), requests)
        rule.onNodeWithText(tr(R.string.refresh)).performClick()
        settle()
        rule.onNodeWithText(names[0]).assertIsDisplayed()
    }

    @Test fun tooLargeRequiresExplicitLegacyChoice() {
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readPage = { id, start ->
                    pages.add(id to start)
                    FolderPage("Tailscale", files, more = true)
                }, readSorted = { _, _, _, _ -> throw DirectoryUnavailable(SORT_LIMIT) }) {}
            }
        }
        settle()
        assertTrue(pages.isEmpty())
        rule.onNodeWithText(tr(R.string.browse_legacy)).performClick()
        settle()
        rule.onNodeWithText(tr(R.string.page_only_sort)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.next_page)).assertIsDisplayed()
        assertEquals(listOf("FKS1root" to 0), pages)
    }

    @Test fun indexedWindowLoadsOnDemandAndResortsOnceOnDismiss() {
        val requests = mutableListOf<Pair<Int, SortedQuery>>()
        val entries = List(641) { FolderItem("entry$it", "条目$it.txt", it.toLong(), 10L) }
        rule.setContent {
            BridgeTheme {
                FolderBrowser(peer, true, root.copy(id = "FKS1root"), {}, readSorted = { _, start, query, _ ->
                    requests += start to query
                    val result = if (query.order.descending) entries.reversed() else entries
                    FolderPage(HistoryValue.LAN.stored, result.drop(start).take(128), start + 128 < entries.size,
                        token = "snapshot", total = entries.size)
                }) {}
            }
        }
        settle()
        assertEquals(listOf(0), requests.map { it.first })
        rule.onNodeWithText(tr(R.string.next_page)).assertDoesNotExist()
        rule.onNodeWithTag("folder-items").performScrollToIndex(120)
        settle()
        assertEquals(listOf(0, 128), requests.map { it.first })
        rule.onNodeWithTag("folder-items").performScrollToIndex(320)
        settle()
        rule.onNodeWithText("条目320.txt").assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.select_named, "条目320.txt")).performClick()
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.sort_after_selection)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        rule.onNodeWithText(tr(R.string.deselect)).performClick()
        val before = requests.size
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.size)).performClick()
        rule.onNodeWithText(tr(R.string.largest_first)).performClick()
        rule.onNodeWithText(tr(R.string.folders_first)).performScrollTo().assertIsOn().performClick().assertIsOff()
        assertEquals(before, requests.size)
        rule.onNodeWithText(tr(R.string.done)).performClick()
        settle()
        assertEquals(before + 1, requests.size)
        assertEquals(0 to SortedQuery(FolderOrder(SortField.SIZE, true, false), "snapshot"), requests.last())
        rule.onNodeWithText("条目640.txt").assertIsDisplayed()
        val prefs = app.getSharedPreferences("folder-display", 0)
        assertEquals("SIZE", prefs.getString("sortField", null))
        assertTrue(prefs.getBoolean("sortDescending", false))
        assertFalse(prefs.getBoolean("foldersFirst", true))
    }

    @Test fun onlyVisibleFilesLoadedAndSelectionSurvivesViewSwitch() {
        show()
        snapshot("list")
        val initial = batches.flatten()
        assertTrue("visible $initial", initial.size in 1..12)
        assertTrue(initial.all { it.hasThumbnail && files.indexOf(it) <= 12 })
        assertEquals(initial.distinct(), initial)
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[2])).performClick()
        rule.onNodeWithText(tr(R.string.download_selection, 1)).assertIsDisplayed()
        chooseView(R.string.grid_view)
        rule.onNodeWithText(tr(R.string.download_selection, 1)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[2])).assertIsOn()
        assertEquals(initial, batches.flatten())
        snapshot("select")
        rule.onNodeWithText(tr(R.string.select_page)).performClick()
        rule.onNodeWithText(tr(R.string.download_selection, 126)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.deselect)).performClick()
        settle()
        snapshot("grid")
        assertEquals(1, pages.size)
        batches.flatten().drop(initial.size).forEach { rule.onNodeWithText(it.name).assertIsDisplayed() }
        assertEquals(batches.flatten().distinct(), batches.flatten())
        rule.onNodeWithTag("folder-items").performScrollToIndex(72)
        settle()
        val scrolled = batches.flatten()
        assertTrue(scrolled.any { files.indexOf(it) in 72..90 })
        assertFalse(scrolled.any { files.indexOf(it) in 20..60 })
        chooseView(R.string.list_view)
        rule.onNodeWithText(files[72].name).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.next_page)).performClick()
        rule.onNodeWithText("子目录中的文档.txt").assertIsDisplayed()
        assertEquals(listOf(root.id to 0, root.id to FOLDER_PAGE_SIZE), pages)
        rule.onNodeWithText(tr(R.string.previous_page)).performClick()
        rule.onNodeWithText(names[0]).performClick()
        rule.onNodeWithText("子目录中的文档.txt").assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        rule.onNodeWithText(names[0]).assertIsDisplayed()
    }

    @Test fun gridReflowsAtEveryDensityWithoutRefetchingVisibleFiles() {
        show()
        assertColumns(1)
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.list_view)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.grid_view)).performClick()
        rule.onNodeWithText(tr(R.string.auto)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.update_for_sort), substring = true).assertIsDisplayed()
        settle()
        snapshot("display")
        rule.onNodeWithText(tr(R.string.done)).performClick()
        settle()
        assertColumns(4)
        snapshot("auto")
        val densities = listOf(2 to R.string.columns_two, 3 to R.string.columns_three,
            4 to R.string.columns_four, 5 to R.string.columns_five)
        for ((columns, label) in densities) {
            val loaded = batches.size
            chooseView(label)
            assertColumns(columns)
            batches.drop(loaded).flatten().forEach { rule.onNodeWithText(it.name).assertIsDisplayed() }
            snapshot("grid-$columns")
        }
        val menu = rule.onNodeWithContentDescription(tr(R.string.more_actions, names[2]))
        menu.assertWidthIsAtLeast(48.dp).assertHeightIsAtLeast(48.dp)
        val caption = rule.onNodeWithText(names[2], useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        assertTrue(menu.fetchSemanticsNode().boundsInRoot.bottom <= caption.top)
        menu.performClick()
        rule.onNodeWithText(tr(R.string.select_download)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[2])).assertIsOn()
            .assertWidthIsAtLeast(48.dp).assertHeightIsAtLeast(48.dp)
        assertTrue(batches.all { it.size in 1..THUMBNAIL_BATCH })
        assertEquals(batches.flatten().distinct(), batches.flatten())
        assertEquals(1, pages.size)
    }

    @Test fun galleryActionsAcceptPhotosAndVideosButNotMixedDocuments() {
        show()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, names[2])).performClick()
        rule.onNodeWithText(tr(R.string.save_gallery)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.select_download)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[3])).performClick()
        rule.onNodeWithContentDescription(tr(R.string.save_gallery)).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[4])).performClick()
        rule.onNodeWithContentDescription(tr(R.string.save_gallery)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.download_selection, 3)).assertIsDisplayed()
    }

    @Test fun gridRowHeightAdaptsPerRowAndAlignsTitlesAtTop() {
        show()
        chooseView(R.string.grid_view, R.string.columns_three)
        val row0FolderCard = rule.onNodeWithText(names[0]).fetchSemanticsNode().boundsInRoot
        val row0FileCard = rule.onNodeWithText(names[2]).fetchSemanticsNode().boundsInRoot
        assertEquals(row0FolderCard.top, row0FileCard.top)
        assertEquals(row0FolderCard.bottom, row0FileCard.bottom)
        val row0FolderTitle = rule.onNodeWithText(names[0], useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        val row0FileTitle = rule.onNodeWithText(names[2], useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        assertEquals(row0FolderTitle.top, row0FileTitle.top)
        val row1Card = rule.onNodeWithText(names[5]).fetchSemanticsNode().boundsInRoot
        val row2Card = rule.onNodeWithText(names[6]).fetchSemanticsNode().boundsInRoot
        assertTrue("1-line row (${row2Card.height}) should be shorter than 2-line row (${row1Card.height})",
            row2Card.height < row1Card.height)
    }

    @Test fun densityChangeInSubdirectoryDoesNotNavigateOrReload() {
        show()
        rule.onNodeWithText(names[0]).performClick()
        rule.onNodeWithText("子目录中的文档.txt").performClick()
        chooseView(R.string.grid_view, R.string.columns_four)
        rule.onNodeWithContentDescription(tr(R.string.select_named, "子目录中的文档.txt")).assertIsOn()
        rule.onNodeWithContentDescription(tr(R.string.exit_selection)).performClick()
        rule.onNodeWithText(names[0]).assertIsDisplayed()
        assertEquals(listOf(root.id to 0, files.first().id to 0), pages)
    }

    @Test fun offRowAnchorAndMultiSelectionSurviveRepeatedDensityChanges() {
        show()
        rule.onNodeWithTag("folder-items").performScrollToIndex(73)
        settle()
        for (index in 73..74) rule.onNodeWithContentDescription(tr(R.string.select_named, files[index].name)).performClick()
        val loaded = batches.size
        val options = listOf(R.string.grid_view, R.string.columns_five, R.string.columns_four,
            R.string.columns_two, R.string.list_view)
        for (option in options) {
            chooseView(option)
            rule.onNodeWithText(tr(R.string.download_selection, 2)).assertIsDisplayed()
            for (index in 73..74) {
                rule.onNodeWithContentDescription(tr(R.string.select_named, files[index].name)).assertIsDisplayed().assertIsOn()
            }
            if (option == R.string.columns_five) snapshot("dense-selection")
        }
        rule.onNodeWithText(files[72].name).assertIsNotDisplayed()
        assertEquals(loaded, batches.size)
        assertEquals(listOf(root.id to 0), pages)
    }

    @Test fun returningFromDenserLastRowsKeepsTheEndInView() {
        show()
        rule.onNodeWithTag("folder-items").performScrollToIndex(files.lastIndex)
        settle()
        rule.onNodeWithText(files.last().name).assertIsDisplayed()
        chooseView(R.string.grid_view, R.string.columns_five)
        rule.onNodeWithText(files.last().name).assertIsDisplayed()
        chooseView(R.string.list_view)
        rule.onNodeWithText(files.last().name).assertIsDisplayed()
    }

    @Test fun legacyGridRetainsAllFlagsAndSavesOnlyDisplayOptions() {
        val prefs = app.getSharedPreferences("folder-display", 0)
        prefs.edit().clear().putBoolean("grid", true).putBoolean("thumbnails", false)
            .putBoolean("remoteThumbnails", true).putBoolean("choosePlayer", true).commit()
        show()
        assertColumns(4)
        chooseView(R.string.columns_four, R.string.list_view)
        assertEquals(mapOf("grid" to false, "thumbnails" to false, "remoteThumbnails" to true,
            "choosePlayer" to true, "columns" to 4, "sortField" to "NAME",
            "sortDescending" to false, "foldersFirst" to true), prefs.all)
        chooseView(R.string.grid_view)
        assertColumns(4)
        rule.runOnIdle { prefs.edit().putInt("columns", 99).apply() }
        assertColumns(4)
        assertTrue(batches.isEmpty())
    }

    @Test fun optOutAndRemoteDefaultsPreventArtworkCalls() {
        show(route = "Tailscale")
        chooseView(R.string.grid_view, R.string.columns_five)
        assertTrue(batches.isEmpty())
        rule.runOnIdle { FolderDisplay(thumbnails = false, remoteThumbnails = true).save(app) }
        settle()
        assertTrue(batches.isEmpty())
        rule.runOnIdle { FolderDisplay(remoteThumbnails = true).save(app) }
        settle()
        assertTrue(batches.isNotEmpty())
        rule.onNodeWithContentDescription(tr(R.string.more_actions, names[2])).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).assertIsDisplayed()
    }

    @Test fun navigationAndPlayerCancelSpeculativeWork() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        FolderDisplay(choosePlayer = true).save(app)
        app.installPlayer("viewer", "播放器甲")
        var cancelled = 0
        show { items, _ ->
            batches += items
            try { awaitCancellation() } finally { cancelled++ }
        }
        assertEquals(1, batches.size)
        rule.onNodeWithTag("folder-items").performScrollToIndex(57)
        settle()
        assertEquals(1, cancelled)
        assertEquals(2, batches.size - cancelled)
        rule.onNodeWithTag("folder-items").performScrollToIndex(0)
        settle()
        assertEquals(3, cancelled)
        assertEquals(1, batches.size - cancelled)
        rule.onNodeWithText(names[2]).performClick()
        settle()
        assertEquals(4, cancelled)
        assertNull(shadowOf(app).nextStartedActivity)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.built_in_player)).assertIsSelected()
        rule.onNodeWithText("播放器甲").assertIsDisplayed().performClick()
        assertNull(shadowOf(app).peekNextStartedActivity())
        rule.onNodeWithText(tr(R.string.open_once)).performClick()
        assertEquals(Intent.ACTION_VIEW, shadowOf(app).nextStartedActivity.action)
        rule.onNodeWithContentDescription(tr(R.string.streaming)).assertDoesNotExist()
        VideoPlayback.stop()
        settle()
        val beforeNavigation = cancelled
        rule.onNodeWithText(names[1]).performClick()
        settle()
        assertEquals(beforeNavigation + 1, cancelled)
    }

    @Test fun gridVideoTapWithoutThumbnailsHonorsSelectionAndPlayerChoice() {
        FolderDisplay(grid = true, thumbnails = false, choosePlayer = true).save(app)
        show()
        val video = rule.onNodeWithText(names[2])
        video.performSemanticsAction(SemanticsActions.OnLongClick)
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[2])).assertIsOn()
        video.performClick()
        rule.onNodeWithText(tr(R.string.built_in_player)).assertDoesNotExist()
        assertEquals(tr(R.string.play), video.fetchSemanticsNode().config[SemanticsActions.OnClick].label)
        video.performTouchInput { click() }
        rule.onNodeWithText(tr(R.string.built_in_player)).assertIsSelected()
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        video.assertIsDisplayed()
        assertTrue(batches.isEmpty())
    }

    @Test @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi")
    fun compactDarkGridAndContextMenu() {
        app.setAppearance(Appearance.DARK)
        FolderDisplay(grid = true).save(app)
        show(writable = true)
        assertColumns(3)
        snapshot("dark-grid")
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.columns_five)).performClick()
        rule.onNodeWithText(qty(R.plurals.limited_columns, 4), substring = true).assertIsDisplayed()
        snapshot("dark-display")
        rule.onNodeWithText(tr(R.string.done)).performClick()
        settle()
        assertColumns(4)
        snapshot("dark-dense")
        rule.onNodeWithContentDescription(tr(R.string.add)).assertIsDisplayed()
        rule.onNodeWithText(names[2]).assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, names[2])).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).assertIsDisplayed()
    }

    @Test @Config(qualifiers = "zh-rCN-w320dp-h640dp-mdpi")
    fun largeTypeKeepsFileActionsReachable() {
        RuntimeEnvironment.setFontScale(2f)
        show(writable = true)
        snapshot("large-type")
        rule.onNodeWithContentDescription(tr(R.string.add)).performClick()
        rule.onNodeWithText(tr(R.string.create_folder)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithTag("folder-items").performScrollToIndex(2)
        rule.onNodeWithContentDescription(tr(R.string.select_named, names[2])).performClick()
        rule.onNodeWithContentDescription(tr(R.string.select_page)).performClick()
        rule.onNodeWithText(tr(R.string.selected_short, 126)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.download_selection, 126)).assertIsDisplayed()
        snapshot("large-selection")
        rule.onNodeWithText(tr(R.string.deselect)).performClick()
        chooseView(R.string.grid_view)
        rule.onNodeWithContentDescription(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.columns_five)).performScrollTo().assertWidthIsAtLeast(48.dp).performClick()
        rule.onNodeWithText(qty(R.plurals.limited_columns, 2), substring = true).performScrollTo().assertIsDisplayed()
        snapshot("large-display")
        rule.onNodeWithText(tr(R.string.done)).performClick()
        settle()
        val left = rule.onNodeWithText(names[2]).fetchSemanticsNode().boundsInRoot
        val right = rule.onNodeWithText(names[3]).fetchSemanticsNode().boundsInRoot
        assertTrue(left.right < right.left && left.top == right.top)
        snapshot("large-grid")
        assertEquals(5, app.getSharedPreferences("folder-display", 0).getInt("columns", 0))
        rule.onNodeWithText(names[2]).assertIsDisplayed()
        RuntimeEnvironment.setFontScale(1f)
    }

    @Test @Config(qualifiers = "zh-rCN-w740dp-h340dp-land-mdpi", fontScale = 1f)
    fun landscapeKeepsTheRouteAndSearchInPlaceWhileNavigating() {
        show()
        val label = rule.onNodeWithText(tr(R.string.detail_pair, tr(R.string.read_only), tr(R.string.lan)))
        val search = rule.onNodeWithContentDescription(tr(R.string.search_files))
        fun bounds() = listOf(label, search).map { it.fetchSemanticsNode().boundsInRoot }
        val before = bounds()
        rule.onNodeWithText(names.first()).performClick()
        rule.onNodeWithContentDescription(tr(R.string.folder_actions)).assertIsDisplayed()
        assertEquals(before, bounds())
        rule.onNodeWithContentDescription(tr(R.string.back)).performClick()
        assertEquals(before, bounds())
    }

    @Test @Config(qualifiers = "zh-rCN-w740dp-h340dp-land-mdpi")
    fun landscapeStillAllowsScrollingAndOpeningFiles() {
        FolderDisplay(grid = true).save(app)
        show(writable = true)
        chooseView(R.string.columns_two)
        chooseView(R.string.columns_five)
        val tiles = files.take(5).map { rule.onNodeWithText(it.name).fetchSemanticsNode().boundsInRoot }
        assertTrue(tiles.zipWithNext().all { (a, b) -> a.right < b.left && a.top == b.top })
        snapshot("landscape")
        rule.onNodeWithTag("folder-items").performScrollToIndex(20)
        settle()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, files[20].name)).assertIsDisplayed().performClick()
        rule.onNodeWithText(tr(R.string.select_download)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.select_named, files[20].name)).assertIsDisplayed().assertIsOn()
        rule.onNodeWithText(tr(R.string.download_selection, 1)).assertIsDisplayed()
    }

    @Test fun photoPreviewStreamSwitchAndTextMenuUseTheSamePickerButSeparateDefaults() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        val gallery = app.installPlayer("photos", "图库", "image/*")
        val reader = app.installPlayer("reader", "文本阅读器", "text/plain")
        show()
        rule.onNodeWithText(names[3]).performClick()
        rule.onNodeWithContentDescription(tr(R.string.open_with)).performClick()
        rule.onNodeWithText("文本阅读器").assertDoesNotExist()
        rule.onNodeWithText("图库").performClick()
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        val view = shadowOf(app).nextStartedActivity
        assertEquals(gallery, view.component)
        assertEquals(1, view.clipData!!.itemCount)
        val photo = checkNotNull(VideoPlayback.find(checkNotNull(view.data)))
        VideoPlayback.reading(photo, true)
        rule.onNodeWithContentDescription(tr(R.string.close_preview)).performClick()
        rule.onNodeWithContentDescription(tr(R.string.switch_app)).performClick()
        rule.onNodeWithText("图库").assertIsSelected()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertSame(photo, VideoPlayback.active.value)
        VideoPlayback.stop()
        rule.onNodeWithContentDescription(tr(R.string.more_actions, names[6])).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).performClick()
        rule.onNodeWithText("图库").assertDoesNotExist()
        rule.onNodeWithText("文本阅读器").performClick()
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        assertEquals(reader, shadowOf(app).nextStartedActivity.component)
        rule.onNodeWithContentDescription(tr(R.string.more_actions, names[3])).performClick()
        rule.onNodeWithText(tr(R.string.open_default)).performClick()
        assertEquals(gallery, shadowOf(app).nextStartedActivity.component)
    }

    @Test fun documentMenuCanBypassDefaultEvenWhenVideoChooserIsOff() {
        Computers.savePair(app, peer.pin, peer.name, false, InetAddress.getLoopbackAddress(), null, true)
        Bridge.started(RunMode.RESIDENT)
        show()
        val reader = app.installPlayer("reader", "文档阅读器", "application/pdf")
        val menu = tr(R.string.more_actions, names[4])
        rule.onNodeWithContentDescription(menu).performClick()
        rule.onNodeWithText(tr(R.string.open_default)).performClick()
        val first = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, first.action)
        assertEquals("application/pdf", first.type)
        rule.onNodeWithContentDescription(menu).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).performClick()
        rule.onNodeWithText(tr(R.string.open_with_title)).assertIsDisplayed()
        rule.onNodeWithText("文档阅读器").performClick()
        assertNull(shadowOf(app).peekNextStartedActivity())
        assertNotNull(VideoPlayback.find(checkNotNull(first.data)))
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        assertNotNull(VideoPlayback.find(checkNotNull(first.data)))
        rule.onNodeWithContentDescription(menu).performClick()
        rule.onNodeWithText(tr(R.string.open_with)).performClick()
        rule.onNodeWithText("文档阅读器").performClick()
        rule.onNodeWithText(tr(R.string.set_default_app)).performClick()
        val second = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, second.action)
        assertEquals(reader, second.component)
        assertEquals(1, second.clipData!!.itemCount)
        assertEquals(Intent.FLAG_GRANT_READ_URI_PERMISSION, second.flags)
        rule.onNodeWithContentDescription(menu).performClick()
        rule.onNodeWithText(tr(R.string.open_default)).performClick()
        assertEquals(reader, shadowOf(app).nextStartedActivity.component)
        assertNull(VideoPlayback.find(checkNotNull(first.data)))
        assertNull(VideoPlayback.active.value)
        assertFalse(transferInProgress())
    }

    @Test @Config(qualifiers = "zh-rCN-w390dp-h900dp-mdpi")
    fun settingsPersistAndRespectMasterToggle() {
        var version by mutableIntStateOf(0)
        rule.setContent {
            key(version) {
                BridgeTheme {
                    settings = LocalView.current
                    Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
                        Column { SettingsScreen(BridgeState(), rememberScrollState(), true, false,
                            RunMode.RESIDENT, true, false, {}, {}, {}, {}, {}) }
                    }
                }
            }
        }
        rule.onNodeWithText(tr(R.string.shared_preferences)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.default_player)).assertExists()
        rule.onNodeWithText(tr(R.string.view_sort)).performClick()
        rule.onNodeWithText(tr(R.string.grid_view)).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.columns_four)).performClick().assertIsSelected()
        rule.onNodeWithText(tr(R.string.done)).performClick()
        rule.onNodeWithText(tr(R.string.choose_player)).performScrollTo().performClick().assertIsOn()
        rule.onNodeWithText(tr(R.string.prompt_player)).assertExists()
        snapshot("settings", false)
        snapshot("settings-folders")
        rule.onNodeWithText(tr(R.string.visible_first)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.skip_remote)).assertExists()
        rule.onNodeWithText(tr(R.string.remote_thumbnails)).performScrollTo().assertIsOff().performClick()
        rule.onNodeWithText(tr(R.string.load_remote)).assertExists()
        rule.onNodeWithText(tr(R.string.media_thumbnails)).performScrollTo().performClick().assertIsOff()
        rule.onNodeWithText(tr(R.string.show_type_icons)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.remote_thumbnails)).assertDoesNotExist()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.runOnIdle { version++ }
        rule.onNodeWithText("图标，4 列，仅显示文件图标，每次选播放器").performScrollTo().assertIsDisplayed()
        rule.onAllNodes(hasText(" · ", substring = true)).assertCountEquals(0)
        rule.onNodeWithText(tr(R.string.shared_preferences)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.choose_player)).performScrollTo().assertIsOn()
        rule.onNodeWithText(tr(R.string.media_thumbnails)).performScrollTo().assertIsOff()
    }

    @Test fun settingsDistinguishCurrentModeFromNextLaunchAndActualNetwork() {
        var state by mutableStateOf(BridgeState())
        var preferred by mutableStateOf(RunMode.RESIDENT)
        var auto by mutableStateOf(true)
        var boosted by mutableStateOf(false)
        rule.setContent {
            BridgeTheme {
                settings = LocalView.current
                Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background) {
                    Column { SettingsScreen(state, rememberScrollState(), false, false, preferred,
                        auto, boosted, {}, {}, { preferred = it }, { auto = it }, { boosted = it }) }
                }
            }
        }
        val resident = tr(R.string.resident)
        val temporary = tr(R.string.temporary)
        rule.onNodeWithText(tr(R.string.notification_disabled)).assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.mode_next, resident), substring = true).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.bridge_off), substring = true).performScrollTo().assertIsDisplayed()
        rule.runOnIdle { state = BridgeState(Phase.WAITING, mode = RunMode.TEMPORARY) }
        rule.onNodeWithText(tr(R.string.mode_current, temporary)).assertExists()
        rule.onNodeWithText(tr(R.string.mode_next, resident)).assertExists()
        rule.onNodeWithText(tr(R.string.temporary_no_restore)).assertExists()
        rule.onNodeWithText(tr(R.string.restore_on_boot)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.manual_after_restart)).assertExists()
        rule.onNodeWithText(tr(R.string.advanced_background)).performScrollTo().performClick()
        snapshot("settings-advanced")
        rule.onNodeWithText(tr(R.string.screen_off_boost)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.background_only)).assertExists()
        rule.runOnIdle {
            state = BridgeState(Phase.LISTENING, "192.0.2.1", listOf(InetAddress.getByName("2001:db8::1") as Inet6Address), mode = preferred)
        }
        rule.onNodeWithText(tr(R.string.boost_active)).assertExists()
        rule.onNodeWithText(tr(R.string.keep_phone_connections)).performScrollTo().assertIsOff().performClick().assertIsOn()
        rule.onNodeWithText(tr(R.string.next_background)).assertExists()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(tr(R.string.mode_current, resident), substring = true).performScrollTo().assertExists()
        rule.onNodeWithText(resident).assertIsSelected()
        rule.onNodeWithText(temporary).performClick()
        rule.onNodeWithText(tr(R.string.mode_current, resident)).assertExists()
        rule.onNodeWithText(tr(R.string.mode_next, temporary)).assertExists()
        rule.onNodeWithText(tr(R.string.restore_on_boot)).assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.requires_background)).assertExists()
        rule.onNodeWithText(tr(R.string.advanced_background)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.keep_phone_connections)).assertIsNotEnabled()
        rule.onNodeWithText(tr(R.string.screen_off_boost)).assertIsNotEnabled()
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onNodeWithText(resident).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.restore_on_boot)).assertIsOff()
        rule.onNodeWithText(tr(R.string.wifi_dual), substring = true).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.network_information)).performScrollTo().performClick()
        rule.onNodeWithText("192.0.2.1").performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.auto_bluetooth)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.keep_phone_connections)).assertDoesNotExist()
        snapshot("settings-addresses")
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        rule.onAllNodes(hasText(" · ", substring = true)).assertCountEquals(0)
        rule.onNodeWithText(tr(R.string.hotspot_bluetooth)).performScrollTo().performClick()
        snapshot("settings-network")
        rule.onNodeWithText(tr(R.string.transfer_ble)).performScrollTo().assertIsOff()
        if (!app.packageManager.hasSystemFeature(android.content.pm.PackageManager.FEATURE_BLUETOOTH_LE)) {
            rule.onNodeWithText(tr(R.string.auto_bluetooth)).assertIsOff().assertIsNotEnabled()
            rule.onNodeWithText(tr(R.string.transfer_ble)).assertIsNotEnabled()
        }
        rule.onNodeWithContentDescription(tr(R.string.close)).performClick()
        snapshot("settings-status", false)
        rule.onNodeWithText(tr(R.string.help)).performClick()
        rule.onNodeWithText(tr(R.string.help_offline_tab)).assertIsSelected()
        rule.onNodeWithText(tr(R.string.help_missing_network)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.lan_reconnect_vpn)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.help_receive_tab)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.help_downloads_location)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.help_missing_network)).assertDoesNotExist()
        rule.onNodeWithText(tr(R.string.help_send_tab)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.help_send_picker)).performScrollTo().assertIsDisplayed()
        rule.onNodeWithText(tr(R.string.help_share_tab)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.help_access_steps)).performScrollTo().assertIsDisplayed()
        snapshot("settings-help")
        rule.onNodeWithText(tr(R.string.help_open)).performScrollTo().performClick()
        rule.onNodeWithText(tr(R.string.help_open_picker), substring = true).performScrollTo().assertIsDisplayed()
    }
}
