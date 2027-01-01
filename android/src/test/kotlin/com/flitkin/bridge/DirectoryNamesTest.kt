package com.flitkin.bridge

import android.net.Uri
import java.io.IOException
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [31, 35])
class DirectoryNamesTest {
    private val directory = Uri.parse("content://example.invalid/tree/sample/children")

    @Test fun boundedCacheIsReusedOnlyAfterCompleteScans() {
        val names = DirectoryNames()
        assertThrows(IOException::class.java) {
            names.choose(directory, "x", true, true) {
                it("x")
                throw IOException("interrupted")
            }
        }
        assertEquals("x", names.choose(directory, "x", true, true) {})
        names.published("X")
        assertEquals("x (1)", names.choose(directory, "x", true, true) { fail("small cache miss") })
        repeat(4096) { names.published("name$it") }
        assertEquals("x", names.choose(directory, "x", true, true) {})
        assertEquals("x (1)", names.choose(directory, "x", true, false) { it("x") })
        assertEquals("x", names.choose(directory, "x", true, false) {})
    }

    @Test fun hugeDirectoriesScanOnceAndMatchExactShortenedNames() {
        val names = DirectoryNames()
        val name = "📷".repeat(54) + ".jpg"
        val first = folderFileName(name, setOf(name), false)
        val second = folderFileName(name, setOf(name, first), false)
        var scans = 0
        val next = names.choose(directory, name, true, true) { accept ->
            scans++
            accept(name.uppercase())
            repeat(100_000) { accept("unrelated-$it") }
            accept(first.uppercase())
            accept(second.replace("(2)", "(02)"))
        }
        assertEquals(1, scans)
        assertEquals(second, next)
        assertEquals(name, names.choose(directory, name, true, true) {})
    }

    @Test fun inboxCanAdvanceToAnotherWindowButShareStillHonorsItsLimit() {
        val names = DirectoryNames()
        var scans = 0
        fun scan(accept: (String) -> Unit) {
            scans++
            accept("X.TXT")
            for (i in 1..10002) accept("x ($i).TXT")
        }
        assertEquals("X (10003).txt", names.choose(directory, "X.txt", false, true, ::scan))
        assertEquals(2, scans)
        assertThrows(IOException::class.java) { names.choose(directory, "X.txt", true, true, ::scan) }
        assertEquals(3, scans)
    }
}
