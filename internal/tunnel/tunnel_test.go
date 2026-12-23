package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

func TestPinnedLinkDatagramRoundTrip(t *testing.T) {
	a, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	b, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := Listen("127.0.0.1:0", Config{Identity: a, PeerKey: b.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	accepted := make(chan *Link, 1)
	acceptErr := make(chan error, 1)
	go func() {
		link, err := listener.Accept(ctx)
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- link
	}()
	linkB, err := Dial(ctx, listener.Addr(), Config{Identity: b, PeerKey: a.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer linkB.Close()
	var linkA *Link
	select {
	case linkA = <-accepted:
	case err := <-acceptErr:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer linkA.Close()

	payload := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef}
	if err := linkB.SendDatagram(payload); err != nil {
		t.Fatal(err)
	}
	got, err := linkA.ReceiveDatagram(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: %x", got)
	}
	if err := linkA.SendDatagram([]byte("reply")); err != nil {
		t.Fatal(err)
	}
	reply, err := linkB.ReceiveDatagram(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "reply" {
		t.Fatalf("reply mismatch: %q", reply)
	}
}

func TestWrongPinnedKeyRejected(t *testing.T) {
	a, _ := identity.Generate()
	b, _ := identity.Generate()
	other, _ := identity.Generate()
	listener, err := Listen("127.0.0.1:0", Config{Identity: a, PeerKey: b.Public})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _, _ = listener.Accept(ctx) }()
	// B listens on the client's side? Dial expects A's key, but presents B's
	// certificate while the server pins B; use a mismatched client key instead.
	link, err := Dial(ctx, listener.Addr(), Config{Identity: other, PeerKey: a.Public})
	if err == nil {
		_ = link.Close()
		t.Fatal("mismatched client key was accepted")
	}
}

func TestClientHandshakeDeadline(t *testing.T) {
	serverID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	tlsConf, err := serverID.TLSConfig(true, clientID.Public)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := quic.ListenAddr("127.0.0.1:0", tlsConf, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	serverConnCh := make(chan *quic.Conn, 1)
	go func() {
		conn, err := ln.Accept(context.Background())
		if err == nil {
			serverConnCh <- conn
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	link, err := Dial(ctx, ln.Addr().String(), Config{
		Identity:         clientID,
		PeerKey:          serverID.Public,
		HandshakeTimeout: 5 * time.Second, // the context deadline must win
	})
	elapsed := time.Since(start)
	if err == nil {
		_ = link.Close()
		t.Fatal("dial succeeded without a control handshake reply")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("dial took %s, want a deadline-bound failure", elapsed)
	}
	if !strings.Contains(err.Error(), "control handshake") || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want control handshake timeout", err)
	}

	select {
	case conn := <-serverConnCh:
		defer conn.CloseWithError(0, "test done")
		select {
		case <-conn.Context().Done():
		case <-time.After(2 * time.Second):
			t.Fatal("server-side QUIC connection was not released after handshake timeout")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not accept the QUIC connection")
	}
}

func TestServerHandshakeDeadline(t *testing.T) {
	serverID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := Listen("127.0.0.1:0", Config{
		Identity:         serverID,
		PeerKey:          clientID.Public,
		HandshakeTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tlsConf, err := clientID.TLSConfig(false, serverID.Public)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := quic.DialAddr(ctx, listener.Addr(), tlsConf, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseWithError(0, "test done")
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	// Send a partial hello without a newline so the server accepts the stream
	// and then blocks in its deadline-bound read.
	if _, err := stream.Write([]byte("LTMESH/0")); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	link, err := listener.Accept(context.Background())
	elapsed := time.Since(start)
	if err == nil {
		_ = link.Close()
		t.Fatal("accept succeeded without a control hello")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("accept took %s, want a deadline-bound failure", elapsed)
	}
	if !strings.Contains(err.Error(), "control handshake") || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want control handshake timeout", err)
	}
}

func TestClientHandshakeRejectsBadAck(t *testing.T) {
	serverID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	tlsConf, err := serverID.TLSConfig(true, clientID.Public)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := quic.ListenAddr("127.0.0.1:0", tlsConf, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		defer conn.CloseWithError(0, "test done")
		stream, err := conn.AcceptStream(context.Background())
		if err != nil {
			return
		}
		defer stream.Close()
		if _, err := bufio.NewReader(stream).ReadString('\n'); err != nil {
			return
		}
		_, _ = stream.Write([]byte("NO\n"))
		// Keep the connection open until the client has read the bad ack and
		// closed its side; otherwise the client may observe the close first.
		select {
		case <-conn.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	link, err := Dial(ctx, ln.Addr().String(), Config{
		Identity:         clientID,
		PeerKey:          serverID.Public,
		HandshakeTimeout: time.Second,
	})
	if err == nil {
		_ = link.Close()
		t.Fatal("dial accepted a bad control ack")
	}
	if !strings.Contains(err.Error(), "unexpected ack") {
		t.Fatalf("error = %v, want unexpected ack", err)
	}
}

func TestClientHandshakePeerDisconnect(t *testing.T) {
	serverID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	tlsConf, err := serverID.TLSConfig(true, clientID.Public)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := quic.ListenAddr("127.0.0.1:0", tlsConf, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept(context.Background())
		if err != nil {
			return
		}
		stream, err := conn.AcceptStream(context.Background())
		if err != nil {
			_ = conn.CloseWithError(0, "test done")
			return
		}
		_, _ = bufio.NewReader(stream).ReadString('\n')
		_ = conn.CloseWithError(0, "peer disconnected")
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	link, err := Dial(ctx, ln.Addr().String(), Config{
		Identity:         clientID,
		PeerKey:          serverID.Public,
		HandshakeTimeout: 5 * time.Second,
	})
	if err == nil {
		_ = link.Close()
		t.Fatal("dial succeeded after peer disconnect")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("dial took %s after peer disconnect", elapsed)
	}
}
