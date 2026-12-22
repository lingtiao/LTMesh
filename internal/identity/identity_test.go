package identity

import (
	"crypto/ed25519"
	"crypto/x509"
	"testing"
)

func TestLoadOrCreateRoundTrip(t *testing.T) {
	path := t.TempDir() + "/node.identity"
	id, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if id.PublicKeyHex() != again.PublicKeyHex() {
		t.Fatal("identity changed on reload")
	}
	if len(id.Public) != ed25519.PublicKeySize {
		t.Fatal("wrong public key size")
	}
}

func TestCertificatePinsEd25519Key(t *testing.T) {
	id, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := id.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pub, ok := parsed.PublicKey.(ed25519.PublicKey)
	if !ok || string(pub) != string(id.Public) {
		t.Fatal("certificate does not contain identity public key")
	}
	if err := parsed.CheckSignature(parsed.SignatureAlgorithm, parsed.RawTBSCertificate, parsed.Signature); err != nil {
		t.Fatalf("self-signature check failed: %v", err)
	}
}

func TestTLSConfigRequiresPinnedPeer(t *testing.T) {
	id, _ := Generate()
	peer, _ := Generate()
	other, _ := Generate()
	if _, err := id.TLSConfig(false, peer.Public); err != nil {
		t.Fatalf("valid peer key rejected: %v", err)
	}
	if _, err := id.TLSConfig(false, nil); err == nil {
		t.Fatal("empty peer key accepted")
	}
	// A certificate minted by another identity must not pass the pin check.
	cert, err := other.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := id.TLSConfig(false, peer.Public)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.VerifyPeerCertificate(cert.Certificate, nil); err == nil {
		t.Fatal("unexpected peer key passed pin check")
	}
}
