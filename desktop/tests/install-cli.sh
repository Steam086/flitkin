#!/usr/bin/env bash
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd -P)
export HOME="$work/home" PATH="$work/tools:$work/home/.local/bin:/usr/bin:/bin"
mkdir -p "$work/tools"
cat > "$work/tools/uname" <<'SH'
#!/bin/sh
case "$1" in -s) echo "$system" ;; -m) echo "$machine" ;; *) exit 1 ;; esac
SH
chmod +x "$work/tools/uname"
link="$HOME/.local/bin/flitkin"
refuse() { if "$@" >/dev/null 2>&1; then echo "Unexpected success: $*" >&2; exit 1; fi; }
check() (
  export system=$1 machine=$2
  root="$work/source tree"
  mkdir -p "$root/desktop" "$root/dist/$(dirname "$3")"
  cp "$here/install-cli.sh" "$root/desktop/"
  run() { /bin/bash "$root/desktop/install-cli.sh" "$@"; }
  run --refresh
  [[ ! -e $link && ! -L $link ]]
  refuse run
  cp "$work/tools/uname" "$root/dist/$3"
  run --refresh
  [[ ! -L $link ]]
  run
  run
  run --status
  [[ $(readlink "$link") == "$root/dist/$3" ]]
  mv "$root" "$work/moved-$1-$2"
  root="$work/moved-$1-$2"
  refuse run --status
  run --refresh
  run --status
  [[ $(readlink "$link") == "$root/dist/$3" ]]
  run --uninstall
  run --refresh
  [[ ! -L $link && -x "$root/dist/$3" ]]
  if [[ $system == Darwin ]]; then
    installed="$HOME/Applications/$3"
    mkdir -p "$(dirname "$installed")"
    cp "$work/tools/uname" "$installed"
    run
    [[ $(readlink "$link") == "$installed" ]]
    run --status
    run --uninstall
    [[ -x "$installed" && ! -L "$link" ]]
  fi
  cp "$work/tools/uname" "$link"
  refuse run
  refuse run --uninstall
  run --refresh
  [[ -f $link && ! -L $link ]]
  rm "$link"
  ln -s "$work/foreign/dist/$3" "$link"
  refuse run
  refuse run --uninstall
  run --refresh
  [[ $(readlink "$link") == "$work/foreign/dist/$3" ]]
  rm "$link"
  cp "$work/tools/uname" "$work/tools/flitkin"
  refuse run
  rm "$work/tools/flitkin"
)
check Darwin arm64 FlitKin.app/Contents/MacOS/flitkinctl
check Linux x86_64 flitkinctl-linux-amd64
check Linux aarch64 flitkinctl-linux-arm64
