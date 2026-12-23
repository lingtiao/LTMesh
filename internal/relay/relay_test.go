package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/e2e"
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

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func newTestTransport(t *testing.T) *quic.Transport {
	t.Helper()
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	transport := &quic.Transport{Conn: udpConn}
	t.Cleanup(func() {
		_ = transport.Close()
		_ = udpConn.Close()
	})
	return transport
}

func newTestServer(t *testing.T, cfg Config) *Server {
	t.Helper()
	if cfg.Identity == nil {
		cfg.Identity = mustIdentity(t)
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:0"
	}
	srv, err := Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func newTestClient(t *testing.T, srv *Server, id *identity.Identity, peerKey []byte) (*Client, *quic.Transport) {
	t.Helper()
	transport := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	client, err := Dial(ctx, transport, addr, id, srv.cfg.Identity.Public, peerKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, transport
}

func waitFor(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("condition was not met before timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func serverSessionCount(srv *Server) int {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return len(srv.sessions)
}

func serverRegistrationCount(srv *Server) int {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	return len(srv.regs)
}

func relayErrorCode(err error) string {
	var relayErr *Error
	if errors.As(err, &relayErr) {
		return relayErr.Code
	}
	return ""
}

func openPair(t *testing.T, ctx context.Context, a, b *Client) (*Session, *Session) {
	t.Helper()
	type result struct {
		sess *Session
		err  error
	}
	bCh := make(chan result, 1)
	go func() {
		sess, err := b.AcceptSession(ctx)
		bCh <- result{sess: sess, err: err}
	}()
	aSess, err := a.OpenSession(ctx, b.identity.Public)
	if err != nil {
		t.Fatalf("open relay session: %v", err)
	}
	var bSess *Session
	select {
	case res := <-bCh:
		if res.err != nil {
			t.Fatalf("accept relay session: %v", res.err)
		}
		bSess = res.sess
	case <-ctx.Done():
		t.Fatal("accept relay session timed out")
	}
	errCh := make(chan error, 2)
	go func() { errCh <- aSess.Handshake(ctx) }()
	go func() { errCh <- bSess.Handshake(ctx) }()
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("E2E handshake: %v", err)
		}
	}
	return aSess, bSess
}

func TestManyRelayControlStreamsDoNotExhaust(t *testing.T) {
	srv := newTestServer(t, Config{RateLimit: 1000, RateBurst: 1000})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	client, _ := newTestClient(t, srv, idA, idB.Public)
	ctx := testContext(t)
	if _, err := client.Register(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 64; i++ {
		_, err := client.OpenSession(ctx, idB.Public)
		if code := relayErrorCode(err); code != ErrorPeerNotRegistered {
			t.Fatalf("open session %d error = %v (code %q), want %q", i, err, code, ErrorPeerNotRegistered)
		}
	}
}

func TestRegisterAndSessionData(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)

	pubA, err := clientA.Register(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pubA != idA.PublicKeyHex() {
		t.Fatalf("registered public key = %s, want %s", pubA, idA.PublicKeyHex())
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	if aSess.ID() != bSess.ID() {
		t.Fatalf("session IDs differ: %s vs %s", aSess.ID(), bSess.ID())
	}
	if !aSess.Initiator() || bSess.Initiator() {
		t.Fatal("initiator flags are wrong")
	}
	if !bytes.Equal(aSess.PeerKey(), idB.Public) || !bytes.Equal(bSess.PeerKey(), idA.Public) {
		t.Fatal("session peer keys are wrong")
	}

	packet := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef, 's', 'e', 'c', 'r', 'e', 't'}
	if err := aSess.SendPacket(packet); err != nil {
		t.Fatal(err)
	}
	got, err := bSess.ReceivePacket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, packet) {
		t.Fatalf("packet = %x, want %x", got, packet)
	}
	if err := bSess.SendPacket([]byte("reply")); err != nil {
		t.Fatal(err)
	}
	reply, err := aSess.ReceivePacket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "reply" {
		t.Fatalf("reply = %q", reply)
	}

	if err := aSess.Close(); err != nil {
		t.Fatal(err)
	}
	if err := bSess.Close(); err != nil {
		t.Fatal(err)
	}
	if err := clientA.Close(); err != nil {
		t.Fatal(err)
	}
	if err := clientB.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool {
		return serverSessionCount(srv) == 0 && serverRegistrationCount(srv) == 0
	})
}

