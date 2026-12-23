package mesh

import (
	"context"
	"crypto/ed25519"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ltmesh/internal/identity"
	"ltmesh/internal/p2p"
)

type fakeLink struct {
	closed atomic.Int32
}

func (f *fakeLink) SendDatagram([]byte) error { return nil }
func (f *fakeLink) ReceiveDatagram(ctx context.Context) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (f *fakeLink) Close() error       { f.closed.Add(1); return nil }
func (f *fakeLink) RemoteAddr() string { return "fake" }
func (f *fakeLink) LocalKey() string   { return "local" }
func (f *fakeLink) RemoteKey() string  { return "remote" }

func testPeer(name string, ip [4]byte) *peerState {
	return &peerState{
		name:   name,
		ip:     ip,
		sendCh: make(chan []byte, 4),
	}
}

func ipv4Packet(dst string) []byte {
	packet := make([]byte, 20)
	packet[0] = 0x45
	copy(packet[16:20], net.ParseIP(dst).To4())
	return packet
}

func TestNodeDispatchByDestinationAndUnknownDrop(t *testing.T) {
	local := [4]byte{10, 200, 0, 1}
	peerB := testPeer("B", [4]byte{10, 200, 0, 2})
	peerC := testPeer("C", [4]byte{10, 200, 0, 3})
	peerB.setLink(&fakeLink{})
	peerC.setLink(&fakeLink{})
	node := &Node{routes: newRoutingTable(local, []*peerState{peerB, peerC})}

	node.dispatch(ipv4Packet("10.200.0.2"))
	select {
	case <-peerB.sendCh:
	default:
		t.Fatal("packet for B was not queued to B")
	}
	select {
	case <-peerC.sendCh:
		t.Fatal("packet for B was queued to C")
	default:
	}

	node.dispatch(ipv4Packet("10.200.0.3"))
	select {
	case <-peerC.sendCh:
	default:
		t.Fatal("packet for C was not queued to C")
	}
	select {
	case <-peerB.sendCh:
		t.Fatal("packet for C was queued to B")
	default:
	}

	node.dispatch(ipv4Packet("10.200.0.99"))
	if node.unknownDrops.Load() != 1 {
		t.Fatalf("unknown drops = %d, want 1", node.unknownDrops.Load())
	}
	select {
	case <-peerB.sendCh:
		t.Fatal("unknown destination was broadcast to B")
	default:
	}
	select {
	case <-peerC.sendCh:
		t.Fatal("unknown destination was broadcast to C")
	default:
	}

	node.dispatch(ipv4Packet("10.200.0.1"))
	if node.unknownDrops.Load() != 2 {
		t.Fatalf("local destination drops = %d, want 2", node.unknownDrops.Load())
	}
}

func TestPeerEnqueueQueueFullAndFailureIsolation(t *testing.T) {
	peerB := testPeer("B", [4]byte{10, 200, 0, 2})
	peerC := testPeer("C", [4]byte{10, 200, 0, 3})
	peerB.sendCh = make(chan []byte, 1)
	peerC.sendCh = make(chan []byte, 2)
	peerB.setLink(&fakeLink{})
	peerC.setLink(&fakeLink{})

	if !peerB.enqueue([]byte("first")) {
		t.Fatal("first packet was dropped")
	}
	if peerB.enqueue([]byte("second")) {
		t.Fatal("full peer queue accepted a packet")
	}
	if peerB.stats.txDrops.Load() != 1 {
		t.Fatalf("B tx drops = %d, want 1", peerB.stats.txDrops.Load())
	}
	if !peerC.enqueue([]byte("c-packet")) {
		t.Fatal("failure/fullness on B affected C")
	}

	peerB.clearLink(peerB.getLink())
	if peerB.enqueue([]byte("after-clear")) {
		t.Fatal("packet was queued after the link was cleared")
	}
	if !peerC.enqueue([]byte("c-still")) {
		t.Fatal("C stopped accepting packets after B lost its link")
	}
}

func TestPeerSetLinkReplacesAndClosesOld(t *testing.T) {
	peer := testPeer("B", [4]byte{10, 200, 0, 2})
	first := &fakeLink{}
	second := &fakeLink{}
	peer.setLink(first)
	peer.setLink(second)
	if first.closed.Load() != 1 {
		t.Fatalf("old link close count = %d, want 1", first.closed.Load())
	}
	if second.closed.Load() != 0 {
		t.Fatalf("new link was closed prematurely")
	}
	peer.clearLink(first)
	if peer.getLink() != second {
		t.Fatal("clearLink with a stale link cleared the current link")
	}
	peer.closeLink()
	if second.closed.Load() != 1 {
		t.Fatalf("current link close count = %d, want 1", second.closed.Load())
	}
	if peer.getLink() != nil {
		t.Fatal("link remained after closeLink")
	}
}

