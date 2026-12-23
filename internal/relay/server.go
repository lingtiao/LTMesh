package relay

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

const (
	defaultListenAddr        = "0.0.0.0:7779"
	defaultRegistrationTTL   = 90 * time.Second
	defaultMaxConnections    = 1024
	defaultMaxRegistrations  = 4096
	defaultMaxSessions       = 1024
	defaultRequestTimeout    = 5 * time.Second
	defaultSessionSetup      = 10 * time.Second
	defaultSessionIdle       = 2 * time.Minute
	defaultMaxSessionBytes   = 64 << 20
	defaultQueueCapacity     = 32
	defaultControlRate       = 10.0
	defaultControlBurst      = 20
	defaultFrameRate         = 2000.0
	defaultFrameBurst        = 4000
	defaultByteRate          = 4 << 20
	defaultByteBurst         = 8 << 20
	relayMaxIncomingStreams  = 256
	relayStreamReceiveWindow = 64 << 10
	relayConnReceiveWindow   = 256 << 10
)

var (
	errSessionRejected = errors.New("target rejected relay session")
	errPeerUnreachable = errors.New("target is unreachable")
)

// Config configures a relay server.
type Config struct {
	Identity *identity.Identity
	// ListenAddr is the UDP/QUIC listen address. Empty selects 0.0.0.0:7779.
	ListenAddr string
	// RegistrationTTL bounds how long a registration remains valid without a
	// refresh. Zero selects 90s.
	RegistrationTTL  time.Duration
	MaxConnections   int
	MaxRegistrations int
	MaxSessions      int
	// RequestTimeout bounds one control request/response.
	RequestTimeout time.Duration
	// SessionSetupTimeout bounds target acceptance and data-stream setup.
	SessionSetupTimeout time.Duration
	// SessionIdleTimeout closes sessions with no forwarded frames.
	SessionIdleTimeout time.Duration
	// MaxSessionBytes bounds total payload bytes forwarded by one session.
	MaxSessionBytes int64
	// QueueCapacity bounds frames buffered per direction.
	QueueCapacity int
	// RateLimit/RateBurst configure the per-connection control token bucket.
	RateLimit float64
	RateBurst int
	// FrameRate/FrameBurst and ByteRate/ByteBurst configure per-node data limits.
	FrameRate  float64
	FrameBurst int
	ByteRate   float64
	ByteBurst  int
	// OnFrame is an optional diagnostic hook. It receives each validated opaque
	// relay frame before forwarding; it must not log or retain payloads in
	// production.
	OnFrame func(Frame)
}

type registration struct {
	conn      *clientConn
	expiresAt time.Time
}

type clientConn struct {
	server         *Server
	conn           *quic.Conn
	pubHex         string
	controlLimiter *tokenBucket
	dataLimiter    *dataLimiter
}

type session struct {
	server *Server
	id     [SessionIDSize]byte

	initiator *clientConn
	target    *clientConn

	createdAt    time.Time
	lastActivity time.Time
	active       bool
	bytes        uint64

	initiatorStream *quic.Stream
	targetStream    *quic.Stream

	initiatorNextSeq uint64
	targetNextSeq    uint64

	done      chan struct{}
	closeOnce sync.Once
	startOnce sync.Once
	mu        sync.Mutex
}

// Server is a self-hosted authenticated relay. It forwards opaque E2E frames
// only between registered node public keys and never parses TUN plaintext.
type Server struct {
	cfg Config
	ln  *quic.Listener

	ctx    context.Context
	cancel context.CancelFunc

	connSlots chan struct{}
	wg        sync.WaitGroup

	mu       sync.Mutex
	regs     map[string]*registration
	conns    map[*quic.Conn]*clientConn
	sessions map[[SessionIDSize]byte]*session

	acceptDone  chan struct{}
	cleanupDone chan struct{}

	closeOnce sync.Once
	closeErr  error
}

