package rendezvous

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

const (
	defaultListenAddr        = "0.0.0.0:7778"
	defaultRegistrationTTL   = 90 * time.Second
	defaultMaxConnections    = 1024
	defaultMaxRegistrations  = 4096
	defaultRateLimit         = 10.0
	defaultRateBurst         = 20
	serverMaxIncomingStreams = 8
)

// Config configures a rendezvous server.
type Config struct {
	Identity *identity.Identity
	// ListenAddr is the UDP/QUIC listen address. Empty selects 0.0.0.0:7778.
	ListenAddr string
	// RegistrationTTL bounds how long a registration remains valid without a
	// refresh. Empty/zero selects 90s.
	RegistrationTTL time.Duration
	// MaxConnections bounds concurrently handled QUIC connections.
	MaxConnections int
	// MaxRegistrations bounds the number of live node registrations.
	MaxRegistrations int
	// RateLimit and RateBurst configure the per-connection token bucket.
	RateLimit float64
	RateBurst int
	// RequestTimeout bounds reading one control request and writing its response.
	RequestTimeout time.Duration
}

type registration struct {
	info      NodeInfo
	conn      *quic.Conn
	expiresAt time.Time
}

// Server is a self-hosted rendezvous service. It authenticates clients with
// TLS 1.3 client certificates, exchanges node metadata, and never relays IP
// traffic.
type Server struct {
	cfg Config
	ln  *quic.Listener

	ctx    context.Context
	cancel context.CancelFunc

	connSlots chan struct{}
	wg        sync.WaitGroup

	mu    sync.Mutex
	regs  map[string]*registration
	conns map[*quic.Conn]struct{}

	acceptDone  chan struct{}
	cleanupDone chan struct{}

	closeOnce sync.Once
	closeErr  error
}

// Listen starts a rendezvous server and its accept/cleanup goroutines.
func Listen(cfg Config) (*Server, error) {
	if cfg.Identity == nil {
		return nil, errors.New("rendezvous identity is required")
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = defaultListenAddr
	}
	if cfg.RegistrationTTL <= 0 {
		cfg.RegistrationTTL = defaultRegistrationTTL
	}
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = defaultMaxConnections
	}
	if cfg.MaxRegistrations <= 0 {
		cfg.MaxRegistrations = defaultMaxRegistrations
	}
	if cfg.RateLimit <= 0 {
		cfg.RateLimit = defaultRateLimit
	}
	if cfg.RateBurst <= 0 {
		cfg.RateBurst = defaultRateBurst
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestTimeout
	}

	tlsConf, err := cfg.Identity.ServerTLSConfig(ALPN)
	if err != nil {
		return nil, fmt.Errorf("build rendezvous TLS config: %w", err)
	}
	ln, err := quic.ListenAddr(cfg.ListenAddr, tlsConf, serverQUICConfig())
	if err != nil {
		return nil, fmt.Errorf("listen rendezvous %s: %w", cfg.ListenAddr, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:         cfg,
		ln:          ln,
		ctx:         ctx,
		cancel:      cancel,
		connSlots:   make(chan struct{}, cfg.MaxConnections),
		regs:        make(map[string]*registration),
		conns:       make(map[*quic.Conn]struct{}),
		acceptDone:  make(chan struct{}),
		cleanupDone: make(chan struct{}),
	}
	go s.acceptLoop()
	go s.cleanupLoop()
	return s, nil
}

// Addr returns the bound UDP address.
func (s *Server) Addr() string {
	if s == nil || s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Close stops accepting connections, closes active connections, and waits for
// all server goroutines to exit. It is idempotent.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.cancel()
		s.closeErr = s.ln.Close()
		<-s.acceptDone

		s.mu.Lock()
		conns := make([]*quic.Conn, 0, len(s.conns))
		for conn := range s.conns {
			conns = append(conns, conn)
		}
		s.mu.Unlock()
		for _, conn := range conns {
			_ = conn.CloseWithError(0, "rendezvous server shutting down")
		}
		s.wg.Wait()
		<-s.cleanupDone
	})
	return s.closeErr
}

