from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest


class SourceChecks(unittest.TestCase):
    def test_comments_are_distinct_from_strings(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            script = root / "scripts/check-source.py"
            script.parent.mkdir()
            shutil.copyfile(Path(__file__).parents[1] / script.name, script)
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            fixtures = {
                "a.go": ('var x = `// 值`', 'var y = "https://example.org" // 中文'),
                "a.kt": ('val x = """/* 值 */"""', '/* block\n * 中文 */'),
                "a.swift": ('let url = "https://example.org/值"', '/// 中文'),
                "a.py": ('print("# 值")', 'x = 1  # 中文'),
                "build.sh": ("echo '# 值'", 'echo "${v#prefix}" # 中文'),
                "strings.xml": ("<string>值</string>", "<!-- 中文 -->"),
                "check.yml": ('name: "值 # 值"', 'run: echo ok # 中文'),
            }
            for name, (value, _) in fixtures.items():
                (root / name).write_text(value + "\n")
            subprocess.run(["git", "add", *fixtures], cwd=root, check=True)
            subprocess.run([sys.executable, script], cwd=root, check=True, capture_output=True)
            for name, (value, comment) in fixtures.items():
                (root / name).write_text(value + "\n" + comment + "\n")
            result = subprocess.run([sys.executable, script], cwd=root, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            for name in fixtures:
                line = 3 if name == "a.kt" else 2
                self.assertIn(f"{name}:{line}: non-English comment", result.stderr)

    def test_signing_key_and_r8_mappings_are_ignored_and_rejected_if_tracked(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = Path(__file__).resolve().parents[2]
            script = root / "scripts/check-source.py"
            script.parent.mkdir()
            shutil.copyfile(repo / "scripts/check-source.py", script)
            shutil.copyfile(repo / ".gitignore", root / ".gitignore")
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            fixtures = ("AuthKey_EXAMPLE.p8", "mapping.txt", "mapping.txt.gz", "mapping.prt")
            for name in fixtures:
                (root / name).touch()
            ignored = subprocess.check_output(["git", "check-ignore", *fixtures], cwd=root, text=True)
            subprocess.run(["git", "add", "-f", *fixtures], cwd=root, check=True)
            result = subprocess.run([sys.executable, script], cwd=root, capture_output=True, text=True)
            self.assertCountEqual(ignored.splitlines(), fixtures)
            self.assertNotEqual(result.returncode, 0)
            for name in fixtures:
                self.assertIn(f"{name}: private or generated path", result.stderr)

    def test_linux_home_paths(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            script = root / "scripts/check-source.py"
            script.parent.mkdir()
            shutil.copyfile(Path(__file__).parents[1] / script.name, script)
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            fixture = root / "fixture.txt"
            fixture.write_text("/home/example/Downloads\n$work/home/.local/bin\n")
            subprocess.run(["git", "add", fixture.name], cwd=root, check=True)
            subprocess.run([sys.executable, script], cwd=root, check=True, capture_output=True)
            fixture.write_text("/home/" + "fictional/Downloads\n")
            result = subprocess.run([sys.executable, script], cwd=root, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("fixture.txt: potential credential or home directory", result.stderr)
            self.assertNotIn("fictional", result.stderr)

    def test_public_docs_reject_local_build_details(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            script = root / "scripts/check-source.py"
            script.parent.mkdir()
            shutil.copyfile(Path(__file__).parents[1] / script.name, script)
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            fixture = root / "README.md"
            fixture.write_text("Set `FLITKIN_MAC_SIGN_IDENTITY`. Keep `~/.config/flitkin-build/android-local`.\n")
            subprocess.run(["git", "add", fixture.name], cwd=root, check=True)
            subprocess.run([sys.executable, script], cwd=root, check=True, capture_output=True)
            for value in (
                ".flitkin/notes", "FlitKin Local Signing", "lanlink-build", r"C:\Users\fictional",
                "~/.local/share/flitkin-build", "~/Library/Caches/flitkin-build", "~/.config/flitkin-build/personal",
            ):
                with self.subTest(value=value):
                    fixture.write_text(f"Use `{value}`.\n")
                    result = subprocess.run([sys.executable, script], cwd=root, capture_output=True, text=True)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("README.md: local configuration reference", result.stderr)
                    self.assertNotIn(value, result.stderr)

    def test_pr_template_blob_links(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            script = root / "scripts/check-source.py"
            script.parent.mkdir()
            shutil.copyfile(Path(__file__).parents[1] / script.name, script)
            subprocess.run(["git", "init", "-q"], cwd=root, check=True)
            (root / "CONTRIBUTING.md").write_text("# Contributing\n")
            tpl = root / ".github/PULL_REQUEST_TEMPLATE.md"
            tpl.parent.mkdir()
            tpl.write_text("See [guide](../blob/main/CONTRIBUTING.md).\n")
            subprocess.run(["git", "add", "CONTRIBUTING.md", ".github/PULL_REQUEST_TEMPLATE.md"], cwd=root, check=True)
            subprocess.run([sys.executable, script], cwd=root, check=True, capture_output=True)
            tpl.write_text("See [missing](../blob/main/MISSING.md).\n")
            result = subprocess.run([sys.executable, script], cwd=root, capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn(".github/PULL_REQUEST_TEMPLATE.md: untracked or missing link", result.stderr)
