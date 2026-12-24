#!/bin/sh
# Build the Android debug APK. Requires Go 1.27, JDK 17+, Android SDK
# platform 35/build-tools, Android NDK, gomobile, and Gradle 8.9+.
# No Android SDK/NDK/JDK is bundled and no APK is fabricated when tooling is
# missing: the script exits with a clear error.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
VERSION=$(tr -d '\r\n' <"$ROOT/VERSION")
ANDROID_DIR="$ROOT/android"
SDK=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}
NDK=${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-}}
GRADLE=${GRADLE:-gradle}
APK_OUT=${APK_OUT:-$ROOT/dist/android}

info() { printf 'build-android: %s\n' "$*"; }
die() { printf 'build-android: error: %s\n' "$*" >&2; exit 1; }

if [ -n "${BUILD_LOG:-}" ]; then
	mkdir -p "$(dirname -- "$BUILD_LOG")"
	exec >"$BUILD_LOG" 2>&1
fi

command -v go >/dev/null 2>&1 || die "go is required"
grep -q '^tool golang.org/x/mobile/cmd/gobind$' "$ROOT/go.mod" || \
	die "go.mod must contain: tool golang.org/x/mobile/cmd/gobind (run go get -tool golang.org/x/mobile/cmd/gobind@<version>)"
command -v java >/dev/null 2>&1 || die "JDK 17+ is required (java not found)"
command -v gomobile >/dev/null 2>&1 || die "gomobile is required; install with: go install golang.org/x/mobile/cmd/gomobile@latest"
[ -n "$SDK" ] || die "ANDROID_HOME or ANDROID_SDK_ROOT must point to an Android SDK"
[ -d "$SDK" ] || die "Android SDK directory not found: $SDK"
[ -f "$SDK/platforms/android-35/android.jar" ] || die "Android SDK platform 35 is required ($SDK/platforms/android-35/android.jar)"
[ -d "$SDK/build-tools" ] || die "Android SDK build-tools are required under $SDK/build-tools"
if [ -z "$NDK" ]; then
	for candidate in "$SDK/ndk-bundle" "$SDK/ndk"/*; do
		if [ -d "$candidate" ]; then NDK=$candidate; break; fi
	done
fi
[ -n "$NDK" ] && [ -d "$NDK" ] || die "ANDROID_NDK_HOME/ANDROID_NDK_ROOT (or SDK ndk-bundle/ndk/*) is required"
info "checking Go Android-target bridge compilation"
(
	cd "$ROOT"
	GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./mobile/androidbridge
)
info "building Go Android binding (androidapi 24, target all Android ABIs)"
mkdir -p "$ANDROID_DIR/app/libs"
(
	cd "$ROOT"
	gomobile bind -target=android -androidapi 24 \
		-javapkg=com.ltmesh.android \
		-o "$ANDROID_DIR/app/libs/androidbridge.aar" \
		./mobile/androidbridge
)
[ -s "$ANDROID_DIR/app/libs/androidbridge.aar" ] || die "gomobile did not produce androidbridge.aar"
if [ -x "$ANDROID_DIR/gradlew" ]; then
	GRADLE="$ANDROID_DIR/gradlew"
else
	command -v "$GRADLE" >/dev/null 2>&1 || die "Gradle 8.9+ is required (gradle not found; use Android Studio or ./gradlew)"
	GRADLE=$(command -v "$GRADLE")
fi
info "building debug APK"
(
	cd "$ANDROID_DIR"
	ANDROID_HOME="$SDK" ANDROID_SDK_ROOT="$SDK" ANDROID_NDK_HOME="$NDK" \
		"$GRADLE" --no-daemon clean assembleDebug
)
APK="$ANDROID_DIR/app/build/outputs/apk/debug/app-debug.apk"
[ -s "$APK" ] || die "Gradle produced no debug APK"
mkdir -p "$APK_OUT"
OUT="$APK_OUT/ltmesh-$VERSION-android-debug.apk"
cp "$APK" "$OUT"
if command -v sha256sum >/dev/null 2>&1; then
	(cd "$APK_OUT" && sha256sum "$(basename "$OUT")") >"$OUT.sha256"
fi
info "built $OUT (debug-signed; not for production distribution)"
