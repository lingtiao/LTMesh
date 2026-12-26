#!/bin/sh
# Manage multiple LTMesh network instances on one Linux host.
#
# Each network instance is an independent ltmeshd process with its own:
#   - config     /etc/ltmesh/networks/<net>.json
#   - identity   /var/lib/ltmesh/networks/<net>/identity.json
#   - state/token /var/lib/ltmesh/networks/<net>/ (management token, settings)
#   - TUN device  (the "tun" field inside the config, e.g. ltmesh0/ltmesh1)
#   - management UI/API address (127.0.0.1:<port>, written to <net>.env)
#
# Instances are run by the systemd template unit ltmesh@<net>.service
# (packaging/linux/ltmesh@.service). This script creates the per-instance
# files and wraps systemctl; it never edits the single-instance
# /etc/ltmesh/config.json used by ltmesh.service.
set -eu

LTMESH_ETC=${LTMESH_ETC:-/etc/ltmesh}
LTMESH_STATE=${LTMESH_STATE:-/var/lib/ltmesh}
NET_ETC="$LTMESH_ETC/networks"
NET_STATE="$LTMESH_STATE/networks"
UNIT_TEMPLATE=${LTMESH_UNIT_TEMPLATE:-ltmesh@.service}
MANAGE_PORT_BASE=${LTMESH_MANAGE_PORT_BASE:-7790}

die() { printf 'ltmesh-networks: %s\n' "$*" >&2; exit 1; }
info() { printf 'ltmesh-networks: %s\n' "$*"; }

valid_name() {
	case "$1" in
	''|*[!a-zA-Z0-9_-]*) return 1 ;;
	esac
	# systemd instance names must not look like options or paths
	case "$1" in
	-*|.*) return 1 ;;
	esac
	return 0
}

