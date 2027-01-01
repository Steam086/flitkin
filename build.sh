#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

usage() {
  echo "Usage: $0 [darwin|android|universal|linux-headless|linux|windows|all]" >&2
  echo "'darwin' builds for macOS ARM64. 'all' selects desktop platforms only." >&2
}
if (( $# > 1 )); then usage; exit 2; fi
case ${1-} in
  android) exec ./android/build.sh ;;
  darwin|universal|linux-headless|linux|windows|all) exec ./desktop/build.sh "$1" ;;
  ''|-h|--help) usage ;;
  *) usage; exit 2 ;;
esac
