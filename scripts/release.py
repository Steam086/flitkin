"""Package only reviewed build outputs and verify them before drafting a release."""
import hashlib
import json
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

ARCHES = ("amd64", "arm64")
PACKAGES = Path("packages")
APP = Path("dist/FlitKin.app")
NOTICES = ("LICENSE", "NOTICE")
DESKTOP_FILES = (*NOTICES, "third_party/go-licenses.txt", "desktop/cmd/flitkind/search-licenses.txt")
VERSION = r"[0-9]+\.[0-9]+\.[0-9]+"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def version(product):
    if product == "android":
        gradle = Path("android/build.gradle.kts").read_text(encoding="utf-8")
        return re.search(r'(?m)^\s*versionName = "(' + VERSION + ')"$', gradle)[1]
    require(product == "desktop", "Unknown product")
    info = plistlib.loads(Path("desktop/Info.plist").read_bytes())
    value = info["CFBundleShortVersionString"]
    go = Path("desktop/internal/api/errors.go").read_text(encoding="utf-8")
    require(re.fullmatch(VERSION, value) and value == info["CFBundleVersion"]
            and f'const Version = "{value}"' in go.splitlines(), "Desktop versions disagree")
    return value


def check_tag(tag):
    product, _, value = tag.partition("-v")
    require(value == version(product), "Tag must match the source version")
    return product, value


def windows_files(arch):
    return [f"dist/{name}-windows-{arch}.exe" for name in ("flitkin", "flitkind", "flitkinctl")]


def write_zip(name, files):
    with zipfile.ZipFile(PACKAGES / name, "x", zipfile.ZIP_DEFLATED) as archive:
        for path in files:
            require(Path(path).is_file() and not Path(path).is_symlink(), f"Invalid file: {path}")
            archive.write(path)


def package(system):
    PACKAGES.mkdir(exist_ok=True)
    if system == "android":
        name = f"FlitKin-{version('android')}-android"
        check_apk(Path("dist/release/FlitKin.apk"))
        shutil.copyfile("dist/release/FlitKin.apk", PACKAGES / (name + ".apk"))
        write_zip(name + "-notices.zip", (*NOTICES, "third_party/android-runtime.txt",
                                          "android/src/main/assets/fzf-license.txt"))
        return

    prefix = f"FlitKin-{version('desktop')}"
    if system == "linux":
        for arch in ARCHES:
            for variant in ("linux", "headless-linux"):
                src = Path(f"dist/flitkin-{variant}-{arch}.tar.gz")
                suffix = "linux" if variant == "linux" else "linux-headless"
                shutil.copyfile(src, PACKAGES / f"{prefix}-{suffix}-{arch}.tar.gz")
        return

    require(system in ("macos", "windows"), "Unknown platform")
    guides = ["SECURITY.md", "SECURITY.zh-CN.md"]
    guides.extend(f"docs/{lang}/{page}.md" for lang in ("en", "zh-CN")
                  for page in ("installation", "desktop", "windows", "linux", "docker", "cli", "troubleshooting",
                               "android", "architecture", "protocol"))
    if system == "windows":
        for arch in ARCHES:
            write_zip(f"{prefix}-windows-{arch}.zip",
                      [*DESKTOP_FILES, *guides, "desktop/install-cli.ps1", *windows_files(arch)])
        return

    with tempfile.TemporaryDirectory() as tmp:
        for path in (*DESKTOP_FILES, *guides, "scripts/macos/install.sh", "desktop/install-cli.sh"):
            dst = Path(tmp) / path
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(path, dst)
        subprocess.run(["ditto", APP, Path(tmp) / APP], check=True)
        subprocess.run(["ditto", "-c", "-k", "--sequesterRsrc", tmp,
                        PACKAGES / f"{prefix}-macos-universal.zip"], check=True)


def unpack(system, root, arches=ARCHES):
    prefix = PACKAGES / f"FlitKin-{version('desktop')}"
    if system == "macos":
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run(["ditto", "-x", "-k", f"{prefix}-macos-universal.zip", tmp], check=True)
            subprocess.run(["ditto", Path(tmp) / APP, root / APP], check=True)
        return
    require(system == "windows", "Unknown signing platform")
    for arch in arches:
        with zipfile.ZipFile(f"{prefix}-windows-{arch}.zip") as archive:
            for name in windows_files(arch):
                archive.extract(name, root)


