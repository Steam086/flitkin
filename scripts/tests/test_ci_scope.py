from contextlib import redirect_stdout
import io
from pathlib import Path
import subprocess
import tempfile
import unittest

from scripts import ci_scope


class CiScopeTests(unittest.TestCase):
    def test_paths(self):
        for expected, paths in (
            ("docs", ["README.md", "docs/zh-CN/cli.md", "docs/assets/devices-desktop.png"]),
            ("android", ["android/src/main/res/values/strings.xml", "README.zh-CN.md"]),
            ("desktop", ["docs/en/desktop.md", "desktop/internal/core/file.go"]),
            ("full", ["android/build.sh", "desktop/build.sh"]),
            ("full", [".github/workflows/checks.yml"]),
            ("full", ["scripts/release.py", "android/build.sh"]),
            ("full", ["build.sh"]),
            ("full", ["docs/tool.py"]),
            ("full", ["unknown/file.md"]),
            ("full", []),
        ):
            with self.subTest(paths=paths):
                self.assertEqual(ci_scope.classify(paths), expected)

    def test_entire_merge_diff_and_renames(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)

            def git(*args):
                return subprocess.check_output(
                    ["git", "-c", "user.name=Example", "-c", "user.email=test@example.org",
                     "-c", "commit.gpgSign=false", *args], cwd=root, text=True,
                ).strip()

            git("init", "-q", "-b", "main")
            (root / "desktop").mkdir()
            (root / "desktop/file").write_text("example")
            git("add", ".")
            git("commit", "-qm", "base")
            base = git("rev-parse", "HEAD")
            git("switch", "-qc", "topic")
            (root / "android").mkdir()
            (root / "android/screen").write_text("ui")
            git("add", ".")
            git("commit", "-qm", "change Android")
            (root / "README.md").write_text("example")
            git("add", ".")
            git("commit", "-qm", "update guide")
            head = git("rev-parse", "HEAD")
            with redirect_stdout(io.StringIO()):
                self.assertEqual(ci_scope.pr_scope(root, base, head), "full")
            git("switch", "-q", "main")
            git("merge", "-q", "--no-ff", "--no-edit", "topic")
            self.assertEqual(ci_scope.pr_scope(root, base, head), "android")

            base = git("rev-parse", "HEAD")
            git("switch", "-qc", "move")
            git("mv", "desktop/file", "android/file")
            git("commit", "-qm", "move between clients")
            head = git("rev-parse", "HEAD")
            git("switch", "-q", "main")
            git("merge", "-q", "--no-ff", "--no-edit", "move")
            self.assertEqual(ci_scope.pr_scope(root, base, head), "full")
