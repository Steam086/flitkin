#!/usr/bin/env bash
set -euo pipefail
umask 077
: "${ANDROID_P12_BASE64:?}" "${ANDROID_SIGN_PASSWORD:?}" "${FLITKIN_SIGNER_SHA256:?}"
[[ $FLITKIN_SIGNER_SHA256 =~ ^[0-9a-f]{64}$ ]] || exit 1
signer="${ANDROID_HOME:?}/build-tools/37.0.0/apksigner"
work=$(mktemp -d "${RUNNER_TEMP:?}/android-sign.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
printf %s "$ANDROID_P12_BASE64" | base64 --decode > "$work/app.p12"
printf %s "$ANDROID_SIGN_PASSWORD" > "$work/sign.pass"
unset ANDROID_P12_BASE64 ANDROID_SIGN_PASSWORD
"$signer" sign --ks "$work/app.p12" --ks-pass "file:$work/sign.pass" \
  --v4-signing-enabled false --out "$work/FlitKin.apk" FlitKin-release-unsigned.apk
actual=$("$signer" verify --print-certs "$work/FlitKin.apk" |
  awk '/Signer( #[0-9]+|:) certificate SHA-256 digest:/ {print tolower($NF)}' | sort -u)
[[ $actual == "$FLITKIN_SIGNER_SHA256" ]] || { echo 'Unexpected APK signer.' >&2; exit 1; }
mkdir -p dist
mkdir dist/release
mv "$work/FlitKin.apk" dist/release/FlitKin.apk
