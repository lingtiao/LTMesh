#!/bin/sh
# Build the P3E release payloads locally:
#   dist/ltmesh-<version>-linux-amd64.tar.gz
#   dist/ltmesh-<version>-windows-amd64.zip
# No identity, config, token, log, state, test binary, or wintun.dll is packaged.
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
VERSION=$(tr -d '\r\n' <"$ROOT/VERSION")
[ -n "$VERSION" ] || { echo "VERSION is empty" >&2; exit 1; }
GO=${GO:-go}
DIST=${DIST:-$ROOT/dist}
STAGE="$DIST/stage"
LINUX_NAME="ltmesh-$VERSION-linux-amd64"
WINDOWS_NAME="ltmesh-$VERSION-windows-amd64"
LDFLAGS="-s -w -buildid= -X ltmesh/internal/version.Version=$VERSION"
export CGO_ENABLED=0
[ -f "$ROOT/docs/DEPLOYMENT.md" ] || { echo "missing docs/DEPLOYMENT.md" >&2; exit 1; }

rm -rf "$DIST"
mkdir -p "$STAGE/linux/$LINUX_NAME/bin" "$STAGE/linux/$LINUX_NAME/share/ltmesh" \
	"$STAGE/linux/$LINUX_NAME/docs" "$STAGE/windows/$WINDOWS_NAME/bin" \
	"$STAGE/windows/$WINDOWS_NAME/docs"
echo "building version $VERSION"
for cmd in ltmeshd ltmesh-server ltmesh-relay ltmesh-control; do
	GOOS=linux GOARCH=amd64 "$GO" build -trimpath -buildvcs=false -ldflags "$LDFLAGS" \
		-o "$STAGE/linux/$LINUX_NAME/bin/$cmd" "$ROOT/cmd/$cmd"
	GOOS=windows GOARCH=amd64 "$GO" build -trimpath -buildvcs=false -ldflags "$LDFLAGS" \
		-o "$STAGE/windows/$WINDOWS_NAME/bin/$cmd.exe" "$ROOT/cmd/$cmd"
done

for f in README.md LICENSE THIRD_PARTY_NOTICES.md VERSION; do
	cp "$ROOT/$f" "$STAGE/linux/$LINUX_NAME/$f"
	cp "$ROOT/$f" "$STAGE/windows/$WINDOWS_NAME/$f"
done
cp "$ROOT/docs/DEPLOYMENT.md" "$STAGE/linux/$LINUX_NAME/docs/DEPLOYMENT.md"
cp "$ROOT/docs/DEPLOYMENT.md" "$STAGE/windows/$WINDOWS_NAME/docs/DEPLOYMENT.md"
cp "$ROOT/packaging/config.example.json" "$STAGE/linux/$LINUX_NAME/config.example.json"
cp "$ROOT/packaging/config.example.json" "$STAGE/windows/$WINDOWS_NAME/config.example.json"
cp "$ROOT/packaging/linux/install.sh" "$STAGE/linux/$LINUX_NAME/share/ltmesh/install.sh"
cp "$ROOT/packaging/linux/uninstall.sh" "$STAGE/linux/$LINUX_NAME/share/ltmesh/uninstall.sh"
cp "$ROOT/packaging/linux/ltmesh.service" "$STAGE/linux/$LINUX_NAME/share/ltmesh/ltmesh.service"
cp "$ROOT/packaging/linux/ltmesh@.service" "$STAGE/linux/$LINUX_NAME/share/ltmesh/ltmesh@.service"
cp "$ROOT/scripts/ltmesh-networks.sh" "$STAGE/linux/$LINUX_NAME/share/ltmesh/ltmesh-networks.sh"
cp "$ROOT/packaging/windows/install.ps1" "$STAGE/windows/$WINDOWS_NAME/install.ps1"
cp "$ROOT/packaging/windows/ltmesh-hidden.vbs" "$STAGE/windows/$WINDOWS_NAME/ltmesh-hidden.vbs"
cp "$ROOT/packaging/windows/uninstall.ps1" "$STAGE/windows/$WINDOWS_NAME/uninstall.ps1"
cp "$ROOT/scripts/ltmesh-networks.ps1" "$STAGE/windows/$WINDOWS_NAME/ltmesh-networks.ps1"
chmod 0755 "$STAGE/linux/$LINUX_NAME/share/ltmesh/install.sh" \
	"$STAGE/linux/$LINUX_NAME/share/ltmesh/uninstall.sh" \
	"$STAGE/linux/$LINUX_NAME/share/ltmesh/ltmesh-networks.sh" \
	"$STAGE/linux/$LINUX_NAME/bin/"*
chmod 0644 "$STAGE/linux/$LINUX_NAME/share/ltmesh/ltmesh.service" \
	"$STAGE/linux/$LINUX_NAME/share/ltmesh/ltmesh@.service"

mkdir -p "$DIST"
# Fixed mtimes/owners make the tar order deterministic for a given source tree.
tar --sort=name --mtime='@0' --owner=0 --group=0 --numeric-owner \
	-czf "$DIST/$LINUX_NAME.tar.gz" -C "$STAGE/linux" "$LINUX_NAME"
(
	cd "$STAGE/windows"
	zip -X -q -r "$DIST/$WINDOWS_NAME.zip" "$WINDOWS_NAME"
)
python3 "$ROOT/scripts/check-release.py" "$DIST/$LINUX_NAME.tar.gz" "$DIST/$WINDOWS_NAME.zip"
echo "release artifacts:"
ls -l "$DIST"
echo "release build passed"
