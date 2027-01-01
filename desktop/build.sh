#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

usage() {
  echo "Usage: $0 [darwin|universal|linux-headless|linux|windows|all]" >&2
  echo "Default: macOS ARM64. 'all' builds all desktop targets." >&2
  exit 2
}

if (( $# > 1 )); then usage; fi
target=${1:-darwin}
case "$target" in
  darwin|universal|linux-headless|linux|windows|all) ;;
  *) usage ;;
esac

dist=../dist
mkdir -p "$dist"

build_binary() {
  local flags="-s -w"
  if [[ $1 == windows && ${4:-.} != ./cmd/flitkinctl ]]; then flags="$flags -H=windowsgui"; fi
  GOOS="$1" GOARCH="$2" CGO_ENABLED=0 go build -trimpath -ldflags="$flags" -o "$3" "${4:-.}"
}

build_both_arches() (
  local system=$1 arch suffix="" resource
  if [[ $system == windows ]]; then
    suffix=.exe
    for resource in flitkin_icon_windows_{arm64,amd64}.syso; do
      if [[ -e $resource || -L $resource ]]; then
        echo "Refusing to overwrite $resource" >&2
        exit 1
      fi
    done
    trap 'rm -f flitkin_icon_windows_{arm64,amd64}.syso' EXIT
    go run github.com/tc-hib/go-winres@v0.3.3 simply --manifest none --arch arm64,amd64 \
      --icon internal/gui/flitkin-desktop.png --out flitkin_icon
  fi
  for arch in arm64 amd64; do
    build_binary "$system" "$arch" "$dist/flitkin-$system-$arch$suffix"
    build_binary "$system" "$arch" "$dist/flitkind-$system-$arch$suffix" ./cmd/flitkind
    if [[ $system != darwin ]]; then
      build_binary "$system" "$arch" "$dist/flitkinctl-$system-$arch$suffix" ./cmd/flitkinctl
    fi
  done
)

build_mac() (
  local app="$dist/FlitKin.app" host out locale
  host=$(uname -s)
  if [[ $1 == universal ]]; then
    build_both_arches darwin
    if [[ $host != Darwin ]]; then return; fi
  elif [[ $host != Darwin ]]; then
    build_binary darwin arm64 "$dist/flitkin-darwin-arm64"
    build_binary darwin arm64 "$dist/flitkind-darwin-arm64" ./cmd/flitkind
    return
  fi

  local identity=${FLITKIN_MAC_SIGN_IDENTITY:--}
  sign_mac() {
    codesign --force --sign "$identity" "$@"
  }

  out=$(mktemp -d "$dist/.mac-build.XXXXXXXX")
  trap 'rm -rf "$out"' EXIT
  if [[ $1 == universal ]]; then
    for arch in arm64 amd64; do
      build_binary darwin "$arch" "$out/ctl-$arch" ./cmd/flitkinctl
    done
    lipo -create "$out/ctl-arm64" "$out/ctl-amd64" -output "$out/flitkinctl"
    lipo -create "$dist/flitkind-darwin-arm64" "$dist/flitkind-darwin-amd64" -output "$out/flitkind"
    lipo -create "$dist/flitkin-darwin-arm64" "$dist/flitkin-darwin-amd64" -output "$out/FlitKin"
  else
    build_binary darwin arm64 "$out/flitkinctl" ./cmd/flitkinctl
    build_binary darwin arm64 "$out/FlitKin"
    build_binary darwin arm64 "$out/flitkind" ./cmd/flitkind
  fi
  mkdir -p "$app/Contents/MacOS"
  mkdir -p "$app/Contents/Frameworks" "$app/Contents/Helpers"
  local agent="$out/FlitKin Notifications.app"
  mkdir -p "$agent/Contents/MacOS" "$agent/Contents/Resources" "$app/Contents/Resources"
  xcrun swift mac/Icon.swift "$agent/Contents/Resources/FlitKin.icns"
  cp "$agent/Contents/Resources/FlitKin.icns" "$app/Contents/Resources/"
  cp mac/Notifications.plist "$agent/Contents/Info.plist"
  for locale in en zh-Hans; do
    mkdir -p "$agent/Contents/Resources/$locale.lproj"
    cp "mac/$locale.lproj/Notifications.strings" "$agent/Contents/Resources/$locale.lproj/InfoPlist.strings"
  done
  xcrun swiftc -target arm64-apple-macosx13.0 -O mac/Notifications.swift -o "$out/FlitKinNotifications"
  xcrun swiftc -target arm64-apple-macosx13.0 -O mac/Clipboard.swift -o "$out/FlitKinClipboard"
  xcrun swiftc -target arm64-apple-macosx13.0 -O -framework AppKit mac/Thumbnail.swift -o "$out/FlitKinThumbnail"
  xcrun swiftc -emit-library -target arm64-apple-macosx13.0 -O mac/Nearby.swift -o "$out/FlitKinNearby.dylib"
  if [[ $1 == universal ]]; then
    xcrun swiftc -target x86_64-apple-macosx13.0 -O mac/Notifications.swift -o "$out/intel-notifications"
    lipo -create "$out/FlitKinNotifications" "$out/intel-notifications" -output "$out/notifications-fat"
    mv "$out/notifications-fat" "$out/FlitKinNotifications"
    xcrun swiftc -target x86_64-apple-macosx13.0 -O mac/Clipboard.swift -o "$out/intel-clipboard"
    lipo -create "$out/FlitKinClipboard" "$out/intel-clipboard" -output "$out/clipboard-fat"
    mv "$out/clipboard-fat" "$out/FlitKinClipboard"
    xcrun swiftc -target x86_64-apple-macosx13.0 -O -framework AppKit mac/Thumbnail.swift -o "$out/intel-thumbnail"
    lipo -create "$out/FlitKinThumbnail" "$out/intel-thumbnail" -output "$out/thumbnail-fat"
    mv "$out/thumbnail-fat" "$out/FlitKinThumbnail"
    xcrun swiftc -emit-library -target x86_64-apple-macosx13.0 -O mac/Nearby.swift -o "$out/intel.dylib"
    lipo -create "$out/FlitKinNearby.dylib" "$out/intel.dylib" -output "$out/fat.dylib"
    mv "$out/fat.dylib" "$out/FlitKinNearby.dylib"
  fi
  mv "$out/FlitKinNotifications" "$agent/Contents/MacOS/"
  sign_mac "$agent"
  if [[ -d "$app/Contents/Helpers/FlitKin Notifications.app" ]]; then
    mv "$app/Contents/Helpers/FlitKin Notifications.app" "$out/previous-agent.app"
  fi
  mv "$agent" "$app/Contents/Helpers/"
  sign_mac "$out/FlitKinNearby.dylib"
  mv "$out/FlitKinNearby.dylib" "$app/Contents/Frameworks/"
  sign_mac --identifier com.flitkin.clipboard "$out/FlitKinClipboard"
  mv "$out/FlitKinClipboard" "$app/Contents/MacOS/"
  sign_mac --identifier com.flitkin.thumbnail "$out/FlitKinThumbnail"
  mv "$out/FlitKinThumbnail" "$app/Contents/MacOS/"
  sign_mac --identifier com.flitkin.cli "$out/flitkinctl"
  mv "$out/flitkinctl" "$app/Contents/MacOS/flitkinctl"
  sign_mac --identifier com.flitkin.daemon "$out/flitkind"
  mv "$out/flitkind" "$app/Contents/MacOS/flitkind"
  mv "$out/FlitKin" "$app/Contents/MacOS/FlitKin"
  cp Info.plist "$app/Contents/"
  for locale in en zh-Hans; do
    mkdir -p "$app/Contents/Resources/$locale.lproj"
    cp "mac/$locale.lproj/InfoPlist.strings" "$app/Contents/Resources/$locale.lproj/"
  done
  sign_mac "$app"
  codesign --verify --deep --strict "$app"
)