func (s *Server) acceptLoop() {
	defer close(s.acceptDone)
	for {
		conn, err := s.ln.Accept(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			log.Printf("rendezvous accept: %v", err)
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		select {
		case s.connSlots <- struct{}{}:
		default:
			_ = conn.CloseWithError(1, ErrorTooManyConnections)
			continue
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn *quic.Conn) {
	defer s.wg.Done()
	defer func() { <-s.connSlots }()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	defer conn.CloseWithError(0, "closed")

	pub, err := peerPublicKey(conn)
	if err != nil {
		_ = conn.CloseWithError(2, "unauthenticated")
		return
	}
	pubHex := hex.EncodeToString(pub)
	defer s.unregister(conn, pubHex)

	limiter := newTokenBucket(s.cfg.RateLimit, s.cfg.RateBurst)
	for {
		stream, err := conn.AcceptStream(s.ctx)
		if err != nil {
			return
		}
		s.handleStream(conn, pubHex, stream, limiter)
	}
}

func (s *Server) handleStream(conn *quic.Conn, pubHex string, stream *quic.Stream, limiter *tokenBucket) {
	// One request uses one bidirectional stream. Close our write side after the
	// response and cancel the receive side so the peer's stream credit is
	// released even when the client does not read the final FIN. Without this,
	// frequent wait/query polling can exhaust MaxIncomingStreams and stall new
	// control streams.
	defer stream.CancelRead(0)
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(s.cfg.RequestTimeout))
	_ = stream.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))

	var req Request
	if err := ReadMessage(stream, &req); err != nil {
		code := ErrorBadRequest
		if errors.Is(err, ErrMessageTooLarge) {
			code = ErrorMessageTooLarge
		}
		s.writeResponse(stream, errorResponse(code, err.Error()))
		return
	}
	if !limiter.Allow() {
		s.writeResponse(stream, errorResponse(ErrorRateLimited, "too many requests"))
		return
	}
	if req.Version != Version {
		s.writeResponse(stream, errorResponse(ErrorBadVersion, fmt.Sprintf("unsupported version %d", req.Version)))
		return
	}

	var resp Response
	switch req.Type {
	case TypeRegister:
		info, err := s.register(conn, pubHex, req.Name, req.Listen)
		if err != nil {
			resp = protocolErrorResponse(err)
			break
		}
		resp = Response{
			Version:       Version,
			Type:          TypeRegistered,
			Authenticated: true,
			OK:            true,
			Node:          &info,
		}
	case TypeQuery:
		peerPub, err := ValidatePublicKeyHex(req.PeerKey)
		if err != nil {
			resp = errorResponse(ErrorInvalidPublicKey, err.Error())
			break
		}
		info, err := s.query(conn, pubHex, hex.EncodeToString(peerPub))
		if err != nil {
			resp = protocolErrorResponse(err)
			break
		}
		resp = Response{
			Version:       Version,
			Type:          TypePeer,
			Authenticated: true,
			OK:            true,
			Peer:          &info,
		}
	default:
		resp = errorResponse(ErrorBadRequest, fmt.Sprintf("unsupported request type %q", req.Type))
	}
	s.writeResponse(stream, resp)
}

func (s *Server) writeResponse(stream *quic.Stream, resp Response) {
	_ = stream.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))
	_ = WriteMessage(stream, resp)
}

func (s *Server) register(conn *quic.Conn, pubHex, name, listen string) (NodeInfo, error) {
	if err := ValidateName(name); err != nil {
		return NodeInfo{}, &ServerError{Code: ErrorInvalidName, Message: err.Error()}
	}
	listenCanonical, listenFamily, err := ValidateListenAddress(listen)
	if err != nil {
		return NodeInfo{}, &ServerError{Code: ErrorInvalidAddress, Message: err.Error()}
	}
	observed, observedFamily, err := observedAddress(conn.RemoteAddr())
	if err != nil {
		return NodeInfo{}, &ServerError{Code: ErrorInvalidAddress, Message: err.Error()}
	}
	info := NodeInfo{
		PublicKey:      pubHex,
		Name:           name,
		Listen:         listenCanonical,
		ListenFamily:   listenFamily,
		Observed:       observed,
		ObservedFamily: observedFamily,
	}

	now := time.Now()
	var oldConn *quic.Conn
	s.mu.Lock()
	if existing, ok := s.regs[pubHex]; ok {
		if existing.conn != conn {
			oldConn = existing.conn
		}
	} else if len(s.regs) >= s.cfg.MaxRegistrations {
		s.mu.Unlock()
		return NodeInfo{}, &ServerError{Code: ErrorTooManyRegistrations, Message: "registration table is full"}
	}
	s.regs[pubHex] = &registration{
		info:      info,
		conn:      conn,
		expiresAt: now.Add(s.cfg.RegistrationTTL),
	}
	s.mu.Unlock()

	if oldConn != nil {
		_ = oldConn.CloseWithError(2, "registration replaced by a newer connection")
	}
	return info, nil
}

