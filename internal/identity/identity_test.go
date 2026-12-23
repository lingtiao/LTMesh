package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"testing"
	"time"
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

func TestTLSConfigWithALPN(t *testing.T) {
	id, _ := Generate()
	peer, _ := Generate()
	cfg, err := id.TLSConfigWithALPN(false, peer.Public, "test-alpn/1")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.NextProtos) != 1 || cfg.NextProtos[0] != "test-alpn/1" {
		t.Fatalf("NextProtos = %v, want test-alpn/1", cfg.NextProtos)
	}
	if cfg.MinVersion != tls.VersionTLS13 {
		t.Fatalf("MinVersion = %x, want TLS 1.3", cfg.MinVersion)
	}
	peerCert, err := peer.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.VerifyPeerCertificate(peerCert.Certificate, nil); err != nil {
		t.Fatalf("valid pinned peer certificate rejected: %v", err)
	}
	if _, err := id.TLSConfigWithALPN(false, peer.Public, ""); err == nil {
		t.Fatal("empty ALPN accepted")
	}
}

func TestServerTLSConfigValidatesSelfSignedEd25519(t *testing.T) {
	server, _ := Generate()
	client, _ := Generate()
	signer, _ := Generate()
	cfg, err := server.ServerTLSConfig("rv-alpn/1")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClientAuth != tls.RequireAnyClientCert {
		t.Fatalf("ClientAuth = %v, want RequireAnyClientCert", cfg.ClientAuth)
	}
	if len(cfg.NextProtos) != 1 || cfg.NextProtos[0] != "rv-alpn/1" {
		t.Fatalf("NextProtos = %v", cfg.NextProtos)
	}
	clientCert, err := client.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.VerifyPeerCertificate(clientCert.Certificate, nil); err != nil {
		t.Fatalf("valid self-signed client certificate rejected: %v", err)
	}
	if err := cfg.VerifyPeerCertificate(nil, nil); err == nil {
		t.Fatal("missing client certificate accepted")
	}
	badCert := nonSelfSignedCertificate(t, client, signer)
	if err := cfg.VerifyPeerCertificate([][]byte{badCert}, nil); err == nil {
		t.Fatal("non-self-signed client certificate accepted")
	}
}

func TestPublicKeyFromCertificate(t *testing.T) {
	id, _ := Generate()
	cert, err := id.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := PublicKeyFromCertificate(cert.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	if string(pub) != string(id.Public) {
		t.Fatal("certificate public key mismatch")
	}
	if _, err := PublicKeyFromCertificate(nil); err == nil {
		t.Fatal("missing certificate accepted")
	}
}

func nonSelfSignedCertificate(t *testing.T, subject, signer *Identity) []byte {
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
	return der
}