func TestRelayForwardsOnlyOpaqueFrames(t *testing.T) {
	var mu sync.Mutex
	var frames []Frame
	srv := newTestServer(t, Config{OnFrame: func(frame Frame) {
		mu.Lock()
		frames = append(frames, Frame{
			Version:   frame.Version,
			Type:      frame.Type,
			SessionID: frame.SessionID,
			Sequence:  frame.Sequence,
			Payload:   append([]byte(nil), frame.Payload...),
		})
		mu.Unlock()
	}})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	packet := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef, 's', 'e', 'c', 'r', 'e', 't'}
	if err := aSess.SendPacket(packet); err != nil {
		t.Fatal(err)
	}
	if _, err := bSess.ReceivePacket(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, frame := range frames {
			if frame.Type == FrameTypeData {
				return true
			}
		}
		return false
	})
	mu.Lock()
	defer mu.Unlock()
	for _, frame := range frames {
		if bytes.Contains(frame.Payload, packet) {
			t.Fatal("relay observed the plaintext IP packet")
		}
	}
}

func TestOversizedPlaintextDoesNotCloseSession(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	if err := aSess.SendPacket(make([]byte, e2e.MaxPlaintext+1)); err == nil {
		t.Fatal("oversized plaintext was accepted")
	}
	if err := aSess.SendPacket([]byte("still alive")); err != nil {
		t.Fatalf("session closed after a local oversized packet: %v", err)
	}
	got, err := bSess.ReceivePacket(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "still alive" {
		t.Fatalf("plaintext = %q", got)
	}
}

func TestRelaySessionClosesOnE2EFailure(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	bad := make([]byte, 14+16)
	bad[0] = e2e.Version
	bad[1] = 4
	bad[13] = 16
	if _, err := aSess.e2e.Open(bad); err == nil {
		t.Fatal("corrupt E2E frame was accepted")
	}
	if err := aSess.SendPacket([]byte("x")); err == nil {
		t.Fatal("send succeeded after the E2E state failed")
	}
	if _, err := bSess.ReceivePacket(ctx); err == nil {
		t.Fatal("peer did not observe relay session closure after E2E failure")
	}
}

func TestMultiSessionOneRelayConnection(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	ctx := testContext(t)

	transportA := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	clientA, err := DialWithPeers(ctx, transportA, addr, idA, srv.cfg.Identity.Public, []ed25519.PublicKey{idB.Public, idC.Public})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientA.Close() })
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	clientC, _ := newTestClient(t, srv, idC, idA.Public)
	for _, client := range []*Client{clientA, clientB, clientC} {
		if _, err := client.Register(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count := serverRegistrationCount(srv); count != 3 {
		t.Fatalf("registrations = %d, want 3", count)
	}

	aSessB, bSess := openPair(t, ctx, clientA, clientB)
	aSessC, cSess := openPair(t, ctx, clientA, clientC)
	if !bytes.Equal(aSessB.PeerKey(), idB.Public) || !bytes.Equal(aSessC.PeerKey(), idC.Public) {
		t.Fatal("session peer key mapping is wrong")
	}
	if count := serverRegistrationCount(srv); count != 3 {
		t.Fatalf("registrations after sessions = %d, want 3", count)
	}

	if err := aSessB.SendPacket([]byte("to-b")); err != nil {
		t.Fatal(err)
	}
	if got, err := bSess.ReceivePacket(ctx); err != nil || string(got) != "to-b" {
		t.Fatalf("B receive = %q, %v", got, err)
	}
	if err := aSessC.SendPacket([]byte("to-c")); err != nil {
		t.Fatal(err)
	}
	if got, err := cSess.ReceivePacket(ctx); err != nil || string(got) != "to-c" {
		t.Fatalf("C receive = %q, %v", got, err)
	}
	if err := bSess.SendPacket([]byte("from-b")); err != nil {
		t.Fatal(err)
	}
	if err := cSess.SendPacket([]byte("from-c")); err != nil {
		t.Fatal(err)
	}
	if got, err := aSessB.ReceivePacket(ctx); err != nil || string(got) != "from-b" {
		t.Fatalf("A receive from B = %q, %v", got, err)
	}
	if got, err := aSessC.ReceivePacket(ctx); err != nil || string(got) != "from-c" {
		t.Fatalf("A receive from C = %q, %v", got, err)
	}

	// Closing one session must not affect the other.
	if err := aSessB.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := bSess.ReceivePacket(ctx); err == nil {
		t.Fatal("B did not observe session closure")
	}
	if err := aSessC.SendPacket([]byte("c-still")); err != nil {
		t.Fatal(err)
	}
	if got, err := cSess.ReceivePacket(ctx); err != nil || string(got) != "c-still" {
		t.Fatalf("C receive after B close = %q, %v", got, err)
	}
	if err := cSess.SendPacket([]byte("a-still")); err != nil {
		t.Fatal(err)
	}
	if got, err := aSessC.ReceivePacket(ctx); err != nil || string(got) != "a-still" {
		t.Fatalf("A receive after B close = %q, %v", got, err)
	}
	waitFor(t, 2*time.Second, func() bool { return serverSessionCount(srv) == 1 })
}

func TestConcurrentMultiSessionOpen(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	ctx := testContext(t)
	transportA := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	clientA, err := DialWithPeers(ctx, transportA, addr, idA, srv.cfg.Identity.Public, []ed25519.PublicKey{idB.Public, idC.Public})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientA.Close() })
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	clientC, _ := newTestClient(t, srv, idC, idA.Public)
	for _, client := range []*Client{clientA, clientB, clientC} {
		if _, err := client.Register(ctx); err != nil {
			t.Fatal(err)
		}
	}

	type openResult struct {
		sess *Session
		err  error
	}
	bCh := make(chan openResult, 1)
	cCh := make(chan openResult, 1)
	go func() {
		sess, err := clientB.AcceptSession(ctx)
		bCh <- openResult{sess: sess, err: err}
	}()
	go func() {
		sess, err := clientC.AcceptSession(ctx)
		cCh <- openResult{sess: sess, err: err}
	}()
	aBCh := make(chan openResult, 1)
	aCCh := make(chan openResult, 1)
	go func() {
		sess, err := clientA.OpenSession(ctx, idB.Public)
		aBCh <- openResult{sess: sess, err: err}
	}()
	go func() {
		sess, err := clientA.OpenSession(ctx, idC.Public)
		aCCh <- openResult{sess: sess, err: err}
	}()
	collect := func(ch chan openResult) *Session {
		select {
		case res := <-ch:
			if res.err != nil {
				t.Fatalf("session open/accept: %v", res.err)
			}
			return res.sess
		case <-ctx.Done():
			t.Fatal("session open/accept timed out")
			return nil
		}
	}
	aSessB := collect(aBCh)
	aSessC := collect(aCCh)
	bSess := collect(bCh)
	cSess := collect(cCh)
	handshakeErr := make(chan error, 4)
	for _, sess := range []*Session{aSessB, aSessC, bSess, cSess} {
		go func(sess *Session) { handshakeErr <- sess.Handshake(ctx) }(sess)
	}
	for i := 0; i < 4; i++ {
		if err := <-handshakeErr; err != nil {
			t.Fatalf("E2E handshake: %v", err)
		}
	}
	if err := aSessB.SendPacket([]byte("to-b")); err != nil {
		t.Fatal(err)
	}
	if got, err := bSess.ReceivePacket(ctx); err != nil || string(got) != "to-b" {
		t.Fatalf("B receive = %q, %v", got, err)
	}
	if err := aSessC.SendPacket([]byte("to-c")); err != nil {
		t.Fatal(err)
	}
	if got, err := cSess.ReceivePacket(ctx); err != nil || string(got) != "to-c" {
		t.Fatalf("C receive = %q, %v", got, err)
	}
}

