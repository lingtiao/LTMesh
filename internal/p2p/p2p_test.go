package p2p

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"testing"
	"time"

	"ltmesh/internal/identity"
	"ltmesh/internal/tunnel"
)

func mustIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestProbeRoundTripAndRejection(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	now := time.Now()
	packet, err := encodeProbe(idA, idB.Public, probeTypeRequest, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(packet) != probePacketSize {
		t.Fatalf("probe length = %d, want %d", len(packet), probePacketSize)
	}
	if !isProbePacket(packet) {
		t.Fatal("encoded probe was not recognized")
	}
	p, err := decodeProbe(packet, idB.Public, idA.Public, now)
	if err != nil {
		t.Fatal(err)
	}
	if p.Type != probeTypeRequest || !bytes.Equal(p.Sender, idA.Public) || !bytes.Equal(p.Recipient, idB.Public) {
		t.Fatalf("decoded probe = %+v", p)
	}
	if _, err := decodeProbe(packet, idA.Public, idA.Public, now); err == nil {
		t.Fatal("probe with the wrong recipient was accepted")
	}
	if _, err := decodeProbe(packet, idB.Public, idB.Public, now); err == nil {
		t.Fatal("probe with the wrong sender was accepted")
	}
	if _, err := decodeProbe(packet, idB.Public, idA.Public, now.Add(2*probeTimestampSkew)); err == nil {
		t.Fatal("expired probe was accepted")
	}
	tampered := append([]byte(nil), packet...)
	tampered[len(tampered)-1] ^= 0xff
	if _, err := decodeProbe(tampered, idB.Public, idA.Public, now); err == nil {
		t.Fatal("probe with a bad signature was accepted")
	}
	if _, err := decodeProbe([]byte("not a probe"), idB.Public, idA.Public, now); !errors.Is(err, errNotProbe) {
		t.Fatalf("unknown packet error = %v, want errNotProbe", err)
	}
	shortMagic := append(append([]byte(nil), probeMagic[:]...), 1, 2)
	if _, err := decodeProbe(shortMagic, idB.Public, idA.Public, now); !errors.Is(err, errInvalidProbe) {
		t.Fatalf("short magic packet error = %v, want errInvalidProbe", err)
	}
	idC := mustIdentity(t)
	if _, err := decodeProbeAllowed(packet, idB.Public, []ed25519.PublicKey{idA.Public, idC.Public}, now); err != nil {
		t.Fatalf("probe from an allowed sender was rejected: %v", err)
	}
	if _, err := decodeProbeAllowed(packet, idB.Public, []ed25519.PublicKey{idC.Public}, now); err == nil {
		t.Fatal("probe from a sender outside the allow-list was accepted")
	}
}

func TestSelectCandidates(t *testing.T) {
	candidates, err := SelectCandidates("203.0.113.1:4000", "0.0.0.0:4001", "ipv4")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Source != "observed" {
		t.Fatalf("wildcard listen candidates = %+v", candidates)
	}

	candidates, err = SelectCandidates("203.0.113.1:4000", "192.168.1.2:4001", "ipv4")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 || candidates[0].Source != "observed" || candidates[1].Source != "listen" {
		t.Fatalf("ordered candidates = %+v", candidates)
	}

	candidates, err = SelectCandidates("[2001:db8::1]:4000", "192.168.1.2:4001", "ipv6")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 || candidates[0].Source != "listen" || candidates[1].Source != "observed" {
		t.Fatalf("IPv4 preference candidates = %+v", candidates)
	}

	candidates, err = SelectCandidates("[::ffff:203.0.113.1]:4000", "203.0.113.1:4000", "ipv4-mapped-ipv6")
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Source != "observed" || candidates[0].Addr.IP.To4() == nil {
		t.Fatalf("mapped/dedup candidates = %+v", candidates)
	}

	if _, err := SelectCandidates("", "0.0.0.0:4001", ""); err == nil {
		t.Fatal("no usable candidates was accepted")
	}
	if _, err := SelectCandidates("not-an-address", "", ""); err == nil {
		t.Fatal("invalid observed address was accepted")
	}
	if _, err := SelectCandidates("203.0.113.1:4000", "", "ipv6"); err == nil {
		t.Fatal("observed family mismatch was accepted")
	}
}

func TestSelectInitiator(t *testing.T) {
	a := ed25519.PublicKey(bytes.Repeat([]byte{1}, ed25519.PublicKeySize))
	b := ed25519.PublicKey(bytes.Repeat([]byte{2}, ed25519.PublicKeySize))
	initiator, err := selectInitiator(a, b)
	if err != nil || !initiator {
		t.Fatalf("selectInitiator(a,b) = (%v, %v), want (true, nil)", initiator, err)
	}
	initiator, err = selectInitiator(b, a)
	if err != nil || initiator {
		t.Fatalf("selectInitiator(b,a) = (%v, %v), want (false, nil)", initiator, err)
	}
	if _, err := selectInitiator(a, a); err == nil {
		t.Fatal("identical keys selected an initiator")
	}
	if _, err := selectInitiator(a[:31], b); err == nil {
		t.Fatal("short key selected an initiator")
	}
}

type directResult struct {
	link *tunnel.Link
	err  error
}

func TestDirectLoopback(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	sockA, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idA, PeerKey: idB.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockA.Close()
	sockB, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idB, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockB.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	opts := DirectOptions{
		PunchTimeout:     8 * time.Second,
		ProbeInterval:    50 * time.Millisecond,
		DialTimeout:      time.Second,
		HandshakeTimeout: 2 * time.Second,
		PunchDelay:       50 * time.Millisecond,
		RetryInterval:    100 * time.Millisecond,
		Logf:             t.Logf,
	}
	linkA, linkB := runDirectPair(t, ctx, sockA, idA, []Candidate{{Addr: sockB.LocalAddr(), Source: "listen"}}, sockB, idB, []Candidate{{Addr: sockA.LocalAddr(), Source: "listen"}}, opts)
	defer linkA.Close()
	defer linkB.Close()

	if err := linkA.SendDatagram([]byte("a-to-b")); err != nil {
		t.Fatal(err)
	}
	got, err := linkB.ReceiveDatagram(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a-to-b" {
		t.Fatalf("datagram = %q, want a-to-b", got)
	}
	if err := linkB.SendDatagram([]byte("b-to-a")); err != nil {
		t.Fatal(err)
	}
	got, err = linkA.ReceiveDatagram(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "b-to-a" {
		t.Fatalf("datagram = %q, want b-to-a", got)
	}
}

func runDirectPair(t *testing.T, ctx context.Context, sockA *Socket, idA *identity.Identity, candA []Candidate, sockB *Socket, idB *identity.Identity, candB []Candidate, opts DirectOptions) (*tunnel.Link, *tunnel.Link) {
	t.Helper()
	initiatorA, err := selectInitiator(idA.Public, idB.Public)
	if err != nil {
		t.Fatal(err)
	}
	if initiatorA {
		linkA, linkB := runInitiatorResponder(t, ctx, sockA, idA, candA, sockB, idB, candB, opts)
		return linkA, linkB
	}
	linkB, linkA := runInitiatorResponder(t, ctx, sockB, idB, candB, sockA, idA, candA, opts)
	return linkA, linkB
}

func runInitiatorResponder(t *testing.T, ctx context.Context, initSock *Socket, initID *identity.Identity, initCands []Candidate, respSock *Socket, respID *identity.Identity, respCands []Candidate, opts DirectOptions) (*tunnel.Link, *tunnel.Link) {
	t.Helper()
	ready := make(chan struct{})
	respOpts := opts
	respOpts.OnListening = func() { close(ready) }
	respCh := make(chan directResult, 1)
	go func() {
		link, err := Direct(ctx, respSock, respID, initID.Public, respCands, respOpts)
		respCh <- directResult{link: link, err: err}
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("responder did not start listening")
	}
	initLink, err := Direct(ctx, initSock, initID, respID.Public, initCands, opts)
	if err != nil {
		t.Fatalf("initiator Direct: %v", err)
	}
	select {
	case res := <-respCh:
		if res.err != nil {
			t.Fatalf("responder Direct: %v", res.err)
		}
		return initLink, res.link
	case <-time.After(5 * time.Second):
		t.Fatal("responder Direct did not finish")
		return nil, nil
	}
}

func TestDuplicateDirectConnectionRejected(t *testing.T) {
	var initID, respID *identity.Identity
	for i := 0; i < 100; i++ {
		a := mustIdentity(t)
		b := mustIdentity(t)
		if bytes.Compare(a.Public, b.Public) < 0 {
			initID, respID = a, b
			break
		}
	}
	if initID == nil {
		t.Fatal("could not generate an initiator/responder key pair")
	}
	respSock, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: respID, PeerKey: initID.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer respSock.Close()
	initSock1, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: initID, PeerKey: respID.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer initSock1.Close()
	initSock2, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: initID, PeerKey: respID.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer initSock2.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := DirectOptions{
		PunchTimeout:     2 * time.Second,
		ProbeInterval:    50 * time.Millisecond,
		DialTimeout:      300 * time.Millisecond,
		HandshakeTimeout: 500 * time.Millisecond,
		PunchDelay:       20 * time.Millisecond,
		RetryInterval:    100 * time.Millisecond,
	}
	ready := make(chan struct{})
	respOpts := opts
	respOpts.OnListening = func() { close(ready) }
	respCh := make(chan directResult, 1)
	go func() {
		link, err := Direct(ctx, respSock, respID, initID.Public, []Candidate{{Addr: initSock1.LocalAddr(), Source: "listen"}}, respOpts)
		respCh <- directResult{link: link, err: err}
	}()
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("responder did not start listening")
	}
	link1, err := Direct(ctx, initSock1, initID, respID.Public, []Candidate{{Addr: respSock.LocalAddr(), Source: "listen"}}, opts)
	if err != nil {
		t.Fatalf("first initiator Direct: %v", err)
	}
	defer link1.Close()
	select {
	case res := <-respCh:
		if res.err != nil {
			t.Fatalf("responder Direct: %v", res.err)
		}
		defer res.link.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("responder Direct did not finish")
	}

	link2, err := Direct(ctx, initSock2, initID, respID.Public, []Candidate{{Addr: respSock.LocalAddr(), Source: "listen"}}, DirectOptions{
		PunchTimeout:     800 * time.Millisecond,
		ProbeInterval:    50 * time.Millisecond,
		DialTimeout:      200 * time.Millisecond,
		HandshakeTimeout: 200 * time.Millisecond,
		PunchDelay:       -1,
		RetryInterval:    100 * time.Millisecond,
	})
	if err == nil {
		_ = link2.Close()
		t.Fatal("a second direct connection was accepted after the listener closed")
	}
	if !errors.Is(err, ErrDirectConnectionFailed) {
		t.Fatalf("second Direct error = %v, want ErrDirectConnectionFailed", err)
	}
}

func TestDirectFailure(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	sock, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idA, PeerKey: idB.Public})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	link, err := Direct(ctx, sock, idA, idB.Public, []Candidate{{
		Addr:   &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 1},
		Source: "listen",
	}}, DirectOptions{
		PunchTimeout:     500 * time.Millisecond,
		ProbeInterval:    50 * time.Millisecond,
		DialTimeout:      200 * time.Millisecond,
		HandshakeTimeout: 200 * time.Millisecond,
		PunchDelay:       -1,
		RetryInterval:    50 * time.Millisecond,
	})
	if err == nil {
		_ = link.Close()
		t.Fatal("Direct succeeded without a peer")
	}
	if !errors.Is(err, ErrDirectConnectionFailed) {
		t.Fatalf("Direct error = %v, want ErrDirectConnectionFailed", err)
	}
	if err := sock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sock.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPeerDirectUsesReflexiveCandidate(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	if bytes.Compare(idA.Public, idB.Public) > 0 {
		idA, idB = idB, idA
	}
	sockA, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idA, PeerKey: idB.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockA.Close()
	sockB, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idB, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockB.Close()
	listener, err := tunnel.ListenAnyTransport(sockB.Transport(), tunnel.MultiConfig{
		Identity:         idB,
		AllowedPeerKeys:  []ed25519.PublicKey{idA.Public},
		HandshakeTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	listenerAddr, err := net.ResolveUDPAddr("udp", listener.Addr())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type acceptResult struct {
		link *tunnel.Link
		err  error
	}
	accepted := make(chan acceptResult, 1)
	go func() {
		link, err := listener.Accept(ctx)
		accepted <- acceptResult{link: link, err: err}
	}()
	probeCh := make(chan *net.UDPAddr, 1)
	probeCh <- listenerAddr
	linkA, err := PeerDirect(ctx, sockA, idA, idB.Public, []Candidate{{
		Addr:   &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 1},
		Source: "listen",
	}}, PeerDirectOptions{
		DirectOptions: DirectOptions{
			PunchTimeout:     3 * time.Second,
			ProbeInterval:    20 * time.Millisecond,
			DialTimeout:      200 * time.Millisecond,
			HandshakeTimeout: time.Second,
			PunchDelay:       -1,
			RetryInterval:    50 * time.Millisecond,
			Logf:             t.Logf,
		},
		ProbeEvents: probeCh,
	})
	if err != nil {
		t.Fatalf("PeerDirect did not use the reflexive candidate: %v", err)
	}
	defer linkA.Close()
	select {
	case res := <-accepted:
		if res.err != nil {
			t.Fatal(res.err)
		}
		defer res.link.Close()
	case <-ctx.Done():
		t.Fatal("responder did not accept the reflexive direct connection")
	}
}

func TestMultiPeerProbeAllowList(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	idD := mustIdentity(t)
	sockA, err := OpenSocket(SocketConfig{
		LocalAddr: "127.0.0.1:0",
		Identity:  idA,
		PeerKeys:  []ed25519.PublicKey{idB.Public, idC.Public},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sockA.Close()
	sockB, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idB, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockB.Close()
	sockC, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idC, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockC.Close()
	sockD, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idD, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockD.Close()

	waitEvent := func(want ed25519.PublicKey) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case event := <-sockA.PeerProbeEvents():
				if event.Addr == nil {
					continue
				}
				if bytes.Equal(event.PeerKey, idD.Public) {
					t.Fatalf("unauthorized probe from %x was accepted", event.PeerKey)
				}
				if bytes.Equal(event.PeerKey, want) {
					return
				}
				// A duplicate event from the other allowed peer is harmless.
			case <-deadline:
				t.Fatalf("timed out waiting for probe from %x", want)
			}
		}
	}
	// Initialize A's quic.Transport read loop before expecting an inbound
	// probe. The first transport write starts the socket read loop.
	if err := sockA.SendProbeTo(idB.Public, sockB.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := sockB.SendProbe(sockA.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	waitEvent(idB.Public)
	if err := sockC.SendProbe(sockA.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	waitEvent(idC.Public)
	if err := sockD.SendProbe(sockA.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(200 * time.Millisecond)
drain:
	for {
		select {
		case event := <-sockA.PeerProbeEvents():
			if bytes.Equal(event.PeerKey, idD.Public) {
				t.Fatalf("unauthorized probe from %x was accepted", event.PeerKey)
			}
		case <-deadline:
			break drain
		}
	}

	if err := sockA.SendProbe(sockB.LocalAddr()); err == nil {
		t.Fatal("legacy SendProbe succeeded on a multi-peer socket")
	}
	if err := sockA.SendProbeTo(idD.Public, sockD.LocalAddr()); err == nil {
		t.Fatal("SendProbeTo accepted an unauthorized peer")
	}
	if err := sockA.SendProbeTo(idB.Public, sockB.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	waitEvent(idB.Public)
	if err := sockA.SendProbeTo(idC.Public, sockC.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	waitEvent(idC.Public)
}

func TestSocketProbeExchange(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	sockA, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idA, PeerKey: idB.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockA.Close()
	sockB, err := OpenSocket(SocketConfig{LocalAddr: "127.0.0.1:0", Identity: idB, PeerKey: idA.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer sockB.Close()

	// The first send initializes A's transport read loop; B's transport is not
	// reading yet, so that first probe may be dropped. B's probe then reaches A,
	// which replies, and both sides observe an authenticated probe event.
	if err := sockA.SendProbe(sockB.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	if err := sockB.SendProbe(sockA.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	waitEvent := func(ch <-chan *net.UDPAddr) *net.UDPAddr {
		t.Helper()
		select {
		case addr := <-ch:
			return addr
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for probe event")
			return nil
		}
	}
	fromB := waitEvent(sockA.ProbeEvents())
	fromA := waitEvent(sockB.ProbeEvents())
	if fromB == nil || fromB.Port != sockB.LocalAddr().Port {
		t.Fatalf("A observed probe from %v, want port %d", fromB, sockB.LocalAddr().Port)
	}
	if fromA == nil || fromA.Port != sockA.LocalAddr().Port {
		t.Fatalf("B observed probe from %v, want port %d", fromA, sockA.LocalAddr().Port)
	}
}

func TestDemuxInterceptsProbes(t *testing.T) {
	connA, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer connA.Close()
	connB, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer connB.Close()

	probeCh := make(chan probeDatagram, 1)
	demux := &demuxPacketConn{conn: connA, probeCh: probeCh}
	type readResult struct {
		n    int
		addr net.Addr
		err  error
	}
	readCh := make(chan readResult, 1)
	go func() {
		buf := make([]byte, 2048)
		n, addr, err := demux.ReadFrom(buf)
		readCh <- readResult{n: n, addr: addr, err: err}
	}()

	probe := append(append([]byte(nil), probeMagic[:]...), 1, 2, 3)
	if _, err := connB.WriteToUDP(probe, connA.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	select {
	case datagram := <-probeCh:
		if !bytes.Equal(datagram.data, probe) {
			t.Fatalf("probe data = %x, want %x", datagram.data, probe)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe was not intercepted")
	}
	select {
	case res := <-readCh:
		t.Fatalf("ReadFrom returned a probe: %+v", res)
	default:
	}

	if _, err := connB.WriteToUDP([]byte("hello"), connA.LocalAddr().(*net.UDPAddr)); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-readCh:
		if res.err != nil || res.n != 5 {
			t.Fatalf("ReadFrom = (%d, %v), want (5, nil)", res.n, res.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("non-probe packet was not passed through")
	}
}
