package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/e2e"
	"ltmesh/internal/identity"
)

const (
	defaultHandshakeTimeout   = 10 * time.Second
	defaultFrameTimeout       = 10 * time.Second
	defaultSessionOpenTimeout = 15 * time.Second
)

type incomingSession struct {
	id  [SessionIDSize]byte
	err error
}

// Client is one authenticated QUIC connection to a relay server. It supports
// one active relay session at a time with the configured peer public key.
type Client struct {
	conn     *quic.Conn
	identity *identity.Identity
	peerKey  ed25519.PublicKey

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	active    *Session
	pending   bool
	pendingID [SessionIDSize]byte
	incoming  chan incomingSession

	closeOnce sync.Once
	closeErr  error
}

// Dial connects to a relay server using the caller's QUIC transport. The
// server's Ed25519 public key is pinned; the client presents its own
// self-signed Ed25519 certificate.
func Dial(ctx context.Context, transport *quic.Transport, serverAddr *net.UDPAddr, id *identity.Identity, serverKey ed25519.PublicKey, peerKey ed25519.PublicKey) (*Client, error) {
	if transport == nil {
		return nil, errors.New("QUIC transport is required")
	}
	if serverAddr == nil {
		return nil, errors.New("relay server address is required")
	}
	if id == nil {
		return nil, errors.New("identity is required")
	}
	if len(serverKey) != ed25519.PublicKeySize {
		return nil, errors.New("pinned relay server key is required")
	}
	if len(peerKey) != ed25519.PublicKeySize {
		return nil, errors.New("authorized peer public key is required")
	}
	tlsConf, err := id.TLSConfigWithALPN(false, serverKey, ALPN)
	if err != nil {
		return nil, err
	}
	conn, err := transport.Dial(ctx, serverAddr, tlsConf, clientQUICConfig())
	if err != nil {
		return nil, fmt.Errorf("dial relay %s: %w", serverAddr, err)
	}
	clientCtx, cancel := context.WithCancel(context.Background())
	c := &Client{
		conn:     conn,
		identity: id,
		peerKey:  append(ed25519.PublicKey(nil), peerKey...),
		ctx:      clientCtx,
		cancel:   cancel,
		incoming: make(chan incomingSession, 1),
	}
	go c.controlLoop()
	return c, nil
}

// Register registers this authenticated node with the relay server.
func (c *Client) Register(ctx context.Context) (string, error) {
	resp, err := c.doControl(ctx, ControlMessage{
		Version: Version,
		Type:    TypeRegister,
	})
	if err != nil {
		return "", err
	}
	if resp.Type != TypeRegistered || resp.PublicKey != c.identity.PublicKeyHex() {
		return "", errors.New("relay register response has the wrong node public key")
	}
	return resp.PublicKey, nil
}

// OpenSession opens a relay session to the configured peer. The caller is the
// E2E initiator.
func (c *Client) OpenSession(ctx context.Context, peerKey ed25519.PublicKey) (*Session, error) {
	if c == nil {
		return nil, errors.New("relay client is nil")
	}
	if !bytes.Equal(peerKey, c.peerKey) {
		return nil, errors.New("relay session peer does not match the authorized --peer-key")
	}
	var sessionID [SessionIDSize]byte
	if _, err := rand.Read(sessionID[:]); err != nil {
		return nil, fmt.Errorf("generate relay session ID: %w", err)
	}
	c.mu.Lock()
	if c.active != nil || c.pending {
		c.mu.Unlock()
		return nil, errors.New("relay client already has an active or pending session")
	}
	c.pending = true
	c.pendingID = sessionID
	c.mu.Unlock()

	openCtx, cancelOpen := context.WithTimeout(ctx, defaultSessionOpenTimeout)
	defer cancelOpen()
	resp, err := c.doControlWithTimeout(openCtx, ControlMessage{
		Version:   Version,
		Type:      TypeSessionOpen,
		PeerKey:   hex.EncodeToString(peerKey),
		SessionID: SessionIDString(sessionID),
	}, defaultSessionOpenTimeout)
	if err != nil {
		c.clearPending()
		return nil, err
	}
	if resp.Type != TypeSessionOpened || resp.SessionID != SessionIDString(sessionID) || resp.PeerKey != hex.EncodeToString(peerKey) {
		c.clearPending()
		return nil, errors.New("relay session open response mismatch")
	}
	stream, err := c.conn.OpenStreamSync(openCtx)
	if err != nil {
		c.clearPending()
		return nil, fmt.Errorf("open relay data stream: %w", err)
	}
	if err := WriteDataStreamHeader(stream, sessionID); err != nil {
		_ = stream.Close()
		c.clearPending()
		return nil, fmt.Errorf("write relay data stream header: %w", err)
	}
	e2eSession, err := e2e.NewInitiator(c.identity, peerKey, sessionID)
	if err != nil {
		_ = stream.Close()
		c.clearPending()
		return nil, err
	}
	sess := &Session{
		client:    c,
		id:        sessionID,
		stream:    stream,
		initiator: true,
		e2e:       e2eSession,
		done:      make(chan struct{}),
	}
	c.mu.Lock()
	c.active = sess
	c.pending = false
	c.pendingID = [SessionIDSize]byte{}
	c.mu.Unlock()
	return sess, nil
}