def smoke(system):
    arch = subprocess.check_output(["go", "env", "GOARCH"], text=True).strip()
    require(arch in ARCHES, "Unsupported architecture")
    if "RUNNER_ARCH" in os.environ:
        require(arch == {"X64": "amd64", "ARM64": "arm64"}[os.environ["RUNNER_ARCH"]],
                "Go toolchain must match runner architecture")
    expected = version("desktop")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        if system == "linux":
            for variant in ("linux", "linux-headless"):
                name = f"FlitKin-{expected}-{variant}-{arch}.tar.gz"
                with tarfile.open(PACKAGES / name) as archive:
                    files = {"flitkin", "flitkind", "flitkind.service", "install.sh", "uninstall.sh",
                             "INSTALL.md", "INSTALL.zh-CN.md", "CLI.md", "CLI.zh-CN.md", *DESKTOP_FILES}
                    if variant == "linux":
                        files.update(("flitkin-desktop", "flitkin-desktop.desktop", "flitkin-desktop.png"))
                    for entry in archive:
                        if entry.isdir() and Path(entry.name) in (Path("."), Path("third_party"),
                                                                 Path("desktop"), Path("desktop/cmd"),
                                                                 Path("desktop/cmd/flitkind")):
                            continue
                        path = Path(entry.name).as_posix()
                        require(entry.isfile() and path in files, f"Unexpected entry: {entry.name}")
                        if path in ("install.sh", "uninstall.sh"):
                            require(entry.mode & 0o111, f"Non-executable script: {path}")
                        files.remove(path)
                    require(not files, f"Missing files: {files}")
                    archive.extractall(root / variant, filter="data")
                if variant == "linux":
                    entry = (root / variant / "flitkin-desktop.desktop").read_text(encoding="utf-8").splitlines()
                    for key in ("Exec", "Icon", "StartupWMClass"):
                        require(f"{key}=flitkin-desktop" in entry, f"Incorrect launcher {key}")
                    icon = (root / variant / "flitkin-desktop.png").read_bytes()
                    require(icon and icon in (root / variant / "flitkin-desktop").read_bytes(),
                            "Linux launcher and window icons differ")
                check_cli(root / variant / "flitkin", expected, tmp)
            return
        unpack(system, root, [arch])
        if system == "windows":
            import ctypes
            gui = root / f"dist/flitkin-windows-{arch}.exe"
            require(ctypes.windll.shell32.ExtractIconExW(str(gui), -1, None, None, 0) > 0,
                    "Missing Windows desktop icon")
            cli = root / f"dist/flitkinctl-windows-{arch}.exe"
        else:
            app = root / APP
            subprocess.run(["codesign", "--verify", "--deep", "--strict", app], check=True)
            for binary in ("MacOS/FlitKin", "MacOS/flitkind", "MacOS/flitkinctl", "MacOS/FlitKinClipboard",
                           "MacOS/FlitKinThumbnail", "Frameworks/FlitKinNearby.dylib",
                           "Helpers/FlitKin Notifications.app/Contents/MacOS/FlitKinNotifications"):
                subprocess.run(["lipo", app / "Contents" / binary, "-verify_arch", "arm64", "x86_64"], check=True)
            cli = app / "Contents/MacOS/flitkinctl"
        check_cli(cli, expected, tmp)


def check_cli(cli, expected, home):
    env = dict(os.environ, HOME=home, USERPROFILE=home, APPDATA=home, XDG_CONFIG_HOME=home)
    output = subprocess.check_output([cli, "version", "--json"], env=env, timeout=15)
    require(json.loads(output)["version"] == expected, "Unexpected CLI version")


def check_apk(path):
    aapt = Path(os.environ["ANDROID_HOME"]) / "build-tools/37.0.0/aapt2"
    manifest = subprocess.check_output([aapt, "dump", "badging", path], text=True).splitlines()[0]
    code = re.search(r"(?m)^\s*versionCode = (\d+)$", Path("android/build.gradle.kts").read_text())[1]
    require(manifest.startswith(f"package: name='com.flitkin.bridge' versionCode='{code}' "
                                f"versionName='{version('android')}' "), "Unexpected APK identity or version")


def checksums(tag):
    product, value = check_tag(tag)
    suffixes = ["android.apk", "android-notices.zip"] if product == "android" else [
        "macos-universal.zip", *(f"windows-{arch}.zip" for arch in ARCHES),
        *(f"{kind}-{arch}.tar.gz" for kind in ("linux", "linux-headless") for arch in ARCHES)]
    expected = {f"FlitKin-{value}-{suffix}" for suffix in suffixes}
    require({p.name for p in PACKAGES.iterdir()} == expected, "Missing or unexpected release files")
    lines = []
    for name in sorted(expected):
        path = PACKAGES / name
        require(path.is_file() and not path.is_symlink() and path.stat().st_size, f"Invalid asset: {name}")
        with path.open("rb") as file:
            lines.append(f"{hashlib.file_digest(file, 'sha256').hexdigest()}  {name}\n")
    (PACKAGES / "SHA256SUMS").write_text("".join(lines), encoding="ascii")


if __name__ == "__main__":
    command, arg = sys.argv[1:]
    if command == "tag":
        product, value = check_tag(arg)
        print(f"product={product}\nversion={value}")
    elif command == "package":
        package(arg)
    elif command == "smoke":
        smoke(arg)
    elif command == "unpack":
        unpack(arg, Path("."))
    elif command == "check-apk":
        check_apk(Path(arg))
    elif command == "checksums":
        checksums(arg)
    else:
        sys.exit("Unknown release command")
