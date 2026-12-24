#!/bin/sh
# P3E management integration: loopback Web API/UI, auth/CSRF, status/config/log
# handling, in-process core start/stop/restart, real TUN + Linux gateway
# iptables/NAT cleanup, and a peer visible in the management status.
set -eu
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
LTMESHD=${LTMESHD:-$ROOT/bin/ltmeshd}
LTMESH_SERVER=${LTMESH_SERVER:-$ROOT/bin/ltmesh-server}
LTMESH_RELAY=${LTMESH_RELAY:-$ROOT/bin/ltmesh-relay}
LTMESH_CONTROL=${LTMESH_CONTROL:-$ROOT/bin/ltmesh-control}
for bin in "$LTMESHD" "$LTMESH_SERVER" "$LTMESH_RELAY" "$LTMESH_CONTROL"; do
	[ -x "$bin" ] || { echo "missing $bin; build the commands first" >&2; exit 1; }
done
[ "$(id -u)" = "0" ] || { echo "run as root" >&2; exit 1; }
for cmd in ip curl python3 iptables timeout; do
	command -v "$cmd" >/dev/null || { echo "$cmd is required" >&2; exit 1; }
done
[ -c /dev/net/tun ] || { echo "/dev/net/tun is required" >&2; exit 1; }

SUFFIX=$$
NS_CTRL="mg-ctrl-$SUFFIX"
NS_MGR="mg-mgr-$SUFFIX"
NS_PEER="mg-peer-$SUFFIX"
NS_LAN="mg-lan-$SUFFIX"
BR="mgbr$SUFFIX"
TMP=$(mktemp -d)
CTRL_PID= SERVER_PID= RELAY_PID= MANAGER_PID= PEER_PID=
KEEP_TMP=${KEEP_TMP:-0}

