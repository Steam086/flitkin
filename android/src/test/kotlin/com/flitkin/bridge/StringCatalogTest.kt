package com.flitkin.bridge

import java.io.File
import javax.xml.parsers.DocumentBuilderFactory
import org.junit.Assert.*
import org.junit.Test
import org.w3c.dom.Element

class StringCatalogTest {
    private val root = File("src/main")
    private val argument = Regex("""%(\d+)\$[sd]""")
    private val han = Regex("""\p{IsHan}""")
    private val sourceFiles get() = root.resolve("kotlin").walkTopDown().filter { it.extension == "kt" }

    private fun catalog(folder: String): Map<String, List<String>> {
        val document = DocumentBuilderFactory.newInstance().newDocumentBuilder()
            .parse(root.resolve("res/$folder/strings.xml"))
        val resources = document.documentElement.childNodes
        val result = mutableMapOf<String, List<String>>()
        for (i in 0 until resources.length) {
            val entry = resources.item(i) as? Element ?: continue
            val key = entry.tagName + "." + entry.getAttribute("name")
            val forms = if (entry.tagName == "plurals") {
                val items = entry.getElementsByTagName("item")
                val variants = (0 until items.length).associate {
                    val item = items.item(it) as Element
                    item.getAttribute("quantity") to item.textContent
                }
                assertEquals("Duplicate plural form $key", items.length, variants.size)
                assertTrue(key, variants.containsKey("other"))
                if (folder == "values") assertTrue(key, variants.containsKey("one"))
                variants.values
            } else listOf(entry.textContent)
            val signatures = forms.map { value ->
                assertTrue(key, value.isNotBlank())
                if (folder == "values" && key != "string.language_zh")
                    assertFalse("Untranslated English text in $key", han.containsMatchIn(value))
                val arguments = argument.findAll(value).toList()
                val indices = arguments.map { it.groupValues[1].toInt() }.distinct().sorted()
                assertEquals("Missing argument in $key", (1..indices.size).toList(), indices)
                if (indices.isNotEmpty()) {
                    val rest = argument.replace(value.replace("%%", ""), "")
                    assertFalse("Invalid placeholder in $key", '%' in rest)
                }
                arguments.map { it.value }.sorted()
            }.distinct()
            assertEquals(key, 1, signatures.size)
            assertNull("Repeated key $key", result.put(key, signatures.single()))
        }
        return result
    }

    @Test fun bothCatalogsHaveMatchingFormatsAndEveryKeyHasACaller() {
        val en = catalog("values")
        val zh = catalog("values-zh-rCN")
        assertEquals(en.keys, zh.keys)
        for ((key, format) in en) assertEquals(key, format, zh.getValue(key))
        val resource = Regex("""\bR\.(string|plurals)\.(\w+)""")
        val xmlReference = Regex("""@(string|plurals)/(\w+)""")
        val xml = root.walkTopDown().filter { it.extension == "xml" && it.name != "strings.xml" }
            .flatMap { xmlReference.findAll(it.readText()) }
            .map { it.groupValues[1] + "." + it.groupValues[2] }
        val used = sourceFiles.flatMap { resource.findAll(it.readText()) }
            .map { it.value.removePrefix("R.") }.plus(xml).toSet()
        assertEquals("Unused resources", emptySet<String>(), en.keys - used)
        assertEquals("Missing translations", emptySet<String>(), used - en.keys)
    }

    @Test fun labelsDoNotBypassTheCatalog() {
        val direct = Regex("""\b(Text|SectionTitle|TaskSheetHeader|Note|Address|setContentTitle|setContentText)\(\s*"[A-Za-z\p{IsHan}]|contentDescription\s*=\s*"[A-Za-z\p{IsHan}]""")
        val xml = Regex("""android:(text|hint|label|contentDescription|title|summary)="[^@?"]""")
        for (file in sourceFiles) {
            file.readLines().forEachIndexed { index, line ->
                val source = line.substringBefore("//")
                val where = file.name + ":" + (index + 1)
                assertFalse(where, direct.containsMatchIn(source))
                if (file.name == "HistoryValue.kt" && ".string." in source) return@forEachIndexed
                if (file.name == "TrayImageName.kt" && "Screenshot" in source) return@forEachIndexed
                assertFalse(where, han.containsMatchIn(source))
            }
        }
        for (file in root.walkTopDown().filter { it.extension == "xml" }) {
            assertFalse(file.name, xml.containsMatchIn(file.readText()))
        }
    }
}
