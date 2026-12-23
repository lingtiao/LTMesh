#!/bin/sh
# P3D Linux integration: one gateway node shares a real LAN subnet with direct
# and relay overlay clients. Verifies control-plane route publication/sync,
# per-peer authorization, client route installation, gateway forwarding and
# masquerade/NAT, no default route, revocation, control-unavailable static
# client routes, and complete rule/route/netns cleanup.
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
for cmd in ip ping timeout python3 iptables; do
	command -v "$cmd" >/dev/null || { echo "$cmd is required" >&2; exit 1; }
done
[ -c /dev/net/tun ] || { echo "/dev/net/tun is required" >&2; exit 1; }

SUFFIX=$$
NS_RV="gw-rv-$SUFFIX"
NS_A="gw-a-$SUFFIX"
NS_B="gw-b-$SUFFIX"
NS_C="gw-c-$SUFFIX"
NS_LAN="gw-lan-$SUFFIX"
BR="gwbr$SUFFIX"
TMP=$(mktemp -d)
CONTROL_PID= SERVER_PID= RELAY_PID= A_PID= B_PID= C_PID=
KEEP_TMP=${KEEP_TMP:-0}

cleanup() {
	if [ -f "$TMP/service.pids" ]; then
		while read -r pid; do
			[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
		done <"$TMP/service.pids"
		while read -r pid; do
			[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
		done <"$TMP/service.pids"
	fi
	for pid in "${A_PID:-}" "${B_PID:-}" "${C_PID:-}" "${CONTROL_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	for pid in "${A_PID:-}" "${B_PID:-}" "${C_PID:-}" "${CONTROL_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
	done
	for ns in "$NS_RV" "$NS_A" "$NS_B" "$NS_C" "$NS_LAN"; do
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

for ns in "$NS_RV" "$NS_A" "$NS_B" "$NS_C" "$NS_LAN"; do
	ip netns add "$ns"
	ip netns exec "$ns" ip link set lo up
done
ip link add "$BR" type bridge
ip link set "$BR" up
connect_ns() {
	ns=$1
	dev=$2
	ip=$3
	ip link add "$dev" type veth peer name v0
	ip link set v0 netns "$ns"
	ip link set "$dev" master "$BR"
	ip link set "$dev" up
	ip netns exec "$ns" ip addr add "$ip/24" dev v0
	ip netns exec "$ns" ip link set v0 up
}
connect_ns "$NS_RV" "rv$SUFFIX" 203.0.113.10
connect_ns "$NS_A" "a$SUFFIX" 203.0.113.11
connect_ns "$NS_B" "b$SUFFIX" 203.0.113.12
connect_ns "$NS_C" "c$SUFFIX" 203.0.113.13
LAN_HOST_DEV="blan$SUFFIX"
ip link add "$LAN_HOST_DEV" type veth peer name lan0
ip link set lan0 netns "$NS_B"
ip link set "$LAN_HOST_DEV" netns "$NS_LAN"
ip netns exec "$NS_LAN" ip link set "$LAN_HOST_DEV" name eth0
ip netns exec "$NS_B" ip addr add 192.168.2.1/24 dev lan0
ip netns exec "$NS_B" ip link set lan0 up
ip netns exec "$NS_LAN" ip addr add 192.168.2.50/24 dev eth0
ip netns exec "$NS_LAN" ip addr add 192.168.2.51/24 dev eth0
ip netns exec "$NS_LAN" ip link set eth0 up
# Start with forwarding disabled in the gateway namespace so the test proves
# the gateway enables and later restores ip_forward instead of leaking it.
ip netns exec "$NS_B" sh -c 'echo 0 > /proc/sys/net/ipv4/ip_forward'
FWD_BEFORE=$(ip netns exec "$NS_B" cat /proc/sys/net/ipv4/ip_forward | tr -d '[:space:]')

CONTROL_KEY=$("$LTMESH_CONTROL" --identity "$TMP/control.identity" --print-key)
SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
RELAY_KEY=$("$LTMESH_RELAY" --identity "$TMP/relay.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
KEY_C=$("$LTMESHD" --identity "$TMP/c.identity" --print-key)
echo "control=$CONTROL_KEY"
echo "node-a=$KEY_A node-b=$KEY_B node-c=$KEY_C fwd_before=$FWD_BEFORE"

cat >"$TMP/control.json" <<EOF
{
  "lease_ttl_seconds": 300,
  "networks": [
    {
      "id": "net-a",
      "name": "P3D Gateway Network",
      "cidr": "10.200.0.0/24",
      "pool_start": "10.200.0.10",
      "pool_end": "10.200.0.100",
      "reserved": ["10.200.0.1"],
      "members": [
        {"name":"node-a","public_key":"$KEY_A"},
        {"name":"node-b","public_key":"$KEY_B"},
        {"name":"node-c","public_key":"$KEY_C"}
      ]
    }
  ]
}
EOF

LAN_AUTO_AC=', "lan_interface": "lan0", "lan_routes": [{"name":"office","cidr":"192.168.2.0/24","allowed_peers":["'"$KEY_A"'","'"$KEY_C"'"],"masquerade":true}]'
LAN_AUTO_A=', "lan_interface": "lan0", "lan_routes": [{"name":"office","cidr":"192.168.2.0/24","allowed_peers":["'"$KEY_A"'"],"masquerade":true}]'
LAN_STATIC_B=', "lan_interface": "lan0", "lan_routes": [{"name":"office","cidr":"192.168.2.0/24","allowed_peers":["'"$KEY_A"'"],"masquerade":false}]'

write_auto_config() {
	file=$1
	name=$2
	mode=$3
	lan_extra=$4
	if [ "$mode" = "relay" ]; then
		cat >"$file" <<EOF
{
  "name": "$name",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "control": "203.0.113.10:7780",
  "control_key": "$CONTROL_KEY",
  "network": "net-a",
  "punch_timeout": "5s",
  "relay_wait": "60s",
  "force_relay": true$lan_extra
}
EOF
	else
		cat >"$file" <<EOF
{
  "name": "$name",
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
  "rendezvous_wait": "5s",
  "punch_timeout": "5s",
  "relay_wait": "60s"$lan_extra
}
EOF
	fi
}

write_static_config() {
	file=$1
	name=$2
	mode=$3
	peers=$4
	lan_extra=$5
	if [ "$mode" = "relay" ]; then
		cat >"$file" <<EOF
{
  "name": "$name",
  "virtual_ip": "10.200.0.12",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "punch_timeout": "5s",
  "relay_wait": "60s",
  "force_relay": true,
  "peers": $peers$lan_extra
}
EOF
	else
		local_ip=10.200.0.10
		[ "$name" = "node-b" ] && local_ip=10.200.0.11
		cat >"$file" <<EOF
{
  "name": "$name",
  "virtual_ip": "$local_ip",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "$SERVER_KEY",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "rendezvous_wait": "5s",
  "punch_timeout": "5s",
  "relay_wait": "60s",
  "peers": $peers$lan_extra
}
EOF
	fi
}

PEERS_A_STATIC='[
  {"name":"node-b","public_key":"'"$KEY_B"'","virtual_ip":"10.200.0.11","lan_routes":["192.168.2.0/24"]},
  {"name":"node-c","public_key":"'"$KEY_C"'","virtual_ip":"10.200.0.12"}
]'
PEERS_B_STATIC='[
  {"name":"node-a","public_key":"'"$KEY_A"'","virtual_ip":"10.200.0.10"},
  {"name":"node-c","public_key":"'"$KEY_C"'","virtual_ip":"10.200.0.12"}
]'
PEERS_C_STATIC='[
  {"name":"node-a","public_key":"'"$KEY_A"'","virtual_ip":"10.200.0.10"},
  {"name":"node-b","public_key":"'"$KEY_B"'","virtual_ip":"10.200.0.11","lan_routes":["192.168.2.0/24"]}
]'

write_auto_config "$TMP/a-auto.json" node-a direct ""
write_auto_config "$TMP/b-auto.json" node-b direct "$LAN_AUTO_AC"
write_auto_config "$TMP/c-auto.json" node-c relay ""
write_auto_config "$TMP/b-revoked.json" node-b direct "$LAN_AUTO_A"
write_static_config "$TMP/a-static.json" node-a direct "$PEERS_A_STATIC" ""
write_static_config "$TMP/b-static.json" node-b direct "$PEERS_B_STATIC" "$LAN_STATIC_B"
write_static_config "$TMP/c-static.json" node-c relay "$PEERS_C_STATIC" ""

cat >"$TMP/echo_service.py" <<'PY'
import socket
import sys
import threading

proto = sys.argv[1]
host = sys.argv[2]
port = int(sys.argv[3])

if proto == "tcp":
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    sock.bind((host, port))
    sock.listen(16)
    print("LISTEN", flush=True)

    def handle(conn):
        try:
            while True:
                data = conn.recv(4096)
                if not data:
                    break
                conn.sendall(data)
        finally:
            conn.close()

    while True:
        conn, _ = sock.accept()
        threading.Thread(target=handle, args=(conn,), daemon=True).start()
else:
    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    sock.bind((host, port))
    print("LISTEN", flush=True)
    while True:
        data, addr = sock.recvfrom(4096)
        sock.sendto(data, addr)
PY

cat >"$TMP/client.py" <<'PY'
import socket
import sys

proto = sys.argv[1]
host = sys.argv[2]
port = int(sys.argv[3])
timeout = float(sys.argv[4]) if len(sys.argv) > 4 else 2.0

try:
    if proto == "tcp":
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        sock.settimeout(timeout)
        sock.connect((host, port))
        sock.sendall(b"hello")
        data = sock.recv(4096)
        sock.close()
    else:
        sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        sock.settimeout(timeout)
        sock.sendto(b"hello", (host, port))
        data, _ = sock.recvfrom(4096)
        sock.close()
    if data != b"hello":
        raise RuntimeError("unexpected echo payload")
    print("OK:hello", flush=True)
except Exception as exc:
    print("FAIL:%s" % exc, file=sys.stderr, flush=True)
    sys.exit(1)
PY

wait_log() {
	file=$1
	pattern=$2
	timeout_s=$3
	i=0
	while [ "$i" -lt $((timeout_s * 10)) ]; do
		if grep -q -F "$pattern" "$file" 2>/dev/null; then
			return 0
		fi
		sleep 0.1
		i=$((i + 1))
	done
	echo "timeout waiting for '$pattern' in $file" >&2
	tail -100 "$file" >&2 || true
	return 1
}
wait_peers() {
	file=$1
	want=$2
	timeout_s=$3
	i=0
	while [ "$i" -lt $((timeout_s * 10)) ]; do
		count=$(grep -c "peer connected" "$file" 2>/dev/null || true)
		count=${count:-0}
		if [ "$count" -ge "$want" ]; then
			return 0
		fi
		sleep 0.1
		i=$((i + 1))
	done
	echo "timeout waiting for $want peer connections in $file" >&2
	tail -100 "$file" >&2 || true
	return 1
}
stop_pid() {
	pid=$1
	[ -n "$pid" ] || return 0
	kill "$pid" 2>/dev/null || true
	wait "$pid" 2>/dev/null || true
}
lease_ip() {
	grep -o 'control lease network=net-a virtual_ip=[0-9.]*' "$1" 2>/dev/null | tail -1 | sed 's/.*virtual_ip=//' || true
}
start_control() {
	config=$1
	log=$2
	ip netns exec "$NS_RV" "$LTMESH_CONTROL" --identity "$TMP/control.identity" \
		--config "$config" --state "$TMP/control-state.json" --listen 203.0.113.10:7780 \
		>"$log" 2>&1 &
	CONTROL_PID=$!
	wait_log "$log" "control listening on" 30
}
start_node() {
	name=$1
	ns=$2
	label=$3
	config=$4
	ip netns exec "$ns" "$LTMESHD" --identity "$TMP/$name.identity" --config "$config" \
		>"$TMP/$label.log" 2>&1 &
	LAST_PID=$!
}
start_auto_nodes() {
	a_config=$1
	b_config=$2
	c_config=$3
	a_label=$4
	b_label=$5
	c_label=$6
	start_node a "$NS_A" "$a_label" "$a_config"
	A_PID=$LAST_PID
	start_node b "$NS_B" "$b_label" "$b_config"
	B_PID=$LAST_PID
	start_node c "$NS_C" "$c_label" "$c_config"
	C_PID=$LAST_PID
	wait_peers "$TMP/$a_label.log" 2 75
	wait_peers "$TMP/$b_label.log" 2 75
	wait_peers "$TMP/$c_label.log" 2 75
}
start_static_nodes() {
	start_node a "$NS_A" a3 "$TMP/a-static.json"
	A_PID=$LAST_PID
	start_node b "$NS_B" b3 "$TMP/b-static.json"
	B_PID=$LAST_PID
	start_node c "$NS_C" c3 "$TMP/c-static.json"
	C_PID=$LAST_PID
	wait_peers "$TMP/a3.log" 2 75
	wait_peers "$TMP/b3.log" 2 75
	wait_peers "$TMP/c3.log" 2 75
}
stop_nodes() {
	stop_pid "${A_PID:-}"; A_PID=
	stop_pid "${B_PID:-}"; B_PID=
	stop_pid "${C_PID:-}"; C_PID=
}
stop_services() {
	if [ -f "$TMP/service.pids" ]; then
		while read -r pid; do
			[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
		done <"$TMP/service.pids"
		while read -r pid; do
			[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
		done <"$TMP/service.pids"
		rm -f "$TMP/service.pids"
	fi
}
start_service() {
	ns=$1
	proto=$2
	ip=$3
	port=$4
	label=$5
	ip netns exec "$ns" python3 "$TMP/echo_service.py" "$proto" "$ip" "$port" \
		>"$TMP/svc-$label.log" 2>&1 &
	echo $! >>"$TMP/service.pids"
	wait_log "$TMP/svc-$label.log" "LISTEN" 10
}
expect_ok() {
	ns=$1
	proto=$2
	ip=$3
	port=$4
	label=$5
	echo "--- expect OK: $label ($proto $ip:$port) ---"
	ip netns exec "$ns" python3 "$TMP/client.py" "$proto" "$ip" "$port" 3
}
expect_fail() {
	ns=$1
	proto=$2
	ip=$3
	port=$4
	label=$5
	echo "--- expect DENY: $label ($proto $ip:$port) ---"
	if ip netns exec "$ns" python3 "$TMP/client.py" "$proto" "$ip" "$port" 1.5; then
		echo "unexpected service access: $label" >&2
		exit 1
	fi
	echo "denied as expected: $label"
}
expect_ping_ok() {
	ns=$1
	ip=$2
	label=$3
	echo "--- expect PING OK: $label ---"
	ip netns exec "$ns" ping -c 4 -i 0.2 -W 2 "$ip" >/dev/null || {
		echo "LAN ping failed: $label" >&2
		exit 1
	}
}
expect_ping_fail() {
	ns=$1
	ip=$2
	label=$3
	echo "--- expect PING DENY: $label ---"
	if ip netns exec "$ns" ping -c 2 -i 0.2 -W 1 "$ip" >/dev/null 2>&1; then
		echo "unexpected LAN ping success: $label" >&2
		exit 1
	fi
	echo "ping denied as expected: $label"
}
wait_route_installed() {
	ns=$1
	cidr=$2
	label=$3
	i=0
	while [ "$i" -lt 100 ]; do
		if ip netns exec "$ns" ip -4 route show "$cidr" 2>/dev/null | grep -q "dev ltmesh0"; then
			return 0
		fi
		sleep 0.1
		i=$((i + 1))
	done
	echo "LAN route $cidr was not installed in $ns ($label)" >&2
	ip netns exec "$ns" ip -4 route show >&2 || true
	exit 1
}
assert_no_default_route() {
	ns=$1
	label=$2
	if [ -n "$(ip netns exec "$ns" ip -4 route show default 2>/dev/null)" ]; then
		echo "default route was installed in $ns ($label)" >&2
		ip netns exec "$ns" ip -4 route show default >&2 || true
		exit 1
	fi
}
check_control_routes() {
	phase=$1
	python3 - "$TMP/control-state.json" "$KEY_A" "$KEY_B" "$KEY_C" "$phase" <<'PY'
import json
import sys

path, key_a, key_b, key_c, phase = sys.argv[1:6]
state = json.load(open(path))
gateway = state["networks"]["net-a"].get("gateways", {}).get(key_b, {})
assert gateway.get("lan_interface") == "lan0", gateway
routes = gateway.get("routes", [])
assert len(routes) == 1, routes
route = routes[0]
assert route["name"] == "office" and route["cidr"] == "192.168.2.0/24", route
allowed = route.get("allowed_peers", [])
if phase == "initial":
    assert key_a in allowed and key_c in allowed, route
    assert route.get("masquerade") is True, route
elif phase == "revoked":
    assert allowed == [key_a], route
    assert route.get("masquerade") is True, route
else:
    raise AssertionError(phase)
PY
}
check_gateway_cleanup() {
	if ip netns exec "$NS_B" iptables -w -t filter -S 2>/dev/null | grep -q LTM3D; then
		echo "gateway filter rules remained after node exit" >&2
		exit 1
	fi
	if ip netns exec "$NS_B" iptables -w -t nat -S 2>/dev/null | grep -q LTM3D; then
		echo "gateway NAT rules remained after node exit" >&2
		exit 1
	fi
	if ip netns exec "$NS_B" iptables -w -t filter -S FORWARD 2>/dev/null | grep -q LTM3D; then
		echo "gateway FORWARD jump remained after node exit" >&2
		exit 1
	fi
	if ip netns exec "$NS_B" iptables -w -t nat -S POSTROUTING 2>/dev/null | grep -q LTM3D; then
		echo "gateway POSTROUTING jump remained after node exit" >&2
		exit 1
	fi
	now=$(ip netns exec "$NS_B" cat /proc/sys/net/ipv4/ip_forward | tr -d '[:space:]')
	[ "$now" = "$FWD_BEFORE" ] || {
		echo "ip_forward was not restored: before=$FWD_BEFORE now=$now" >&2
		exit 1
	}
}

start_control "$TMP/control.json" "$TMP/control.log"
ip netns exec "$NS_RV" "$LTMESH_SERVER" --identity "$TMP/server.identity" \
	--listen 203.0.113.10:7778 >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
ip netns exec "$NS_RV" "$LTMESH_RELAY" --identity "$TMP/relay.identity" \
	--listen 203.0.113.10:7779 --session-setup-timeout 30s >"$TMP/relay.log" 2>&1 &
RELAY_PID=$!
wait_log "$TMP/server.log" "rendezvous listening" 30
wait_log "$TMP/relay.log" "relay listening" 30

start_service "$NS_LAN" tcp 192.168.2.50 8080 lan-tcp-50
start_service "$NS_LAN" tcp 192.168.2.51 8080 lan-tcp-51
start_service "$NS_LAN" udp 192.168.2.50 5353 lan-udp-50

echo "--- auto phase: gateway publishes LAN route; A direct, C relay ---"
start_auto_nodes "$TMP/a-auto.json" "$TMP/b-auto.json" "$TMP/c-auto.json" a1 b1 c1
[ "$(lease_ip "$TMP/a1.log")" = "10.200.0.10" ] || { echo "A lease mismatch" >&2; cat "$TMP/a1.log" >&2; exit 1; }
[ "$(lease_ip "$TMP/b1.log")" = "10.200.0.11" ] || { echo "B lease mismatch" >&2; cat "$TMP/b1.log" >&2; exit 1; }
[ "$(lease_ip "$TMP/c1.log")" = "10.200.0.12" ] || { echo "C lease mismatch" >&2; cat "$TMP/c1.log" >&2; exit 1; }
check_control_routes initial
wait_route_installed "$NS_A" 192.168.2.0/24 "auto A"
wait_route_installed "$NS_C" 192.168.2.0/24 "auto C"
assert_no_default_route "$NS_A" "auto A"
assert_no_default_route "$NS_C" "auto C"
expect_ok "$NS_A" tcp 192.168.2.50 8080 "A direct -> LAN .50 TCP"
expect_ok "$NS_A" tcp 192.168.2.51 8080 "A direct -> LAN .51 TCP"
expect_ok "$NS_A" udp 192.168.2.50 5353 "A direct -> LAN .50 UDP"
expect_ok "$NS_C" tcp 192.168.2.50 8080 "C relay -> LAN .50 TCP"
expect_ok "$NS_C" udp 192.168.2.50 5353 "C relay -> LAN .50 UDP"
expect_ping_ok "$NS_A" 192.168.2.50 "A direct -> LAN .50 ICMP"
expect_ping_ok "$NS_C" 192.168.2.50 "C relay -> LAN .50 ICMP"
ip netns exec "$NS_A" ip route replace 192.168.3.0/24 dev ltmesh0
expect_fail "$NS_A" tcp 192.168.3.50 8080 "A unpublished LAN CIDR TCP"
expect_fail "$NS_C" tcp 192.168.3.50 8080 "C unpublished LAN CIDR TCP"
expect_ping_fail "$NS_A" 192.168.3.50 "A unpublished LAN CIDR ICMP"
expect_ping_fail "$NS_A" 8.8.8.8 "A public destination without default route"

echo "--- revocation phase: B republishes route for A only; restart nodes ---"
stop_nodes
# Old routes become inactive when B's old control connection closes, before
# any client restart. Wait for the control service to record that event.
wait_log "$TMP/control.log" "control routes deactivated network=net-a owner=$KEY_B" 15
# Reproduce the revocation race deterministically: C starts and finishes its
# route sync BEFORE B reconnects/republishes. Persisted old B route metadata
# must not be returned as active to C.
start_node c "$NS_C" c2 "$TMP/c-auto.json"
C_PID=$LAST_PID
wait_log "$TMP/c2.log" "TUN ready" 30
if ip netns exec "$NS_C" ip -4 route show 192.168.2.0/24 2>/dev/null | grep -q "dev ltmesh0"; then
	echo "C installed the old persisted LAN route before B republished" >&2
	exit 1
fi
# B reconnects and publishes the new list (allowed A only); then A starts.
start_node b "$NS_B" b2 "$TMP/b-revoked.json"
B_PID=$LAST_PID
wait_log "$TMP/b2.log" "TUN ready" 30
check_control_routes revoked
start_node a "$NS_A" a2 "$TMP/a-auto.json"
A_PID=$LAST_PID
wait_peers "$TMP/a2.log" 2 75
wait_peers "$TMP/b2.log" 2 75
wait_peers "$TMP/c2.log" 2 75
wait_route_installed "$NS_A" 192.168.2.0/24 "revoked A"
if ip netns exec "$NS_C" ip -4 route show 192.168.2.0/24 2>/dev/null | grep -q "dev ltmesh0"; then
	echo "revoked C still has an authorized LAN route" >&2
	exit 1
fi
expect_ok "$NS_A" tcp 192.168.2.50 8080 "A after revocation -> LAN TCP"
expect_ping_ok "$NS_A" 192.168.2.50 "A after revocation -> LAN ICMP"
# Force a route on C to prove the gateway ACL (not just missing client route) rejects it.
ip netns exec "$NS_C" ip route replace 192.168.2.0/24 dev ltmesh0
expect_fail "$NS_C" tcp 192.168.2.50 8080 "revoked C forced route TCP"
expect_fail "$NS_C" udp 192.168.2.50 5353 "revoked C forced route UDP"
expect_ping_fail "$NS_C" 192.168.2.50 "revoked C forced route ICMP"

echo "--- static phase: control service stopped; masquerade=false; C local route denied by B ---"
stop_nodes
stop_pid "${CONTROL_PID:-}"; CONTROL_PID=
ip netns exec "$NS_LAN" ip route replace 10.200.0.0/24 via 192.168.2.1 dev eth0
start_static_nodes
wait_route_installed "$NS_A" 192.168.2.0/24 "static A"
wait_route_installed "$NS_C" 192.168.2.0/24 "static C local route"
assert_no_default_route "$NS_A" "static A"
assert_no_default_route "$NS_C" "static C"
expect_ok "$NS_A" tcp 192.168.2.50 8080 "static A direct -> LAN TCP without control"
expect_ok "$NS_A" tcp 192.168.2.51 8080 "static A direct -> LAN .51 TCP"
expect_ok "$NS_A" udp 192.168.2.50 5353 "static A direct -> LAN UDP"
expect_ping_ok "$NS_A" 192.168.2.50 "static A direct -> LAN ICMP (no masquerade)"
expect_fail "$NS_C" tcp 192.168.2.50 8080 "static C local route -> B gateway ACL"
expect_fail "$NS_C" udp 192.168.2.50 5353 "static C local route -> B gateway ACL UDP"
expect_ping_fail "$NS_C" 192.168.2.50 "static C local route -> B gateway ACL ICMP"

echo "--- cleanup checks: gateway rules/ip_forward and TUN removal ---"
stop_nodes
check_gateway_cleanup
if ip netns exec "$NS_A" ip link show ltmesh0 >/dev/null 2>&1; then
	echo "A TUN remained after node exit" >&2
	exit 1
fi
if ip netns exec "$NS_C" ip link show ltmesh0 >/dev/null 2>&1; then
	echo "C TUN remained after node exit" >&2
	exit 1
fi
stop_services
echo "P3D gateway integration passed"