// AcceptSession waits for an incoming relay session request from the
// configured peer, accepts it, and returns the responder-side session.
func (c *Client) AcceptSession(ctx context.Context) (*Session, error) {
	if c == nil {
		return nil, errors.New("relay client is nil")
	}
	select {
	case event := <-c.incoming:
		if event.err != nil {
			return nil, event.err
		}
		openCtx, cancelOpen := context.WithTimeout(ctx, defaultSessionOpenTimeout)
		defer cancelOpen()
		stream, err := c.conn.OpenStreamSync(openCtx)
		if err != nil {
			c.clearPending()
			return nil, fmt.Errorf("open relay data stream: %w", err)
		}
		if err := WriteDataStreamHeader(stream, event.id); err != nil {
			_ = stream.Close()
			c.clearPending()
			return nil, fmt.Errorf("write relay data stream header: %w", err)
		}
		e2eSession, err := e2e.NewResponder(c.identity, c.peerKey, event.id)
		if err != nil {
			_ = stream.Close()
			c.clearPending()
			return nil, err
		}
		sess := &Session{
			client:    c,
			id:        event.id,
			stream:    stream,
			initiator: false,
			e2e:       e2eSession,
			done:      make(chan struct{}),
		}
		c.mu.Lock()
		c.active = sess
		c.pending = false
		c.pendingID = [SessionIDSize]byte{}
		c.mu.Unlock()
		return sess, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, errors.New("relay client is closed")
	}
}

// Close closes the relay connection and any active session.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.cancel()
		c.mu.Lock()
		active := c.active
		c.mu.Unlock()
		if active != nil {
			active.CloseWithError(errors.New("relay client closed"))
		}
		if c.conn != nil {
			c.closeErr = c.conn.CloseWithError(0, "closed")
		}
	})
	return c.closeErr
}

// RemoteAddr returns the relay server's UDP address.
func (c *Client) RemoteAddr() string {
	if c == nil || c.conn == nil {
		return ""
	}
	return c.conn.RemoteAddr().String()
}

func (c *Client) doControl(ctx context.Context, msg ControlMessage) (ControlMessage, error) {
	return c.doControlWithTimeout(ctx, msg, defaultRequestTimeout)
}

func (c *Client) doControlWithTimeout(ctx context.Context, msg ControlMessage, timeout time.Duration) (ControlMessage, error) {
	if c == nil || c.conn == nil {
		return ControlMessage{}, errors.New("relay client is closed")
	}
	deadline := controlDeadline(ctx, timeout)
	reqCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	stream, err := c.conn.OpenStreamSync(reqCtx)
	if err != nil {
		return ControlMessage{}, fmt.Errorf("open relay control stream: %w", err)
	}
	defer stream.Close()
	_ = stream.SetReadDeadline(deadline)
	_ = stream.SetWriteDeadline(deadline)
	if err := WriteControl(stream, msg); err != nil {
		return ControlMessage{}, fmt.Errorf("write relay control: %w", err)
	}
	resp, err := ReadControl(stream)
	if err != nil {
		return ControlMessage{}, fmt.Errorf("read relay control: %w", err)
	}
	if resp.Version != Version {
		return resp, fmt.Errorf("relay response version %d, want %d", resp.Version, Version)
	}
	if !resp.Authenticated {
		return resp, errors.New("relay server did not authenticate this client")
	}
	if !resp.OK {
		return resp, &Error{Code: resp.ErrorCode, Message: resp.Error}
	}
	return resp, nil
}

