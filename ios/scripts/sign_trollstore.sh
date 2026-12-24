#!/bin/sh
# Ad-hoc sign the no-codesign Xcode app, verify synthetic TrollStore
# entitlements, and package Payload/ltmesh.app as an IPA. Run on macOS only.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
APP=${1:?usage: sign_trollstore.sh <path/to/ltmesh.app> [version]}
VERSION=${2:-$(tr -d '\r\n' <"$ROOT/VERSION")}
APP_ENTITLEMENTS=${APP_ENTITLEMENTS:-$ROOT/ios/App/App.entitlements}
EXT_ENTITLEMENTS=${EXT_ENTITLEMENTS:-$ROOT/ios/PacketTunnel/PacketTunnel.entitlements}
EXT="$APP/PlugIns/PacketTunnel.appex"
OUT_DIR=${IPA_OUT:-$ROOT/dist/ios}
IPA="$OUT_DIR/ltmesh-$VERSION-ios-trollstore.ipa"

[ -d "$APP" ] || { echo "sign_trollstore: app not found: $APP" >&2; exit 1; }
[ -d "$EXT" ] || { echo "sign_trollstore: extension not found: $EXT" >&2; exit 1; }
[ -f "$APP_ENTITLEMENTS" ] || { echo "sign_trollstore: missing app entitlements" >&2; exit 1; }
[ -f "$EXT_ENTITLEMENTS" ] || { echo "sign_trollstore: missing extension entitlements" >&2; exit 1; }

# Sign nested code first (there are no bundled frameworks in this MVP, but
# keep this ordering explicit for future embedding).
if [ -d "$APP/Frameworks" ]; then
	find "$APP/Frameworks" -name '*.framework' -type d -print | while IFS= read -r framework; do
		codesign --force --sign - --timestamp=none "$framework"
	done
fi

echo "sign_trollstore: signing extension $EXT"
codesign --force --sign - --timestamp=none --entitlements "$EXT_ENTITLEMENTS" "$EXT"
echo "sign_trollstore: signing app $APP"
codesign --force --sign - --timestamp=none --entitlements "$APP_ENTITLEMENTS" "$APP"

echo "sign_trollstore: verifying deep signature"
codesign --verify --deep --strict --verbose=2 "$APP"

echo "sign_trollstore: checking entitlements and bundle metadata"
python3 "$ROOT/ios/scripts/check_entitlements.py" "$APP" "$EXT" trollstore

mkdir -p "$OUT_DIR/Payload"
rm -rf "$OUT_DIR/Payload/ltmesh.app"
cp -R "$APP" "$OUT_DIR/Payload/ltmesh.app"
rm -f "$IPA" "$IPA.sha256"
(
	cd "$OUT_DIR"
	COPYFILE_DISABLE=1 zip -qry "$(basename "$IPA")" Payload/ltmesh.app
	shasum -a 256 "$(basename "$IPA")" >"$(basename "$IPA").sha256"
)
echo "sign_trollstore: wrote $IPA"
echo "sign_trollstore: sha256 $(cut -d' ' -f1 "$IPA.sha256")"