func TestIPv4DestinationValidation(t *testing.T) {
	if dst, ok := ipv4Destination(ipv4Packet("10.200.0.2")); !ok || dst != [4]byte{10, 200, 0, 2} {
		t.Fatalf("valid IPv4 destination = %v, %v", dst, ok)
	}
	ipv6 := make([]byte, 40)
	ipv6[0] = 0x60
	if _, ok := ipv4Destination(ipv6); ok {
		t.Fatal("IPv6 packet was accepted as IPv4")
	}
	if _, ok := ipv4Destination(make([]byte, 10)); ok {
		t.Fatal("short packet was accepted")
	}
	badIHL := ipv4Packet("10.200.0.2")
	badIHL[0] = 0x44
	if _, ok := ipv4Destination(badIHL); ok {
		t.Fatal("IHL below 20 was accepted")
	}
	options := make([]byte, 24)
	options[0] = 0x46
	copy(options[16:20], net.ParseIP("10.200.0.3").To4())
	if dst, ok := ipv4Destination(options); !ok || dst != [4]byte{10, 200, 0, 3} {
		t.Fatalf("IPv4 options destination = %v, %v", dst, ok)
	}
}

func TestRoutingTableConcurrentLookup(t *testing.T) {
	local := [4]byte{10, 200, 0, 1}
	peerB := testPeer("B", [4]byte{10, 200, 0, 2})
	peerC := testPeer("C", [4]byte{10, 200, 0, 3})
	table := newRoutingTable(local, []*peerState{peerB, peerC})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				if got := table.lookup([4]byte{10, 200, 0, 2}); got != peerB {
					t.Errorf("lookup B = %v", got)
				}
				if got := table.lookup([4]byte{10, 200, 0, 3}); got != peerC {
					t.Errorf("lookup C = %v", got)
				}
				if got := table.lookup([4]byte{10, 200, 0, 99}); got != nil {
					t.Errorf("lookup unknown = %v", got)
				}
				if got := table.lookup(local); got != nil {
					t.Errorf("lookup local = %v", got)
				}
			}
		}()
	}
	wg.Wait()
}

func TestDispatchProbesByPeerKey(t *testing.T) {
	idA, _ := identity.Generate()
	idB, _ := identity.Generate()
	idC, _ := identity.Generate()
	sockA, err := p2p.OpenSocket(p2p.SocketConfig{
		LocalAddr: "127.0.0.1:0",
		Identity:  idA,
		PeerKeys:  []ed25519.PublicKey{idB.Public, idC.Public},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sockA.Close()
	sockB, err := p2p.OpenSocket(p2p.SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idB, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockB.Close()
	sockC, err := p2p.OpenSocket(p2p.SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idC, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockC.Close()

	peerB := &peerState{name: "B", probeCh: make(chan *net.UDPAddr, 8)}
	peerC := &peerState{name: "C", probeCh: make(chan *net.UDPAddr, 8)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	node := &Node{
		ctx:    ctx,
		socket: sockA,
		peerByKey: map[string]*peerState{
			idB.PublicKeyHex(): peerB,
			idC.PublicKeyHex(): peerC,
		},
	}
	go node.dispatchProbes()

	// Initialize A's transport read loop before waiting for inbound probes.
	if err := sockA.SendProbeTo(idB.Public, sockB.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := sockB.SendProbe(sockA.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peerB.probeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("probe from B was not dispatched to peer B")
	}
	if err := sockC.SendProbe(sockA.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peerC.probeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("probe from C was not dispatched to peer C")
	}
}

func TestRoutingTableSetAddsPeer(t *testing.T) {
	local := [4]byte{10, 200, 0, 1}
	table := newRoutingTable(local, nil)
	if table.lookup([4]byte{10, 200, 0, 2}) != nil {
		t.Fatal("empty table returned a peer")
	}
	peer := testPeer("B", [4]byte{10, 200, 0, 2})
	table.set(peer)
	if table.lookup(peer.ip) != peer {
		t.Fatal("set peer was not found")
	}
	table.set(testPeer("local", local))
	if table.lookup(local) != nil {
		t.Fatal("local address was inserted as a peer")
	}
}