// Listen starts a relay server and its accept/cleanup goroutines.
func Listen(cfg Config) (*Server, error) {
	if cfg.Identity == nil {
		return nil, errors.New("relay identity is required")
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
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = defaultMaxSessions
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestTimeout
	}
	if cfg.SessionSetupTimeout <= 0 {
		cfg.SessionSetupTimeout = defaultSessionSetup
	}
	if cfg.SessionIdleTimeout <= 0 {
		cfg.SessionIdleTimeout = defaultSessionIdle
	}
	if cfg.MaxSessionBytes <= 0 {
		cfg.MaxSessionBytes = defaultMaxSessionBytes
	}
	if cfg.QueueCapacity <= 0 {
		cfg.QueueCapacity = defaultQueueCapacity
	}
	if cfg.RateLimit <= 0 {
		cfg.RateLimit = defaultControlRate
	}
	if cfg.RateBurst <= 0 {
		cfg.RateBurst = defaultControlBurst
	}
	if cfg.FrameRate <= 0 {
		cfg.FrameRate = defaultFrameRate
	}
	if cfg.FrameBurst <= 0 {
		cfg.FrameBurst = defaultFrameBurst
	}
	if cfg.ByteRate <= 0 {
		cfg.ByteRate = defaultByteRate
	}
	if cfg.ByteBurst <= 0 {
		cfg.ByteBurst = defaultByteBurst
	}

	tlsConf, err := cfg.Identity.ServerTLSConfig(ALPN)
	if err != nil {
		return nil, fmt.Errorf("build relay TLS config: %w", err)
	}
	ln, err := quic.ListenAddr(cfg.ListenAddr, tlsConf, serverQUICConfig())
	if err != nil {
		return nil, fmt.Errorf("listen relay %s: %w", cfg.ListenAddr, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:         cfg,
		ln:          ln,
		ctx:         ctx,
		cancel:      cancel,
		connSlots:   make(chan struct{}, cfg.MaxConnections),
		regs:        make(map[string]*registration),
		conns:       make(map[*quic.Conn]*clientConn),
		sessions:    make(map[[SessionIDSize]byte]*session),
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

// Close stops accepting, closes active connections and sessions, and waits for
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
		conns := make([]*clientConn, 0, len(s.conns))
		for _, cc := range s.conns {
			conns = append(conns, cc)
		}
		s.mu.Unlock()
		for _, cc := range conns {
			_ = cc.conn.CloseWithError(0, "relay server shutting down")
		}

		// Wait for the cleanup loop before waiting on wg: the cleanup loop can
		// close sessions and spawn notification goroutines that are tracked by
		// wg.
		<-s.cleanupDone

		s.mu.Lock()
		sessions := make([]*session, 0, len(s.sessions))
		for _, sess := range s.sessions {
			sessions = append(sessions, sess)
		}
		s.mu.Unlock()
		for _, sess := range sessions {
			s.closeSession(sess, ErrorSessionClosed, "relay server shutting down")
		}
		s.wg.Wait()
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
			log.Printf("relay accept: %v", err)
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
		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn *quic.Conn) {
	defer s.wg.Done()
	defer func() { <-s.connSlots }()
	defer conn.CloseWithError(0, "closed")

	pub, err := peerPublicKey(conn)
	if err != nil {
		_ = conn.CloseWithError(2, "unauthenticated")
		return
	}
	cc := &clientConn{
		server:         s,
		conn:           conn,
		pubHex:         hex.EncodeToString(pub),
		controlLimiter: newTokenBucket(s.cfg.RateLimit, s.cfg.RateBurst),
		dataLimiter:    newDataLimiter(s.cfg.FrameRate, s.cfg.FrameBurst, s.cfg.ByteRate, s.cfg.ByteBurst),
	}
	s.mu.Lock()
	s.conns[conn] = cc
	s.mu.Unlock()
	defer s.removeConn(cc)
	defer s.unregisterClient(cc)
	defer s.closeSessionsForClient(cc)

	for {
		stream, err := conn.AcceptStream(s.ctx)
		if err != nil {
			return
		}
		var header [4]byte
		_ = stream.SetReadDeadline(time.Now().Add(s.cfg.RequestTimeout))
		if _, err := io.ReadFull(stream, header[:]); err != nil {
			_ = stream.Close()
			continue
		}
		if string(header[:]) == DataStreamMagic {
			s.handleDataStream(cc, stream)
			continue
		}
		s.wg.Add(1)
		go func(stream *quic.Stream, header [4]byte) {
			defer s.wg.Done()
			s.handleControlStream(cc, stream, header)
		}(stream, header)
	}
}

func (s *Server) handleControlStream(cc *clientConn, stream *quic.Stream, header [4]byte) {
	// One request uses one stream. Release the receive side after the response
	// so a polling client cannot exhaust MaxIncomingStreams while waiting for a
	// peer to register.
	defer stream.CancelRead(0)
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(s.cfg.RequestTimeout))
	_ = stream.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))

	msg, err := readControlBody(stream, header)
	if err != nil {
		code := ErrorBadRequest
		if errors.Is(err, ErrMessageTooLarge) {
			code = ErrorMessageTooLarge
		}
		s.writeControl(stream, errorControl(code, err.Error()))
		return
	}
	if !cc.controlLimiter.Allow() {
		s.writeControl(stream, errorControl(ErrorRateLimited, "too many relay control requests"))
		return
	}
	if msg.Version != Version {
		s.writeControl(stream, errorControl(ErrorBadVersion, fmt.Sprintf("unsupported version %d", msg.Version)))
		return
	}

	var resp ControlMessage
	switch msg.Type {
	case TypeRegister:
		resp = s.handleRegister(cc)
	case TypeSessionOpen:
		resp = s.handleSessionOpen(cc, msg)
	case TypeSessionClose:
		resp = s.handleSessionClose(cc, msg)
	default:
		resp = errorControl(ErrorBadRequest, fmt.Sprintf("unsupported request type %q", msg.Type))
	}
	s.writeControl(stream, resp)
}