cleanup() {
	for pid in "${PEER_PID:-}" "${MANAGER_PID:-}" "${CONTROL_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	for pid in "${PEER_PID:-}" "${MANAGER_PID:-}" "${CONTROL_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
	done
	for ns in "$NS_CTRL" "$NS_MGR" "$NS_PEER" "$NS_LAN"; do
		ip netns del "$ns" 2>/dev/null || true
	done
	ip link del "$BR" 2>/dev/null || true
	if [ "$KEEP_TMP" = "1" ]; then
		echo "kept temporary directory: $TMP" >&2
	else
		rm -rf "$TMP"
	fi
}
trap cleanup EXIT HUP INT TERM

for ns in "$NS_CTRL" "$NS_MGR" "$NS_PEER" "$NS_LAN"; do
	ip netns add "$ns"
	ip netns exec "$ns" ip link set lo up
done
ip link add "$BR" type bridge
ip link set "$BR" up
connect_ns() {
	ns=$1; dev=$2; ip=$3
	ip link add "$dev" type veth peer name v0
	ip link set v0 netns "$ns"
	ip link set "$dev" master "$BR"
	ip link set "$dev" up
	ip netns exec "$ns" ip addr add "$ip/24" dev v0
	ip netns exec "$ns" ip link set v0 up
}
connect_ns "$NS_CTRL" "c$SUFFIX" 203.0.113.10
connect_ns "$NS_MGR" "a$SUFFIX" 203.0.113.11
connect_ns "$NS_PEER" "b$SUFFIX" 203.0.113.12
LAN_HOST_DEV="lanh$SUFFIX"
ip link add "$LAN_HOST_DEV" type veth peer name lan0
ip link set lan0 netns "$NS_MGR"
ip link set "$LAN_HOST_DEV" netns "$NS_LAN"
ip netns exec "$NS_LAN" ip link set "$LAN_HOST_DEV" name eth0
ip netns exec "$NS_MGR" ip addr add 192.168.2.1/24 dev lan0
ip netns exec "$NS_MGR" ip link set lan0 up
ip netns exec "$NS_LAN" ip addr add 192.168.2.50/24 dev eth0
ip netns exec "$NS_LAN" ip link set eth0 up
ip netns exec "$NS_MGR" sh -c 'echo 0 > /proc/sys/net/ipv4/ip_forward'
FWD_BEFORE=$(ip netns exec "$NS_MGR" cat /proc/sys/net/ipv4/ip_forward | tr -d '[:space:]')

CONTROL_KEY=$("$LTMESH_CONTROL" --identity "$TMP/control.identity" --print-key)
SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
RELAY_KEY=$("$LTMESH_RELAY" --identity "$TMP/relay.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/manager.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/peer.identity" --print-key)
echo "manager-a=$KEY_A peer-b=$KEY_B"

cat >"$TMP/control.json" <<EOF
{
  "lease_ttl_seconds": 300,
  "networks": [
    {
      "id": "net-a",
      "name": "P3E Management Network",
      "cidr": "10.200.0.0/24",
      "pool_start": "10.200.0.10",
      "pool_end": "10.200.0.50",
      "reserved": ["10.200.0.1"],
      "members": [
        {"name":"manager-a","public_key":"$KEY_A"},
        {"name":"peer-b","public_key":"$KEY_B"}
      ]
    }
  ]
}
EOF

cat >"$TMP/manager.json" <<EOF
{
  "name": "manager-a",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "$SERVER_KEY",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "control": "203.0.113.10:7780",
  "control_key": "$CONTROL_KEY",
  "network": "net-a",
  "rendezvous_wait": "60s",
  "punch_timeout": "5s",
  "relay_wait": "60s",
  "lan_interface": "lan0",
  "lan_routes": [
    {
      "name": "office",
      "cidr": "192.168.2.0/24",
      "allowed_peers": ["$KEY_B"],
      "masquerade": true
    }
  ]
}
EOF
cat >"$TMP/peer.json" <<EOF
{
  "name": "peer-b",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "$SERVER_KEY",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "control": "203.0.113.10:7780",
  "control_key": "$CONTROL_KEY",
  "network": "net-a",
  "rendezvous_wait": "60s",
  "punch_timeout": "5s",
  "relay_wait": "60s"
}
EOF

wait_log() {
	file=$1; pattern=$2; timeout_s=$3; i=0
	while [ "$i" -lt $((timeout_s * 10)) ]; do
		if grep -q -F "$pattern" "$file" 2>/dev/null; then return 0; fi
		sleep 0.1; i=$((i + 1))
	done
	echo "timeout waiting for '$pattern' in $file" >&2
	tail -80 "$file" >&2 || true
	return 1
}
fail() { echo "$*" >&2; exit 1; }
stop_pid() { pid=$1; [ -n "$pid" ] || return 0; kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; }

start_control_stack() {
	ip netns exec "$NS_CTRL" "$LTMESH_CONTROL" --identity "$TMP/control.identity" \
		--config "$TMP/control.json" --state "$TMP/control-state.json" --listen 203.0.113.10:7780 \
		>"$TMP/control.log" 2>&1 &
	CONTROL_PID=$!
	ip netns exec "$NS_CTRL" "$LTMESH_SERVER" --identity "$TMP/server.identity" \
		--listen 203.0.113.10:7778 >"$TMP/server.log" 2>&1 &
	SERVER_PID=$!
	ip netns exec "$NS_CTRL" "$LTMESH_RELAY" --identity "$TMP/relay.identity" \
		--listen 203.0.113.10:7779 --session-setup-timeout 30s >"$TMP/relay.log" 2>&1 &
	RELAY_PID=$!
	wait_log "$TMP/control.log" "control listening on" 30
	wait_log "$TMP/server.log" "rendezvous listening" 30
	wait_log "$TMP/relay.log" "relay listening" 30
}

MANAGER_URL=http://127.0.0.1:7781
TOKEN_FILE="$TMP/management.token"
api() {
	ip netns exec "$NS_MGR" curl -sS -H "Authorization: Bearer $TOKEN" "$@"
}
api_code() {
	ip netns exec "$NS_MGR" curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "$@"
}
api_post() {
	path=$1
	ip netns exec "$NS_MGR" curl -sS -X POST -H "Authorization: Bearer $TOKEN" \
		-H "X-LTmesh-CSRF: 1" -H "X-LTmesh-Confirm: true" \
		-H "Origin: $MANAGER_URL" -H "Sec-Fetch-Site: same-origin" \
		"$MANAGER_URL$path"
}
wait_status_py() {
	condition=$1; label=$2; i=0
	while [ "$i" -lt 300 ]; do
		if body=$(ip netns exec "$NS_MGR" curl -fsS -H "Authorization: Bearer $TOKEN" "$MANAGER_URL/api/status" 2>/dev/null); then
			if printf '%s' "$body" | python3 -c "$condition" 2>/dev/null; then return 0; fi
		fi
		sleep 0.1; i=$((i + 1))
	done
	echo "timeout waiting for status: $label" >&2
	tail -80 "$TMP/manager.out" >&2 || true
	[ -n "${body:-}" ] && printf '%s\n' "$body" >&2 || true
	return 1
}
wait_no_tun() {
	i=0
	while [ "$i" -lt 150 ]; do
		if ! ip netns exec "$NS_MGR" ip link show ltmesh0 >/dev/null 2>&1; then return 0; fi
		sleep 0.1; i=$((i + 1))
	done
	echo "ltmesh0 remained after core stop" >&2
	return 1
}
wait_tun() {
	i=0
	while [ "$i" -lt 150 ]; do
		if ip netns exec "$NS_MGR" ip link show ltmesh0 >/dev/null 2>&1; then return 0; fi
		sleep 0.1; i=$((i + 1))
	done
	echo "ltmesh0 did not appear" >&2
	return 1
}
wait_rules_gone() {
	i=0
	while [ "$i" -lt 150 ]; do
		if ! ip netns exec "$NS_MGR" iptables -w -t filter -S 2>/dev/null | grep -q LTM3D &&
			! ip netns exec "$NS_MGR" iptables -w -t nat -S 2>/dev/null | grep -q LTM3D; then return 0; fi
		sleep 0.1; i=$((i + 1))
	done
	echo "gateway LTM3D rules remained after core stop" >&2
	return 1
}
wait_rules() {
	i=0
	while [ "$i" -lt 150 ]; do
		if ip netns exec "$NS_MGR" iptables -w -t filter -S 2>/dev/null | grep -q LTM3D &&
			ip netns exec "$NS_MGR" iptables -w -t nat -S 2>/dev/null | grep -q LTM3D; then return 0; fi
		sleep 0.1; i=$((i + 1))
	done
	echo "gateway LTM3D rules did not appear" >&2
	return 1
}
assert_fwd() {
	now=$(ip netns exec "$NS_MGR" cat /proc/sys/net/ipv4/ip_forward | tr -d '[:space:]')
	[ "$now" = "$1" ] || fail "ip_forward=$now expected $1"
}

start_control_stack
ip netns exec "$NS_MGR" "$LTMESHD" --manage --config "$TMP/manager.json" \
	--identity "$TMP/manager.identity" --manage-addr 127.0.0.1:7781 \
	--manage-state-dir "$TMP/state" --manage-token-file "$TOKEN_FILE" \
	--manage-log-file "$TMP/management.log" >"$TMP/manager.out" 2>&1 &
MANAGER_PID=$!
wait_log "$TMP/manager.out" "management UI listening" 30
[ -s "$TOKEN_FILE" ] || fail "management token file was not created"
TOKEN=$(tr -d '\r\n' <"$TOKEN_FILE")
[ "${#TOKEN}" -ge 32 ] || fail "management token is unexpectedly short"
echo "manager UI started"

# A loopback-only management listener must reject a public bind.
if ip netns exec "$NS_MGR" timeout 5 "$LTMESHD" --manage --config "$TMP/manager.json" \
	--identity "$TMP/manager.identity" --manage-addr 0.0.0.0:7790 --manage-state-dir "$TMP/state" \
	--manage-token-file "$TOKEN_FILE" >"$TMP/reject.out" 2>&1; then
	fail "management accepted non-loopback address"
fi
grep -q "loopback" "$TMP/reject.out" || { cat "$TMP/reject.out" >&2; fail "non-loopback rejection was not explicit"; }
echo "non-loopback bind rejected"

ip netns exec "$NS_PEER" "$LTMESHD" --config "$TMP/peer.json" --identity "$TMP/peer.identity" \
	>"$TMP/peer.out" 2>&1 &
PEER_PID=$!

# Wait for manager core, lease, gateway rules and the peer connection.
wait_status_py 'import json,sys; s=json.load(sys.stdin); assert s["core"]["running"]; assert s["node"]["name"]=="manager-a"; assert s["control"]["lease"]["virtual_ip"]=="10.200.0.10"; assert s["lan_routes"][0]["cidr"]=="192.168.2.0/24"; assert any(p["name"]=="peer-b" and p["connected"] for p in s["peers"])' "core+peer"
wait_tun
wait_rules
assert_fwd 1
ip netns exec "$NS_MGR" iptables -w -t nat -S 2>/dev/null | grep -q MASQUERADE || fail "gateway NAT rule missing"
echo "manager core, TUN, gateway rules and peer are active"

# Auth, CSRF, loopback UI and status content.
code=$(ip netns exec "$NS_MGR" curl -sS -o /dev/null -w '%{http_code}' "$MANAGER_URL/api/status")
[ "$code" = "401" ] || fail "status without token = $code (want 401)"
code=$(ip netns exec "$NS_MGR" curl -sS -o /dev/null -w '%{http_code}' "$MANAGER_URL/api/health")
[ "$code" = "200" ] || fail "health without token = $code (want 200)"
code=$(api_code -X POST -H "Origin: http://evil.example" "$MANAGER_URL/api/core/stop")
[ "$code" = "403" ] || fail "cross-origin stop without CSRF = $code (want 403)"
code=$(api_code -X POST -H "X-LTmesh-CSRF: 1" -H "Origin: http://evil.example" "$MANAGER_URL/api/core/stop")
[ "$code" = "403" ] || fail "cross-origin stop with CSRF = $code (want 403)"
api "$MANAGER_URL/" >"$TMP/ui.html"
grep -q "ltmesh management" "$TMP/ui.html" || fail "management UI HTML missing"
api "$MANAGER_URL/static/app.js" >"$TMP/ui.js"
grep -q "X-LTmesh-CSRF" "$TMP/ui.js" || fail "management UI JS missing CSRF header"
headers=$(ip netns exec "$NS_MGR" curl -sS -D - -o /dev/null -H "Authorization: Bearer $TOKEN" "$MANAGER_URL/api/status")
printf '%s' "$headers" | grep -qi '^Access-Control-Allow-Origin:' && fail "management API emitted CORS header"
status=$(api "$MANAGER_URL/api/status")
private_hex=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["privateKey"])' "$TMP/manager.identity")
printf '%s' "$status" | grep -q "$private_hex" && fail "status leaked identity private key"
printf '%s' "$status" | python3 -c 'import json,sys; s=json.load(sys.stdin); assert s["identity"]["public_key"]; assert s["core"]["running"]; assert s["lan_routes"]; assert any(p["connected"] for p in s["peers"]); assert len(s["services"])==0'
config_view=$(api "$MANAGER_URL/api/config")
printf '%s' "$config_view" | python3 -c 'import json,sys; v=json.load(sys.stdin); assert v["valid"]; assert v["config"]["name"]=="manager-a"; assert v["backup_path"].endswith(".bak")'
echo "HTTP auth/CSRF/UI/status/config checks passed"

