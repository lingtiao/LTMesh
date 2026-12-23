package mesh

import (
	"encoding/binary"
	"net"
	"sync"
	"testing"
	"time"

	"ltmesh/internal/config"
)

var (
	aclLocal = [4]byte{10, 200, 0, 10}
	aclPeerA = [4]byte{10, 200, 0, 11}
	aclPeerC = [4]byte{10, 200, 0, 12}
)

func aclTestPeer(ip [4]byte, key string, name string) *peerState {
	return &peerState{name: name, keyHex: key, ip: ip}
}

func aclTestServices() []config.Service {
	return []config.Service{
		{Name: "web", Protocol: "tcp", Port: 8080, AllowedPeers: []string{"peer-a"}},
		{Name: "web-c", Protocol: "tcp", Port: 8081, AllowedPeers: []string{"peer-c"}},
		{Name: "private", Protocol: "tcp", Port: 7070},
		{Name: "dns", Protocol: "udp", Port: 5353, AllowedPeers: []string{"peer-a", "peer-c"}},
		{Name: "dns-a", Protocol: "udp", Port: 5354, AllowedPeers: []string{"peer-a"}},
	}
}

func aclTestACL() *packetACL {
	return newPacketACL(aclLocal, []*peerState{
		aclTestPeer(aclPeerA, "peer-a", "node-a"),
		aclTestPeer(aclPeerC, "peer-c", "node-c"),
	}, aclTestServices())
}

func aclIPv4Packet(src, dst [4]byte, protocol uint8, transport []byte, flagsFrag uint16) []byte {
	total := 20 + len(transport)
	packet := make([]byte, total)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(total))
	packet[8] = 64
	packet[9] = protocol
	binary.BigEndian.PutUint16(packet[6:8], flagsFrag)
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])
	copy(packet[20:], transport)
	return packet
}

func aclTCP(src, dst [4]byte, srcPort, dstPort uint16, flags uint8) []byte {
	transport := make([]byte, 20)
	binary.BigEndian.PutUint16(transport[0:2], srcPort)
	binary.BigEndian.PutUint16(transport[2:4], dstPort)
	transport[12] = 0x50
	transport[13] = flags
	return aclIPv4Packet(src, dst, aclProtoTCP, transport, 0)
}

func aclUDP(src, dst [4]byte, srcPort, dstPort uint16) []byte {
	transport := make([]byte, 8)
	binary.BigEndian.PutUint16(transport[0:2], srcPort)
	binary.BigEndian.PutUint16(transport[2:4], dstPort)
	binary.BigEndian.PutUint16(transport[4:6], 8)
	return aclIPv4Packet(src, dst, aclProtoUDP, transport, 0)
}

func aclICMP(src, dst [4]byte, icmpType uint8) []byte {
	transport := make([]byte, 8)
	transport[0] = icmpType
	return aclIPv4Packet(src, dst, aclProtoICMP, transport, 0)
}