func (s *Server) writeControl(stream *quic.Stream, msg ControlMessage) {
	_ = stream.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))
	_ = WriteControl(stream, msg)
}

func (s *Server) handleRegister(cc *clientConn) ControlMessage {
	now := time.Now()
	var oldConn *clientConn
	s.mu.Lock()
	if existing, ok := s.regs[cc.pubHex]; ok {
		if existing.conn != cc {
			oldConn = existing.conn
		}
	} else if len(s.regs) >= s.cfg.MaxRegistrations {
		s.mu.Unlock()
		return errorControl(ErrorTooManyRegistrations, "relay registration table is full")
	}
	s.regs[cc.pubHex] = &registration{conn: cc, expiresAt: now.Add(s.cfg.RegistrationTTL)}
	s.mu.Unlock()
	if oldConn != nil {
		_ = oldConn.conn.CloseWithError(2, "relay registration replaced by a newer connection")
	}
	log.Printf("relay registered node=%s", cc.pubHex)
	return ControlMessage{
		Version:       Version,
		Type:          TypeRegistered,
		Authenticated: true,
		OK:            true,
		PublicKey:     cc.pubHex,
	}
}

func (s *Server) handleSessionOpen(cc *clientConn, msg ControlMessage) ControlMessage {
	peerPub, err := ValidatePublicKeyHex(msg.PeerKey)
	if err != nil {
		return errorControl(ErrorInvalidPublicKey, err.Error())
	}
	sessionID, err := ValidateSessionIDHex(msg.SessionID)
	if err != nil {
		return errorControl(ErrorInvalidSessionID, err.Error())
	}
	targetHex := hex.EncodeToString(peerPub)
	if targetHex == cc.pubHex {
		return errorControl(ErrorBadRequest, "cannot open a relay session to self")
	}
	if !s.isRegistered(cc) {
		return errorControl(ErrorNotRegistered, "register before opening a relay session")
	}
	target, err := s.targetConn(targetHex)
	if err != nil {
		return errorControl(ErrorPeerNotRegistered, err.Error())
	}

	now := time.Now()
	s.mu.Lock()
	if _, exists := s.sessions[sessionID]; exists {
		s.mu.Unlock()
		return errorControl(ErrorSessionExists, "relay session ID already exists")
	}
	if len(s.sessions) >= s.cfg.MaxSessions {
		s.mu.Unlock()
		return errorControl(ErrorTooManySessions, "relay session table is full")
	}
	sess := &session{
		server:       s,
		id:           sessionID,
		initiator:    cc,
		target:       target,
		createdAt:    now,
		lastActivity: now,
		done:         make(chan struct{}),
	}
	s.sessions[sessionID] = sess
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(s.ctx, s.cfg.SessionSetupTimeout)
	defer cancel()
	stop := context.AfterFunc(cc.conn.Context(), cancel)
	defer stop()
	accepted, err := s.openSessionRequest(ctx, target, cc.pubHex, sessionID)
	if err != nil {
		switch {
		case errors.Is(err, errSessionRejected):
			s.closeSession(sess, ErrorSessionRejected, err.Error())
			return errorControl(ErrorSessionRejected, err.Error())
		case errors.Is(err, context.DeadlineExceeded):
			s.closeSession(sess, ErrorSessionTimeout, err.Error())
			return errorControl(ErrorSessionTimeout, err.Error())
		default:
			s.closeSession(sess, ErrorPeerUnreachable, err.Error())
			return errorControl(ErrorPeerUnreachable, err.Error())
		}
	}
	if !accepted {
		s.closeSession(sess, ErrorSessionRejected, "target rejected relay session")
		return errorControl(ErrorSessionRejected, "target rejected relay session")
	}

	// The target may have sent session_close while we were waiting for its
	// response, and the cleanup loop may have timed out a pending session.
	// Never revive a session that is no longer in the table.
	s.mu.Lock()
	stillCurrent := s.sessions[sessionID] == sess
	s.mu.Unlock()
	if !stillCurrent {
		return errorControl(ErrorSessionClosed, "relay session was closed while target was accepting")
	}

	sess.mu.Lock()
	select {
	case <-sess.done:
		sess.mu.Unlock()
		return errorControl(ErrorSessionClosed, "relay session was closed while target was accepting")
	default:
	}
	sess.active = true
	sess.lastActivity = time.Now()
	sess.mu.Unlock()
	s.maybeStartForwarding(sess)
	log.Printf("relay session opened session=%s initiator=%s target=%s", SessionIDString(sessionID), cc.pubHex, targetHex)
	return ControlMessage{
		Version:       Version,
		Type:          TypeSessionOpened,
		Authenticated: true,
		OK:            true,
		PeerKey:       targetHex,
		SessionID:     SessionIDString(sessionID),
	}
}