func (c *Client) controlLoop() {
	defer func() {
		c.mu.Lock()
		active := c.active
		pending := c.pending
		c.pending = false
		c.pendingID = [SessionIDSize]byte{}
		c.mu.Unlock()
		if active != nil {
			active.CloseWithError(errors.New("relay connection closed"))
		}
		if pending {
			select {
			case c.incoming <- incomingSession{err: errors.New("relay connection closed")}:
			default:
			}
		}
	}()
	for {
		stream, err := c.conn.AcceptStream(c.ctx)
		if err != nil {
			return
		}
		c.handleServerControl(stream)
	}
}

func (c *Client) handleServerControl(stream *quic.Stream) {
	// Release the inbound stream credit once the server control message has
	// been handled; the server may open many such streams over the connection's
	// lifetime.
	defer stream.CancelRead(0)
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(defaultRequestTimeout))
	_ = stream.SetWriteDeadline(time.Now().Add(defaultRequestTimeout))
	msg, err := ReadControl(stream)
	if err != nil || msg.Version != Version || !msg.Authenticated {
		return
	}
	switch msg.Type {
	case TypeSessionRequest:
		c.handleSessionRequest(stream, msg)
	case TypeSessionClosed:
		c.handleSessionClosed(msg)
	}
}

func (c *Client) handleSessionRequest(stream *quic.Stream, msg ControlMessage) {
	sessionID, err := ValidateSessionIDHex(msg.SessionID)
	if err != nil {
		c.rejectSession(stream, msg.SessionID, ErrorInvalidSessionID, err.Error())
		return
	}
	peerPub, err := ValidatePublicKeyHex(msg.PeerKey)
	if err != nil {
		c.rejectSession(stream, msg.SessionID, ErrorInvalidPublicKey, err.Error())
		return
	}
	if !bytes.Equal(peerPub, c.peerKey) {
		c.rejectSession(stream, msg.SessionID, ErrorSessionRejected, "initiator is not the authorized peer")
		return
	}
	c.mu.Lock()
	if c.active != nil || c.pending {
		c.mu.Unlock()
		c.rejectSession(stream, msg.SessionID, ErrorSessionRejected, "relay client already has an active or pending session")
		return
	}
	c.pending = true
	c.pendingID = sessionID
	c.mu.Unlock()
	if err := WriteControl(stream, ControlMessage{
		Version:       Version,
		Type:          TypeSessionAccept,
		Authenticated: true,
		OK:            true,
		SessionID:     SessionIDString(sessionID),
	}); err != nil {
		c.clearPending()
		return
	}
	select {
	case c.incoming <- incomingSession{id: sessionID}:
	default:
		c.clearPending()
	}
}

func (c *Client) handleSessionClosed(msg ControlMessage) {
	sessionID, err := ValidateSessionIDHex(msg.SessionID)
	if err != nil {
		return
	}
	relayErr := &Error{Code: msg.ErrorCode, Message: msg.Error}
	c.mu.Lock()
	active := c.active
	pending := c.pending
	pendingID := c.pendingID
	if active != nil && active.id == sessionID {
		c.mu.Unlock()
		active.CloseWithError(relayErr)
		return
	}
	if pending && pendingID == sessionID {
		c.pending = false
		c.pendingID = [SessionIDSize]byte{}
		c.mu.Unlock()
		select {
		case c.incoming <- incomingSession{err: relayErr}:
		default:
		}
		return
	}
	c.mu.Unlock()
}

