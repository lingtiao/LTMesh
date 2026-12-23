#!/bin/sh
# P2B Linux integration demo: both nodes are behind separate MASQUERADE NATs.
# Direct P2A hole punching fails; both nodes fall back to an authenticated
# relay and establish an end-to-end encrypted TUN link.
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
NS_NAT_B="ltm-nb-$SUFFIX"
NS_NODE_A="ltm-va-$SUFFIX"
NS_NODE_B="ltm-vb-$SUFFIX"
BR="ltmbr$SUFFIX"
V_RV="rvp$SUFFIX"
V_NAT_A="nap$SUFFIX"
V_NAT_B="nbp$SUFFIX"
V_PRIV_A="na1$SUFFIX"
V_PRIV_B="nb1$SUFFIX"
TMP=$(mktemp -d)
SERVER_PID= RELAY_PID= A_PID= B_PID=

cleanup() {
	for pid in "${A_PID:-}" "${B_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && kill "$pid" 2>/dev/null || true
	done
	for pid in "${A_PID:-}" "${B_PID:-}" "${RELAY_PID:-}" "${SERVER_PID:-}"; do
		[ -n "$pid" ] && wait "$pid" 2>/dev/null || true
	done
	ip netns del "$NS_RV" 2>/dev/null || true
	ip netns del "$NS_NAT_A" 2>/dev/null || true
	ip netns del "$NS_NAT_B" 2>/dev/null || true
	ip netns del "$NS_NODE_A" 2>/dev/null || true
	ip netns del "$NS_NODE_B" 2>/dev/null || true
	ip link del "$BR" 2>/dev/null || true
	rm -rf "$TMP"
}
trap cleanup EXIT HUP INT TERM

ip netns add "$NS_RV"
ip netns add "$NS_NAT_A"
ip netns add "$NS_NAT_B"
ip netns add "$NS_NODE_A"
ip netns add "$NS_NODE_B"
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
ip link add "$V_NAT_B" type veth peer name nat0
ip link set nat0 netns "$NS_NAT_B"
ip link set "$V_NAT_B" master "$BR"
ip link set "$V_NAT_B" up
ip link add "$V_PRIV_A" type veth peer name node0
ip link set node0 netns "$NS_NODE_A"
ip link set "$V_PRIV_A" netns "$NS_NAT_A"
ip link add "$V_PRIV_B" type veth peer name node0
ip link set node0 netns "$NS_NODE_B"
ip link set "$V_PRIV_B" netns "$NS_NAT_B"

for ns in "$NS_RV" "$NS_NAT_A" "$NS_NAT_B" "$NS_NODE_A" "$NS_NODE_B"; do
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

ip netns exec "$NS_NAT_B" ip addr add 203.0.113.2/24 dev nat0
ip netns exec "$NS_NAT_B" ip link set nat0 up
ip netns exec "$NS_NAT_B" ip addr add 10.10.2.1/24 dev "$V_PRIV_B"
ip netns exec "$NS_NAT_B" ip link set "$V_PRIV_B" up
ip netns exec "$NS_NAT_B" sysctl -q -w net.ipv4.ip_forward=1
ip netns exec "$NS_NAT_B" iptables -t nat -A POSTROUTING -o nat0 -j MASQUERADE
ip netns exec "$NS_NAT_B" iptables -A FORWARD -i "$V_PRIV_B" -o nat0 -j ACCEPT
ip netns exec "$NS_NAT_B" iptables -A FORWARD -i nat0 -o "$V_PRIV_B" -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
ip netns exec "$NS_NODE_B" ip addr add 10.10.2.2/24 dev node0
ip netns exec "$NS_NODE_B" ip link set node0 up
ip netns exec "$NS_NODE_B" ip route add default via 10.10.2.1

SERVER_KEY=$("$LTMESH_SERVER" --identity "$TMP/server.identity" --print-key)
RELAY_KEY=$("$LTMESH_RELAY" --identity "$TMP/relay.identity" --print-key)
KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
echo "server=$SERVER_KEY"
echo "relay=$RELAY_KEY"
echo "node-a=$KEY_A"
echo "node-b=$KEY_B"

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

ip netns exec "$NS_NODE_A" "$LTMESHD" --identity "$TMP/a.identity" --name node-a \
	--rendezvous 203.0.113.10:7778 --server-key "$SERVER_KEY" \
	--relay 203.0.113.10:7779 --relay-key "$RELAY_KEY" \
	--peer-key "$KEY_B" --udp-listen 0.0.0.0:0 \
	--punch-timeout 3s --relay-wait 15s \
	--tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2 \
	>"$TMP/a.log" 2>&1 &
A_PID=$!
ip netns exec "$NS_NODE_B" "$LTMESHD" --identity "$TMP/b.identity" --name node-b \
	--rendezvous 203.0.113.10:7778 --server-key "$SERVER_KEY" \
	--relay 203.0.113.10:7779 --relay-key "$RELAY_KEY" \
	--peer-key "$KEY_A" --udp-listen 0.0.0.0:0 \
	--punch-timeout 3s --relay-wait 15s \
	--tun ltmesh0 --local-ip 10.200.0.2 --peer-ip 10.200.0.1 \
	>"$TMP/b.log" 2>&1 &
B_PID=$!

for _ in $(seq 1 400); do
	if grep -q "peer connected" "$TMP/a.log" && grep -q "peer connected" "$TMP/b.log"; then
		break
	fi
	if ! kill -0 "$A_PID" 2>/dev/null || ! kill -0 "$B_PID" 2>/dev/null; then
		break
	fi
	sleep 0.1
done
if ! grep -q "peer connected" "$TMP/a.log" || ! grep -q "peer connected" "$TMP/b.log"; then
	echo "nodes did not establish a relay link" >&2
	echo "--- node-a log ---" >&2
	cat "$TMP/a.log" >&2
	echo "--- node-b log ---" >&2
	cat "$TMP/b.log" >&2
	echo "--- relay log ---" >&2
	cat "$TMP/relay.log" >&2
	exit 1
fi

echo "--- ping node-a -> node-b over relay ---"
ip netns exec "$NS_NODE_A" ping -c 2 -W 2 10.200.0.2
ip netns exec "$NS_NODE_A" ping -c 1 -W 2 -s 1172 10.200.0.2
echo "--- ping node-b -> node-a over relay ---"
ip netns exec "$NS_NODE_B" ping -c 2 -W 2 10.200.0.1
echo "--- node-a log ---"
cat "$TMP/a.log"
echo "--- node-b log ---"
cat "$TMP/b.log"
echo "--- relay log ---"
cat "$TMP/relay.log"