func (s *Server) openSessionRequest(ctx context.Context, target *clientConn, initiatorHex string, sessionID [SessionIDSize]byte) (bool, error) {
	stream, err := target.conn.OpenStreamSync(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, fmt.Errorf("%w: open target control stream: %v", errPeerUnreachable, err)
	}
	defer stream.Close()
	stopCancel := context.AfterFunc(ctx, func() {
		stream.CancelRead(0)
		stream.CancelWrite(0)
	})
	defer stopCancel()
	_ = stream.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))
	if err := WriteControl(stream, ControlMessage{
		Version:       Version,
		Type:          TypeSessionRequest,
		Authenticated: true,
		PeerKey:       initiatorHex,
		SessionID:     SessionIDString(sessionID),
	}); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, fmt.Errorf("%w: write session request: %v", errPeerUnreachable, err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(s.cfg.SessionSetupTimeout))
	resp, err := ReadControl(stream)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, fmt.Errorf("%w: read session response: %v", errPeerUnreachable, err)
	}
	if resp.Version != Version || !resp.Authenticated || resp.SessionID != SessionIDString(sessionID) {
		return false, fmt.Errorf("%w: invalid session response", errSessionRejected)
	}
	if resp.Type == TypeSessionAccept && resp.OK {
		return true, nil
	}
	if resp.Type == TypeSessionReject || resp.Type == TypeError {
		if resp.Error != "" {
			return false, fmt.Errorf("%w: %s", errSessionRejected, resp.Error)
		}
		return false, errSessionRejected
	}
	return false, fmt.Errorf("%w: target returned an invalid session response", errSessionRejected)
}

