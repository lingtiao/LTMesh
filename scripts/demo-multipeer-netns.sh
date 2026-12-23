#!/bin/sh
# P3A Linux integration: one node (A) connects to B and C simultaneously.
# B is public; A and C are behind separate MASQUERADE NATs. A-B uses direct
# P2P. A-C uses per-peer force_relay so the relay assertion is deterministic.
# A-C must remain usable when B is stopped.
set -eu
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
LTMESHD=${LTMESHD:-$ROOT/bin/ltmeshd}
LTMESH_SERVER=${LTMESH_SERVER:-$ROOT/bin/ltmesh-server}
LTMESH_RELAY=${LTMESH_RELAY:-$ROOT/bin/ltmesh-relay}
[ -x "$LTMESHD" ] || { echo "missing $LTMESHD; build ./cmd/ltmeshd" >&2; exit 1; }
[ -x "$LTMESH_SERVER" ] || { echo "missing $LTMESH_SERVER; build ./cmd/ltmesh-server" >&2; exit 1; }
[ -x "$LTMESH_RELAY" ] || { echo "missing $LTMESH_RELAY; build ./cmd/ltmesh-relay" >&2; exit 1; }
[ "$(id -u)" = "0" ] || { echo "run as root" >&2; exit 1; }
for cmd in ip iptables ping; do
	command -v "$cmd" >/dev/null || { echo "$cmd is required" >&2; exit 1; }
done
[ -c /dev/net/tun ] || { echo "/dev/net/tun is required" >&2; exit 1; }

SUFFIX=$$
NS_RV="ltm-rv-$SUFFIX"
NS_NAT_A="ltm-na-$SUFFIX"
NS_NAT_C="ltm-nc-$SUFFIX"
NS_NODE_A="ltm-va-$SUFFIX"
NS_NODE_B="ltm-vb-$SUFFIX"
NS_NODE_C="ltm-vc-$SUFFIX"
BR="ltmbr$SUFFIX"
V_RV="rvp$SUFFIX"
V_NAT_A="nap$SUFFIX"
V_NAT_C="ncp$SUFFIX"
V_B="bp$SUFFIX"
V_PRIV_A="na1$SUFFIX"
V_PRIV_C="nc1$SUFFIX"
TMP=$(mktemp -d)
SERVER_PID= RELAY_PID= A_PID= B_PID= C_PID=