package_linux() (
  local arch=$1 variant=$2 out name
  out=$(mktemp -d "$dist/.linux.XXXXXXXX")
  trap 'rm -rf "$out"' EXIT
  name="flitkin-headless-linux-$arch"
  if [[ $variant == desktop ]]; then
    name="flitkin-linux-$arch"
    cp "$dist/flitkin-linux-$arch" "$out/flitkin-desktop"
    cp linux/flitkin-desktop.desktop internal/gui/flitkin-desktop.png "$out/"
    cp "$dist/flitkind-linux-$arch" "$out/flitkind"
  else
    build_binary linux "$arch" "$out/flitkind" ./cmd/flitkind
    build_binary linux "$arch" "$dist/flitkinctl-linux-$arch" ./cmd/flitkinctl
  fi
  cp "$dist/flitkinctl-linux-$arch" "$out/flitkin"
  cp linux/flitkind.service "$out/"
  install -m755 linux/install.sh linux/uninstall.sh "$out/"
  mkdir -p "$out/third_party" "$out/desktop/cmd/flitkind"
  cp ../LICENSE ../NOTICE "$out/"
  cp ../third_party/go-licenses.txt "$out/third_party/"
  cp cmd/flitkind/search-licenses.txt "$out/desktop/cmd/flitkind/"
  ./linux/package-docs.sh "$out"
  COPYFILE_DISABLE=1 tar -czf "$dist/$name.tar.gz" -C "$out" .
)

refresh_cli() {
  [[ ${FLITKIN_REFRESH_CLI:-0} == 1 ]] || return 0
  case "$(uname -s):$target" in
    Darwin:darwin|Darwin:universal|Darwin:all|Linux:linux|Linux:linux-headless|Linux:all)
      ./install-cli.sh --refresh ;;
    MINGW*:windows|MINGW*:all|MSYS*:windows|MSYS*:all)
      if [[ -n ${LOCALAPPDATA:-} && -f "$LOCALAPPDATA/Programs/FlitKinCLI/install.json" ]]; then
        powershell.exe -NoProfile -NonInteractive -File ./install-cli.ps1 -Refresh
      fi ;;
  esac
}

if [[ $target == linux-headless ]]; then
  packages=(./cmd/flitkinctl ./cmd/flitkind ./internal/{api,beacon,cli,core,files,ipc,share})
  if go list -deps "${packages[@]}" | grep -E '^(flitkin/internal/gui|github.com/egoist/mygo)(/|$)'; then
    echo 'Headless target must not depend on the GUI.' >&2
    exit 1
  fi
  env -u DISPLAY -u WAYLAND_DISPLAY go test "${packages[@]}"
  for arch in arm64 amd64; do package_linux "$arch" headless; done
  refresh_cli
  exit 0
fi

go test ./...
case "$target" in
  darwin) build_mac arm64 ;;
  universal) build_mac universal ;;
  linux)
    build_both_arches linux
    for arch in arm64 amd64; do package_linux "$arch" desktop; done
    ;;
  windows) build_both_arches windows ;;
  all)
    build_mac universal
    build_both_arches linux
    build_both_arches windows
    ;;
esac
refresh_cli