func (s *Server) handleSessionClose(cc *clientConn, msg ControlMessage) ControlMessage {
	sessionID, err := ValidateSessionIDHex(msg.SessionID)
	if err != nil {
		return errorControl(ErrorInvalidSessionID, err.Error())
	}
	sess := s.sessionByID(sessionID)
	if sess == nil {
		return errorControl(ErrorSessionNotFound, "relay session not found")
	}
	if sess.initiator != cc && sess.target != cc {
		return errorControl(ErrorBadRequest, "not a participant in this relay session")
	}
	s.closeSession(sess, ErrorSessionClosed, "peer closed relay session")
	return ControlMessage{
		Version:       Version,
		Type:          TypeSessionClosed,
		Authenticated: true,
		OK:            true,
		SessionID:     SessionIDString(sessionID),
	}
}

func (s *Server) handleDataStream(cc *clientConn, stream *quic.Stream) {
	// handleConn already consumed the 4-byte data-stream magic.
	var sessionID [SessionIDSize]byte
	_ = stream.SetReadDeadline(time.Now().Add(s.cfg.RequestTimeout))
	_, err := io.ReadFull(stream, sessionID[:])
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		_ = stream.Close()
		return
	}
	sess := s.sessionByID(sessionID)
	if sess == nil {
		_ = stream.Close()
		return
	}
	if err := sess.setStream(cc, stream); err != nil {
		_ = stream.Close()
		return
	}
	s.maybeStartForwarding(sess)
}

func (sess *session) setStream(cc *clientConn, stream *quic.Stream) error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	select {
	case <-sess.done:
		return errors.New("relay session is closed")
	default:
	}
	switch cc {
	case sess.initiator:
		if sess.initiatorStream != nil {
			return errors.New("duplicate initiator data stream")
		}
		sess.initiatorStream = stream
		return nil
	case sess.target:
		if sess.targetStream != nil {
			return errors.New("duplicate target data stream")
		}
		sess.targetStream = stream
		return nil
	default:
		return errors.New("not a participant in this relay session")
	}
}

func (s *Server) maybeStartForwarding(sess *session) {
	sess.mu.Lock()
	if !sess.active || sess.initiatorStream == nil || sess.targetStream == nil {
		sess.mu.Unlock()
		return
	}
	select {
	case <-sess.done:
		sess.mu.Unlock()
		return
	default:
	}
	initiatorStream := sess.initiatorStream
	targetStream := sess.targetStream
	sess.mu.Unlock()

	sess.startOnce.Do(func() {
		queueIT := newFrameQueue(s.cfg.QueueCapacity)
		queueTI := newFrameQueue(s.cfg.QueueCapacity)
		s.wg.Add(4)
		go s.readFrames(sess, initiatorStream, queueIT, true)
		go s.writeFrames(sess, targetStream, queueIT)
		go s.readFrames(sess, targetStream, queueTI, false)
		go s.writeFrames(sess, initiatorStream, queueTI)
	})
}

