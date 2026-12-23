package e2e

import (
	"bytes"
	"testing"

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

func testSessionID() [SessionIDSize]byte {
	return [SessionIDSize]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
}

func completeHandshake(t *testing.T, initiator, responder *Session) {
	t.Helper()
	hello, err := initiator.Start()
	if err != nil {
		t.Fatal(err)
	}
	reply, err := responder.HandleHello(hello)
	if err != nil {
		t.Fatal(err)
	}
	confirm, err := initiator.HandleReply(reply)
	if err != nil {
		t.Fatal(err)
	}
	if err := responder.HandleConfirm(confirm); err != nil {
		t.Fatal(err)
	}
	if !initiator.Ready() || !responder.Ready() {
		t.Fatal("sessions are not ready after handshake")
	}
}

func newTestPair(t *testing.T) (*Session, *Session) {
	t.Helper()
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	sessionID := testSessionID()
	initiator, err := NewInitiator(idA, idB.Public, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder(idB, idA.Public, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return initiator, responder
}

func TestHandshakeAndData(t *testing.T) {
	initiator, responder := newTestPair(t)
	completeHandshake(t, initiator, responder)

	packet := []byte{0x45, 0x00, 0x00, 0x1c, 0xde, 0xad, 0xbe, 0xef, 's', 'e', 'c', 'r', 'e', 't'}
	frame, err := initiator.Seal(packet)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(frame, packet) {
		t.Fatal("sealed frame contains the plaintext packet")
	}
	got, err := responder.Open(frame)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, packet) {
		t.Fatalf("decrypted packet = %x, want %x", got, packet)
	}

	replyFrame, err := responder.Seal([]byte("reply"))
	if err != nil {
		t.Fatal(err)
	}
	reply, err := initiator.Open(replyFrame)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "reply" {
		t.Fatalf("reply = %q", reply)
	}

	// Two encryptions of the same plaintext must not produce identical frames.
	frame2, err := initiator.Seal(packet)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(frame, frame2) {
		t.Fatal("two sealed frames are identical")
	}
	if _, err := responder.Open(frame2); err != nil {
		t.Fatal(err)
	}
}

func TestHandshakeWrongPeerKey(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	wrong := mustIdentity(t)
	sessionID := testSessionID()

	initiator, err := NewInitiator(idA, wrong.Public, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	responder, err := NewResponder(idB, idA.Public, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	hello, err := initiator.Start()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := responder.HandleHello(hello); err == nil {
		t.Fatal("responder accepted a Hello for the wrong peer key")
	}

	initiator, err = NewInitiator(idA, idB.Public, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	responder, err = NewResponder(idB, wrong.Public, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	hello, err = initiator.Start()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := responder.HandleHello(hello); err == nil {
		t.Fatal("responder accepted a Hello with the wrong local peer key")
	}
}

func TestHandshakeTampering(t *testing.T) {
	t.Run("hello signature", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		hello, err := initiator.Start()
		if err != nil {
			t.Fatal(err)
		}
		hello[len(hello)-1] ^= 0xff
		if _, err := responder.HandleHello(hello); err == nil {
			t.Fatal("tampered Hello signature accepted")
		}
	})
	t.Run("reply signature", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		hello, _ := initiator.Start()
		reply, err := responder.HandleHello(hello)
		if err != nil {
			t.Fatal(err)
		}
		reply[150] ^= 0xff
		if _, err := initiator.HandleReply(reply); err == nil {
			t.Fatal("tampered Reply signature accepted")
		}
	})
	t.Run("reply confirmation", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		hello, _ := initiator.Start()
		reply, err := responder.HandleHello(hello)
		if err != nil {
			t.Fatal(err)
		}
		reply[len(reply)-1] ^= 0xff
		if _, err := initiator.HandleReply(reply); err == nil {
			t.Fatal("tampered responder confirmation accepted")
		}
	})
	t.Run("confirm", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		hello, _ := initiator.Start()
		reply, err := responder.HandleHello(hello)
		if err != nil {
			t.Fatal(err)
		}
		confirm, err := initiator.HandleReply(reply)
		if err != nil {
			t.Fatal(err)
		}
		confirm[len(confirm)-1] ^= 0xff
		if err := responder.HandleConfirm(confirm); err == nil {
			t.Fatal("tampered initiator confirmation accepted")
		}
	})
	t.Run("session id", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		hello, _ := initiator.Start()
		hello[2] ^= 0xff
		if _, err := responder.HandleHello(hello); err == nil {
			t.Fatal("Hello with a different session ID accepted")
		}
	})
	t.Run("message type", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		hello, _ := initiator.Start()
		hello[1] = msgReply
		if _, err := responder.HandleHello(hello); err == nil {
			t.Fatal("Hello with the wrong message type accepted")
		}
	})
}

func TestReplayAndOutOfOrder(t *testing.T) {
	t.Run("duplicate frame", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		completeHandshake(t, initiator, responder)
		frame, err := initiator.Seal([]byte("one"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := responder.Open(frame); err != nil {
			t.Fatal(err)
		}
		if _, err := responder.Open(frame); err == nil {
			t.Fatal("duplicate frame accepted")
		}
	})
	t.Run("out of order", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		completeHandshake(t, initiator, responder)
		first, _ := initiator.Seal([]byte("one"))
		second, _ := initiator.Seal([]byte("two"))
		if _, err := responder.Open(second); err == nil {
			t.Fatal("out-of-order frame accepted")
		}
		_ = first
	})
	t.Run("tampered ciphertext", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		completeHandshake(t, initiator, responder)
		frame, _ := initiator.Seal([]byte("one"))
		frame[len(frame)-1] ^= 0xff
		if _, err := responder.Open(frame); err == nil {
			t.Fatal("tampered ciphertext accepted")
		}
	})
	t.Run("wrong direction", func(t *testing.T) {
		initiator, responder := newTestPair(t)
		completeHandshake(t, initiator, responder)
		frame, _ := initiator.Seal([]byte("one"))
		if _, err := initiator.Open(frame); err == nil {
			t.Fatal("frame opened with the wrong direction key")
		}
	})
}

func TestLimitsAndState(t *testing.T) {
	initiator, responder := newTestPair(t)
	if _, err := initiator.Seal([]byte("too early")); err == nil {
		t.Fatal("Seal succeeded before the handshake")
	}
	if _, err := responder.Open([]byte("too early")); err == nil {
		t.Fatal("Open succeeded before the handshake")
	}
	completeHandshake(t, initiator, responder)
	if _, err := initiator.Seal(make([]byte, MaxPlaintext+1)); err == nil {
		t.Fatal("oversized plaintext accepted")
	}
	if _, err := responder.Open(make([]byte, dataHeader-1)); err == nil {
		t.Fatal("truncated frame accepted")
	}
	if _, err := responder.Open(make([]byte, dataHeader+maxCiphertext+1)); err == nil {
		t.Fatal("oversized frame accepted")
	}
	if _, err := initiator.HandleReply(nil); err == nil {
		t.Fatal("HandleReply accepted after the handshake")
	}
	if _, err := responder.HandleHello(nil); err == nil {
		t.Fatal("HandleHello accepted after the handshake")
	}
}

func TestSequenceExhaustion(t *testing.T) {
	initiator, responder := newTestPair(t)
	completeHandshake(t, initiator, responder)
	initiator.sendSeq = ^uint64(0)
	if _, err := initiator.Seal([]byte("last")); err == nil {
		t.Fatal("Seal succeeded at sequence exhaustion")
	}
	if initiator.Ready() {
		t.Fatal("session remained ready after sequence exhaustion")
	}
	_ = responder
}
