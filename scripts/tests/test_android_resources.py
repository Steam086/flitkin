from collections import Counter
from pathlib import Path
import re
import unittest
from xml.etree import ElementTree


class AndroidResources(unittest.TestCase):
    def catalog(self, folder, quantities):
        root = Path(__file__).resolve().parents[2] / "android/src/main/res"
        resources = {}
        for entry in ElementTree.parse(root / folder / "strings.xml").getroot():
            key = entry.attrib["name"]
            self.assertNotIn(key, resources)
            if entry.tag == "plurals":
                self.assertCountEqual([item.attrib["quantity"] for item in entry], quantities, key)
                items = list(entry)
            else:
                self.assertEqual(entry.tag, "string", key)
                items = [entry]
            formats = []
            for item in items:
                text = "".join(item.itertext()).strip()
                self.assertTrue(text, key)
                if folder == "values" and key != "language_zh":
                    self.assertNotRegex(text, r"[\u3400-\u9fff]", key)
                formats.append(Counter(re.findall(r"%(?:\d+\$)?[-+.#0-9]*[a-zA-Z%]", text)))
            self.assertTrue(all(f == formats[0] for f in formats), key)
            resources[key] = entry.tag, formats[0]
        return resources

    def test_default_and_chinese_copy(self):
        english = self.catalog("values", ["one", "other"])
        chinese = self.catalog("values-zh-rCN", ["other"])
        self.assertEqual(english.keys(), chinese.keys())
        for key in english:
            self.assertEqual(english[key], chinese[key], key)