func TestRelayClientRejectsUnauthorizedPeer(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	ctx := testContext(t)
	transportA := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	clientA, err := DialWithPeers(ctx, transportA, addr, idA, srv.cfg.Identity.Public, []ed25519.PublicKey{idB.Public})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientA.Close() })
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	clientC, _ := newTestClient(t, srv, idC, idA.Public)
	for _, client := range []*Client{clientA, clientB, clientC} {
		if _, err := client.Register(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := clientA.OpenSession(ctx, idC.Public); err == nil {
		t.Fatal("client opened a relay session to an unauthorized peer")
	}
}

func TestWrongServerKeyRejected(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	wrong := mustIdentity(t)
	transport := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	client, err := Dial(ctx, transport, addr, idA, wrong.Public, idB.Public)
	if err == nil {
		_ = client.Close()
		t.Fatal("client accepted the wrong relay server key")
	}
}

func TestUnauthenticatedClientRejected(t *testing.T) {
	srv := newTestServer(t, Config{})
	ctx := testContext(t)
	tlsConf := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		NextProtos:         []string{ALPN},
	}
	conn, err := quic.DialAddr(ctx, srv.Addr(), tlsConf, &quic.Config{})
	if err == nil {
		assertRelayRejected(t, conn)
	}
}

