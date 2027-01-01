import os
from pathlib import Path
import re
import subprocess
import tempfile
import unittest


class AndroidSdkTests(unittest.TestCase):
    def test_sdkmanager_outside_path(self):
        root = Path(__file__).resolve().parents[2]
        workflows = root / ".github" / "workflows"
        gradle = (root / "android/build.gradle.kts").read_text()
        platform, = re.findall(r"compileSdk\s*=\s*(\d+)", gradle)
        version, = re.findall(r'buildToolsVersion\s*=\s*"([\d.]+)"', gradle)
        for script in ("android/build.sh", "scripts/release.py"):
            with self.subTest(script=script):
                self.assertEqual(re.findall(r"/?build-tools/([\d.]+)", (root / script).read_text()), [version])
        with tempfile.TemporaryDirectory() as tmp:
            sdk = Path(tmp) / "Android SDK"
            manager = sdk / "cmdline-tools/latest/bin/sdkmanager"
            manager.parent.mkdir(parents=True)
            manager.write_text('#!/bin/sh\nprintf "%s\\n" "$@"\n')
            manager.chmod(0o755)
            for name, packages in (
                ("checks", [f"platforms;android-{platform}.0", f"build-tools;{version}"]),
                ("release", [f"build-tools;{version}"]),
            ):
                with self.subTest(workflow=name):
                    lines = (workflows / f"{name}.yml").read_text().splitlines()
                    command, = (line.split("run: ", 1)[1] for line in lines
                                if "run: " in line and "sdkmanager" in line)
                    result = subprocess.run(
                        ["/bin/bash", "-ec", command.strip("'")],
                        env={"ANDROID_HOME": str(sdk), "PATH": os.devnull},
                        capture_output=True, text=True,
                    )
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(result.stdout.splitlines(), packages)
