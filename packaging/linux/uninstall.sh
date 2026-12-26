#!/bin/sh
# Uninstall ltmesh binaries, unit, and documentation. Configuration, identity,
# token, logs, and state are preserved unless --purge is supplied.
set -eu
PREFIX=
PURGE=0
NO_SYSTEMD=0
while [ $# -gt 0 ]; do
	case "$1" in
	--prefix)
		[ $# -ge 2 ] || { echo "--prefix requires a directory" >&2; exit 2; }
		PREFIX=$2; shift 2 ;;
	--purge)
		PURGE=1; shift ;;
	--no-systemd)
		NO_SYSTEMD=1; shift ;;
	-h|--help)
		echo "usage: $0 [--prefix DIR] [--no-systemd] [--purge]"; exit 0 ;;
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
	echo "run the system uninstaller as root (or use --prefix for a staging directory)" >&2
	exit 1
fi
if [ "$NO_SYSTEMD" = "0" ] && [ -z "$PREFIX" ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
	systemctl disable --now ltmesh.service >/dev/null 2>&1 || true
	# Stop and disable every multi-network instance of the template unit.
	for unit in $(systemctl list-units --all --plain --no-legend 'ltmesh@*.service' 2>/dev/null | awk '{print $1}'); do
		systemctl disable --now "$unit" >/dev/null 2>&1 || true
	done
fi
for bin in ltmeshd ltmesh-server ltmesh-relay ltmesh-control ltmesh-networks; do
	rm -f "$PREFIX/usr/bin/$bin"
done
rm -f "$PREFIX/lib/systemd/system/ltmesh.service" "$PREFIX/lib/systemd/system/ltmesh@.service"
rm -rf "$PREFIX/usr/share/doc/ltmesh"
rm -f "$PREFIX/etc/ltmesh/config.example.json"
if [ "$NO_SYSTEMD" = "0" ] && [ -z "$PREFIX" ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
	systemctl daemon-reload >/dev/null 2>&1 || true
fi
if [ "$PURGE" = "1" ]; then
	rm -rf "$PREFIX/etc/ltmesh" "$PREFIX/var/lib/ltmesh"
	echo "removed ltmesh binaries, unit, and user configuration/state (purge)"
else
	echo "removed ltmesh binaries, unit, and documentation"
	echo "preserved configuration: $PREFIX/etc/ltmesh"
	echo "preserved identity/state/token/logs: $PREFIX/var/lib/ltmesh"
	echo "use --purge to remove those directories as well"
fi
