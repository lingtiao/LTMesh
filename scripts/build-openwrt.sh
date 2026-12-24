#!/bin/sh
# Build one OpenWrt package with an official OpenWrt SDK.
#
#   sh scripts/build-openwrt.sh --sdk /path/to/openwrt-sdk --version 24.10 \
#       --goarch amd64 --arch x86_64 --out dist/openwrt
#
# The static ltmeshd binary is built from this repository with Go 1.27 and the
# "openwrt" build tag. The SDK creates the .ipk (24.10) or .apk (25.12) with
# the SDK's own package tooling and metadata; no package format is hand-made.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
VERSION=$(tr -d '\r\n' <"$ROOT/VERSION")
SDK=
OPENWRT_VERSION=
GOARCH=amd64
GOARM=
ARCH=x86_64
RELEASE=1
OUT="$ROOT/dist/openwrt"
GO=${GO:-go}
while [ $# -gt 0 ]; do
	case "$1" in
	--sdk) SDK=$2; shift 2 ;;
	--version) OPENWRT_VERSION=$2; shift 2 ;;
	--goarch) GOARCH=$2; shift 2 ;;
	--goarm) GOARM=$2; shift 2 ;;
	--arch) ARCH=$2; shift 2 ;;
	--release) RELEASE=$2; shift 2 ;;
	--out) OUT=$2; shift 2 ;;
	-h|--help)
		echo "usage: $0 --sdk DIR --version 24.10|25.12 [--goarch amd64|arm64|arm] [--goarm 7] [--arch x86_64|aarch64_generic|arm_cortex-a7_neon-vfpv4] [--release N] [--out DIR]"
		exit 0 ;;
	*) echo "unknown argument: $1" >&2; exit 2 ;;
	esac
done
[ -n "$SDK" ] && [ -d "$SDK" ] || { echo "--sdk must name an extracted OpenWrt SDK" >&2; exit 2; }
case "$OPENWRT_VERSION" in 24.10|25.12) ;; *) echo "--version must be 24.10 or 25.12" >&2; exit 2 ;; esac
case "$GOARCH" in amd64|arm64|arm) ;; *) echo "--goarch must be amd64, arm64, or arm" >&2; exit 2 ;; esac
case "$RELEASE" in ''|*[!0-9]*) echo "--release must be a positive integer" >&2; exit 2 ;; esac
[ -d "$SDK/package" ] || { echo "SDK directory has no package/ subdirectory: $SDK" >&2; exit 2; }
[ -d "$ROOT/packaging/openwrt/files" ] || { echo "missing packaging/openwrt/files" >&2; exit 2; }

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT HUP INT TERM
mkdir -p "$TMP/prebuilt"
echo "building ltmeshd for $GOARCH with OpenWrt gateway backend (version $VERSION)"
BUILD_ENV="GOOS=linux GOARCH=$GOARCH CGO_ENABLED=0"
if [ -n "$GOARM" ]; then BUILD_ENV="$BUILD_ENV GOARM=$GOARM"; fi
env $BUILD_ENV "$GO" build -trimpath -buildvcs=false \
	-tags openwrt -ldflags "-s -w -buildid= -X ltmesh/internal/version.Version=$VERSION" \
	-o "$TMP/prebuilt/ltmeshd" "$ROOT/cmd/ltmeshd"

PKG="$SDK/package/ltmesh"
rm -rf "$PKG"
mkdir -p "$PKG"
sed -e "s|@VERSION@|$VERSION|g" \
	-e "s|@RELEASE@|$RELEASE|g" \
	-e "s|@PREBUILT@|$TMP/prebuilt|g" \
	-e "s|@SOURCE@|$ROOT/packaging/openwrt|g" \
	"$ROOT/packaging/openwrt/Makefile.in" >"$PKG/Makefile"

# Do not run a full feeds build: the package has no source build steps. The SDK
# still generates metadata, control scripts, conffiles and the final format.
(
	cd "$SDK"
	# Select the local package and let the SDK resolve its format defaults.
	if [ "$OPENWRT_VERSION" = "25.12" ]; then
		make defconfig >/dev/null
	else
		make defconfig >/dev/null
	fi
	# CONFIG_PACKAGE_ltmesh=y is appended if defconfig did not select the local package.
	if ! grep -q '^CONFIG_PACKAGE_ltmesh=y' .config 2>/dev/null; then
		echo 'CONFIG_PACKAGE_ltmesh=y' >>.config
	fi
	make package/ltmesh/compile V=s
)
find "$SDK/bin" -type f \( -name "ltmesh_*.ipk" -o -name "ltmesh-*.apk" \) -print >"$TMP/outputs"
[ -s "$TMP/outputs" ] || { echo "SDK produced no ltmesh package" >&2; find "$SDK/bin" -maxdepth 4 -type f 2>/dev/null | tail -30 >&2; exit 1; }
mkdir -p "$OUT"
while IFS= read -r package; do
	[ -n "$package" ] || continue
	base=$(basename "$package")
	ext=${base##*.}
	out="$OUT/ltmesh-$VERSION-openwrt-$OPENWRT_VERSION-$GOARCH.$ext"
	cp "$package" "$out"
	sha256sum "$out" | awk '{print $1}' >"$out.sha256"
	echo "OpenWrt $OPENWRT_VERSION package: $out"
done <"$TMP/outputs"