cleanup() {
	for pid in "${A_PID:-}" "${B_PID:-}" "${C_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	for pid in "${A_PID:-}" "${B_PID:-}" "${C_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
	done
	ip netns del "$NS_RV" 2>/dev/null || true
	ip netns del "$NS_NAT_A" 2>/dev/null || true
	ip netns del "$NS_NAT_C" 2>/dev/null || true
	ip netns del "$NS_NODE_A" 2>/dev/null || true
	ip netns del "$NS_NODE_B" 2>/dev/null || true
	ip netns del "$NS_NODE_C" 2>/dev/null || true
	ip link del "$BR" 2>/dev/null || true
	rm -rf "$TMP"
}
trap cleanup EXIT HUP INT TERM

for ns in "$NS_RV" "$NS_NAT_A" "$NS_NAT_C" "$NS_NODE_A" "$NS_NODE_B" "$NS_NODE_C"; do
	ip netns add "$ns"
done
ip link add "$BR" type bridge
ip link set "$BR" up
ip link add "$V_RV" type veth peer name rv0
ip link set rv0 netns "$NS_RV"
ip link set "$V_RV" master "$BR"
ip link set "$V_RV" up
ip link add "$V_NAT_A" type veth peer name nat0
ip link set nat0 netns "$NS_NAT_A"
ip link set "$V_NAT_A" master "$BR"
ip link set "$V_NAT_A" up
ip link add "$V_NAT_C" type veth peer name nat0
ip link set nat0 netns "$NS_NAT_C"
ip link set "$V_NAT_C" master "$BR"
ip link set "$V_NAT_C" up
ip link add "$V_B" type veth peer name b0
ip link set b0 netns "$NS_NODE_B"
ip link set "$V_B" master "$BR"
ip link set "$V_B" up
ip link add "$V_PRIV_A" type veth peer name node0
ip link set node0 netns "$NS_NODE_A"
ip link set "$V_PRIV_A" netns "$NS_NAT_A"
ip link add "$V_PRIV_C" type veth peer name node0
ip link set node0 netns "$NS_NODE_C"
ip link set "$V_PRIV_C" netns "$NS_NAT_C"

for ns in "$NS_RV" "$NS_NAT_A" "$NS_NAT_C" "$NS_NODE_A" "$NS_NODE_B" "$NS_NODE_C"; do
	ip netns exec "$ns" ip link set lo up
done
ip netns exec "$NS_RV" ip addr add 203.0.113.10/24 dev rv0
ip netns exec "$NS_RV" ip link set rv0 up

ip netns exec "$NS_NAT_A" ip addr add 203.0.113.1/24 dev nat0
ip netns exec "$NS_NAT_A" ip link set nat0 up
ip netns exec "$NS_NAT_A" ip addr add 10.10.1.1/24 dev "$V_PRIV_A"
ip netns exec "$NS_NAT_A" ip link set "$V_PRIV_A" up
ip netns exec "$NS_NAT_A" sysctl -q -w net.ipv4.ip_forward=1
ip netns exec "$NS_NAT_A" iptables -t nat -A POSTROUTING -o nat0 -j MASQUERADE
ip netns exec "$NS_NAT_A" iptables -A FORWARD -i "$V_PRIV_A" -o nat0 -j ACCEPT
ip netns exec "$NS_NAT_A" iptables -A FORWARD -i nat0 -o "$V_PRIV_A" -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
ip netns exec "$NS_NODE_A" ip addr add 10.10.1.2/24 dev node0
ip netns exec "$NS_NODE_A" ip link set node0 up
ip netns exec "$NS_NODE_A" ip route add default via 10.10.1.1

ip netns exec "$NS_NAT_C" ip addr add 203.0.113.2/24 dev nat0
ip netns exec "$NS_NAT_C" ip link set nat0 up
ip netns exec "$NS_NAT_C" ip addr add 10.10.2.1/24 dev "$V_PRIV_C"
ip netns exec "$NS_NAT_C" ip link set "$V_PRIV_C" up
ip netns exec "$NS_NAT_C" sysctl -q -w net.ipv4.ip_forward=1
ip netns exec "$NS_NAT_C" iptables -t nat -A POSTROUTING -o nat0 -j MASQUERADE
ip netns exec "$NS_NAT_C" iptables -A FORWARD -i "$V_PRIV_C" -o nat0 -j ACCEPT
ip netns exec "$NS_NAT_C" iptables -A FORWARD -i nat0 -o "$V_PRIV_C" -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
ip netns exec "$NS_NODE_C" ip addr add 10.10.2.2/24 dev node0
ip netns exec "$NS_NODE_C" ip link set node0 up
ip netns exec "$NS_NODE_C" ip route add default via 10.10.2.1

ip netns exec "$NS_NODE_B" ip addr add 203.0.113.20/24 dev b0
ip netns exec "$NS_NODE_B" ip link set b0 up

SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
RELAY_KEY=$("$LTMESH_RELAY" --identity "$TMP/relay.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
KEY_C=$("$LTMESHD" --identity "$TMP/c.identity" --print-key)
echo "server=$SERVER_KEY"
echo "relay=$RELAY_KEY"
echo "node-a=$KEY_A"
echo "node-b=$KEY_B"
echo "node-c=$KEY_C"

cat >"$TMP/a.json" <<EOF
{
  "name": "node-a",
  "virtual_ip": "10.200.0.1",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "$SERVER_KEY",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "rendezvous_wait": "20s",
  "punch_timeout": "8s",
  "relay_wait": "20s",
  "peers": [
    {"name":"node-b","public_key":"$KEY_B","virtual_ip":"10.200.0.2"},
    {"name":"node-c","public_key":"$KEY_C","virtual_ip":"10.200.0.3","force_relay":true}
  ]
}
EOF
cat >"$TMP/b.json" <<EOF
{
  "name": "node-b",
  "virtual_ip": "10.200.0.2",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "$SERVER_KEY",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "rendezvous_wait": "20s",
  "punch_timeout": "8s",
  "relay_wait": "20s",
  "peers": [
    {"name":"node-a","public_key":"$KEY_A","virtual_ip":"10.200.0.1"},
    {"name":"node-c","public_key":"$KEY_C","virtual_ip":"10.200.0.3"}
  ]
}
EOF
cat >"$TMP/c.json" <<EOF
{
  "name": "node-c",
  "virtual_ip": "10.200.0.3",
  "tun": "ltmesh0",
  "mtu": 1200,
  "udp_listen": "0.0.0.0:0",
  "rendezvous": "203.0.113.10:7778",
  "server_key": "$SERVER_KEY",
  "relay": "203.0.113.10:7779",
  "relay_key": "$RELAY_KEY",
  "rendezvous_wait": "20s",
  "punch_timeout": "8s",
  "relay_wait": "20s",
  "peers": [
    {"name":"node-a","public_key":"$KEY_A","virtual_ip":"10.200.0.1","force_relay":true},
    {"name":"node-b","public_key":"$KEY_B","virtual_ip":"10.200.0.2"}
  ]
}
EOF

ip netns exec "$NS_RV" "$LTMESH_SERVER" --identity "$TMP/server.identity" \
	--listen 203.0.113.10:7778 >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
ip netns exec "$NS_RV" "$LTMESH_RELAY" --identity "$TMP/relay.identity" \
	--listen 203.0.113.10:7779 >"$TMP/relay.log" 2>&1 &
RELAY_PID=$!
for _ in $(seq 1 50); do
	grep -q "rendezvous listening" "$TMP/server.log" && grep -q "relay listening" "$TMP/relay.log" && break
	sleep 0.1
done
grep -q "rendezvous listening" "$TMP/server.log" || { echo "rendezvous server did not start" >&2; cat "$TMP/server.log" >&2; exit 1; }
grep -q "relay listening" "$TMP/relay.log" || { echo "relay server did not start" >&2; cat "$TMP/relay.log" >&2; exit 1; }

ip netns exec "$NS_NODE_A" "$LTMESHD" --identity "$TMP/a.identity" --config "$TMP/a.json" >"$TMP/a.log" 2>&1 &
A_PID=$!
ip netns exec "$NS_NODE_B" "$LTMESHD" --identity "$TMP/b.identity" --config "$TMP/b.json" >"$TMP/b.log" 2>&1 &
B_PID=$!
ip netns exec "$NS_NODE_C" "$LTMESHD" --identity "$TMP/c.identity" --config "$TMP/c.json" >"$TMP/c.log" 2>&1 &
C_PID=$!

for _ in $(seq 1 900); do
	a=$(grep -c "peer connected" "$TMP/a.log" || true)
	b=$(grep -c "peer connected" "$TMP/b.log" || true)
	c=$(grep -c "peer connected" "$TMP/c.log" || true)
	if [ "$a" -ge 2 ] && [ "$b" -ge 2 ] && [ "$c" -ge 2 ]; then
		break
	fi
	if ! kill -0 "$A_PID" 2>/dev/null || ! kill -0 "$B_PID" 2>/dev/null || ! kill -0 "$C_PID" 2>/dev/null; then
		break
	fi
	sleep 0.1
done
if [ "$(grep -c "peer connected" "$TMP/a.log" || true)" -lt 2 ] ||
   [ "$(grep -c "peer connected" "$TMP/b.log" || true)" -lt 2 ] ||
   [ "$(grep -c "peer connected" "$TMP/c.log" || true)" -lt 2 ]; then
	echo "nodes did not establish all peer links" >&2
	for f in a b c; do
		echo "--- node-$f log ---" >&2
		cat "$TMP/$f.log" >&2
	done
	echo "--- relay log ---" >&2
	cat "$TMP/relay.log" >&2
	exit 1
fi

grep -q "peer connected name=node-b remote=203.0.113.20:" "$TMP/a.log" || {
	echo "A-B did not use the direct path" >&2
	cat "$TMP/a.log" >&2
	exit 1
}
grep -q "peer connected name=node-c remote=relay:" "$TMP/a.log" || {
	echo "A-C did not use force_relay" >&2
	cat "$TMP/a.log" >&2
	exit 1
}

echo "--- routes ---"
for ns in "$NS_NODE_A" "$NS_NODE_B" "$NS_NODE_C"; do
	echo "$ns:"
	ip netns exec "$ns" ip route show dev ltmesh0
done

echo "--- ping A -> B (direct) ---"
ip netns exec "$NS_NODE_A" ping -c 4 -i 0.2 -W 2 10.200.0.2
ip netns exec "$NS_NODE_A" ping -c 4 -i 0.2 -W 2 -s 1172 10.200.0.2
echo "--- ping A -> C (forced relay) ---"
ip netns exec "$NS_NODE_A" ping -c 4 -i 0.2 -W 2 10.200.0.3
ip netns exec "$NS_NODE_A" ping -c 4 -i 0.2 -W 2 -s 1172 10.200.0.3
echo "--- ping B -> C (direct) ---"
ip netns exec "$NS_NODE_B" ping -c 4 -i 0.2 -W 2 10.200.0.3
echo "--- ping C -> A (relay) ---"
ip netns exec "$NS_NODE_C" ping -c 4 -i 0.2 -W 2 10.200.0.1
grep -q "relay session opened" "$TMP/relay.log" || { echo "relay was not used for A-C" >&2; cat "$TMP/relay.log" >&2; exit 1; }

echo "--- stopping B; A-C must remain usable ---"
kill "$B_PID" 2>/dev/null || true
wait "$B_PID" 2>/dev/null || true
B_PID=
sleep 1
if ip netns exec "$NS_NODE_B" ip link show ltmesh0 2>/dev/null; then
	echo "node-b TUN was not cleaned up" >&2
	exit 1
fi
ip netns exec "$NS_NODE_A" ping -c 4 -i 0.2 -W 2 10.200.0.3
ip netns exec "$NS_NODE_C" ping -c 4 -i 0.2 -W 2 10.200.0.1

echo "--- node-a log ---"
cat "$TMP/a.log"
echo "--- node-b log ---"
cat "$TMP/b.log"
echo "--- node-c log ---"
cat "$TMP/c.log"
echo "--- relay log ---"
cat "$TMP/relay.log"