func TestNonSelfSignedClientCertificateRejected(t *testing.T) {
	srv := newTestServer(t, Config{})
	subject := mustIdentity(t)
	signer := mustIdentity(t)
	badCert := nonSelfSignedClientCert(t, subject, signer)
	ctx := testContext(t)
	tlsConf := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		NextProtos:         []string{ALPN},
		Certificates:       []tls.Certificate{badCert},
	}
	conn, err := quic.DialAddr(ctx, srv.Addr(), tlsConf, &quic.Config{})
	if err == nil {
		assertRelayRejected(t, conn)
	}
}

func assertRelayRejected(t *testing.T, conn *quic.Conn) {
	t.Helper()
	defer conn.CloseWithError(0, "test done")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(2 * time.Second))
	if err := WriteControl(stream, ControlMessage{Version: Version, Type: TypeRegister}); err != nil {
		return
	}
	if resp, err := ReadControl(stream); err == nil {
		t.Fatalf("relay accepted an unauthenticated client: %+v", resp)
	}
}

func nonSelfSignedClientCert(t *testing.T, subject, signer *identity.Identity) tls.Certificate {
	t.Helper()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, subject.Public, signer.Private)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: subject.Private}
}

func TestUnregisteredTargetRejected(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	_ = clientB
	if _, err := clientA.OpenSession(ctx, idB.Public); err == nil {
		t.Fatal("session to an unregistered target was accepted")
	} else if code := relayErrorCode(err); code != ErrorPeerNotRegistered {
		t.Fatalf("unregistered target error code = %q, want %q", code, ErrorPeerNotRegistered)
	}
}

func TestWrongPeerKeyRejected(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idC.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.OpenSession(ctx, idB.Public); err == nil {
		t.Fatal("session with the wrong peer key was accepted")
	} else if code := relayErrorCode(err); code != ErrorSessionRejected {
		t.Fatalf("wrong peer key error code = %q, want %q", code, ErrorSessionRejected)
	}
}

func TestSessionCloseNotification(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	if err := aSess.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := bSess.ReceivePacket(ctx); err == nil {
		t.Fatal("peer did not observe relay session closure")
	}
}

func TestServerClose(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := aSess.ReceivePacket(ctx); err == nil {
		t.Fatal("session remained usable after relay server close")
	}
	select {
	case <-bSess.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("B session was not closed after relay server close")
	}
	if err := bSess.SendPacket([]byte("after close")); err == nil {
		t.Fatal("send succeeded after relay server close")
	}
}

func TestFramingAndValidation(t *testing.T) {
	var buf bytes.Buffer
	msg := ControlMessage{Version: Version, Type: TypeRegistered, Authenticated: true, OK: true, PublicKey: "abc"}
	if err := WriteControl(&buf, msg); err != nil {
		t.Fatal(err)
	}
	got, err := ReadControl(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if got != msg {
		t.Fatalf("control roundtrip = %+v, want %+v", got, msg)
	}

	buf.Reset()
	if err := WriteControl(&buf, ControlMessage{Version: Version, Type: TypeError, Error: string(make([]byte, MaxControlMessageSize))}); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("oversized control error = %v, want ErrMessageTooLarge", err)
	}
	buf.Reset()
	buf.Write([]byte{0, 0, 0, 0})
	if _, err := ReadControl(&buf); !errors.Is(err, ErrBadMessage) {
		t.Fatalf("zero-length control error = %v, want ErrBadMessage", err)
	}

	sessionID := [SessionIDSize]byte{1, 2, 3}
	frame := Frame{Version: Version, Type: FrameTypeData, SessionID: sessionID, Sequence: 7, Payload: []byte("payload")}
	buf.Reset()
	if err := WriteFrame(&buf, frame); err != nil {
		t.Fatal(err)
	}
	gotFrame, err := ReadFrame(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if gotFrame.Version != frame.Version || gotFrame.Type != frame.Type || gotFrame.SessionID != frame.SessionID ||
		gotFrame.Sequence != frame.Sequence || !bytes.Equal(gotFrame.Payload, frame.Payload) {
		t.Fatalf("frame roundtrip = %+v, want %+v", gotFrame, frame)
	}
	buf.Reset()
	if err := WriteFrame(&buf, Frame{Version: Version, Type: FrameTypeData, Payload: make([]byte, MaxFrameSize)}); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized frame error = %v, want ErrFrameTooLarge", err)
	}
	buf.Reset()
	buf.Write([]byte{0, 0, 0, 1})
	if _, err := ReadFrame(&buf); !errors.Is(err, ErrBadFrame) {
		t.Fatalf("short frame error = %v, want ErrBadFrame", err)
	}

	buf.Reset()
	if err := WriteDataStreamHeader(&buf, sessionID); err != nil {
		t.Fatal(err)
	}
	gotID, err := ReadDataStreamHeader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if gotID != sessionID {
		t.Fatalf("data stream header = %x, want %x", gotID, sessionID)
	}

	if _, err := ValidateSessionIDHex("zz"); err == nil {
		t.Fatal("invalid session ID accepted")
	}
	if id, err := ValidateSessionIDHex(SessionIDString(sessionID)); err != nil || id != sessionID {
		t.Fatalf("valid session ID rejected: %v", err)
	}

	id := mustIdentity(t)
	if _, err := ValidatePublicKeyHex(id.PublicKeyHex()); err != nil {
		t.Fatalf("valid public key rejected: %v", err)
	}
	if _, err := ValidatePublicKeyHex(strings.ToUpper(id.PublicKeyHex())); err == nil {
		t.Fatal("upper-case public key accepted")
	}
	if _, err := ValidatePublicKeyHex("zz"); err == nil {
		t.Fatal("invalid public key accepted")
	}
}