func (s *Server) query(conn *quic.Conn, callerHex, peerHex string) (NodeInfo, error) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	caller, ok := s.regs[callerHex]
	if !ok || caller.conn != conn {
		return NodeInfo{}, &ServerError{Code: ErrorNotRegistered, Message: "register before querying"}
	}
	if now.After(caller.expiresAt) {
		delete(s.regs, callerHex)
		return NodeInfo{}, &ServerError{Code: ErrorNotRegistered, Message: "registration expired"}
	}
	peer, ok := s.regs[peerHex]
	if !ok {
		return NodeInfo{}, &ServerError{Code: ErrorPeerNotFound, Message: "peer is not registered"}
	}
	if now.After(peer.expiresAt) {
		delete(s.regs, peerHex)
		return NodeInfo{}, &ServerError{Code: ErrorPeerNotFound, Message: "peer registration expired"}
	}
	return peer.info, nil
}

func (s *Server) unregister(conn *quic.Conn, pubHex string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reg, ok := s.regs[pubHex]; ok && reg.conn == conn {
		delete(s.regs, pubHex)
	}
}

func (s *Server) cleanupLoop() {
	defer close(s.cleanupDone)
	interval := s.cfg.RegistrationTTL / 2
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			for key, reg := range s.regs {
				if now.After(reg.expiresAt) {
					delete(s.regs, key)
				}
			}
			s.mu.Unlock()
		}
	}
}

func peerPublicKey(conn *quic.Conn) (ed25519.PublicKey, error) {
	state := conn.ConnectionState()
	if len(state.TLS.PeerCertificates) == 0 {
		return nil, errors.New("no authenticated client certificate")
	}
	return identity.PublicKeyFromCertificate([][]byte{state.TLS.PeerCertificates[0].Raw})
}

func observedAddress(addr net.Addr) (string, string, error) {
	udpAddr, ok := addr.(*net.UDPAddr)
	if !ok || udpAddr == nil {
		return "", "", fmt.Errorf("unexpected remote address type %T", addr)
	}
	ip, ok := netip.AddrFromSlice(udpAddr.IP)
	if !ok {
		return "", "", errors.New("remote address is not a valid IP")
	}
	observed := net.JoinHostPort(ip.String(), strconv.Itoa(udpAddr.Port))
	return ValidateObservedAddress(observed)
}

func protocolErrorResponse(err error) Response {
	var serverErr *ServerError
	if errors.As(err, &serverErr) {
		return errorResponse(serverErr.Code, serverErr.Message)
	}
	return errorResponse(ErrorInternal, "internal error")
}

func serverQUICConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams:       false,
		MaxIdleTimeout:        90 * time.Second,
		KeepAlivePeriod:       20 * time.Second,
		HandshakeIdleTimeout:  5 * time.Second,
		MaxIncomingStreams:    serverMaxIncomingStreams,
		MaxIncomingUniStreams: -1,
	}
}

type tokenBucket struct {
	mu     sync.Mutex
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rate float64, burst int) *tokenBucket {
	if rate <= 0 {
		rate = defaultRateLimit
	}
	if burst <= 0 {
		burst = defaultRateBurst
	}
	return &tokenBucket{
		rate:   rate,
		burst:  float64(burst),
		tokens: float64(burst),
		last:   time.Now(),
	}
}

func (b *tokenBucket) Allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * b.rate
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
