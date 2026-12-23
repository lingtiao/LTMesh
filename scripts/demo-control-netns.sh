#!/bin/sh
# P3B Linux integration: one control service manages a network with explicit
# members. Nodes acquire virtual IPs and peer lists from the control service,
# build a mixed direct/relay mesh, survive client and control service restarts,
# reject unauthorized members, and fail new connections after member removal.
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
for cmd in ip ping timeout; do
	command -v "$cmd" >/dev/null || { echo "$cmd is required" >&2; exit 1; }
done
[ -c /dev/net/tun ] || { echo "/dev/net/tun is required" >&2; exit 1; }

SUFFIX=$$
NS_RV="ctl-rv-$SUFFIX"
NS_A="ctl-a-$SUFFIX"
NS_B="ctl-b-$SUFFIX"
NS_C="ctl-c-$SUFFIX"
NS_D="ctl-d-$SUFFIX"
BR="ctlbr$SUFFIX"
TMP=$(mktemp -d)
CONTROL_PID= SERVER_PID= RELAY_PID= A_PID= B_PID= C_PID= D_PID=
KEEP_TMP=${KEEP_TMP:-0}

cleanup() {
	for pid in "${A_PID:-}" "${B_PID:-}" "${C_PID:-}" "${D_PID:-}" "${CONTROL_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	for pid in "${A_PID:-}" "${B_PID:-}" "${C_PID:-}" "${D_PID:-}" "${CONTROL_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
	done
	for ns in "$NS_RV" "$NS_A" "$NS_B" "$NS_C" "$NS_D"; do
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

for ns in "$NS_RV" "$NS_A" "$NS_B" "$NS_C" "$NS_D"; do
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
connect_ns "$NS_D" "d$SUFFIX" 203.0.113.14

CONTROL_KEY=$("$LTMESH_CONTROL" --identity "$TMP/control.identity" --print-key)
SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
RELAY_KEY=$("$LTMESH_RELAY" --identity "$TMP/relay.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
KEY_C=$("$LTMESHD" --identity "$TMP/c.identity" --print-key)
KEY_D=$("$LTMESHD" --identity "$TMP/d.identity" --print-key)
echo "control=$CONTROL_KEY"
echo "node-a=$KEY_A node-b=$KEY_B node-c=$KEY_C node-d=$KEY_D"

write_control_config() {
	file=$1
	include_c=$2
	c_member=""
	if [ "$include_c" = "1" ]; then
		c_member=', {"name":"node-c","public_key":"'"$KEY_C"'"}'
	fi
	cat >"$file" <<EOF
{
  "lease_ttl_seconds": 300,
  "networks": [
    {
      "id": "net-a",
      "name": "P3B Test Network",
      "cidr": "10.200.0.0/24",
      "pool_start": "10.200.0.10",
      "pool_end": "10.200.0.100",
      "reserved": ["10.200.0.1"],
      "members": [
        {"name":"node-a","public_key":"$KEY_A"},
        {"name":"node-b","public_key":"$KEY_B"}$c_member
      ]
    }
  ]
}
EOF
}
write_control_config "$TMP/control.json" 1
write_control_config "$TMP/control-rm.json" 0

write_node_config() {
	file=$1
	name=$2
	mode=$3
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
  "force_relay": true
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
  "relay_wait": "60s"
}
EOF
	fi
}
write_node_config "$TMP/a.json" node-a direct
write_node_config "$TMP/b.json" node-b direct
write_node_config "$TMP/c.json" node-c relay
write_node_config "$TMP/d.json" node-d direct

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
wait_exit() {
	pid=$1
	timeout_s=$2
	i=0
	while kill -0 "$pid" 2>/dev/null && [ "$i" -lt $((timeout_s * 10)) ]; do
		sleep 0.1
		i=$((i + 1))
	done
	if kill -0 "$pid" 2>/dev/null; then
		echo "process $pid did not exit within ${timeout_s}s" >&2
		return 1
	fi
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
	ip netns exec "$ns" "$LTMESHD" --identity "$TMP/$name.identity" --config "$TMP/$name.json" \
		>"$TMP/$label.log" 2>&1 &
	LAST_PID=$!
}

start_control "$TMP/control.json" "$TMP/control1.log"
ip netns exec "$NS_RV" "$LTMESH_SERVER" --identity "$TMP/server.identity" \
	--listen 203.0.113.10:7778 >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
ip netns exec "$NS_RV" "$LTMESH_RELAY" --identity "$TMP/relay.identity" \
	--listen 203.0.113.10:7779 --session-setup-timeout 30s >"$TMP/relay.log" 2>&1 &
RELAY_PID=$!
wait_log "$TMP/server.log" "rendezvous listening" 30
wait_log "$TMP/relay.log" "relay listening" 30

start_node a "$NS_A" a1
A_PID=$LAST_PID
start_node b "$NS_B" b1
B_PID=$LAST_PID
start_node c "$NS_C" c1
C_PID=$LAST_PID
wait_peers "$TMP/a1.log" 2 75
wait_peers "$TMP/b1.log" 2 75
wait_peers "$TMP/c1.log" 2 75

IP_A1=$(lease_ip "$TMP/a1.log")
IP_B1=$(lease_ip "$TMP/b1.log")
IP_C1=$(lease_ip "$TMP/c1.log")
[ "$IP_A1" = "10.200.0.10" ] || { echo "A IP = $IP_A1" >&2; cat "$TMP/a1.log" >&2; exit 1; }
[ "$IP_B1" = "10.200.0.11" ] || { echo "B IP = $IP_B1" >&2; cat "$TMP/b1.log" >&2; exit 1; }
[ "$IP_C1" = "10.200.0.12" ] || { echo "C IP = $IP_C1" >&2; cat "$TMP/c1.log" >&2; exit 1; }
for log in a1 b1 c1; do
	grep -q "control lease network=net-a .*members=3" "$TMP/$log.log" || {
		echo "$log did not synchronize 3 members" >&2
		cat "$TMP/$log.log" >&2
		exit 1
	}
done
grep -q "peer connected name=node-b remote=203.0.113.12:" "$TMP/a1.log" || { echo "A-B was not direct" >&2; cat "$TMP/a1.log" >&2; exit 1; }
grep -q "peer connected name=node-c remote=relay:" "$TMP/a1.log" || { echo "A-C did not use relay" >&2; cat "$TMP/a1.log" >&2; exit 1; }
grep -q "peer connected name=node-c remote=relay:" "$TMP/b1.log" || { echo "B-C did not use relay" >&2; cat "$TMP/b1.log" >&2; exit 1; }
grep -q "peer connected name=node-a remote=relay:" "$TMP/c1.log" || { echo "C-A did not use relay" >&2; cat "$TMP/c1.log" >&2; exit 1; }
grep -q "peer connected name=node-b remote=relay:" "$TMP/c1.log" || { echo "C-B did not use relay" >&2; cat "$TMP/c1.log" >&2; exit 1; }
relay_sessions=$(grep -c "relay session opened" "$TMP/relay.log" || true)
[ "${relay_sessions:-0}" -ge 2 ] || { echo "relay sessions = ${relay_sessions:-0}, want at least 2" >&2; cat "$TMP/relay.log" >&2; exit 1; }
for entry in "$NS_A:$IP_A1:$IP_B1:$IP_C1" "$NS_B:$IP_B1:$IP_A1:$IP_C1" "$NS_C:$IP_C1:$IP_A1:$IP_B1"; do
	ns=${entry%%:*}
	rest=${entry#*:}
	ip_a=${rest%%:*}
	rest=${rest#*:}
	ip_b=${rest%%:*}
	ip_c=${rest#*:}
	ip netns exec "$ns" ip route show dev ltmesh0 | grep -q "$ip_b" || { echo "$ns missing route to $ip_b" >&2; exit 1; }
	ip netns exec "$ns" ip route show dev ltmesh0 | grep -q "$ip_c" || { echo "$ns missing route to $ip_c" >&2; exit 1; }
	: "$ip_a"
done

echo "--- ping phase 1 (A-B direct, A-C/B-C relay) ---"
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_B1"
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 -s 1172 "$IP_B1"
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_C1"
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 -s 1172 "$IP_C1"
ip netns exec "$NS_B" ping -c 4 -i 0.2 -W 2 "$IP_C1"
ip netns exec "$NS_C" ping -c 4 -i 0.2 -W 2 "$IP_A1"

echo "--- stopping B; A-C must remain usable ---"
stop_pid "$B_PID"
B_PID=
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_C1"
ip netns exec "$NS_C" ping -c 4 -i 0.2 -W 2 "$IP_A1"

echo "--- restarting A/B/C; stable virtual IPs must persist within lease TTL ---"
stop_pid "$A_PID"
A_PID=
stop_pid "$C_PID"
C_PID=
start_node a "$NS_A" a2
A_PID=$LAST_PID
start_node b "$NS_B" b2
B_PID=$LAST_PID
start_node c "$NS_C" c2
C_PID=$LAST_PID
wait_peers "$TMP/a2.log" 2 75
wait_peers "$TMP/b2.log" 2 75
wait_peers "$TMP/c2.log" 2 75
IP_A2=$(lease_ip "$TMP/a2.log")
IP_B2=$(lease_ip "$TMP/b2.log")
IP_C2=$(lease_ip "$TMP/c2.log")
[ "$IP_A2" = "$IP_A1" ] && [ "$IP_B2" = "$IP_B1" ] && [ "$IP_C2" = "$IP_C1" ] || {
	echo "client restart changed IPs: A $IP_A1->$IP_A2 B $IP_B1->$IP_B2 C $IP_C1->$IP_C2" >&2
	exit 1
}
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_C1"

echo "--- stopping control service; nodes must exit and clean TUN ---"
stop_pid "$CONTROL_PID"
CONTROL_PID=
wait_exit "$A_PID" 20
wait_exit "$B_PID" 20
wait_exit "$C_PID" 20
A_PID= B_PID= C_PID=
for ns in "$NS_A" "$NS_B" "$NS_C"; do
	if ip netns exec "$ns" ip link show ltmesh0 >/dev/null 2>&1; then
		echo "$ns left ltmesh0 after control connection loss" >&2
		exit 1
	fi
done

echo "--- restarting control service; leases and membership must persist ---"
start_control "$TMP/control.json" "$TMP/control2.log"
start_node a "$NS_A" a3
A_PID=$LAST_PID
start_node b "$NS_B" b3
B_PID=$LAST_PID
start_node c "$NS_C" c3
C_PID=$LAST_PID
wait_peers "$TMP/a3.log" 2 75
wait_peers "$TMP/b3.log" 2 75
wait_peers "$TMP/c3.log" 2 75
IP_A3=$(lease_ip "$TMP/a3.log")
IP_B3=$(lease_ip "$TMP/b3.log")
IP_C3=$(lease_ip "$TMP/c3.log")
[ "$IP_A3" = "$IP_A1" ] && [ "$IP_B3" = "$IP_B1" ] && [ "$IP_C3" = "$IP_C1" ] || {
	echo "control restart changed IPs: A $IP_A3 B $IP_B3 C $IP_C3" >&2
	exit 1
}
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_B1"
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_C1"

echo "--- unauthorized node D must fail before TUN creation ---"
set +e
timeout 20 ip netns exec "$NS_D" "$LTMESHD" --identity "$TMP/d.identity" --config "$TMP/d.json" >"$TMP/d.log" 2>&1
rc=$?
set -e
[ "$rc" -ne 0 ] || { echo "unauthorized node D exited successfully" >&2; cat "$TMP/d.log" >&2; exit 1; }
grep -q "unauthorized_member" "$TMP/d.log" || { echo "D did not report unauthorized_member" >&2; cat "$TMP/d.log" >&2; exit 1; }
if ip netns exec "$NS_D" ip link show ltmesh0 >/dev/null 2>&1; then
	echo "unauthorized node D created ltmesh0" >&2
	exit 1
fi

echo "--- removing C; new C connection must fail and A/B must keep working ---"
stop_pid "$A_PID"
A_PID=
stop_pid "$B_PID"
B_PID=
stop_pid "$C_PID"
C_PID=
stop_pid "$CONTROL_PID"
CONTROL_PID=
start_control "$TMP/control-rm.json" "$TMP/control3.log"
if grep -q "$KEY_C" "$TMP/control-state.json"; then
	echo "removed member C remained in control state" >&2
	cat "$TMP/control-state.json" >&2
	exit 1
fi
start_node a "$NS_A" a4
A_PID=$LAST_PID
start_node b "$NS_B" b4
B_PID=$LAST_PID
wait_peers "$TMP/a4.log" 1 75
wait_peers "$TMP/b4.log" 1 75
IP_A4=$(lease_ip "$TMP/a4.log")
IP_B4=$(lease_ip "$TMP/b4.log")
[ "$IP_A4" = "$IP_A1" ] && [ "$IP_B4" = "$IP_B1" ] || {
	echo "member removal changed remaining IPs: A $IP_A4 B $IP_B4" >&2
	exit 1
}
grep -q "control lease network=net-a .*members=2" "$TMP/a4.log" || { echo "A sync list still has 3 members" >&2; cat "$TMP/a4.log" >&2; exit 1; }
if ip netns exec "$NS_A" ip route show dev ltmesh0 | grep -q "$IP_C1"; then
	echo "A still has removed member C route" >&2
	exit 1
fi
ip netns exec "$NS_A" ping -c 4 -i 0.2 -W 2 "$IP_B1"

set +e
timeout 20 ip netns exec "$NS_C" "$LTMESHD" --identity "$TMP/c.identity" --config "$TMP/c.json" >"$TMP/c4.log" 2>&1
rc=$?
set -e
[ "$rc" -ne 0 ] || { echo "removed member C exited successfully" >&2; cat "$TMP/c4.log" >&2; exit 1; }
grep -q "unauthorized_member" "$TMP/c4.log" || { echo "removed C did not report unauthorized_member" >&2; cat "$TMP/c4.log" >&2; exit 1; }
if ip netns exec "$NS_C" ip link show ltmesh0 >/dev/null 2>&1; then
	echo "removed member C created ltmesh0" >&2
	exit 1
fi

echo "--- final logs ---"
echo "control initial:"; cat "$TMP/control1.log"
echo "control restart:"; cat "$TMP/control2.log"
echo "control after removal:"; cat "$TMP/control3.log"
echo "relay:"; cat "$TMP/relay.log"
echo "node-a phase 1:"; cat "$TMP/a1.log"
echo "node-c phase 1:"; cat "$TMP/c1.log"
echo "node-a after control restart:"; cat "$TMP/a3.log"
echo "node-a after removal:"; cat "$TMP/a4.log"
echo "removed node-c:"; cat "$TMP/c4.log"
