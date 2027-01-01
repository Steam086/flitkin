#!/usr/bin/env bash
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
work=$(cd "$work" && pwd -P)
repo="$work/checkout"
dist="$repo/dist"
config="$work/home/.config"
current="$config/flitkin-build/android-local"
release=build/outputs/apk/release
mkdir -p "$repo/android/$release" "$config"
cp build.sh "$repo/android/"
cp "$release/FlitKin-release-unsigned.apk" "$repo/android/$release/"
# Reuse the assembled APK. Only the signing tools run against disposable keys.
printf '#!/bin/sh\nexit 0\n' > "$repo/android/gradlew"
chmod +x "$repo/android/gradlew"
build_local() {
  env -i HOME="$work/home" PATH="$PATH" JAVA_HOME="${JAVA_HOME:?}" ANDROID_HOME="${ANDROID_HOME:?}" \
    "$@" bash "$repo/android/build.sh"
}
refuse() {
  local expected=$1 existed=false
  shift
  [[ ! -e "$dist/FlitKin.apk" ]] || existed=true
  if build_local "$@" >"$work/log" 2>&1; then echo "Expected failure: $expected" >&2; exit 1; fi
  grep -Fq "$expected" "$work/log" || { cat "$work/log" >&2; exit 1; }
  if ! $existed; then [[ ! -e "$dist/FlitKin.apk" ]]; fi
}
refuse 'FLITKIN_ANDROID_MODE' FLITKIN_ANDROID_MODE=
[[ ! -e "$current" ]]
build_local
cp "$current/app.p12" "$work/original.p12"
mv "$dist/FlitKin.apk" "$work/original.apk"
mv "$current/sign.pass" "$work/sign.pass"
refuse 'Missing app.p12 or sign.pass'
mv "$current" "$work/old"
cp "$work/original.apk" "$dist/FlitKin.apk"
refuse 'Restore the original local signing key'
[[ ! -e "$current" ]]
rm "$dist/FlitKin.apk"
build_local
rm "$dist/FlitKin.apk"
cp "$work/original.apk" "$dist/FlitKin.apk"
refuse 'Signature changed'
cmp "$work/original.apk" "$dist/FlitKin.apk"

# A linked external signer must survive clean builds without a fallback key.
mv "$current" "$work/development"
mv "$dist/FlitKin.apk" "$work/previous.apk"
ln -s external-keys "$current"
refuse 'Signing directory unavailable'
[[ -L "$current" && ! -e "$current" ]]
mv "$work/sign.pass" "$work/old/sign.pass"
mv "$work/old" "$config/flitkin-build/external-keys"
mv "$work/previous.apk" "$dist/FlitKin.apk"
build_local
cmp "$current/app.p12" "$work/original.p12"
echo 'Local signing checks passed.'

script="$PWD/../scripts/sign-android.sh"
cp "$release/FlitKin-release-unsigned.apk" "$repo/"
cd "$repo"
export RUNNER_TEMP="$work"
ANDROID_P12_BASE64=$(base64 < "$current/app.p12" | tr -d '\n')
ANDROID_SIGN_PASSWORD=$(cat "$current/sign.pass")
export ANDROID_P12_BASE64 ANDROID_SIGN_PASSWORD
if FLITKIN_SIGNER_SHA256=$(printf '%064d' 0) "$script" >"$work/log" 2>&1; then
  echo 'Accepted mismatched release signer' >&2
  exit 1
fi
grep -Fq 'Unexpected APK signer' "$work/log"
[[ ! -e dist/release/FlitKin.apk ]]
fingerprint=$("$JAVA_HOME/bin/keytool" -exportcert -alias flitkin -keystore "$current/app.p12" \
  -storepass:file "$current/sign.pass" | openssl dgst -sha256 | awk '{print $NF}')
FLITKIN_SIGNER_SHA256=$fingerprint "$script"
cmp dist/FlitKin.apk dist/release/FlitKin.apk
echo 'Disposable release signing checks passed.'