logs=$(api "$MANAGER_URL/api/logs?level=all&limit=100")
printf '%s' "$logs" | grep -q "$private_hex" && fail "log API leaked identity private key"
printf '%s' "$logs" | grep -q "$TOKEN" && fail "log API leaked management token"
printf '%s' "$logs" | python3 -c 'import json,sys; v=json.load(sys.stdin); assert v["entries"]; assert v["limit"]==100'
grep -q "$private_hex" "$TMP/management.log" && fail "log file leaked identity private key"
grep -q "$TOKEN" "$TMP/management.log" && fail "log file leaked management token"
[ "$(stat -c %a "$TOKEN_FILE")" = "600" ] || fail "token permissions are not 0600"
[ "$(stat -c %a "$TMP/manager.identity")" = "600" ] || fail "identity permissions are not 0600"
[ "$(stat -c %a "$TMP/management.log")" = "600" ] || fail "log permissions are not 0600"
echo "log redaction, API log limits and permissions passed"

# Config API validation, atomic save, backup and unknown-field rejection.
code=$(api_code -X PUT -H "X-LTmesh-CSRF: 1" -H "Content-Type: application/json" \
	--data '{"name":"manager-a2","unknown_field":1}' "$MANAGER_URL/api/config")
[ "$code" = "400" ] || fail "unknown config field PUT = $code (want 400)"
python3 - "$TOKEN" "$TMP/manager.json" "$TMP/manager2.json" <<'PY'
import json, sys
token_path, src, dst = sys.argv[1:4]
cfg = json.load(open(src))
cfg["name"] = "manager-a2"
open(dst, "w").write(json.dumps(cfg, indent=2) + "\n")
PY
code=$(ip netns exec "$NS_MGR" curl -sS -o "$TMP/save-response.json" -w '%{http_code}' -X PUT \
	-H "Authorization: Bearer $TOKEN" -H "X-LTmesh-CSRF: 1" -H "Content-Type: application/json" \
	--data-binary "@$TMP/manager2.json" "$MANAGER_URL/api/config")
