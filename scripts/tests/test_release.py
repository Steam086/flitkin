import hashlib
import os
from pathlib import Path
import re
import tempfile
import unittest
from unittest.mock import patch
import zipfile

from scripts import release


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        packages = patch.object(release, "PACKAGES", self.root / "packages")
        packages.start()
        self.addCleanup(packages.stop)

    def test_notices_reference_the_packaged_apache_license(self):
        self.assertIn("LICENSE", release.NOTICES)
        for name in ("NOTICE", "third_party/go-licenses.txt", "third_party/android-runtime.txt"):
            with self.subTest(name=name):
                path = Path(name)
                reference = Path(os.path.relpath("LICENSE", path.parent)).as_posix()
                self.assertIn(f"See {reference} for the Apache License", path.read_text(encoding="utf-8"))

    def test_device_icon_credits_ship_with_android_and_desktop(self):
        credits = Path("android/src/main/assets/device-icons.txt").read_text(encoding="utf-8").strip()
        self.assertIn("https://creativecommons.org/licenses/by/3.0/", credits)
        self.assertIn("Google", credits)
        self.assertIn("Larry Ewing", credits)
        self.assertIn("GIMP", credits)
        self.assertIn("NOTICE", release.DESKTOP_FILES)
        self.assertIn(credits, Path("NOTICE").read_text(encoding="utf-8"))

    def test_android_checks_upload_only_apk_and_encrypted_mapping(self):
        workflow = Path(".github/workflows/checks.yml").read_text(encoding="utf-8")
        job = workflow.split("\n  android:\n", 1)[1].split("\n  android-tests:", 1)[0]
        self.assertCountEqual(re.findall(r"^ +path: (.+)$", job, re.MULTILINE), [
            "android/build/outputs/apk/release/FlitKin-release-unsigned.apk",
            "${{ runner.temp }}/mapping.txt.gz.age",
        ])
        self.assertIn("--no-build-cache", job)
        self.assertNotIn("--build-cache", job)

    def test_windows_signing_instructions(self):
        for locale in ("en", "zh-CN"):
            guide = (Path("docs") / locale / "windows.md").read_text()
            with self.subTest(locale=locale):
                self.assertNotIn("-executionpolicy bypass", guide.lower())
                self.assertIn("`unsigned`", guide)
                self.assertIn("`azure`", guide)
                self.assertIn("flitkinctl-windows-", guide)

    def test_independent_tags(self):
        for product in ("desktop", "android"):
            value = release.version(product)
            tag = f"{product}-v{value}"
            self.assertEqual(release.check_tag(tag), (product, value))
            for invalid in ("main", f"v{value}", tag + "-test", tag + "/extra", tag + "\n", tag + ".0"):
                with self.assertRaises(ValueError):
                    release.check_tag(invalid)

    def test_desktop_set_and_checksums(self):
        value = release.version("desktop")
        expected = {"macos-universal.zip", "windows-amd64.zip", "windows-arm64.zip",
                    "linux-amd64.tar.gz", "linux-arm64.tar.gz",
                    "linux-headless-amd64.tar.gz", "linux-headless-arm64.tar.gz"}
        release.PACKAGES.mkdir()
        for suffix in expected:
            (release.PACKAGES / f"FlitKin-{value}-{suffix}").write_bytes(b"reviewed")
        release.checksums(f"desktop-v{value}")
        digest = hashlib.sha256(b"reviewed").hexdigest()
        lines = (release.PACKAGES / "SHA256SUMS").read_text().splitlines()
        self.assertEqual(lines, sorted(f"{digest}  FlitKin-{value}-{suffix}" for suffix in expected))

    def test_reject_incomplete_or_mixed_release(self):
        value = release.version("android")
        tag = f"android-v{value}"
        release.PACKAGES.mkdir()
        apk = release.PACKAGES / f"FlitKin-{value}-android.apk"
        apk.write_bytes(b"fixture")
        with self.assertRaises(ValueError):
            release.checksums(tag)
        (release.PACKAGES / f"FlitKin-{value}-android-notices.zip").write_bytes(b"fixture")
        extra = release.PACKAGES / "FlitKin-release-unsigned.apk"
        extra.write_bytes(b"fixture")
        with self.assertRaises(ValueError):
            release.checksums(tag)
        extra.unlink()
        apk.unlink()
        apk.symlink_to("missing")
        with self.assertRaises(ValueError):
            release.checksums(tag)
        self.assertFalse((release.PACKAGES / "SHA256SUMS").exists())

    def test_unpack_only_selected_executables(self):
        value = release.version("desktop")
        release.PACKAGES.mkdir()
        with zipfile.ZipFile(release.PACKAGES / f"FlitKin-{value}-windows-amd64.zip", "w") as archive:
            for name in ("flitkin", "flitkind", "flitkinctl", "unexpected"):
                archive.writestr(f"dist/{name}-windows-amd64.exe", b"fixture")
            archive.writestr("desktop/install-cli.ps1", b"fixture")
        release.unpack("windows", self.root, ["amd64"])
        self.assertEqual({p.name for p in (self.root / "dist").iterdir()},
                         {"flitkin-windows-amd64.exe", "flitkind-windows-amd64.exe", "flitkinctl-windows-amd64.exe"})
        self.assertFalse((self.root / "desktop").exists())
