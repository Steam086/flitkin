"""Exercise install, update, and rollback on macOS without touching launchd or a live user."""
import os
from pathlib import Path
import plistlib
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
APP = ROOT / "dist/FlitKin.app"
# A missing stub must never fall through to the real service manager.
STUBS = '''
sleep() { :; }
fake_launchctl() {
  case "$1" in
    print) [[ -f "$HOME/loaded" && ${2##*/} == "$(cat "$HOME/loaded")" ]] ;;
    list) echo '"PID" = 123;' ;;
    bootout)
      touch "$HOME/stopped"
      rm -f "$HOME/loaded" "$socket"
      if [[ $CASE == leftover ]]; then ln -s "$HOME/missing" "$socket"; fi ;;
    bootstrap)
      if [[ -f "$HOME/booted" && $CASE == rollback-failure ]]; then return 1; fi
      echo boot >> "$HOME/booted"
      plutil -extract Label raw "$3" > "$HOME/loaded"
      touch "$socket" ;;
    *) exit 24 ;;
  esac
}
fake_check() {
  [[ $2 == 123 ]] || return 1
  if [[ $1 == prepare ]]; then
    case "$CASE" in
      busy|playback|pairing|staging) return 1 ;;
      broken) echo incomplete; return ;;
    esac
  fi
  local code=1
  if [[ ( $CASE == *mismatch || $CASE == rollback-failure ) && -f "$HOME/booted" && $(cat "$HOME/booted") == boot ]]; then
    code=2
  fi
  printf '%064d true\\n' "$code"
}
'''


def exercise(case, folder):
    home = folder / "test home"
    old = folder / "old checkout"
    support = home / "Library/Application Support"
    cfg = support / "FlitKin"
    target = home / "Library/LaunchAgents/com.flitkin.daemon.plist"
    dst = home / "Applications/FlitKin.app"
    cmd = folder / "source repo/scripts/macos/install.sh"
    installed = case not in ("first", "moved", "moved-mismatch")
    original = dst if installed else old / "dist/FlitKin.app"
    orig = original / "Contents/MacOS"
    link = home / ".local/bin/flitkin"
    for sub in (cfg / "run", target.parent, cmd.parent, link.parent):
        sub.mkdir(parents=True, exist_ok=True)

    script = (ROOT / "scripts/macos/install.sh").read_text()
    script = script.replace("launchctl ", "fake_launchctl ")
    script = script.replace('"$source_app/Contents/MacOS/flitkinctl" --service-check ', "fake_check ")
    script = script.replace('-S "$socket"', '-f "$socket"')
    script = script.replace('source_app="$root/dist/FlitKin.app"', 'source_app="$TEST_APP"')
    assert "fake_check " in script and "launchctl " not in script.replace("fake_launchctl ", "")
    cmd.write_text(STUBS + script)
    args = []
    previous = None
    if case != "first":
        if installed:
            if case != "missing-identity":
                (cfg / "identity.pem").write_text("fixture")
            subprocess.run(["ditto", APP, original], check=True)
        else:
            args = ["--from", str(old)]
            (cfg / "identity.pem").write_text("fixture")
        (home / "loaded").write_text(target.stem)
        (cfg / "run/v1.sock").touch()
        (cfg / "state").write_text("previous")
        link.symlink_to(orig / "flitkinctl")
        previous = {
            "Label": target.stem,
            "ProgramArguments": ["other" if case == "conflict" else str(orig / "flitkind")],
        }
        target.write_bytes(plistlib.dumps(previous))

    result = subprocess.run(
        ["/bin/bash", str(cmd), *args],
        env={"HOME": str(home), "CASE": case, "TEST_APP": str(APP)},
        text=True, capture_output=True,
    )
    if case == "leftover":
        assert result.returncode and "shutdown" in result.stderr, result.stderr
        assert not (home / "booted").exists()
        assert (orig / "flitkind").is_file() and (cfg / "run/v1.sock").is_symlink()
        assert plistlib.loads(target.read_bytes()) == previous
    elif case == "rollback-failure":
        assert result.returncode and "rollback" in result.stderr.lower() and "restart" in result.stderr, result.stderr
        assert not (home / "loaded").exists()
        assert (orig / "flitkind").is_file()
        assert plistlib.loads(target.read_bytes()) == previous
        assert next((support / "FlitKin Backups").glob("install.*/failed.app")).is_dir()
    elif case == "missing-identity":
        assert result.returncode and "Missing original desktop identity" in result.stderr, result.stderr
        assert (cfg / "state").read_text() == "previous"
        assert (home / "loaded").read_text().strip() == target.stem
    elif case in ("first", "update", "moved"):
        assert result.returncode == 0, result.stderr
        assert dst.is_dir()
        assert (home / "loaded").read_text().strip() == "com.flitkin.daemon"
        assert plistlib.loads(target.read_bytes())["AssociatedBundleIdentifiers"] == ["com.flitkin.desktop"]
        assert plistlib.loads(target.read_bytes())["ProgramArguments"] == [str(dst / "Contents/MacOS/flitkind")]
        if case != "first":
            assert os.readlink(link) == str(dst / "Contents/MacOS/flitkinctl")
            assert (cfg / "state").read_text() == "previous"
            assert (cfg / "identity.pem").read_text() == "fixture"
        if case == "moved":
            backup = next((support / "FlitKin Backups").glob("install.*"))
            assert (backup / "state/state").read_text() == "previous"
    else:
        assert result.returncode and (home / "loaded").exists(), result.stderr
        assert dst.exists() == (original == dst)
        assert (cfg / "state").read_text() == "previous"
        assert os.readlink(link) == str(orig / "flitkinctl")
        assert (home / "loaded").read_text().strip() == target.stem
        assert plistlib.loads(target.read_bytes()) == previous
        if installed:
            assert (orig / "flitkind").is_file()
            assert (cfg / "identity.pem").read_text() == "fixture"
        if case.endswith("mismatch"):
            assert "Desktop identity changed" in result.stderr, result.stderr
            assert "verified" in result.stderr, result.stderr
        else:
            assert not (home / "stopped").exists(), result.stderr
    print(case, "ok")


if __name__ == "__main__":
    for scenario in ("first", "missing-identity", "update", "busy", "conflict", "pairing", "playback", "leftover",
                     "staging", "broken", "update-mismatch", "rollback-failure", "moved", "moved-mismatch"):
        with tempfile.TemporaryDirectory() as tmp:
            exercise(scenario, Path(tmp).resolve())
    resources = APP / "Contents/Helpers/FlitKin Notifications.app/Contents/Resources"
    for locale in ("en", "zh-Hans"):
        strings = resources / f"{locale}.lproj/InfoPlist.strings"
        message = subprocess.check_output(["plutil", "-extract", "NSDownloadsFolderUsageDescription",
                                           "raw", strings], text=True)
        assert ("open or copy" if locale == "en" else "打开或复制") in message, locale