[ "$code" = "200" ] || fail "valid config PUT = $code"
python3 -c 'import json,sys; v=json.load(open(sys.argv[1])); assert v["valid"]; assert v["config"]["name"]=="manager-a2"; assert v["backup_exists"]; assert v.get("restart_required") is True' "$TMP/save-response.json"
[ -s "$TMP/manager.json.bak" ] || fail "config backup was not created"
[ "$(stat -c %a "$TMP/manager.json")" = "600" ] || fail "config permissions are not 0600"
echo "config save/validation/backup checks passed"

# Stop/start/restart through the API must clean and reinstall TUN/rules.
code=$(api_code -X POST -H "X-LTmesh-CSRF: 1" -H "X-LTmesh-Confirm: true" \
	-H "Origin: $MANAGER_URL" "$MANAGER_URL/api/core/stop")
[ "$code" = "200" ] || fail "core stop = $code"
wait_no_tun
wait_rules_gone
assert_fwd 0
echo "api stop cleaned TUN/rules and restored ip_forward"
stop_pid "${PEER_PID:-}"; PEER_PID=
api_post /api/core/start >"$TMP/start-response.json"
cat "$TMP/start-response.json" | grep -q '"ok":true' || fail "core start API failed"
wait_status_py 'import json,sys; s=json.load(sys.stdin); assert s["core"]["running"]; assert s["node"]["name"]=="manager-a2"; assert s["lan_routes"]' "core after config save"
wait_tun; wait_rules; assert_fwd 1
api_post /api/core/restart >"$TMP/restart-response.json"
cat "$TMP/restart-response.json" | grep -q '"ok":true' || fail "core restart API failed"
wait_status_py 'import json,sys; s=json.load(sys.stdin); assert s["core"]["running"]; assert s["node"]["name"]=="manager-a2"' "core after restart"
wait_tun; wait_rules; assert_fwd 1
echo "api start/restart reinstalled TUN/rules after using saved config"

# Stop the manager process itself; its in-process core must clean up.
stop_pid "${MANAGER_PID:-}"; MANAGER_PID=
wait_no_tun
wait_rules_gone
assert_fwd 0
if pgrep -af "$TMP/manager.json" >/dev/null 2>&1; then fail "manager process remained"; fi
echo "manager shutdown cleaned core state"

# The config rollback endpoint swaps the backup and current file.
# (Tested after manager shutdown via a second short-lived manager invocation is
# omitted here; unit tests cover rollback/atomic replacement.)

echo "P3E management integration passed"
