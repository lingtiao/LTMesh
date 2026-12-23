package tunnel

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

// MultiConfig configures a shared listener that accepts any of a set of
// authenticated peers and dispatches accepted links by their TLS public key.
type MultiConfig struct {
	Identity         *identity.Identity
	AllowedPeerKeys  []ed25519.PublicKey
	HandshakeTimeout time.Duration
}

// MultiListener accepts authenticated QUIC peers from a configured allow-list
// on one shared transport. The caller owns the transport and the listener.
type MultiListener struct {
	ln  *quic.Listener
	cfg MultiConfig

	allowed map[string]struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	links   chan *Link

	wg sync.WaitGroup

	errMu     sync.Mutex
	acceptErr error

	closeOnce sync.Once
	closeErr  error
}

// ListenAnyTransport creates one listener on an existing transport and accepts
// any peer in cfg.AllowedPeerKeys. The peer public key is derived from the
// authenticated TLS client certificate; requests for keys outside the
// allow-list are closed before the control handshake.
func ListenAnyTransport(transport *quic.Transport, cfg MultiConfig) (*MultiListener, error) {
	if transport == nil {
		return nil, errors.New("QUIC transport is required")
	}
	if cfg.Identity == nil || len(cfg.Identity.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	if len(cfg.AllowedPeerKeys) == 0 {
		return nil, errors.New("at least one allowed peer key is required")
	}
	allowed := make(map[string]struct{}, len(cfg.AllowedPeerKeys))
	normalized := make([]ed25519.PublicKey, 0, len(cfg.AllowedPeerKeys))
	for _, key := range cfg.AllowedPeerKeys {
		if len(key) != ed25519.PublicKeySize {
			return nil, errors.New("allowed peer public key is invalid")
		}
		hexKey := hex.EncodeToString(key)
		if _, exists := allowed[hexKey]; exists {
			continue
		}
		allowed[hexKey] = struct{}{}
		normalized = append(normalized, append(ed25519.PublicKey(nil), key...))
	}
	if len(normalized) == 0 {
		return nil, errors.New("at least one allowed peer key is required")
	}
	cfg.AllowedPeerKeys = normalized
	tlsConf, err := cfg.Identity.ServerTLSConfig(ALPN)
	if err != nil {
		return nil, err
	}
	ln, err := transport.Listen(tlsConf, quicConfig())
	if err != nil {
		return nil, fmt.Errorf("listen on shared transport: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &MultiListener{
		ln:      ln,
		cfg:     cfg,
		allowed: allowed,
		ctx:     ctx,
		cancel:  cancel,
		links:   make(chan *Link, 16),
	}
	l.wg.Add(1)
	go l.acceptLoop()
	return l, nil
}

// Accept returns the next authenticated link from any allowed peer.
func (l *MultiListener) Accept(ctx context.Context) (*Link, error) {
	if l == nil {
		return nil, errors.New("listener is nil")
	}
	select {
	case link := <-l.links:
		if link == nil {
			return nil, errors.New("listener returned a nil link")
		}
		return link, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.ctx.Done():
		l.errMu.Lock()
		err := l.acceptErr
		l.errMu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("multi-peer listener: %w", err)
		}
		return nil, errors.New("multi-peer listener is closed")
	}
}

// Addr returns the bound UDP address.
func (l *MultiListener) Addr() string {
	if l == nil || l.ln == nil {
		return ""
	}
	return l.ln.Addr().String()
}

// Close stops accepting, closes active handshakes, and waits for listener
// goroutines to exit.
func (l *MultiListener) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		l.cancel()
		if l.ln != nil {
			l.closeErr = l.ln.Close()
		}
		l.wg.Wait()
		for {
			select {
			case link := <-l.links:
				if link != nil {
					_ = link.Close()
				}
			default:
				return
			}
		}
	})
	return l.closeErr
}

func (l *MultiListener) acceptLoop() {
	defer l.wg.Done()
	for {
		conn, err := l.ln.Accept(l.ctx)
		if err != nil {
			if l.ctx.Err() != nil {
				return
			}
			l.errMu.Lock()
			l.acceptErr = err
			l.errMu.Unlock()
			l.cancel()
			return
		}
		l.wg.Add(1)
		go l.handleConn(conn)
	}
}

func (l *MultiListener) handleConn(conn *quic.Conn) {
	defer l.wg.Done()
	peerKey, err := peerPublicKey(conn)
	if err != nil {
		_ = conn.CloseWithError(2, "unauthenticated")
		return
	}
	if _, ok := l.allowed[hex.EncodeToString(peerKey)]; !ok {
		_ = conn.CloseWithError(3, "peer is not configured")
		return
	}
	stop := context.AfterFunc(l.ctx, func() {
		_ = conn.CloseWithError(0, "listener closed")
	})
	defer stop()
	if err := serverHandshake(l.ctx, conn, l.cfg.HandshakeTimeout); err != nil {
		_ = conn.CloseWithError(2, "handshake failed")
		return
	}
	link := &Link{
		conn:   conn,
		local:  l.cfg.Identity.PublicKeyHex(),
		remote: hex.EncodeToString(peerKey),
	}
	select {
	case l.links <- link:
	case <-l.ctx.Done():
		_ = link.Close()
	}
}

func peerPublicKey(conn *quic.Conn) (ed25519.PublicKey, error) {
	if conn == nil {
		return nil, errors.New("QUIC connection is nil")
	}
	state := conn.ConnectionState()
	if len(state.TLS.PeerCertificates) == 0 {
		return nil, errors.New("peer sent no client certificate")
	}
	return identity.PublicKeyFromCertificate([][]byte{state.TLS.PeerCertificates[0].Raw})
}