func (c *Client) rejectSession(stream *quic.Stream, sessionID, code, message string) {
	_ = WriteControl(stream, ControlMessage{
		Version:       Version,
		Type:          TypeSessionReject,
		Authenticated: true,
		OK:            false,
		SessionID:     sessionID,
		ErrorCode:     code,
		Error:         message,
	})
}

func (c *Client) clearPending() {
	c.mu.Lock()
	c.pending = false
	c.pendingID = [SessionIDSize]byte{}
	c.mu.Unlock()
}

func (c *Client) clearActive(sess *Session) {
	c.mu.Lock()
	if c.active == sess {
		c.active = nil
	}
	c.mu.Unlock()
}

// Session is one relay data stream plus its E2E handshake and record layer.
type Session struct {
	client    *Client
	id        [SessionIDSize]byte
	stream    *quic.Stream
	initiator bool
	e2e       *e2e.Session

	sendMu  sync.Mutex
	recvMu  sync.Mutex
	sendSeq uint64
	recvSeq uint64

	closeOnce sync.Once
	done      chan struct{}
	errMu     sync.Mutex
	err       error
}

// Handshake performs the end-to-end authenticated X25519 handshake over the
// relay data stream. The relay only forwards the handshake frames.
func (s *Session) Handshake(ctx context.Context) error {
	if s == nil {
		return errors.New("relay: session is nil")
	}
	hctx, cancel := context.WithTimeout(ctx, defaultHandshakeTimeout)
	defer cancel()
	var err error
	if s.initiator {
		err = s.handshakeInitiator(hctx)
	} else {
		err = s.handshakeResponder(hctx)
	}
	if err != nil {
		s.CloseWithError(err)
		return err
	}
	if !s.e2e.Ready() {
		err := errors.New("relay: E2E handshake did not complete")
		s.CloseWithError(err)
		return err
	}
	select {
	case <-s.done:
		return errors.New("relay: session closed during E2E handshake")
	default:
	}
	return nil
}

func (s *Session) handshakeInitiator(ctx context.Context) error {
	hello, err := s.e2e.Start()
	if err != nil {
		return err
	}
	if err := s.sendFrame(ctx, FrameTypeHandshake, hello); err != nil {
		return err
	}
	frame, err := s.readFrame(ctx)
	if err != nil {
		return err
	}
	if frame.Type != FrameTypeHandshake {
		return errors.New("relay: expected E2E handshake reply")
	}
	confirm, err := s.e2e.HandleReply(frame.Payload)
	if err != nil {
		return err
	}
	return s.sendFrame(ctx, FrameTypeHandshake, confirm)
}

func (s *Session) handshakeResponder(ctx context.Context) error {
	frame, err := s.readFrame(ctx)
	if err != nil {
		return err
	}
	if frame.Type != FrameTypeHandshake {
		return errors.New("relay: expected E2E handshake hello")
	}
	reply, err := s.e2e.HandleHello(frame.Payload)
	if err != nil {
		return err
	}
	if err := s.sendFrame(ctx, FrameTypeHandshake, reply); err != nil {
		return err
	}
	frame, err = s.readFrame(ctx)
	if err != nil {
		return err
	}
	if frame.Type != FrameTypeHandshake {
		return errors.New("relay: expected E2E handshake confirm")
	}
	return s.e2e.HandleConfirm(frame.Payload)
}

// SendPacket encrypts one IP packet and sends it as an E2E data frame.
func (s *Session) SendPacket(packet []byte) error {
	if s == nil {
		return errors.New("relay: session is nil")
	}
	if len(packet) > e2e.MaxPlaintext {
		return fmt.Errorf("relay: packet %d bytes exceeds E2E maximum %d", len(packet), e2e.MaxPlaintext)
	}
	if !s.e2e.Ready() {
		err := errors.New("relay: E2E session is not ready")
		s.CloseWithError(err)
		return err
	}
	payload, err := s.e2e.Seal(packet)
	if err != nil {
		s.CloseWithError(err)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultFrameTimeout)
	defer cancel()
	if err := s.sendFrame(ctx, FrameTypeData, payload); err != nil {
		s.CloseWithError(err)
		return err
	}
	return nil
}

