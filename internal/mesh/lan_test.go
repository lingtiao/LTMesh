package mesh

import (
	"encoding/binary"
	"testing"

	"ltmesh/internal/config"
)

func aclLANPeer(ip [4]byte, key, name string, routes ...string) *peerState {
	return &peerState{
		name:   name,
		keyHex: key,
		ip:     ip,
		cfg:    config.Peer{Name: name, LANRoutes: routes},
	}
}

func aclICMPEcho(src, dst [4]byte, typ uint8, id, seq uint16) []byte {
	transport := make([]byte, 8)
	transport[0] = typ
	binary.BigEndian.PutUint16(transport[4:6], id)
	binary.BigEndian.PutUint16(transport[6:8], seq)
	return aclIPv4Packet(src, dst, aclProtoICMP, transport, 0)
}

func TestACLGatewayLANAuthorization(t *testing.T) {
	local := [4]byte{10, 200, 0, 11}
	peerA := aclLANPeer([4]byte{10, 200, 0, 10}, "peer-a", "node-a")
	peerC := aclLANPeer([4]byte{10, 200, 0, 12}, "peer-c", "node-c")
	acl := newPacketACL(local, []*peerState{peerA, peerC}, nil,
		config.LANRoute{Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{"peer-a"}, Masquerade: true},
		config.LANRoute{Name: "office-nested", CIDR: "192.168.2.128/25", AllowedPeers: []string{"peer-c"}},
	)

	if ok, drop := acl.allowInbound(peerA, aclTCP([4]byte{10, 200, 0, 10}, [4]byte{192, 168, 2, 50}, 40000, 80, 0x02)); !ok {
		t.Fatalf("authorized LAN TCP dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclUDP([4]byte{10, 200, 0, 10}, [4]byte{192, 168, 2, 50}, 40001, 53)); !ok {
		t.Fatalf("authorized LAN UDP dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclICMPEcho([4]byte{10, 200, 0, 10}, [4]byte{192, 168, 2, 50}, 8, 1, 1)); !ok {
		t.Fatalf("authorized LAN ICMP echo dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclICMPEcho([4]byte{10, 200, 0, 12}, [4]byte{192, 168, 2, 50}, 8, 1, 1)); ok || drop.reason != "lan_unauthorized_peer" {
		t.Fatalf("unauthorized LAN peer = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP([4]byte{10, 200, 0, 10}, [4]byte{192, 168, 3, 1}, 40002, 80, 0x02)); ok || drop.reason != "destination_ip" {
		t.Fatalf("unpublished LAN destination = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP([4]byte{10, 200, 0, 10}, local, 40003, 8080, 0x02)); ok || drop.reason != "unpublished_port" {
		t.Fatalf("unpublished local service = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclICMPEcho([4]byte{10, 200, 0, 10}, [4]byte{192, 168, 2, 50}, 3, 0, 0)); ok || drop.reason != "icmp_type" {
		t.Fatalf("non-echo ICMP to LAN = ok=%v drop=%+v", ok, drop)
	}
	// Nested same-gateway route union: C is authorized for the /25 only.
	if ok, drop := acl.allowInbound(peerC, aclTCP([4]byte{10, 200, 0, 12}, [4]byte{192, 168, 2, 200}, 40004, 80, 0x02)); !ok {
		t.Fatalf("nested LAN route for C dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclTCP([4]byte{10, 200, 0, 12}, [4]byte{192, 168, 2, 10}, 40005, 80, 0x02)); ok || drop.reason != "lan_unauthorized_peer" {
		t.Fatalf("nested LAN route outside C's authorization = ok=%v drop=%+v", ok, drop)
	}
	// Spoofed source on C's link claiming A's virtual IP is still rejected.
	if ok, drop := acl.allowInbound(peerC, aclTCP([4]byte{10, 200, 0, 10}, [4]byte{192, 168, 2, 50}, 40006, 80, 0x02)); ok || drop.reason != "source_ip" {
		t.Fatalf("spoofed LAN source = ok=%v drop=%+v", ok, drop)
	}
}

func TestACLClientLANReturnTraffic(t *testing.T) {
	local := [4]byte{10, 200, 0, 10}
	peerB := aclLANPeer([4]byte{10, 200, 0, 11}, "peer-b", "node-b", "192.168.2.0/24")
	peerC := aclLANPeer([4]byte{10, 200, 0, 12}, "peer-c", "node-c", "192.168.3.0/24")
	services := []config.Service{{
		Name: "web", Protocol: "tcp", Port: 8080, AllowedPeers: []string{"peer-b"},
	}}
	acl := newPacketACL(local, []*peerState{peerB, peerC}, services)

	lanHost := [4]byte{192, 168, 2, 50}
	if ok, drop := acl.allowInbound(peerB, aclTCP(lanHost, local, 443, 40000, 0x12)); ok || drop.reason != "no_outbound_state" {
		t.Fatalf("unsolicited LAN TCP return = ok=%v drop=%+v", ok, drop)
	}
	acl.observeOutbound(aclTCP(local, lanHost, 40000, 443, 0x02), peerB)
	if ok, drop := acl.allowInbound(peerB, aclTCP(lanHost, local, 443, 40000, 0x12)); !ok {
		t.Fatalf("LAN TCP return dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerB, aclTCP(lanHost, local, 443, 40000, 0x10)); !ok {
		t.Fatalf("LAN TCP established return dropped: %+v", drop)
	}
	// A gateway virtual-IP return with matching outbound flow is also allowed.
	if ok, drop := acl.allowInbound(peerB, aclTCP(peerB.ip, local, 443, 40000, 0x12)); !ok {
		t.Fatalf("gateway virtual-IP TCP return dropped: %+v", drop)
	}
	// A different LAN source does not match the exact outbound flow.
	if ok, drop := acl.allowInbound(peerB, aclTCP([4]byte{192, 168, 2, 51}, local, 443, 40000, 0x12)); ok || drop.reason != "no_outbound_state" {
		t.Fatalf("different LAN source return = ok=%v drop=%+v", ok, drop)
	}
	// A LAN source on the wrong gateway link is rejected as a source mismatch.
	if ok, drop := acl.allowInbound(peerC, aclTCP(lanHost, local, 443, 40000, 0x12)); ok || drop.reason != "source_ip" {
		t.Fatalf("cross-gateway LAN return = ok=%v drop=%+v", ok, drop)
	}

	acl.observeOutbound(aclUDP(local, lanHost, 40001, 5353), peerB)
	if ok, drop := acl.allowInbound(peerB, aclUDP(lanHost, local, 5353, 40001)); !ok {
		t.Fatalf("LAN UDP return dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerB, aclUDP(peerB.ip, local, 5353, 40001)); !ok {
		t.Fatalf("gateway UDP return dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerB, aclUDP(lanHost, local, 5353, 40002)); ok || drop.reason != "no_outbound_state" {
		t.Fatalf("unsolicited LAN UDP return = ok=%v drop=%+v", ok, drop)
	}

	acl.observeOutbound(aclICMPEcho(local, lanHost, 8, 7, 9), peerB)
	if ok, drop := acl.allowInbound(peerB, aclICMPEcho(lanHost, local, 0, 7, 9)); !ok {
		t.Fatalf("LAN ICMP echo reply dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerB, aclICMPEcho(lanHost, local, 0, 7, 10)); ok || drop.reason != "no_outbound_state" {
		t.Fatalf("wrong-sequence LAN ICMP reply = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerB, aclICMPEcho(lanHost, local, 0, 8, 1)); ok || drop.reason != "no_outbound_state" {
		t.Fatalf("unsolicited LAN ICMP reply = ok=%v drop=%+v", ok, drop)
	}
	// Existing gateway-virtual-IP ICMP reply behavior remains.
	if ok, drop := acl.allowInbound(peerB, aclICMPEcho(peerB.ip, local, 0, 99, 1)); !ok {
		t.Fatalf("gateway ICMP echo reply dropped: %+v", drop)
	}

	// LAN sources must not bypass the P3C published-service ACL.
	if ok, drop := acl.allowInbound(peerB, aclTCP(peerB.ip, local, 50000, 8080, 0x02)); !ok {
		t.Fatalf("authorized service SYN dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerB, aclTCP(lanHost, local, 50001, 8080, 0x02)); ok || drop.reason != "no_outbound_state" {
		t.Fatalf("LAN source bypassed service ACL = ok=%v drop=%+v", ok, drop)
	}
}

func TestRoutingTableLongestPrefixAndAmbiguity(t *testing.T) {
	local := [4]byte{10, 200, 0, 10}
	peerB := aclLANPeer([4]byte{10, 200, 0, 11}, "peer-b", "node-b", "10.30.0.0/16")
	peerC := aclLANPeer([4]byte{10, 200, 0, 12}, "peer-c", "node-c", "10.30.1.0/24")
	table := newRoutingTable(local, []*peerState{peerB, peerC})
	if got := table.lookup([4]byte{10, 30, 1, 5}); got != peerC {
		t.Fatalf("longest /24 match = %v, want peer C", got)
	}
	if got := table.lookup([4]byte{10, 30, 2, 5}); got != peerB {
		t.Fatalf("broader /16 match = %v, want peer B", got)
	}
	if got := table.lookup([4]byte{10, 30, 1, 5}); got == nil {
		t.Fatal("missing longest prefix route")
	}
	if got := table.lookup([4]byte{10, 31, 0, 1}); got != nil {
		t.Fatalf("unknown destination matched %v", got)
	}

	ambiguousB := aclLANPeer([4]byte{10, 200, 0, 21}, "peer-b2", "node-b2", "10.40.0.0/24")
	ambiguousC := aclLANPeer([4]byte{10, 200, 0, 22}, "peer-c2", "node-c2", "10.40.0.0/24")
	ambiguous := newRoutingTable(local, []*peerState{ambiguousB, ambiguousC})
	if got := ambiguous.lookup([4]byte{10, 40, 0, 5}); got != nil {
		t.Fatalf("ambiguous equal-prefix route silently selected %v", got)
	}

	// set() also installs LAN prefixes for dynamically added peers.
	table2 := newRoutingTable(local, nil)
	table2.set(peerB)
	if got := table2.lookup([4]byte{10, 30, 9, 9}); got != peerB {
		t.Fatalf("large-prefix route after set = %v", got)
	}
}
