#!/bin/sh
# P3C Linux integration: three nodes publish TCP/UDP services with explicit
# per-peer authorization. The owner node enforces source identity, published
# service ports, per-peer grants, ICMP echo connectivity, and bounded return
# state on both direct and relay paths. A second static phase proves the same
# ACL works while the control service is unavailable.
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
for cmd in ip ping timeout python3; do
	command -v "$cmd" >/dev/null || { echo "$cmd is required" >&2; exit 1; }
done
[ -c /dev/net/tun ] || { echo "/dev/net/tun is required" >&2; exit 1; }

SUFFIX=$$
NS_RV="svc-rv-$SUFFIX"
NS_A="svc-a-$SUFFIX"
NS_B="svc-b-$SUFFIX"
NS_C="svc-c-$SUFFIX"
BR="svcbr$SUFFIX"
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
	for ns in "$NS_RV" "$NS_A" "$NS_B" "$NS_C"; do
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

for ns in "$NS_RV" "$NS_A" "$NS_B" "$NS_C"; do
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

CONTROL_KEY=$("$LTMESH_CONTROL" --identity "$TMP/control.identity" --print-key)
SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
RELAY_KEY=$("$LTMESH_RELAY" --identity "$TMP/relay.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
KEY_C=$("$LTMESHD" --identity "$TMP/c.identity" --print-key)
echo "control=$CONTROL_KEY"
echo "node-a=$KEY_A node-b=$KEY_B node-c=$KEY_C"

cat >"$TMP/control.json" <<EOF
{
  "lease_ttl_seconds": 300,
  "networks": [
    {
      "id": "net-a",
      "name": "P3C Service Network",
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

SVC_A='[{"name":"api","protocol":"tcp","port":9090,"allowed_peers":["'"$KEY_B"'"]}]'
SVC_B_AUTO='[
  {"name":"web","protocol":"tcp","port":8080,"allowed_peers":["'"$KEY_A"'"]},
  {"name":"web-c","protocol":"tcp","port":8081,"allowed_peers":["'"$KEY_C"'"]},
  {"name":"dns-lab","protocol":"udp","port":5353,"allowed_peers":["'"$KEY_A"'","'"$KEY_C"'"]},
  {"name":"dns-a","protocol":"udp","port":5354,"allowed_peers":["'"$KEY_A"'"]}
]'
SVC_B_REVOKED='[
  {"name":"web","protocol":"tcp","port":8080,"allowed_peers":["'"$KEY_A"'"]},
  {"name":"dns-lab","protocol":"udp","port":5353,"allowed_peers":["'"$KEY_A"'"]},
  {"name":"dns-a","protocol":"udp","port":5354,"allowed_peers":["'"$KEY_A"'"]}
]'
SVC_B_STATIC='[
  {"name":"web","protocol":"tcp","port":8080,"allowed_peers":["'"$KEY_A"'"]},
  {"name":"dns-lab","protocol":"udp","port":5353,"allowed_peers":["'"$KEY_A"'"]}
]'

write_auto_config() {
	file=$1
	name=$2
	mode=$3
	services=$4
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
  "force_relay": true,
  "services": $services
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
  "relay_wait": "60s",
  "services": $services
}
EOF
	fi
}

write_static_config() {
	file=$1
	name=$2
	mode=$3
	peers=$4
	services=$5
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
  "peers": $peers,
  "services": $services
}
EOF
	else
		cat >"$file" <<EOF
{
  "name": "$name",
  "virtual_ip": "$([ "$name" = "node-a" ] && echo 10.200.0.10 || echo 10.200.0.11)",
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
  "peers": $peers,
  "services": $services
}
EOF
	fi
}

PEERS_A='[
  {"name":"node-b","public_key":"'"$KEY_B"'","virtual_ip":"10.200.0.11"},
  {"name":"node-c","public_key":"'"$KEY_C"'","virtual_ip":"10.200.0.12"}
]'
PEERS_B='[
  {"name":"node-a","public_key":"'"$KEY_A"'","virtual_ip":"10.200.0.10"},
  {"name":"node-c","public_key":"'"$KEY_C"'","virtual_ip":"10.200.0.12"}
]'
PEERS_C='[
  {"name":"node-a","public_key":"'"$KEY_A"'","virtual_ip":"10.200.0.10"},
  {"name":"node-b","public_key":"'"$KEY_B"'","virtual_ip":"10.200.0.11"}
]'