// ReceivePacket reads and decrypts one E2E data frame.
func (s *Session) ReceivePacket(ctx context.Context) ([]byte, error) {
	if s == nil {
		return nil, errors.New("relay: session is nil")
	}
	if !s.e2e.Ready() {
		err := errors.New("relay: E2E session is not ready")
		s.CloseWithError(err)
		return nil, err
	}
	frame, err := s.readFrame(ctx)
	if err != nil {
		s.CloseWithError(err)
		return nil, err
	}
	if frame.Type != FrameTypeData {
		err := errors.New("relay: expected E2E data frame")
		s.CloseWithError(err)
		return nil, err
	}
	plaintext, err := s.e2e.Open(frame.Payload)
	if err != nil {
		s.CloseWithError(err)
		return nil, err
	}
	return plaintext, nil
}

func (s *Session) sendFrame(ctx context.Context, typ byte, payload []byte) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.sendSeq == ^uint64(0) {
		return errors.New("relay: send sequence exhausted")
	}
	_ = s.stream.SetWriteDeadline(frameDeadline(ctx, defaultFrameTimeout))
	frame := Frame{
		Version:   Version,
		Type:      typ,
		SessionID: s.id,
		Sequence:  s.sendSeq,
		Payload:   payload,
	}
	if err := WriteFrame(s.stream, frame); err != nil {
		return fmt.Errorf("relay: write frame: %w", err)
	}
	s.sendSeq++
	return nil
}

func (s *Session) readFrame(ctx context.Context) (Frame, error) {
	s.recvMu.Lock()
	defer s.recvMu.Unlock()
	_ = s.stream.SetReadDeadline(readDeadline(ctx))
	stop := context.AfterFunc(ctx, func() {
		_ = s.stream.SetReadDeadline(time.Now())
	})
	defer stop()
	frame, err := ReadFrame(s.stream)
	if err != nil {
		return Frame{}, fmt.Errorf("relay: read frame: %w", err)
	}
	if frame.Version != Version || frame.SessionID != s.id {
		return Frame{}, errors.New("relay: invalid frame header")
	}
	if frame.Type != FrameTypeHandshake && frame.Type != FrameTypeData {
		return Frame{}, errors.New("relay: invalid frame type")
	}
	if frame.Sequence != s.recvSeq {
		return Frame{}, fmt.Errorf("relay: unexpected frame sequence %d, want %d", frame.Sequence, s.recvSeq)
	}
	s.recvSeq++
	return frame, nil
}

// Close closes the relay session and its data stream.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	s.CloseWithError(nil)
	return nil
}

// CloseWithError closes the relay session and records the first error.
func (s *Session) CloseWithError(err error) {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		s.errMu.Lock()
		s.err = err
		s.errMu.Unlock()
		close(s.done)
		closeStream(s.stream)
		s.client.clearActive(s)
	})
}

// Err returns the session's terminal error, if any.
func (s *Session) Err() error {
	if s == nil {
		return nil
	}
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

// Done is closed when the session is closed.
func (s *Session) Done() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

// ID returns the canonical relay session ID.
func (s *Session) ID() string {
	if s == nil {
		return ""
	}
	return SessionIDString(s.id)
}

// PeerKey returns the authorized peer public key.
func (s *Session) PeerKey() ed25519.PublicKey {
	if s == nil {
		return nil
	}
	return append(ed25519.PublicKey(nil), s.client.peerKey...)
}

// Initiator reports whether this side opened the relay session.
func (s *Session) Initiator() bool {
	return s != nil && s.initiator
}

func controlDeadline(ctx context.Context, timeout time.Duration) time.Time {
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	return deadline
}

func frameDeadline(ctx context.Context, timeout time.Duration) time.Time {
	if timeout <= 0 {
		timeout = defaultFrameTimeout
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	return deadline
}

func readDeadline(ctx context.Context) time.Time {
	if deadline, ok := ctx.Deadline(); ok {
		return deadline
	}
	return time.Time{}
}

func clientQUICConfig() *quic.Config {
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
