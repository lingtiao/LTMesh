#!/bin/sh
# P0 Linux demo: two isolated network namespaces, two ltmeshd nodes, TUN ping.
# Run as root on Linux with iproute2 and /dev/net/tun.
set -eu
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
ROOT=$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)
LTMESHD=${LTMESHD:-$ROOT/bin/ltmeshd}
[ -x "$LTMESHD" ] || { echo "missing $LTMESHD; run: go build -o bin/ltmeshd ./cmd/ltmeshd" >&2; exit 1; }
[ "$(id -u)" = "0" ] || { echo "run as root" >&2; exit 1; }
command -v ip >/dev/null || { echo "ip command is required" >&2; exit 1; }
TMP=$(mktemp -d)
A_PID= B_PID=
cleanup() {
	[ -n "${A_PID:-}" ] && kill "$A_PID" 2>/dev/null || true
	[ -n "${B_PID:-}" ] && kill "$B_PID" 2>/dev/null || true
	ip netns del ltmesh-a 2>/dev/null || true
	ip netns del ltmesh-b 2>/dev/null || true
	rm -rf "$TMP"
}
trap cleanup EXIT HUP INT TERM

ip netns add ltmesh-a
ip netns add ltmesh-b
ip netns exec ltmesh-a ip link set lo up
ip netns exec ltmesh-b ip link set lo up
ip link add ltmesh-a0 type veth peer name ltmesh-b0
ip link set ltmesh-a0 netns ltmesh-a
ip link set ltmesh-b0 netns ltmesh-b
ip -n ltmesh-a addr add 192.168.210.1/30 dev ltmesh-a0
ip -n ltmesh-b addr add 192.168.210.2/30 dev ltmesh-b0
ip -n ltmesh-a link set ltmesh-a0 up
ip -n ltmesh-b link set ltmesh-b0 up

KEY_A=$("$LTMESHD" --identity "$TMP/a.identity" --print-key)
KEY_B=$("$LTMESHD" --identity "$TMP/b.identity" --print-key)
echo "A=$KEY_A"
echo "B=$KEY_B"

ip netns exec ltmesh-a "$LTMESHD" --identity "$TMP/a.identity" --name node-a \
	--listen 192.168.210.1:7777 --peer-key "$KEY_B" \
	--tun ltmesh0 --local-ip 10.200.0.1 --peer-ip 10.200.0.2 \
	>"$TMP/a.log" 2>&1 &
A_PID=$!
sleep 1
ip netns exec ltmesh-b "$LTMESHD" --identity "$TMP/b.identity" --name node-b \
	--connect 192.168.210.1:7777 --peer-key "$KEY_A" \
	--tun ltmesh0 --local-ip 10.200.0.2 --peer-ip 10.200.0.1 \
	>"$TMP/b.log" 2>&1 &
B_PID=$!

sleep 3
ip netns exec ltmesh-a ping -c 2 -W 2 10.200.0.2
ip netns exec ltmesh-a ping -c 1 -W 2 -s 1172 10.200.0.2
ip netns exec ltmesh-b ping -c 2 -W 2 10.200.0.1
echo "--- node-a log ---"
cat "$TMP/a.log"
echo "--- node-b log ---"
cat "$TMP/b.log"