func TestLimits(t *testing.T) {
	bucket := newTokenBucket(0.01, 2)
	if !bucket.Allow() || !bucket.Allow() {
		t.Fatal("initial token bucket burst was rejected")
	}
	if bucket.Allow() {
		t.Fatal("token bucket exceeded its burst")
	}

	limiter := newDataLimiter(0.01, 2, 0.01, 100)
	if !limiter.Allow(50) || !limiter.Allow(50) {
		t.Fatal("initial data limiter burst was rejected")
	}
	if limiter.Allow(1) {
		t.Fatal("data limiter exceeded its byte burst")
	}

	queue := newFrameQueue(1)
	if !queue.Push(Frame{Sequence: 1}) {
		t.Fatal("first queue push failed")
	}
	if queue.Push(Frame{Sequence: 2}) {
		t.Fatal("queue exceeded its capacity")
	}
	done := make(chan struct{})
	frame, ok := queue.Pop(done)
	if !ok || frame.Sequence != 1 {
		t.Fatalf("queue pop = (%+v, %v)", frame, ok)
	}
	close(done)
	if _, ok := queue.Pop(done); ok {
		t.Fatal("queue pop succeeded after done was closed")
	}
}

func TestMaxRegistrations(t *testing.T) {
	srv := newTestServer(t, Config{MaxRegistrations: 1})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err == nil {
		t.Fatal("registration beyond the configured limit was accepted")
	} else if code := relayErrorCode(err); code != ErrorTooManyRegistrations {
		t.Fatalf("registration limit error code = %q, want %q", code, ErrorTooManyRegistrations)
	}
}

func TestMaxConnections(t *testing.T) {
	srv := newTestServer(t, Config{MaxConnections: 1})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	transportB := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	clientB, err := Dial(ctx, transportB, addr, idB, srv.cfg.Identity.Public, idA.Public)
	if err != nil {
		return
	}
	defer clientB.Close()
	if _, err := clientB.Register(ctx); err == nil {
		t.Fatal("connection beyond the configured limit was accepted")
	}
}

