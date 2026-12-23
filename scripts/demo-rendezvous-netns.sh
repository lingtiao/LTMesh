#!/bin/sh
# P2A Linux integration demo: self-hosted rendezvous, one node behind a
# MASQUERADE NAT, UDP hole punching, pinned QUIC/TLS direct link, TUN ping.
# Run as root on Linux with iproute2, iptables, /dev/net/tun, and ping.
set -eu
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
LTMESHD=${LTMESHD:-$ROOT/bin/ltmeshd}
LTMESH_SERVER=${LTMESH_SERVER:-$ROOT/bin/ltmesh-server}
[ -x "$LTMESHD" ] || { echo "missing $LTMESHD; build ./cmd/ltmeshd" >&2; exit 1; }
[ -x "$LTMESH_SERVER" ] || { echo "missing $LTMESH_SERVER; build ./cmd/ltmesh-server" >&2; exit 1; }
[ "$(id -u)" = "0" ] || { echo "run as root" >&2; exit 1; }
for cmd in ip iptables ping; do
	command -v "$cmd" >/dev/null || { echo "$cmd is required" >&2; exit 1; }
done
[ -c /dev/net/tun ] || { echo "/dev/net/tun is required" >&2; exit 1; }

SUFFIX=$$
NS_RV="ltm-rv-$SUFFIX"
NS_PUB="ltm-pub-$SUFFIX"
NS_NAT="ltm-nat-$SUFFIX"
NS_NODE="ltm-node-$SUFFIX"
BR="ltmbr$SUFFIX"
V_RV="rvp$SUFFIX"
V_PUB="pubp$SUFFIX"
V_NAT="natp$SUFFIX"
V_NAT_PRIV="nat1$SUFFIX"
TMP=$(mktemp -d)
SERVER_PID= A_PID= B_PID=

