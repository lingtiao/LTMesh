#!/bin/sh
# Install the ltmesh release tarball layout into a Linux system (or a staging
# prefix). No identity, config, token, logs, state, or wintun.dll is bundled.
set -eu
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
PKG_ROOT=$(CDPATH= cd -- "$HERE/../.." && pwd)
PREFIX=
NO_SYSTEMD=0
while [ $# -gt 0 ]; do
	case "$1" in
	--prefix)
		[ $# -ge 2 ] || { echo "--prefix requires a directory" >&2; exit 2; }
		PREFIX=$2; shift 2 ;;
	--no-systemd)
		NO_SYSTEMD=1; shift ;;
	-h|--help)
		echo "usage: $0 [--prefix DIR] [--no-systemd]"; exit 0 ;;
	*)
		echo "unknown argument: $1" >&2; exit 2 ;;
	esac
done
case "$PREFIX" in
	"") ;;
	/*) PREFIX=${PREFIX%/} ;;
	*) echo "prefix must be an absolute path" >&2; exit 2 ;;
esac
if [ -z "$PREFIX" ] && [ "$(id -u)" != "0" ]; then
	echo "run the system installer as root (or use --prefix for a staging directory)" >&2
	exit 1
fi
[ -x "$PKG_ROOT/bin/ltmeshd" ] || { echo "release payload is incomplete: missing bin/ltmeshd" >&2; exit 1; }

install -d -m 0755 "$PREFIX/usr/bin" "$PREFIX/usr/share/doc/ltmesh"
install -d -m 0750 "$PREFIX/etc/ltmesh"
install -d -m 0700 "$PREFIX/var/lib/ltmesh"
install -d -m 0755 "$PREFIX/lib/systemd/system"
for bin in ltmeshd ltmesh-server ltmesh-relay ltmesh-control; do
	install -m 0755 "$PKG_ROOT/bin/$bin" "$PREFIX/usr/bin/$bin"
done
if [ -f "$PKG_ROOT/share/ltmesh/ltmesh-networks.sh" ]; then
	install -m 0755 "$PKG_ROOT/share/ltmesh/ltmesh-networks.sh" "$PREFIX/usr/bin/ltmesh-networks"
fi
for doc in README.md LICENSE THIRD_PARTY_NOTICES.md; do
	if [ -f "$PKG_ROOT/$doc" ]; then
		install -m 0644 "$PKG_ROOT/$doc" "$PREFIX/usr/share/doc/ltmesh/$doc"
	fi
done
if [ -f "$PKG_ROOT/docs/DEPLOYMENT.md" ]; then
	install -m 0644 "$PKG_ROOT/docs/DEPLOYMENT.md" "$PREFIX/usr/share/doc/ltmesh/DEPLOYMENT.md"
fi
if [ ! -e "$PREFIX/etc/ltmesh/config.example.json" ] && [ -f "$PKG_ROOT/config.example.json" ]; then
	install -m 0640 "$PKG_ROOT/config.example.json" "$PREFIX/etc/ltmesh/config.example.json"
fi

UNIT_SRC="$PKG_ROOT/share/ltmesh/ltmesh.service"
UNIT_DST="$PREFIX/lib/systemd/system/ltmesh.service"
if [ -n "$PREFIX" ]; then
	sed -e "s|/usr/bin/ltmeshd|$PREFIX/usr/bin/ltmeshd|g" \
		-e "s|/etc/ltmesh|$PREFIX/etc/ltmesh|g" \
		-e "s|/var/lib/ltmesh|$PREFIX/var/lib/ltmesh|g" \
		-e "s|/usr/share/doc/ltmesh|$PREFIX/usr/share/doc/ltmesh|g" \
		"$UNIT_SRC" >"$UNIT_DST"
	chmod 0644 "$UNIT_DST"
else
	install -m 0644 "$UNIT_SRC" "$UNIT_DST"
fi

UNIT_TEMPLATE_SRC="$PKG_ROOT/share/ltmesh/ltmesh@.service"
UNIT_TEMPLATE_DST="$PREFIX/lib/systemd/system/ltmesh@.service"
if [ -f "$UNIT_TEMPLATE_SRC" ]; then
	if [ -n "$PREFIX" ]; then
		sed -e "s|/usr/bin/ltmeshd|$PREFIX/usr/bin/ltmeshd|g" \
			-e "s|/etc/ltmesh|$PREFIX/etc/ltmesh|g" \
			-e "s|/var/lib/ltmesh|$PREFIX/var/lib/ltmesh|g" \
			-e "s|/usr/share/doc/ltmesh|$PREFIX/usr/share/doc/ltmesh|g" \
			"$UNIT_TEMPLATE_SRC" >"$UNIT_TEMPLATE_DST"
		chmod 0644 "$UNIT_TEMPLATE_DST"
	else
		install -m 0644 "$UNIT_TEMPLATE_SRC" "$UNIT_TEMPLATE_DST"
	fi
fi

# Create an identity only when none exists. Existing identity material is never
# overwritten by the installer or by the management API.
IDENTITY="$PREFIX/var/lib/ltmesh/identity.json"
if [ ! -e "$IDENTITY" ]; then
	"$PREFIX/usr/bin/ltmeshd" --identity "$IDENTITY" --print-key >/dev/null
	chmod 0600 "$IDENTITY"
fi
# Manager mode also creates a token on first start, with 0600 permissions.

if [ "$NO_SYSTEMD" = "0" ] && [ -z "$PREFIX" ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
	systemctl daemon-reload
	systemctl enable ltmesh.service
	systemctl restart ltmesh.service || echo "ltmesh.service restart failed; check journalctl -u ltmesh" >&2
	echo "systemd service installed: systemctl status ltmesh"
else
	echo "systemd not activated (use --prefix or --no-systemd, or systemd is unavailable)"
fi

echo "ltmesh $([ -f "$PKG_ROOT/VERSION" ] && cat "$PKG_ROOT/VERSION" || echo unknown) installed"
echo "config:  $PREFIX/etc/ltmesh/config.json (example: $PREFIX/etc/ltmesh/config.example.json)"
echo "identity: $IDENTITY"
echo "state/token: $PREFIX/var/lib/ltmesh (management token file: $PREFIX/var/lib/ltmesh/management.token)"
echo "management UI: http://127.0.0.1:7781/ (token is local; protect the token file)"