func TestACLSourceDestinationAndICMP(t *testing.T) {
	acl := aclTestACL()
	peerA := aclTestPeer(aclPeerA, "peer-a", "node-a")

	if ok, drop := acl.allowInbound(peerA, aclICMP(aclPeerA, aclLocal, 8)); !ok {
		t.Fatalf("ICMP echo request dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclICMP(aclPeerA, aclLocal, 0)); !ok {
		t.Fatalf("ICMP echo reply dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclICMP(aclPeerA, aclLocal, 3)); ok || drop.reason != "icmp_type" {
		t.Fatalf("non-echo ICMP = ok=%v drop=%+v, want icmp_type", ok, drop)
	}
	// Spoofed source (packet claims peer A while arriving on peer C's link).
	if ok, drop := acl.allowInbound(aclTestPeer(aclPeerC, "peer-c", "node-c"), aclICMP(aclPeerA, aclLocal, 8)); ok || drop.reason != "source_ip" {
		t.Fatalf("source spoof = ok=%v drop=%+v, want source_ip", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclICMP(aclPeerA, [4]byte{10, 200, 0, 99}, 8)); ok || drop.reason != "destination_ip" {
		t.Fatalf("wrong destination = ok=%v drop=%+v, want destination_ip", ok, drop)
	}
	// Fragment and malformed packets are always dropped.
	fragment := aclIPv4Packet(aclPeerA, aclLocal, aclProtoTCP, make([]byte, 20), 0x2000)
	if ok, drop := acl.allowInbound(peerA, fragment); ok || drop.reason != "fragment" {
		t.Fatalf("fragment = ok=%v drop=%+v, want fragment", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, []byte{0x45, 0, 0}); ok || drop.reason != "malformed" {
		t.Fatalf("malformed = ok=%v drop=%+v, want malformed", ok, drop)
	}
}

func TestACLTCPAuthorizedServicesAndRevocation(t *testing.T) {
	acl := aclTestACL()
	peerA := aclTestPeer(aclPeerA, "peer-a", "node-a")
	peerC := aclTestPeer(aclPeerC, "peer-c", "node-c")

	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40000, 8080, 0x02)); !ok {
		t.Fatalf("authorized TCP SYN dropped: %+v", drop)
	}
	if acl.stateCount() != 1 {
		t.Fatalf("state count = %d, want 1", acl.stateCount())
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40000, 8080, 0x10)); !ok {
		t.Fatalf("authorized established TCP packet dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclTCP(aclPeerC, aclLocal, 40001, 8080, 0x02)); ok || drop.reason != "unauthorized_peer" {
		t.Fatalf("unauthorized peer service access = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40002, 8081, 0x02)); ok || drop.reason != "unauthorized_peer" {
		t.Fatalf("wrong authorized peer port = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40003, 9999, 0x02)); ok || drop.reason != "unpublished_port" {
		t.Fatalf("unpublished TCP port = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40004, 7070, 0x02)); ok || drop.reason != "unauthorized_peer" {
		t.Fatalf("service with empty allowed_peers = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40005, 8080, 0x10)); ok || drop.reason != "no_tcp_state" {
		t.Fatalf("non-SYN without state = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclTCP(aclPeerC, aclLocal, 40006, 8081, 0x02)); !ok {
		t.Fatalf("peer C authorized TCP SYN dropped: %+v", drop)
	}

	// Revoking the peer from the local service ACL invalidates even an
	// established state entry on the next packet.
	acl.mu.Lock()
	delete(acl.services[aclServiceKey{protocol: aclProtoTCP, port: 8080}], "peer-a")
	acl.mu.Unlock()
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 40000, 8080, 0x10)); ok || drop.reason != "unauthorized_peer" {
		t.Fatalf("revoked established TCP packet = ok=%v drop=%+v", ok, drop)
	}
}

func TestACLUDPAuthorizedAndReturnTraffic(t *testing.T) {
	acl := aclTestACL()
	peerA := aclTestPeer(aclPeerA, "peer-a", "node-a")
	peerC := aclTestPeer(aclPeerC, "peer-c", "node-c")

	if ok, drop := acl.allowInbound(peerA, aclUDP(aclPeerA, aclLocal, 50000, 5353)); !ok {
		t.Fatalf("authorized UDP datagram dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclUDP(aclPeerC, aclLocal, 50001, 5353)); !ok {
		t.Fatalf("second authorized UDP datagram dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclUDP(aclPeerC, aclLocal, 50002, 5354)); ok || drop.reason != "unauthorized_peer" {
		t.Fatalf("unauthorized UDP service = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclUDP(aclPeerA, aclLocal, 50003, 9999)); ok || drop.reason != "unpublished_port" {
		t.Fatalf("unpublished UDP port = ok=%v drop=%+v", ok, drop)
	}

	// A locally initiated UDP flow may receive return traffic on its ephemeral
	// local port; without that state the return packet is dropped.
	acl.observeOutbound(aclUDP(aclLocal, aclPeerA, 41000, 5353))
	if ok, drop := acl.allowInbound(peerA, aclUDP(aclPeerA, aclLocal, 5353, 41000)); !ok {
		t.Fatalf("local UDP return dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerC, aclUDP(aclPeerC, aclLocal, 5353, 41000)); ok || drop.reason != "unpublished_port" {
		t.Fatalf("unsolicited UDP return = ok=%v drop=%+v", ok, drop)
	}
}

func TestACLLocalInitiatedTCPReturnTraffic(t *testing.T) {
	acl := aclTestACL()
	peerA := aclTestPeer(aclPeerA, "peer-a", "node-a")

	// Local process connects to peer A's ephemeral service 9999.
	acl.observeOutbound(aclTCP(aclLocal, aclPeerA, 42000, 9999, 0x02))
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 9999, 42000, 0x12)); !ok {
		t.Fatalf("local TCP SYN-ACK return dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 9999, 42000, 0x10)); !ok {
		t.Fatalf("local TCP established return dropped: %+v", drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 9999, 42001, 0x12)); ok || drop.reason != "no_tcp_state" {
		t.Fatalf("unsolicited TCP return = ok=%v drop=%+v", ok, drop)
	}

	// Authorized peer-to-service connection; local response packets refresh
	// the inbound state but do not create an unauthorized blanket state.
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 43000, 8080, 0x02)); !ok {
		t.Fatalf("authorized service SYN dropped: %+v", drop)
	}
	acl.observeOutbound(aclTCP(aclLocal, aclPeerA, 8080, 43000, 0x12))
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 43000, 8080, 0x10)); !ok {
		t.Fatalf("authorized service established packet dropped: %+v", drop)
	}
}

func TestACLStateExpiryLimitAndCleanup(t *testing.T) {
	acl := aclTestACL()
	peerA := aclTestPeer(aclPeerA, "peer-a", "node-a")
	now := time.Unix(1000, 0)
	acl.now = func() time.Time { return now }
	acl.maxStates = 2
	acl.tcpTimeout = time.Second
	acl.udpTimeout = time.Second

	acl.observeOutbound(aclTCP(aclLocal, aclPeerA, 44000, 9000, 0x02))
	acl.observeOutbound(aclTCP(aclLocal, aclPeerA, 44001, 9000, 0x02))
	if acl.stateCount() != 2 {
		t.Fatalf("state count = %d, want 2", acl.stateCount())
	}
	// Table full: a third local state is not created and its return is dropped.
	acl.observeOutbound(aclTCP(aclLocal, aclPeerA, 44002, 9000, 0x02))
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 9000, 44002, 0x12)); ok || drop.reason != "no_tcp_state" {
		t.Fatalf("return with full state table = ok=%v drop=%+v", ok, drop)
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 45000, 8080, 0x02)); ok || drop.reason != "state_limit" {
		t.Fatalf("new service connection with full state table = ok=%v drop=%+v", ok, drop)
	}

	// Expiry removes entries and allows new state.
	now = now.Add(2 * time.Second)
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 44000, 9000, 0x12)); ok || drop.reason != "no_tcp_state" {
		t.Fatalf("expired return = ok=%v drop=%+v", ok, drop)
	}
	acl.cleanup(now)
	if acl.stateCount() != 0 {
		t.Fatalf("state count after cleanup = %d, want 0", acl.stateCount())
	}
	if ok, drop := acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, 45000, 8080, 0x02)); !ok {
		t.Fatalf("new service connection after cleanup dropped: %+v", drop)
	}
}

