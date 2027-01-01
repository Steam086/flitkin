#!/usr/bin/env bash
set -euo pipefail

fail() { echo "flitkin: $*" >&2; exit 1; }
mode=${1:---install}
case "$mode" in
  --install|--status|--uninstall|--refresh) ;;
  *) fail "Usage: $0 [--status|--uninstall]" ;;
esac
(( $# <= 1 )) || fail "Usage: $0 [--status|--uninstall]"

root=$(cd "$(dirname "$0")/.." && pwd -P)
case $(uname -s) in
  Darwin)
    binary=FlitKin.app/Contents/MacOS/flitkinctl
    target=darwin ;;
  Linux)
    case $(uname -m) in
      arm64|aarch64) arch=arm64 ;;
      x86_64|amd64) arch=amd64 ;;
      *) fail 'Only Linux ARM64 and AMD64 are supported.' ;;
    esac
    binary="flitkinctl-linux-$arch"
    target=linux-headless ;;
  *) fail 'Only macOS and Linux are supported. On Windows, use install-cli.ps1.' ;;
esac
src="$root/dist/$binary"
bin="${HOME:?}/.local/bin"
link="$bin/flitkin"
record="$root/dist/.cli-link-$target"
old=$(readlink "$link" 2>/dev/null || :)
if [[ $target == darwin ]]; then
  installed="$HOME/Applications/$binary"
  if [[ $old == "$installed" || ( -z $old && -x $installed ) ]]; then
    src=$installed
  fi
fi
moved=false
if [[ -L $link && ! -e $link && $old == */dist/"$binary" && -f $record && $(cat "$record") == "$old" ]]; then
  moved=true
fi
if [[ $old != "$src" && $moved == false ]]; then
  [[ $mode != --refresh ]] || exit 0
  [[ ! -e $link && ! -L $link ]] || fail 'Another flitkin file or link already exists; left unchanged.'
  case "$mode" in
    --status) fail 'Not installed.' ;;
    --uninstall) exit 0 ;;
  esac
fi
if [[ $mode == --uninstall ]]; then
  rm "$link"
  rm -f "$record"
  echo 'Removed the current user flitkin link.'
  exit 0
fi
if [[ $mode == --status ]]; then
  [[ $old == "$src" && -x $link ]] || fail 'Link is broken. Rebuild and rerun the installer.'
  [[ $(command -v flitkin || :) == "$link" ]] || fail 'Link is installed, but PATH does not resolve ~/.local/bin/flitkin first.'
  echo "flitkin is ready: $link -> $src"
  exit 0
fi
[[ -f $src && -x $src ]] || fail "CLI binary not found. Run ./build.sh $target first."
if [[ $mode == --refresh && $old == "$src" ]]; then exit 0; fi
found=$(command -v flitkin || :)
[[ -z $found || $found == "$link" ]] || fail 'Another flitkin command is already on PATH; left unchanged.'
mkdir -p "$bin"
if [[ $moved == true ]]; then
  ln -sfn "$src" "$link"
elif [[ -z $old ]]; then
  ln -s "$src" "$link"
fi
umask 077
mkdir -p "$root/dist"
tmp=$(mktemp "$record.XXXXXXXX")
printf '%s\n' "$src" > "$tmp"
mv -f "$tmp" "$record"
echo "Installed: $link -> $src"
if [[ :$PATH: != *:"$bin":* ]]; then
  echo 'Add ~/.local/bin to your PATH: export PATH="$HOME/.local/bin:$PATH"' >&2
fi