func (s *Server) readFrames(sess *session, src *quic.Stream, queue *frameQueue, fromInitiator bool) {
	defer s.wg.Done()
	for {
		frame, err := ReadFrame(src)
		if err != nil {
			s.closeSession(sess, ErrorPeerUnreachable, "relay data stream closed")
			return
		}
		if frame.Version != Version || frame.SessionID != sess.id ||
			(frame.Type != FrameTypeHandshake && frame.Type != FrameTypeData) {
			s.closeSession(sess, ErrorBadRequest, "invalid relay frame")
			return
		}
		var expected *uint64
		var limiter *dataLimiter
		if fromInitiator {
			expected = &sess.initiatorNextSeq
			limiter = sess.initiator.dataLimiter
		} else {
			expected = &sess.targetNextSeq
			limiter = sess.target.dataLimiter
		}
		if frame.Sequence != *expected {
			s.closeSession(sess, ErrorBadRequest, "unexpected relay frame sequence")
			return
		}
		*expected++
		if !limiter.Allow(len(frame.Payload)) {
			s.closeSession(sess, ErrorRateLimited, "relay data rate limit exceeded")
			return
		}
		if !sess.addBytes(uint64(len(frame.Payload))) {
			s.closeSession(sess, ErrorRateLimited, "relay session byte budget exceeded")
			return
		}
		if s.cfg.OnFrame != nil {
			s.cfg.OnFrame(frame)
		}
		if !queue.Push(frame) {
			s.closeSession(sess, ErrorQueueFull, "relay queue full")
			return
		}
	}
}

func (s *Server) writeFrames(sess *session, dst *quic.Stream, queue *frameQueue) {
	defer s.wg.Done()
	for {
		frame, ok := queue.Pop(sess.done)
		if !ok {
			return
		}
		_ = dst.SetWriteDeadline(time.Now().Add(s.cfg.RequestTimeout))
		if err := WriteFrame(dst, frame); err != nil {
			s.closeSession(sess, ErrorPeerUnreachable, "relay write failed")
			return
		}
	}
}

func (sess *session) addBytes(n uint64) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.bytes+n > uint64(sess.server.cfg.MaxSessionBytes) {
		return false
	}
	sess.bytes += n
	sess.lastActivity = time.Now()
	return true
}

func (sess *session) isIdle(now time.Time, timeout time.Duration) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.active && now.Sub(sess.lastActivity) > timeout
}

func (sess *session) isSetupExpired(now time.Time, timeout time.Duration) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if now.Sub(sess.createdAt) <= timeout {
		return false
	}
	return !sess.active || sess.initiatorStream == nil || sess.targetStream == nil
}

func (s *Server) closeSession(sess *session, code, message string) {
	if sess == nil {
		return
	}
	sess.closeOnce.Do(func() {
		sess.mu.Lock()
		sess.active = false
		initiatorStream := sess.initiatorStream
		targetStream := sess.targetStream
		sess.initiatorStream = nil
		sess.targetStream = nil
		close(sess.done)
		sess.mu.Unlock()

		s.mu.Lock()
		if s.sessions[sess.id] == sess {
			delete(s.sessions, sess.id)
		}
		s.mu.Unlock()

		closeStream(initiatorStream)
		closeStream(targetStream)
		log.Printf("relay session closed session=%s code=%s", SessionIDString(sess.id), code)
		s.notifySessionClosed(sess, code, message)
	})
}

func (s *Server) notifySessionClosed(sess *session, code, message string) {
	for _, cc := range []*clientConn{sess.initiator, sess.target} {
		if cc == nil {
			continue
		}
		s.wg.Add(1)
		go func(cc *clientConn) {
			defer s.wg.Done()
			ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
			defer cancel()
			stream, err := cc.conn.OpenStreamSync(ctx)
			if err != nil {
				return
			}
			defer stream.Close()
			_ = stream.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = WriteControl(stream, ControlMessage{
				Version:       Version,
				Type:          TypeSessionClosed,
				Authenticated: true,
				OK:            false,
				SessionID:     SessionIDString(sess.id),
				ErrorCode:     code,
				Error:         message,
			})
		}(cc)
	}
}

