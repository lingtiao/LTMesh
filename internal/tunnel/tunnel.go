package tunnel

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

const (
	// ALPN must stay stable while the P0 wire format is raw IP datagrams.
	ALPN = "ltmesh/0"

	controlHello = "LTMESH/0\n"
	controlAck   = "OK\n"

	defaultMaxIdle   = 60 * time.Second
	defaultKeepAlive = 10 * time.Second
)

// Config describes one authenticated peer link endpoint.
type Config struct {
	Identity *identity.Identity
	PeerKey  ed25519.PublicKey
	Server   bool
}

// Listener accepts authenticated QUIC peers.
type Listener struct {
	ln  *quic.Listener
	cfg Config
}

// Dial creates an authenticated QUIC link to addr.
func Dial(ctx context.Context, addr string, cfg Config) (*Link, error) {
	if cfg.Identity == nil || len(cfg.PeerKey) != ed25519.PublicKeySize {
		return nil, errors.New("identity and pinned peer key are required")
	}
	cfg.Server = false
	tlsConf, err := cfg.Identity.TLSConfig(false, cfg.PeerKey)
	if err != nil {
		return nil, err
	}
	conn, err := quic.DialAddr(ctx, addr, tlsConf, quicConfig())
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	if err := clientHandshake(ctx, conn); err != nil {
		_ = conn.CloseWithError(1, "handshake failed")
		return nil, fmt.Errorf("control handshake: %w", err)
	}
	return &Link{conn: conn, local: cfg.Identity.PublicKeyHex(), remote: formatKey(cfg.PeerKey)}, nil
}

// Listen binds a QUIC listener. Accepted peers must present the configured
// pinned public key.
func Listen(addr string, cfg Config) (*Listener, error) {
	if cfg.Identity == nil || len(cfg.PeerKey) != ed25519.PublicKeySize {
		return nil, errors.New("identity and pinned peer key are required")
	}
	cfg.Server = true
	tlsConf, err := cfg.Identity.TLSConfig(true, cfg.PeerKey)
	if err != nil {
		return nil, err
	}
	ln, err := quic.ListenAddr(addr, tlsConf, quicConfig())
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", addr, err)
	}
	return &Listener{ln: ln, cfg: cfg}, nil
}

// Accept waits for one authenticated peer.
func (l *Listener) Accept(ctx context.Context) (*Link, error) {
	conn, err := l.ln.Accept(ctx)
	if err != nil {
		return nil, fmt.Errorf("accept: %w", err)
	}
	if err := serverHandshake(ctx, conn); err != nil {
		_ = conn.CloseWithError(2, "handshake failed")
		return nil, fmt.Errorf("control handshake: %w", err)
	}
	return &Link{conn: conn, local: l.cfg.Identity.PublicKeyHex(), remote: formatKey(l.cfg.PeerKey)}, nil
}

// Addr returns the bound listener address.
func (l *Listener) Addr() string {
	if l == nil || l.ln == nil {
		return ""
	}
	return l.ln.Addr().String()
}

// Close stops the listener.
func (l *Listener) Close() error {
	if l == nil || l.ln == nil {
		return nil
	}
	return l.ln.Close()
}

// Link is one authenticated QUIC connection.
type Link struct {
	conn   *quic.Conn
	local  string
	remote string
}

// SendDatagram sends one raw IP packet as an unreliable QUIC datagram.
func (l *Link) SendDatagram(packet []byte) error {
	if len(packet) == 0 {
		return nil
	}
	if err := l.conn.SendDatagram(packet); err != nil {
		return fmt.Errorf("send datagram: %w", err)
	}
	return nil
}

// ReceiveDatagram receives one raw IP packet datagram.
func (l *Link) ReceiveDatagram(ctx context.Context) ([]byte, error) {
	data, err := l.conn.ReceiveDatagram(ctx)
	if err != nil {
		return nil, fmt.Errorf("receive datagram: %w", err)
	}
	return data, nil
}

// Close closes the underlying QUIC connection.
func (l *Link) Close() error {
	if l == nil || l.conn == nil {
		return nil
	}
	return l.conn.CloseWithError(0, "closed")
}

// CloseWithError closes with an application error code.
func (l *Link) CloseWithError(code quic.ApplicationErrorCode, reason string) error {
	if l == nil || l.conn == nil {
		return nil
	}
	return l.conn.CloseWithError(code, reason)
}

// RemoteAddr returns the peer UDP address.
func (l *Link) RemoteAddr() string {
	if l == nil || l.conn == nil {
		return ""
	}
	return l.conn.RemoteAddr().String()
}

// LocalKey and RemoteKey return the pinned public key identifiers.
func (l *Link) LocalKey() string  { return l.local }
func (l *Link) RemoteKey() string { return l.remote }

func clientHandshake(ctx context.Context, conn *quic.Conn) error {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	if _, err := stream.Write([]byte(controlHello)); err != nil {
		return fmt.Errorf("write hello: %w", err)
	}
	line, err := bufio.NewReader(stream).ReadString('\n')
	if err != nil {
		return fmt.Errorf("read ack: %w", err)
	}
	if line != controlAck {
		return fmt.Errorf("unexpected ack %q", line)
	}
	return nil
}

func serverHandshake(ctx context.Context, conn *quic.Conn) error {
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	line, err := bufio.NewReader(stream).ReadString('\n')
	if err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	if line != controlHello {
		return fmt.Errorf("unexpected hello %q", line)
	}
	if _, err := stream.Write([]byte(controlAck)); err != nil {
		return fmt.Errorf("write ack: %w", err)
	}
	return nil
}

func quicConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams: true,
		MaxIdleTimeout:  defaultMaxIdle,
		KeepAlivePeriod: defaultKeepAlive,
	}
}

func formatKey(pub ed25519.PublicKey) string {
	return fmt.Sprintf("%x", []byte(pub))
}
