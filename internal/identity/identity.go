package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Identity is a persistent Ed25519 device identity. The raw public key is
// also the node identifier used by the protocol.
type Identity struct {
	Private ed25519.PrivateKey
	Public  ed25519.PublicKey
}

type storedIdentity struct {
	PrivateKey string `json:"privateKey"`
	PublicKey  string `json:"publicKey"`
}

// Generate creates a fresh Ed25519 identity.
func Generate() (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate identity: %w", err)
	}
	return &Identity{Private: priv, Public: pub}, nil
}

// LoadOrCreate loads an existing identity file or atomically creates a new one
// with mode 0600. Existing files are never overwritten.
func LoadOrCreate(path string) (*Identity, error) {
	if path == "" {
		return nil, errors.New("identity path is empty")
	}
	data, err := os.ReadFile(path)
	if err == nil {
		return decode(data)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read identity: %w", err)
	}
	id, err := Generate()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create identity directory: %w", err)
	}
	raw, err := json.MarshalIndent(storedIdentity{
		PrivateKey: hex.EncodeToString(id.Private),
		PublicKey:  hex.EncodeToString(id.Public),
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil, fmt.Errorf("read existing identity: %w", readErr)
			}
			return decode(data)
		}
		return nil, fmt.Errorf("create identity: %w", err)
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("write identity: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("close identity: %w", err)
	}
	return id, nil
}

func decode(data []byte) (*Identity, error) {
	var stored storedIdentity
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("decode identity: %w", err)
	}
	priv, err := hex.DecodeString(stored.PrivateKey)
	if err != nil || len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("identity private key is invalid")
	}
	pub, err := hex.DecodeString(stored.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("identity public key is invalid")
	}
	derived := ed25519.PublicKey(priv[ed25519.SeedSize:])
	if !bytes.Equal(derived, pub) || !bytes.Equal(ed25519.PrivateKey(priv).Public().(ed25519.PublicKey), pub) {
		return nil, errors.New("identity public/private key mismatch")
	}
	return &Identity{Private: ed25519.PrivateKey(priv), Public: ed25519.PublicKey(pub)}, nil
}

// PublicKeyHex returns the lower-case 64-character public key identifier.
func (id *Identity) PublicKeyHex() string {
	return hex.EncodeToString(id.Public)
}

// ParsePublicKey parses a 64-character hex public key.
func ParsePublicKey(value string) (ed25519.PublicKey, error) {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("public key must be 64 hex characters")
	}
	return ed25519.PublicKey(raw), nil
}

// Certificate creates a short-lived self-signed TLS certificate using the
// Ed25519 identity. The certificate is not a PKI trust anchor; peer identity is
// pinned by the raw public key in VerifyPeerCertificate.
func (id *Identity) Certificate() (tls.Certificate, error) {
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 120)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate certificate serial: %w", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "ltmesh"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, id.Public, id.Private)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: id.Private, Leaf: leaf}, nil
}

// TLSConfig builds a TLS 1.3 configuration that authenticates exactly the
// expected peer Ed25519 public key. Server cert is also used as client cert so
// authentication works in both directions. The ALPN is the peer data-plane
// ALPN, ltmesh/0.
func (id *Identity) TLSConfig(server bool, expectedPeer ed25519.PublicKey) (*tls.Config, error) {
	return id.TLSConfigWithALPN(server, expectedPeer, "ltmesh/0")
}

// TLSConfigWithALPN is TLSConfig with an explicit ALPN. It pins the expected
// peer Ed25519 public key and validates that the peer certificate is a valid
// self-signed Ed25519 certificate.
func (id *Identity) TLSConfigWithALPN(server bool, expectedPeer ed25519.PublicKey, alpn string) (*tls.Config, error) {
	if id == nil {
		return nil, errors.New("identity is required")
	}
	if len(expectedPeer) != ed25519.PublicKeySize {
		return nil, errors.New("expected peer public key is required")
	}
	if alpn == "" {
		return nil, errors.New("ALPN is required")
	}
	cert, err := id.Certificate()
	if err != nil {
		return nil, err
	}
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{cert},
		NextProtos:         []string{alpn},
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			pub, err := PublicKeyFromCertificate(rawCerts)
			if err != nil {
				return err
			}
			if !bytes.Equal(pub, expectedPeer) {
				return errors.New("peer public key does not match pinned identity")
			}
			return nil
		},
	}
	if server {
		cfg.ClientAuth = tls.RequireAnyClientCert
	}
	return cfg, nil
}

// ServerTLSConfig builds a TLS 1.3 server configuration that requires a client
// certificate and accepts any valid self-signed Ed25519 client identity. The
// caller must derive the authenticated node public key from the TLS connection
// state; it must never trust a node ID supplied in an application message.
func (id *Identity) ServerTLSConfig(alpn string) (*tls.Config, error) {
	if id == nil {
		return nil, errors.New("identity is required")
	}
	if alpn == "" {
		return nil, errors.New("ALPN is required")
	}
	cert, err := id.Certificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{alpn},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			_, err := PublicKeyFromCertificate(rawCerts)
			return err
		},
	}, nil
}

// PublicKeyFromCertificate parses the first certificate and verifies that it
// is a currently valid, self-signed Ed25519 certificate. It returns a copy of
// the Ed25519 public key. TLS 1.3 CertificateVerify separately proves that the
// peer holds the corresponding private key.
func PublicKeyFromCertificate(rawCerts [][]byte) (ed25519.PublicKey, error) {
	if len(rawCerts) == 0 {
		return nil, errors.New("peer sent no certificate")
	}
	cert, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return nil, fmt.Errorf("parse peer certificate: %w", err)
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("peer certificate does not contain an Ed25519 public key")
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return nil, fmt.Errorf("peer certificate is not self-signed: %w", err)
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return nil, errors.New("peer certificate is outside its validity period")
	}
	return append(ed25519.PublicKey(nil), pub...), nil
}
