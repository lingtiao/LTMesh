package tunnel

import (
	"bytes"
	"context"
	"testing"
	"time"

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
