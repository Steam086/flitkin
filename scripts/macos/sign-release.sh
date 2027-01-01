#!/usr/bin/env bash
set -euo pipefail
umask 077
: "${MAC_P12_BASE64:?}" "${MAC_P12_PASSWORD:?}" "${FLITKIN_MAC_SIGN_IDENTITY:?}"
: "${APPLE_API_KEY_BASE64:?}" "${APPLE_API_KEY_ID:?}" "${APPLE_API_ISSUER:?}"
[[ $FLITKIN_MAC_SIGN_IDENTITY == 'Developer ID Application: '* ]] || exit 1
work=$(mktemp -d "${RUNNER_TEMP:?}/mac-sign.XXXXXXXX")
keychain="$work/signing.keychain-db"
trap 'security delete-keychain "$keychain" >/dev/null 2>&1 || true; rm -rf "$work"' EXIT
password=$(openssl rand -hex 32)
printf %s "$MAC_P12_BASE64" | base64 -D > "$work/signing.p12"
printf %s "$APPLE_API_KEY_BASE64" | base64 -D > "$work/key.p8"
unset MAC_P12_BASE64 APPLE_API_KEY_BASE64
security create-keychain -p "$password" "$keychain"
security unlock-keychain -p "$password" "$keychain"
security import "$work/signing.p12" -k "$keychain" -P "$MAC_P12_PASSWORD" -T /usr/bin/codesign
unset MAC_P12_PASSWORD
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$keychain" >/dev/null

root=$(cd "$(dirname "$0")/../.." && pwd -P)
app=dist/FlitKin.app
entitlements="$root/desktop/mac/FlitKin.entitlements"
for item in "$app/Contents/Helpers/FlitKin Notifications.app" "$app/Contents/Frameworks/FlitKinNearby.dylib" \
            "$app/Contents/MacOS/"{FlitKinClipboard,FlitKinThumbnail,flitkinctl,flitkind}; do
  codesign --force --options runtime --timestamp --preserve-metadata=identifier \
    --keychain "$keychain" --sign "$FLITKIN_MAC_SIGN_IDENTITY" "$item"
done
codesign --force --options runtime --timestamp --preserve-metadata=identifier \
  --entitlements "$entitlements" --keychain "$keychain" --sign "$FLITKIN_MAC_SIGN_IDENTITY" "$app"
codesign --verify --strict --deep "$app"
[[ $(codesign -d --entitlements - --xml "$app" 2>/dev/null |
  plutil -extract 'com\.apple\.security\.automation\.apple-events' raw -) == true ]]
ditto -c -k --keepParent "$app" "$work/app.zip"
xcrun notarytool submit "$work/app.zip" --key "$work/key.p8" --key-id "$APPLE_API_KEY_ID" \
  --issuer "$APPLE_API_ISSUER" --wait --timeout 30m --output-format json > "$work/result.json"
[[ $(plutil -extract status raw "$work/result.json") == Accepted ]]
xcrun stapler staple "$app"
xcrun stapler validate "$app"
spctl --assess --type execute --verbose "$app"