func TestServerCloseReleasesGoroutines(t *testing.T) {
	baseline := runtime.NumGoroutine()
	for i := 0; i < 3; i++ {
		srv := newTestServer(t, Config{})
		idA := mustIdentity(t)
		idB := mustIdentity(t)
		clientA, transportA := newTestClient(t, srv, idA, idB.Public)
		clientB, transportB := newTestClient(t, srv, idB, idA.Public)
		ctx := testContext(t)
		if _, err := clientA.Register(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := clientB.Register(ctx); err != nil {
			t.Fatal(err)
		}
		aSess, bSess := openPair(t, ctx, clientA, clientB)
		_ = aSess.Close()
		_ = bSess.Close()
		_ = clientA.Close()
		_ = clientB.Close()
		_ = transportA.Close()
		_ = transportB.Close()
		if err := srv.Close(); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, 3*time.Second, func() bool {
		return runtime.NumGoroutine() <= baseline+15
	})
}

func TestRateLimit(t *testing.T) {
	srv := newTestServer(t, Config{RateLimit: 0.01, RateBurst: 2})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.Register(ctx); err == nil {
		t.Fatal("rate-limited registration was accepted")
	} else if code := relayErrorCode(err); code != ErrorRateLimited {
		t.Fatalf("rate limit error code = %q, want %q", code, ErrorRateLimited)
	}
}

func TestMaxSessions(t *testing.T) {
	srv := newTestServer(t, Config{MaxSessions: 1})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	idC := mustIdentity(t)
	idD := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	clientC, _ := newTestClient(t, srv, idC, idD.Public)
	clientD, _ := newTestClient(t, srv, idD, idC.Public)
	ctx := testContext(t)
	for _, client := range []*Client{clientA, clientB, clientC, clientD} {
		if _, err := client.Register(ctx); err != nil {
			t.Fatal(err)
		}
	}
	openPair(t, ctx, clientA, clientB)
	if _, err := clientC.OpenSession(ctx, idD.Public); err == nil {
		t.Fatal("session beyond the configured limit was accepted")
	} else if code := relayErrorCode(err); code != ErrorTooManySessions {
		t.Fatalf("session limit error code = %q, want %q", code, ErrorTooManySessions)
	}
}

func TestSessionSetupTimeout(t *testing.T) {
	srv := newTestServer(t, Config{RegistrationTTL: time.Second, SessionSetupTimeout: 100 * time.Millisecond})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	// B's control loop accepts the session, but the test never calls
	// AcceptSession, so B never opens its data stream.
	aSess, err := clientA.OpenSession(ctx, idB.Public)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aSess.ReceivePacket(ctx); err == nil {
		t.Fatal("session without a target data stream was not closed")
	}
}

func TestSessionIdleTimeout(t *testing.T) {
	srv := newTestServer(t, Config{RegistrationTTL: time.Second, SessionIdleTimeout: 100 * time.Millisecond})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, _ := openPair(t, ctx, clientA, clientB)
	if _, err := aSess.ReceivePacket(ctx); err == nil {
		t.Fatal("idle relay session was not closed")
	}
}

func TestIdleSessionSurvivesPastClientFrameTimeout(t *testing.T) {
	// A receiver blocked on an idle session must not impose the old 10-second
	// per-frame deadline; only the relay server's idle timeout may close it.
	srv := newTestServer(t, Config{SessionIdleTimeout: 30 * time.Second})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	type received struct {
		data []byte
		err  error
	}
	recvCh := make(chan received, 1)
	go func() {
		data, err := bSess.ReceivePacket(context.Background())
		recvCh <- received{data: data, err: err}
	}()
	time.Sleep(11 * time.Second)
	if err := aSess.SendPacket([]byte("after idle")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-recvCh:
		if got.err != nil {
			t.Fatalf("idle receiver failed: %v", got.err)
		}
		if string(got.data) != "after idle" {
			t.Fatalf("plaintext = %q", got.data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("receiver did not get data after idle period")
	}
}

func TestMaxSessionBytes(t *testing.T) {
	srv := newTestServer(t, Config{RegistrationTTL: time.Second, MaxSessionBytes: 600})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	_ = aSess.SendPacket(make([]byte, 1200))
	if _, err := bSess.ReceivePacket(ctx); err == nil {
		t.Fatal("session exceeded its byte budget without closing")
	}
}

func TestDataRateLimit(t *testing.T) {
	srv := newTestServer(t, Config{
		RegistrationTTL: time.Second,
		FrameRate:       0.01,
		FrameBurst:      10,
		ByteRate:        0.01,
		ByteBurst:       1024,
	})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	clientB, _ := newTestClient(t, srv, idB, idA.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx); err != nil {
		t.Fatal(err)
	}
	aSess, bSess := openPair(t, ctx, clientA, clientB)
	_ = aSess.SendPacket(make([]byte, 1200))
	if _, err := bSess.ReceivePacket(ctx); err == nil {
		t.Fatal("session exceeded its data rate budget without closing")
	}
}

func TestControlMessageTooLarge(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA, idB.Public)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx); err != nil {
		t.Fatal(err)
	}
	// A raw control stream with a length above the limit must be rejected
	// without allocating the body.
	stream, err := clientA.conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], MaxControlMessageSize+1)
	if _, err := stream.Write(header[:]); err != nil {
		t.Fatal(err)
	}
	resp, err := ReadControl(stream)
	if err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.ErrorCode != ErrorMessageTooLarge {
		t.Fatalf("oversized control response = %+v, want %q", resp, ErrorMessageTooLarge)
	}
}
