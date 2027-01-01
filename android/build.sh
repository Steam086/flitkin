#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")"
root=$(cd .. && pwd -P)
dist="$root/dist"
fail() { echo "FlitKin: $*" >&2; exit 1; }
mode=${FLITKIN_ANDROID_MODE-local}
signing=${FLITKIN_ANDROID_SIGNING_DIR:-}
expected=${FLITKIN_SIGNER_SHA256:-}
case "$mode" in
  local)
    [[ -z "$signing" ]] || fail 'Choose personal or release for an external signing key.'
    config=${XDG_CONFIG_HOME:-$HOME/.config}
    keys="$config/flitkin-build/android-local"
    ;;
  personal|release)
    keys=${signing:?Set FLITKIN_ANDROID_SIGNING_DIR to your signing directory}
    dist="$dist/$mode"
    [[ $mode != release || -n "$expected" ]] || fail 'Set FLITKIN_SIGNER_SHA256 for public releases.'
    ;;
  *) fail 'FLITKIN_ANDROID_MODE must be local, personal or release.' ;;
esac
[[ $keys == /* ]] || fail 'Use an absolute signing directory outside the checkout.'
apk="$dist/FlitKin.apk"
export PATH="${JAVA_HOME:?Set JAVA_HOME to JDK 17}/bin:$PATH"
signer="${BUILD_TOOLS:-${ANDROID_HOME:?Set ANDROID_HOME}/build-tools/37.0.0}/apksigner"
fresh=false
if [[ $mode == local && ! -e "$keys" && ! -L "$keys" ]]; then
  [[ ! -e "$apk" ]] || fail 'Restore the original local signing key before upgrading.'
  mkdir -p "$(dirname "$keys")"
  mkdir "$keys"
  fresh=true
fi
[[ -d "$keys" ]] || fail 'Signing directory unavailable. Restore the original directory or repair its symlink.'
keys=$(cd "$keys" && pwd -P)
[[ $keys != "$root" && $keys != "$root/"* ]] || fail 'Keep signing keys outside the checkout.'
mkdir -p "$dist"
out=$(mktemp -d "$dist/.build.XXXXXXXX")
trap 'rm -rf "$out"' EXIT
if $fresh; then
  (set -C; openssl rand -hex 32 > "$keys/sign.pass")
  keytool -genkeypair -keystore "$keys/app.p12" -storetype pkcs12 -alias flitkin \
    -keyalg RSA -keysize 3072 -validity 10000 -dname 'CN=FlitKin Local Build' \
    -storepass:file "$keys/sign.pass" -keypass:file "$keys/sign.pass"
fi
[[ -s "$keys/app.p12" && -s "$keys/sign.pass" ]] || fail 'Missing app.p12 or sign.pass. Restore the original key.'

fingerprint() {
  "$signer" verify --print-certs "$1" | awk '/Signer( #[0-9]+|:) certificate SHA-256 digest:/ {print tolower($NF)}' | sort -u
}
revision=$(git rev-parse --verify HEAD 2>/dev/null || true)
./gradlew "-PflitkinRevision=${revision:0:12}" testDebugUnitTest assembleRelease
unsigned="build/outputs/apk/release/FlitKin-release-unsigned.apk"
"$signer" sign --ks "$keys/app.p12" --ks-pass "file:$keys/sign.pass" \
  --v4-signing-enabled false --out "$out/FlitKin.apk" "$unsigned"
actual=$(fingerprint "$out/FlitKin.apk")
[[ $actual =~ ^[a-f0-9]{64}$ ]] || fail 'Expected one verified APK signer.'
if [[ -n "$expected" ]]; then
  [[ "$actual" == "$expected" ]] || fail 'Unexpected APK signer.'
fi
if [[ -e "$apk" ]]; then
  [[ "$(fingerprint "$apk")" == "$actual" ]] || fail 'Signature changed. Kept the previous APK.'
fi
mv "$out/FlitKin.apk" "$apk"
echo "Verified $mode APK: $apk"