func (s *Server) closeSessionsForClient(cc *clientConn) {
	s.mu.Lock()
	var sessions []*session
	for _, sess := range s.sessions {
		if sess.initiator == cc || sess.target == cc {
			sessions = append(sessions, sess)
		}
	}
	s.mu.Unlock()
	for _, sess := range sessions {
		s.closeSession(sess, ErrorPeerUnreachable, "relay peer disconnected")
	}
}

func (s *Server) cleanupLoop() {
	defer close(s.cleanupDone)
	interval := s.cfg.RegistrationTTL / 2
	if half := s.cfg.SessionSetupTimeout / 2; half < interval {
		interval = half
	}
	if half := s.cfg.SessionIdleTimeout / 2; half < interval {
		interval = half
	}
	if interval > 5*time.Second {
		interval = 5 * time.Second
	}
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
			var expiredSessions []*session
			s.mu.Lock()
			expiredConns := make(map[*clientConn]struct{})
			for pubHex, reg := range s.regs {
				if now.After(reg.expiresAt) {
					delete(s.regs, pubHex)
					expiredConns[reg.conn] = struct{}{}
				}
			}
			for _, sess := range s.sessions {
				_, initiatorExpired := expiredConns[sess.initiator]
				_, targetExpired := expiredConns[sess.target]
				if initiatorExpired || targetExpired ||
					sess.isIdle(now, s.cfg.SessionIdleTimeout) ||
					sess.isSetupExpired(now, s.cfg.SessionSetupTimeout) {
					expiredSessions = append(expiredSessions, sess)
				}
			}
			s.mu.Unlock()
			for _, sess := range expiredSessions {
				s.closeSession(sess, ErrorSessionTimeout, "relay session timed out")
			}
		}
	}
}

func (s *Server) isRegistered(cc *clientConn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	reg, ok := s.regs[cc.pubHex]
	return ok && reg.conn == cc && time.Now().Before(reg.expiresAt)
}

func (s *Server) targetConn(pubHex string) (*clientConn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reg, ok := s.regs[pubHex]
	if !ok || time.Now().After(reg.expiresAt) {
		return nil, errors.New("target is not registered")
	}
	if reg.conn == nil || reg.conn.conn.Context().Err() != nil {
		return nil, errors.New("target connection is unavailable")
	}
	return reg.conn, nil
}

func (s *Server) sessionByID(id [SessionIDSize]byte) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[id]
}

func (s *Server) removeConn(cc *clientConn) {
	s.mu.Lock()
	delete(s.conns, cc.conn)
	s.mu.Unlock()
}

func (s *Server) unregisterClient(cc *clientConn) {
	s.mu.Lock()
	if reg, ok := s.regs[cc.pubHex]; ok && reg.conn == cc {
		delete(s.regs, cc.pubHex)
	}
	s.mu.Unlock()
}

func peerPublicKey(conn *quic.Conn) (ed25519.PublicKey, error) {
	state := conn.ConnectionState()
	if len(state.TLS.PeerCertificates) == 0 {
		return nil, errors.New("no authenticated client certificate")
	}
	return identity.PublicKeyFromCertificate([][]byte{state.TLS.PeerCertificates[0].Raw})
}

func closeStream(stream *quic.Stream) {
	if stream == nil {
		return
	}
	stream.CancelRead(0)
	stream.CancelWrite(0)
	_ = stream.Close()
}

func serverQUICConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams:                false,
		MaxIdleTimeout:                 90 * time.Second,
		KeepAlivePeriod:                20 * time.Second,
		HandshakeIdleTimeout:           5 * time.Second,
		MaxIncomingStreams:             relayMaxIncomingStreams,
		MaxIncomingUniStreams:          -1,
		InitialStreamReceiveWindow:     relayStreamReceiveWindow,
		MaxStreamReceiveWindow:         relayStreamReceiveWindow,
		InitialConnectionReceiveWindow: relayConnReceiveWindow,
		MaxConnectionReceiveWindow:     relayConnReceiveWindow,
	}
}