func TestACLUnpublishedPortEvenIfHostListening(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("host listener unavailable: %v", err)
	}
	defer listener.Close()
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	local := [4]byte{127, 0, 0, 1}
	peerIP := [4]byte{10, 200, 0, 11}
	acl := newPacketACL(local, []*peerState{aclTestPeer(peerIP, "peer-a", "node-a")}, nil)
	if ok, drop := acl.allowInbound(aclTestPeer(peerIP, "peer-a", "node-a"), aclTCP(peerIP, local, 46000, port, 0x02)); ok || drop.reason != "unpublished_port" {
		t.Fatalf("host listener bypassed unpublished-port ACL: ok=%v drop=%+v", ok, drop)
	}
}

func TestACLConcurrentUse(t *testing.T) {
	acl := aclTestACL()
	peerA := aclTestPeer(aclPeerA, "peer-a", "node-a")
	peerC := aclTestPeer(aclPeerC, "peer-c", "node-c")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(offset int) {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				port := uint16(47000 + (j+offset)%100)
				acl.allowInbound(peerA, aclTCP(aclPeerA, aclLocal, port, 8080, 0x02))
				acl.allowInbound(peerC, aclTCP(aclPeerC, aclLocal, port, 8080, 0x02))
				acl.observeOutbound(aclTCP(aclLocal, aclPeerA, port, 9000, 0x02))
				acl.allowInbound(peerA, aclUDP(aclPeerA, aclLocal, port, 5353))
			}
		}(i)
	}
	wg.Wait()
	if acl.stateCount() > acl.maxStates {
		t.Fatalf("state count %d exceeds max %d", acl.stateCount(), acl.maxStates)
	}
}