write_auto_config "$TMP/a-auto.json" node-a direct "$SVC_A"
write_auto_config "$TMP/b-auto.json" node-b direct "$SVC_B_AUTO"
write_auto_config "$TMP/c-auto.json" node-c relay "[]"
write_auto_config "$TMP/b-revoked.json" node-b direct "$SVC_B_REVOKED"
write_static_config "$TMP/a-static.json" node-a direct "$PEERS_A" "$SVC_A"
write_static_config "$TMP/b-static.json" node-b direct "$PEERS_B" "$SVC_B_STATIC"
write_static_config "$TMP/c-static.json" node-c relay "$PEERS_C" "[]"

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
	start_node a "$NS_A" a1 "$TMP/a-auto.json"
	A_PID=$LAST_PID
	start_node b "$NS_B" b1 "$TMP/b-auto.json"
	B_PID=$LAST_PID
	start_node c "$NS_C" c1 "$TMP/c-auto.json"
	C_PID=$LAST_PID
	wait_peers "$TMP/a1.log" 2 75
	wait_peers "$TMP/b1.log" 2 75
	wait_peers "$TMP/c1.log" 2 75
	[ "$(lease_ip "$TMP/a1.log")" = "10.200.0.10" ] || { echo "A lease mismatch" >&2; cat "$TMP/a1.log" >&2; exit 1; }
	[ "$(lease_ip "$TMP/b1.log")" = "10.200.0.11" ] || { echo "B lease mismatch" >&2; cat "$TMP/b1.log" >&2; exit 1; }
	[ "$(lease_ip "$TMP/c1.log")" = "10.200.0.12" ] || { echo "C lease mismatch" >&2; cat "$TMP/c1.log" >&2; exit 1; }
}
start_auto_nodes_revoked() {
	start_node a "$NS_A" a2 "$TMP/a-auto.json"
	A_PID=$LAST_PID
	start_node b "$NS_B" b2 "$TMP/b-revoked.json"
	B_PID=$LAST_PID
	start_node c "$NS_C" c2 "$TMP/c-auto.json"
	C_PID=$LAST_PID
	wait_peers "$TMP/a2.log" 2 75
	wait_peers "$TMP/b2.log" 2 75
	wait_peers "$TMP/c2.log" 2 75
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
check_control_services() {
	phase=$1
	python3 - "$TMP/control-state.json" "$KEY_A" "$KEY_B" "$KEY_C" "$phase" <<'PY'
import json
import sys

path, key_a, key_b, key_c, phase = sys.argv[1:6]
state = json.load(open(path))
services = state["networks"]["net-a"].get("services", {})
b_services = services.get(key_b, [])
if phase == "initial":
    assert len(b_services) == 4, b_services
    assert any(s["name"] == "web-c" and key_c in s.get("allowed_peers", []) for s in b_services), b_services
    assert len(services.get(key_a, [])) == 1, services.get(key_a)
elif phase == "revoked":
    assert all(s["name"] != "web-c" for s in b_services), b_services
    assert all(s["port"] != 8081 for s in b_services), b_services
    assert all(key_c not in s.get("allowed_peers", []) for s in b_services), b_services
    assert all(key_a in s.get("allowed_peers", []) for s in b_services), b_services
else:
    raise AssertionError(phase)
PY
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

echo "--- auto phase: publish services and enforce direct/relay ACL ---"
start_auto_nodes
check_control_services initial
grep -q "control services discovered network=net-a" "$TMP/a1.log" || { echo "A discovery log missing" >&2; cat "$TMP/a1.log" >&2; exit 1; }
grep -q "control services discovered network=net-a" "$TMP/c1.log" || { echo "C discovery log missing" >&2; cat "$TMP/c1.log" >&2; exit 1; }
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 10.200.0.11
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 10.200.0.12
ip netns exec "$NS_C" ping -c 4 -i 0.2 -W 2 10.200.0.11

start_service "$NS_B" tcp 10.200.0.11 8080 b-tcp-8080
start_service "$NS_B" tcp 10.200.0.11 8081 b-tcp-8081
start_service "$NS_B" udp 10.200.0.11 5353 b-udp-5353
start_service "$NS_B" udp 10.200.0.11 5354 b-udp-5354
start_service "$NS_A" tcp 10.200.0.10 9090 a-tcp-9090

expect_ok "$NS_A" tcp 10.200.0.11 8080 "A direct -> B web"
expect_ok "$NS_A" udp 10.200.0.11 5353 "A direct -> B dns-lab"
expect_ok "$NS_C" tcp 10.200.0.11 8081 "C relay -> B web-c"
expect_ok "$NS_C" udp 10.200.0.11 5353 "C relay -> B dns-lab"
expect_ok "$NS_B" tcp 10.200.0.10 9090 "B local-initiated -> A api (return state)"
expect_fail "$NS_C" tcp 10.200.0.11 8080 "C relay -> B web (unauthorized)"
expect_fail "$NS_A" tcp 10.200.0.11 8081 "A direct -> B web-c (unauthorized)"
expect_fail "$NS_C" udp 10.200.0.11 5354 "C relay -> B dns-a (unauthorized UDP)"
expect_fail "$NS_A" tcp 10.200.0.11 9999 "A direct -> B unpublished TCP"
expect_fail "$NS_C" tcp 10.200.0.11 9999 "C relay -> B unpublished TCP"
expect_fail "$NS_A" udp 10.200.0.11 9999 "A direct -> B unpublished UDP"
expect_fail "$NS_B" tcp 10.200.0.10 9999 "B local-initiated -> A unpublished TCP"

echo "--- revocation phase: republish B services without C, restart nodes ---"
stop_services
stop_nodes
start_auto_nodes_revoked
check_control_services revoked
start_service "$NS_B" tcp 10.200.0.11 8080 b2-tcp-8080
start_service "$NS_B" udp 10.200.0.11 5353 b2-udp-5353
start_service "$NS_B" udp 10.200.0.11 5354 b2-udp-5354
start_service "$NS_A" tcp 10.200.0.10 9090 a2-tcp-9090
expect_ok "$NS_A" tcp 10.200.0.11 8080 "A direct -> B web after revocation"
expect_ok "$NS_A" udp 10.200.0.11 5353 "A direct -> B dns-lab after revocation"
expect_fail "$NS_C" tcp 10.200.0.11 8081 "C relay -> removed web-c"
expect_fail "$NS_C" udp 10.200.0.11 5353 "C relay -> revoked dns-lab"
expect_fail "$NS_C" tcp 10.200.0.11 8080 "C relay -> B web still unauthorized"

echo "--- static phase: control service unavailable, local ACL still enforced ---"
stop_services
stop_nodes
stop_pid "${CONTROL_PID:-}"; CONTROL_PID=
start_static_nodes
start_service "$NS_B" tcp 10.200.0.11 8080 b3-tcp-8080
start_service "$NS_B" udp 10.200.0.11 5353 b3-udp-5353
start_service "$NS_A" tcp 10.200.0.10 9090 a3-tcp-9090
expect_ok "$NS_A" tcp 10.200.0.11 8080 "static A direct -> B web without control"
expect_ok "$NS_A" udp 10.200.0.11 5353 "static A direct -> B dns-lab without control"
expect_fail "$NS_C" tcp 10.200.0.11 8080 "static C relay -> B web unauthorized"
expect_fail "$NS_C" udp 10.200.0.11 5353 "static C relay -> B dns-lab unauthorized"
expect_fail "$NS_A" tcp 10.200.0.11 9999 "static A direct -> B unpublished TCP"
expect_ok "$NS_B" tcp 10.200.0.10 9090 "static B local-initiated -> A api"

echo "P3C service ACL integration passed"