cleanup() {
	for pid in "${A_PID:-}" "${B_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	for pid in "${A_PID:-}" "${B_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
	done
	ip netns del "$NS_RV" 2>/dev/null || true
	ip netns del "$NS_PUB" 2>/dev/null || true
	ip netns del "$NS_NAT" 2>/dev/null || true
	ip netns del "$NS_NODE" 2>/dev/null || true
	ip link del "$BR" 2>/dev/null || true
	rm -rf "$TMP"
}
trap cleanup EXIT HUP INT TERM

ip netns add "$NS_RV"
ip netns add "$NS_PUB"
ip netns add "$NS_NAT"
ip netns add "$NS_NODE"
ip link add "$BR" type bridge
ip link set "$BR" up

# Public L2 segment: rendezvous 203.0.113.10, public node 203.0.113.20,
# NAT router public side 203.0.113.1.
ip link add "$V_RV" type veth peer name rv0
ip link set rv0 netns "$NS_RV"
ip link set "$V_RV" master "$BR"
ip link set "$V_RV" up
ip link add "$V_PUB" type veth peer name pub0
ip link set pub0 netns "$NS_PUB"
ip link set "$V_PUB" master "$BR"
ip link set "$V_PUB" up
ip link add "$V_NAT" type veth peer name nat0
ip link set nat0 netns "$NS_NAT"
ip link set "$V_NAT" master "$BR"
ip link set "$V_NAT" up

# Private segment behind the NAT router.
ip link add "$V_NAT_PRIV" type veth peer name node0
ip link set node0 netns "$NS_NODE"
ip link set "$V_NAT_PRIV" netns "$NS_NAT"

for ns in "$NS_RV" "$NS_PUB" "$NS_NAT" "$NS_NODE"; do
	ip netns exec "$ns" ip link set lo up
done
ip netns exec "$NS_RV" ip addr add 203.0.113.10/24 dev rv0
ip netns exec "$NS_RV" ip link set rv0 up
ip netns exec "$NS_PUB" ip addr add 203.0.113.20/24 dev pub0
ip netns exec "$NS_PUB" ip link set pub0 up
ip netns exec "$NS_NAT" ip addr add 203.0.113.1/24 dev nat0
ip netns exec "$NS_NAT" ip link set nat0 up
ip netns exec "$NS_NAT" ip addr add 10.10.0.1/24 dev "$V_NAT_PRIV"
ip netns exec "$NS_NAT" ip link set "$V_NAT_PRIV" up
ip netns exec "$NS_NAT" sysctl -q -w net.ipv4.ip_forward=1
ip netns exec "$NS_NAT" iptables -t nat -A POSTROUTING -o nat0 -j MASQUERADE
ip netns exec "$NS_NAT" iptables -A FORWARD -i "$V_NAT_PRIV" -o nat0 -j ACCEPT
ip netns exec "$NS_NAT" iptables -A FORWARD -i nat0 -o "$V_NAT_PRIV" -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
ip netns exec "$NS_NODE" ip addr add 10.10.0.2/24 dev node0
ip netns exec "$NS_NODE" ip link set node0 up
ip netns exec "$NS_NODE" ip route add default via 10.10.0.1

SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
echo "server=$SERVER_KEY"
echo "node-a=$KEY_A"
echo "node-b=$KEY_B"

ip netns exec "$NS_RV" "$LTMESH_SERVER" --identity "$TMP/server.identity" \
	--listen 203.0.113.10:7778 >"$TMP/server.log" 2>&1 &
SERVER_PID=$!
for _ in $(seq 1 50); do
	grep -q "rendezvous listening" "$TMP/server.log" && break
	sleep 0.1
done
grep -q "rendezvous listening" "$TMP/server.log" || { echo "rendezvous server did not start" >&2; cat "$TMP/server.log" >&2; exit 1; }

ip netns exec "$NS_PUB" "$LTMESHD" --identity "$TMP/a.identity" --name node-a \
	--rendezvous 203.0.113.10:7778 --server-key "$SERVER_KEY" \
	--peer-key "$KEY_B" --udp-listen 0.0.0.0:0 \
	--tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2 \
	>"$TMP/a.log" 2>&1 &
A_PID=$!
ip netns exec "$NS_NODE" "$LTMESHD" --identity "$TMP/b.identity" --name node-b \
	--rendezvous 203.0.113.10:7778 --server-key "$SERVER_KEY" \
	--peer-key "$KEY_A" --udp-listen 0.0.0.0:0 \
	--tun ltmesh0 --local-ip 10.200.0.2 --peer-ip 10.200.0.1 \
	>"$TMP/b.log" 2>&1 &
B_PID=$!

for _ in $(seq 1 300); do
	if grep -q "peer connected" "$TMP/a.log" && grep -q "peer connected" "$TMP/b.log"; then
		break
	fi
	if ! kill -0 "$A_PID" 2>/dev/null || ! kill -0 "$B_PID" 2>/dev/null; then
		break
	fi
	sleep 0.1
done
if ! grep -q "peer connected" "$TMP/a.log" || ! grep -q "peer connected" "$TMP/b.log"; then
	echo "nodes did not establish a direct link" >&2
	echo "--- node-a log ---" >&2
	cat "$TMP/a.log" >&2
	echo "--- node-b log ---" >&2
	cat "$TMP/b.log" >&2
	exit 1
fi

echo "--- ping public -> NAT node ---"
ip netns exec "$NS_PUB" ping -c 2 -W 2 10.200.0.2
ip netns exec "$NS_PUB" ping -c 1 -W 2 -s 1172 10.200.0.2
echo "--- ping NAT node -> public ---"
ip netns exec "$NS_NODE" ping -c 2 -W 2 10.200.0.1
echo "--- node-a log ---"
cat "$TMP/a.log"
echo "--- node-b log ---"
cat "$TMP/b.log"
echo "--- server log ---"
cat "$TMP/server.log"
