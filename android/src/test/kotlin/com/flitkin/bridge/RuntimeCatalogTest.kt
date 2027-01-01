package com.flitkin.bridge

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import java.io.File
import javax.xml.parsers.DocumentBuilderFactory
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.w3c.dom.Element

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "fr-rFR")
class RuntimeCatalogTest {
    private val app = ApplicationProvider.getApplicationContext<Application>()
    private val slot = Regex("""%(\d+)\$([sd])""")

    @Test fun compiledStringsAndPluralFormsMatchTheSelectedCatalog() {
        assertEquals("Devices", tr(R.string.devices))
        try {
            for ((choice, folder) in listOf(AppLanguage.CHINESE to "values-zh-rCN", AppLanguage.ENGLISH to "values")) {
                AppText.select(app, choice)
                val entries = DocumentBuilderFactory.newInstance().newDocumentBuilder()
                    .parse(File("src/main/res/$folder/strings.xml")).documentElement.childNodes
                for (i in 0 until entries.length) {
                    val entry = entries.item(i) as? Element ?: continue
                    val key = entry.getAttribute("name")
                    val plural = entry.tagName == "plurals"
                    val type = if (plural) R.plurals::class.java else R.string::class.java
                    val id = type.getField(key).getInt(null)
                    val items = entry.getElementsByTagName("item")
                    val forms = (0 until items.length).associate {
                        val item = items.item(it) as Element
                        item.getAttribute("quantity") to item.textContent
                    }
                    for (n in if (plural) listOf(0, 1, 2) else listOf(0)) {
                        val source = if (plural) {
                            forms[if (n == 1) "one" else "other"] ?: forms.getValue("other")
                        } else entry.textContent
                        val text = source.removeSurrounding("\"").replace("\\n", "\n")
                            .replace("\\'", "'").replace("\\\"", "\"")
                        val slots = slot.findAll(text).associate { it.groupValues[1].toInt() to it.groupValues[2] }
                        val count = slots.keys.maxOrNull() ?: 0
                        val args = Array<Any>(count) {
                            when {
                                plural && it == 0 -> n
                                slots[it + 1] == "d" -> 17 + it
                                else -> "Δ-$it 100% 📂"
                            }
                        }
                        val expected = if (count == 0) text else String.format(AppText.locale, text, *args)
                        val actual = when {
                            plural -> qty(id, n, *args.drop(1).toTypedArray())
                            args.isEmpty() -> tr(id)
                            else -> tr(id, *args)
                        }
                        assertEquals("$folder/$key ($n)", expected, actual)
                    }
                }
            }
        } finally {
            AppText.select(app, AppLanguage.SYSTEM)
        }
        assertEquals("Devices", tr(R.string.devices))
    }
}