has_systemd() {
	[ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1
}

need_systemd() {
	has_systemd || die "systemd is not available on this host"
}

# Template unit is "ltmesh@.service": the instance name goes right after the @.
UNIT_PREFIX=${UNIT_TEMPLATE%%@*}
unit_of() { printf '%s@%s.service' "$UNIT_PREFIX" "$1"; }

next_port() {
	port=$MANAGE_PORT_BASE
	while [ -e "$NET_ETC/.port-$port" ]; do
		port=$((port + 1))
	done
	printf '%s' "$port"
}

# add <net> <config-json>
# Copies the per-network config, creates env/identity, enables and starts the unit.
cmd_add() {
	[ $# -eq 2 ] || die "usage: ltmesh-networks.sh add <net> <config.json>"
	net=$1; src=$2
	valid_name "$net" || die "invalid network name: $net (allowed: letters, digits, _ -)"
	[ -f "$src" ] || die "config not found: $src"
	[ -e "$NET_ETC/$net.json" ] && die "network already exists: $net (remove it first or choose another name)"
	need_systemd
	systemctl cat "$UNIT_TEMPLATE" >/dev/null 2>&1 || die "template unit $UNIT_TEMPLATE not installed (install the ltmesh package)"

	mkdir -p "$NET_ETC" "$NET_STATE/$net"
	chmod 0750 "$NET_ETC"
	chmod 0700 "$NET_STATE/$net"

	# A new instance starts from a fresh identity unless one already exists.
	identity="$NET_STATE/$net/identity.json"
	[ -e "$identity" ] || {
		ltmeshd_bin=$(command -v ltmeshd 2>/dev/null || true)
		[ -n "$ltmeshd_bin" ] || ltmeshd_bin=/usr/bin/ltmeshd
		[ -x "$ltmeshd_bin" ] || die "ltmeshd not found; install the ltmesh package first"
		"$ltmeshd_bin" --identity "$identity" --print-key >/dev/null
		chmod 0600 "$identity"
	}

	cp "$src" "$NET_ETC/$net.json"
	chmod 0640 "$NET_ETC/$net.json"

	port=$(next_port)
	printf 'LTMESH_MANAGE_ADDR=127.0.0.1:%s\n' "$port" >"$NET_ETC/$net.env"
	chmod 0640 "$NET_ETC/$net.env"
	: >"$NET_ETC/.port-$port"

	systemctl daemon-reload
	systemctl enable "$(unit_of "$net")" >/dev/null
	systemctl restart "$(unit_of "$net")" || die "failed to start $(unit_of "$net"); check: journalctl -u $(unit_of "$net")"
	info "added network $net: $(unit_of "$net")"
	info "  config:   $NET_ETC/$net.json"
	info "  identity: $identity"
	info "  manage:   http://127.0.0.1:$port/"
	info "  token:    $NET_STATE/$net/management.token (created on first start)"
}

cmd_remove() {
	[ $# -eq 1 ] || die "usage: ltmesh-networks.sh remove <net>"
	net=$1
	valid_name "$net" || die "invalid network name: $net"
	need_systemd
	unit=$(unit_of "$net")
	systemctl disable --now "$unit" >/dev/null 2>&1 || true
	if [ -f "$NET_ETC/$net.env" ]; then
		addr=$(sed -n 's/^LTMESH_MANAGE_ADDR=//p' "$NET_ETC/$net.env" || true)
		rm -f "$NET_ETC/.port-${addr##*:}"
	fi
	rm -f "$NET_ETC/$net.json" "$NET_ETC/$net.env"
	rm -rf "$NET_STATE/$net"
	systemctl daemon-reload
	info "removed network $net (config/state/identity deleted; systemd unit disabled)"
}

cmd_list() {
	if [ ! -d "$NET_ETC" ]; then
		info "no networks configured (create one with: ltmesh-networks.sh add <net> <config.json>)"
		return 0
	fi
	printf '%-20s %-10s %s\n' NETWORK STATE MANAGE
	for cfg in "$NET_ETC"/*.json; do
		[ -e "$cfg" ] || continue
		net=$(basename "$cfg" .json)
		addr=$(sed -n 's/^LTMESH_MANAGE_ADDR=//p' "$NET_ETC/$net.env" 2>/dev/null || true)
		state=stopped
		if has_systemd; then
			if state=$(systemctl is-active "$(unit_of "$net")" 2>/dev/null); then :; else state=stopped; fi
		fi
		printf '%-20s %-10s %s\n' "$net" "$state" "${addr:-unknown}"
	done
}

for_each() {
	action=$1
	[ -d "$NET_ETC" ] || die "no networks configured"
	found=0
	for cfg in "$NET_ETC"/*.json; do
		[ -e "$cfg" ] || continue
		found=1
		net=$(basename "$cfg" .json)
		systemctl "$action" "$(unit_of "$net")" || true
	done
	[ "$found" = "1" ] || die "no networks configured"
}

cmd_start() { need_systemd; for_each start; }
cmd_stop() { need_systemd; for_each stop; }
cmd_restart() { need_systemd; for_each restart; }

cmd_status() {
	need_systemd
	[ -d "$NET_ETC" ] || die "no networks configured"
	for cfg in "$NET_ETC"/*.json; do
		[ -e "$cfg" ] || continue
		net=$(basename "$cfg" .json)
		systemctl status --no-pager --lines=0 "$(unit_of "$net")" || true
	done
}

usage() {
	cat <<'EOF'
usage: ltmesh-networks.sh <command> [args]

  add <net> <config.json>   create and start a network instance
  remove <net>              stop and delete a network instance
  list                      list networks, state and management address
  start|stop|restart        apply to all configured networks
  status                    systemctl status for all networks

Environment overrides: LTMESH_ETC (default /etc/ltmesh),
LTMESH_STATE (default /var/lib/ltmesh), LTMESH_MANAGE_PORT_BASE (default 7790).
EOF
}

[ $# -ge 1 ] || { usage; exit 2; }
command=$1; shift
case "$command" in
add) cmd_add "$@" ;;
remove) cmd_remove "$@" ;;
list) cmd_list "$@" ;;
start) cmd_start "$@" ;;
stop) cmd_stop "$@" ;;
restart) cmd_restart "$@" ;;
status) cmd_status "$@" ;;
-h|--help|help) usage ;;
*) usage; exit 2 ;;
esac
