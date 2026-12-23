package rendezvous

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"strconv"
	"strings"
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

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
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

func newTestClient(t *testing.T, srv *Server, id *identity.Identity) (*Client, *quic.Transport) {
	t.Helper()
	transport := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	client, err := Dial(ctx, transport, addr, id, srv.cfg.Identity.Public)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client, transport
}

func dialRaw(t *testing.T, srv *Server, id *identity.Identity) *quic.Conn {
	t.Helper()
	tlsConf, err := id.TLSConfigWithALPN(false, srv.cfg.Identity.Public, ALPN)
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	conn, err := quic.DialAddr(ctx, srv.Addr(), tlsConf, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseWithError(0, "test done") })
	return conn
}

func waitForServerErrorCode(t *testing.T, fn func() error, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last error
	for {
		err := fn()
		var serverErr *ServerError
		if errors.As(err, &serverErr) && serverErr.Code == want {
			return
		}
		last = err
		if time.Now().After(deadline) {
			t.Fatalf("last error = %v, want rendezvous error code %q", last, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestManySequentialQueriesDoNotExhaustStreams(t *testing.T) {
	srv := newTestServer(t, Config{RateLimit: 1000, RateBurst: 1000})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	client, _ := newTestClient(t, srv, idA)
	ctx := testContext(t)
	if _, err := client.Register(ctx, "node-a", "0.0.0.0:41001"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		_, err := client.Query(ctx, idB.Public)
		var serverErr *ServerError
		if !errors.As(err, &serverErr) || serverErr.Code != ErrorPeerNotFound {
			t.Fatalf("query %d error = %v, want peer_not_found", i, err)
		}
	}
}

func TestRegisterAndQuery(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, transportA := newTestClient(t, srv, idA)
	clientB, _ := newTestClient(t, srv, idB)
	ctx := testContext(t)

	infoA, err := clientA.Register(ctx, "node-a", "0.0.0.0:41001")
	if err != nil {
		t.Fatal(err)
	}
	if infoA.PublicKey != idA.PublicKeyHex() {
		t.Fatalf("registered public key = %s, want %s", infoA.PublicKey, idA.PublicKeyHex())
	}
	if infoA.Name != "node-a" || infoA.Listen != "0.0.0.0:41001" || infoA.ListenFamily != "ipv4" {
		t.Fatalf("registered node info = %+v", infoA)
	}
	if infoA.ObservedFamily != "ipv4" {
		t.Fatalf("observed family = %q, want ipv4", infoA.ObservedFamily)
	}
	host, port, err := net.SplitHostPort(infoA.Observed)
	if err != nil {
		t.Fatal(err)
	}
	if host != "127.0.0.1" {
		t.Fatalf("observed host = %q, want 127.0.0.1", host)
	}
	localPort := transportA.Conn.LocalAddr().(*net.UDPAddr).Port
	if port != strconv.Itoa(localPort) {
		t.Fatalf("observed port = %s, want local socket port %d", port, localPort)
	}

	if _, err := clientB.Register(ctx, "node-b", "0.0.0.0:41002"); err != nil {
		t.Fatal(err)
	}
	peerA, err := clientB.Query(ctx, idA.Public)
	if err != nil {
		t.Fatal(err)
	}
	if peerA != infoA {
		t.Fatalf("queried peer = %+v, want %+v", peerA, infoA)
	}
	peerB, err := clientA.Query(ctx, idB.Public)
	if err != nil {
		t.Fatal(err)
	}
	if peerB.PublicKey != idB.PublicKeyHex() || peerB.Name != "node-b" {
		t.Fatalf("queried peer B = %+v", peerB)
	}
}

func TestWrongServerKeyRejected(t *testing.T) {
	srv := newTestServer(t, Config{})
	id := mustIdentity(t)
	wrong := mustIdentity(t)
	transport := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	client, err := Dial(ctx, transport, addr, id, wrong.Public)
	if err == nil {
		_ = client.Close()
		t.Fatal("client accepted the wrong rendezvous server key")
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
		assertRendezvousRejected(t, conn)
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
		assertRendezvousRejected(t, conn)
	}
}

// assertRendezvousRejected verifies that a QUIC connection which completed on
// the client side before the server's TLS alert arrived cannot register or
// query. TLS 1.3 client authentication can fail after the client considers its
// handshake complete, so the application-level check is the authoritative one.
func assertRendezvousRejected(t *testing.T, conn *quic.Conn) {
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
	if err := WriteMessage(stream, Request{
		Version: Version,
		Type:    TypeRegister,
		Name:    "unauthenticated",
		Listen:  "0.0.0.0:41001",
	}); err != nil {
		return
	}
	var resp Response
	if err := ReadMessage(stream, &resp); err == nil {
		t.Fatalf("rendezvous server accepted an unauthenticated client: %+v", resp)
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

func TestProtocolErrors(t *testing.T) {
	srv := newTestServer(t, Config{})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA)
	clientB, _ := newTestClient(t, srv, idB)
	ctx := testContext(t)

	if _, err := clientA.Register(ctx, "node-a", "0.0.0.0:41001"); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.do(ctx, Request{Version: Version, Type: TypeQuery, PeerKey: "not-a-key"}); err == nil {
		t.Fatal("invalid peer key was accepted")
	} else if code := serverErrorCode(err); code != ErrorInvalidPublicKey {
		t.Fatalf("invalid peer key error code = %q, want %q", code, ErrorInvalidPublicKey)
	}
	if _, err := clientA.do(ctx, Request{Version: Version + 1, Type: TypeRegister, Name: "x", Listen: "0.0.0.0:41001"}); err == nil {
		t.Fatal("bad protocol version was accepted")
	} else if code := serverErrorCode(err); code != ErrorBadVersion {
		t.Fatalf("bad version error code = %q, want %q", code, ErrorBadVersion)
	}
	if _, err := clientA.do(ctx, Request{Version: Version, Type: TypeRegister, Name: "", Listen: "0.0.0.0:41001"}); err == nil {
		t.Fatal("empty node name was accepted")
	} else if code := serverErrorCode(err); code != ErrorInvalidName {
		t.Fatalf("invalid name error code = %q, want %q", code, ErrorInvalidName)
	}
	if _, err := clientA.do(ctx, Request{Version: Version, Type: TypeRegister, Name: "node-a", Listen: "not-an-address"}); err == nil {
		t.Fatal("invalid listen address was accepted")
	} else if code := serverErrorCode(err); code != ErrorInvalidAddress {
		t.Fatalf("invalid address error code = %q, want %q", code, ErrorInvalidAddress)
	}
	if _, err := clientA.do(ctx, Request{Version: Version, Type: "bogus"}); err == nil {
		t.Fatal("unknown request type was accepted")
	} else if code := serverErrorCode(err); code != ErrorBadRequest {
		t.Fatalf("unknown type error code = %q, want %q", code, ErrorBadRequest)
	}
	if _, err := clientB.Query(ctx, idA.Public); err == nil {
		t.Fatal("unregistered client was allowed to query")
	} else if code := serverErrorCode(err); code != ErrorNotRegistered {
		t.Fatalf("unregistered query error code = %q, want %q", code, ErrorNotRegistered)
	}
	missing := mustIdentity(t)
	if _, err := clientA.Query(ctx, missing.Public); err == nil {
		t.Fatal("missing peer was returned")
	} else if code := serverErrorCode(err); code != ErrorPeerNotFound {
		t.Fatalf("missing peer error code = %q, want %q", code, ErrorPeerNotFound)
	}
}

func serverErrorCode(err error) string {
	var serverErr *ServerError
	if errors.As(err, &serverErr) {
		return serverErr.Code
	}
	return ""
}

func TestOversizedAndMalformedMessages(t *testing.T) {
	srv := newTestServer(t, Config{})
	id := mustIdentity(t)
	conn := dialRaw(t, srv, id)
	ctx := testContext(t)

	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], MaxMessageSize+1)
	if _, err := stream.Write(header[:]); err != nil {
		t.Fatal(err)
	}
	var resp Response
	if err := ReadMessage(stream, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.ErrorCode != ErrorMessageTooLarge {
		t.Fatalf("oversized response = %+v, want %q", resp, ErrorMessageTooLarge)
	}
	_ = stream.Close()

	stream, err = conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint32(header[:], 5)
	if _, err := stream.Write(append(header[:], []byte("notjs")...)); err != nil {
		t.Fatal(err)
	}
	resp = Response{}
	if err := ReadMessage(stream, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.ErrorCode != ErrorBadRequest {
		t.Fatalf("malformed response = %+v, want %q", resp, ErrorBadRequest)
	}
	_ = stream.Close()
}

func TestRateLimit(t *testing.T) {
	srv := newTestServer(t, Config{RateLimit: 0.01, RateBurst: 2})
	id := mustIdentity(t)
	client, _ := newTestClient(t, srv, id)
	ctx := testContext(t)
	if _, err := client.Register(ctx, "node-a", "0.0.0.0:41001"); err != nil {
		t.Fatal(err)
	}
	missing := mustIdentity(t)
	if _, err := client.Query(ctx, missing.Public); err == nil {
		t.Fatal("first query unexpectedly succeeded")
	} else if code := serverErrorCode(err); code != ErrorPeerNotFound {
		t.Fatalf("first query error code = %q, want %q", code, ErrorPeerNotFound)
	}
	if _, err := client.Query(ctx, missing.Public); err == nil {
		t.Fatal("rate-limited query unexpectedly succeeded")
	} else if code := serverErrorCode(err); code != ErrorRateLimited {
		t.Fatalf("rate-limited query error code = %q, want %q", code, ErrorRateLimited)
	}
}

func TestMaxRegistrations(t *testing.T) {
	srv := newTestServer(t, Config{MaxRegistrations: 1})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA)
	clientB, _ := newTestClient(t, srv, idB)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx, "node-a", "0.0.0.0:41001"); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx, "node-b", "0.0.0.0:41002"); err == nil {
		t.Fatal("registration beyond the configured limit was accepted")
	} else if code := serverErrorCode(err); code != ErrorTooManyRegistrations {
		t.Fatalf("registration limit error code = %q, want %q", code, ErrorTooManyRegistrations)
	}
}

func TestRegistrationExpiry(t *testing.T) {
	srv := newTestServer(t, Config{RegistrationTTL: 50 * time.Millisecond})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA)
	clientB, _ := newTestClient(t, srv, idB)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx, "node-a", "0.0.0.0:41001"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	if _, err := clientB.Register(ctx, "node-b", "0.0.0.0:41002"); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Query(ctx, idA.Public); err == nil {
		t.Fatal("expired registration was returned")
	} else if code := serverErrorCode(err); code != ErrorPeerNotFound {
		t.Fatalf("expired registration error code = %q, want %q", code, ErrorPeerNotFound)
	}
}

func TestDisconnectRemovesRegistration(t *testing.T) {
	srv := newTestServer(t, Config{RateLimit: 1000, RateBurst: 1000})
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	clientA, _ := newTestClient(t, srv, idA)
	clientB, _ := newTestClient(t, srv, idB)
	ctx := testContext(t)
	if _, err := clientA.Register(ctx, "node-a", "0.0.0.0:41001"); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.Register(ctx, "node-b", "0.0.0.0:41002"); err != nil {
		t.Fatal(err)
	}
	if err := clientA.Close(); err != nil {
		t.Fatal(err)
	}
	waitForServerErrorCode(t, func() error {
		_, err := clientB.Query(ctx, idA.Public)
		return err
	}, ErrorPeerNotFound)
}

func TestAddressAndNameValidation(t *testing.T) {
	for _, tc := range []struct {
		addr       string
		listenOK   bool
		observedOK bool
		family     string
	}{
		{"127.0.0.1:1234", true, true, "ipv4"},
		{"0.0.0.0:1234", true, false, "ipv4"},
		{"[::1]:1234", true, true, "ipv6"},
		{"[::ffff:127.0.0.1]:1234", true, true, "ipv4-mapped-ipv6"},
		{"224.0.0.1:1234", false, false, ""},
		{"255.255.255.255:1234", false, false, ""},
		{"127.0.0.1:0", false, false, ""},
		{"127.0.0.1:70000", false, false, ""},
		{"example.com:1234", false, false, ""},
		{"127.0.0.1", false, false, ""},
	} {
		_, family, listenErr := ValidateListenAddress(tc.addr)
		if (listenErr == nil) != tc.listenOK {
			t.Errorf("ValidateListenAddress(%q) error = %v, want ok=%v", tc.addr, listenErr, tc.listenOK)
		}
		_, _, observedErr := ValidateObservedAddress(tc.addr)
		if (observedErr == nil) != tc.observedOK {
			t.Errorf("ValidateObservedAddress(%q) error = %v, want ok=%v", tc.addr, observedErr, tc.observedOK)
		}
		if tc.family != "" && family != tc.family {
			t.Errorf("ValidateListenAddress(%q) family = %q, want %q", tc.addr, family, tc.family)
		}
	}

	if got := AddressFamilyFromIP(net.IP{127, 0, 0, 1}); got != "ipv4" {
		t.Fatalf("IPv4 family = %q", got)
	}
	if got := AddressFamilyFromIP(net.ParseIP("::ffff:127.0.0.1")); got != "ipv4-mapped-ipv6" {
		t.Fatalf("IPv4-mapped IPv6 family = %q", got)
	}
	if got := AddressFamilyFromIP(net.ParseIP("::1")); got != "ipv6" {
		t.Fatalf("IPv6 family = %q", got)
	}

	if err := ValidateName("node-a"); err != nil {
		t.Fatalf("valid name rejected: %v", err)
	}
	if err := ValidateName(""); err == nil {
		t.Fatal("empty name accepted")
	}
	if err := ValidateName(strings.Repeat("a", MaxNameLength+1)); err == nil {
		t.Fatal("long name accepted")
	}
	if err := ValidateName("bad\nname"); err == nil {
		t.Fatal("control character in name accepted")
	}
}
