package tunnel

import (
	"context"
	"crypto/ed25519"
	"net"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

func mustIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newTestTransport(t *testing.T) *quic.Transport {
	t.Helper()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	transport := &quic.Transport{Conn: udp}
	t.Cleanup(func() {
		_ = transport.Close()
		_ = udp.Close()
	})
	return transport
}

func TestMultiListenerDispatchesByAuthenticatedPeer(t *testing.T) {
	serverID := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	idD := mustIdentity(t)
	serverTransport := newTestTransport(t)
	listener, err := ListenAnyTransport(serverTransport, MultiConfig{
		Identity:         serverID,
		AllowedPeerKeys:  []ed25519.PublicKey{idB.Public, idC.Public},
		HandshakeTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	addr, err := net.ResolveUDPAddr("udp", listener.Addr())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	transportB := newTestTransport(t)
	transportC := newTestTransport(t)
	type dialResult struct {
		link *Link
		err  error
	}
	bCh := make(chan dialResult, 1)
	cCh := make(chan dialResult, 1)
	go func() {
		link, err := DialTransport(ctx, transportB, addr, Config{Identity: idB, PeerKey: serverID.Public, HandshakeTimeout: 2 * time.Second})
		bCh <- dialResult{link: link, err: err}
	}()
	go func() {
		link, err := DialTransport(ctx, transportC, addr, Config{Identity: idC, PeerKey: serverID.Public, HandshakeTimeout: 2 * time.Second})
		cCh <- dialResult{link: link, err: err}
	}()
	serverLinks := make(map[string]*Link)
	for i := 0; i < 2; i++ {
		link, err := listener.Accept(ctx)
		if err != nil {
			t.Fatal(err)
		}
		serverLinks[link.RemoteKey()] = link
	}
	linkB := serverLinks[idB.PublicKeyHex()]
	linkC := serverLinks[idC.PublicKeyHex()]
	if linkB == nil || linkC == nil {
		t.Fatalf("listener links = %v, want keys for B and C", serverLinks)
	}
	var clientB, clientC *Link
	select {
	case res := <-bCh:
		if res.err != nil {
			t.Fatal(res.err)
		}
		clientB = res.link
	case <-ctx.Done():
		t.Fatal("B dial timed out")
	}
	select {
	case res := <-cCh:
		if res.err != nil {
			t.Fatal(res.err)
		}
		clientC = res.link
	case <-ctx.Done():
		t.Fatal("C dial timed out")
	}
	defer clientB.Close()
	defer clientC.Close()
	defer linkB.Close()
	defer linkC.Close()

	if err := clientB.SendDatagram([]byte("from-b")); err != nil {
		t.Fatal(err)
	}
	if got, err := linkB.ReceiveDatagram(ctx); err != nil || string(got) != "from-b" {
		t.Fatalf("server B receive = %q, %v", got, err)
	}
	if err := clientC.SendDatagram([]byte("from-c")); err != nil {
		t.Fatal(err)
	}
	if got, err := linkC.ReceiveDatagram(ctx); err != nil || string(got) != "from-c" {
		t.Fatalf("server C receive = %q, %v", got, err)
	}
	if err := linkB.SendDatagram([]byte("to-b")); err != nil {
		t.Fatal(err)
	}
	if got, err := clientB.ReceiveDatagram(ctx); err != nil || string(got) != "to-b" {
		t.Fatalf("client B receive = %q, %v", got, err)
	}
	if err := linkC.SendDatagram([]byte("to-c")); err != nil {
		t.Fatal(err)
	}
	if got, err := clientC.ReceiveDatagram(ctx); err != nil || string(got) != "to-c" {
		t.Fatalf("client C receive = %q, %v", got, err)
	}

	transportD := newTestTransport(t)
	linkD, err := DialTransport(ctx, transportD, addr, Config{Identity: idD, PeerKey: serverID.Public, HandshakeTimeout: 2 * time.Second})
	if err == nil {
		_ = linkD.Close()
		t.Fatal("listener accepted an unauthorized peer")
	}
}
