// Package relay implements ltmesh's self-hosted authenticated relay and its
// client. The relay forwards only opaque end-to-end encrypted frames between
// registered node public keys; it never sees TUN plaintext or session keys.
package relay

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"ltmesh/internal/identity"
)

const (
	// ALPN is distinct from the peer data-plane and rendezvous ALPNs.
	ALPN = "ltmesh-relay/1"

	// Version is the relay control and frame protocol version.
	Version = 1

	// MaxControlMessageSize bounds one length-prefixed JSON control message.
	MaxControlMessageSize = 4096

	// MaxFrameSize bounds one relay data frame body (header + payload).
	MaxFrameSize = 8192

	// SessionIDSize is the relay session identifier size.
	SessionIDSize = 16

	// FrameHeaderSize is version + type + session ID + sequence + payload length.
	FrameHeaderSize = 1 + 1 + SessionIDSize + 8 + 4

	// DataStreamMagic prefixes a per-session data stream.
	DataStreamMagic = "LTM1"
)

// Frame types.
const (
	FrameTypeHandshake = 1
	FrameTypeData      = 2
)

// Control message types.
const (
	TypeRegister       = "register"
	TypeRegistered     = "registered"
	TypeSessionOpen    = "session_open"
	TypeSessionOpened  = "session_opened"
	TypeSessionRequest = "session_request"
	TypeSessionAccept  = "session_accept"
	TypeSessionReject  = "session_reject"
	TypeSessionClose   = "session_close"
	TypeSessionClosed  = "session_closed"
	TypeError          = "error"
)

// Protocol error codes.
const (
	ErrorBadVersion           = "bad_version"
	ErrorBadRequest           = "bad_request"
	ErrorNotRegistered        = "not_registered"
	ErrorPeerNotRegistered    = "peer_not_registered"
	ErrorInvalidPublicKey     = "invalid_public_key"
	ErrorInvalidSessionID     = "invalid_session_id"
	ErrorSessionExists        = "session_exists"
	ErrorSessionRejected      = "session_rejected"
	ErrorSessionTimeout       = "session_timeout"
	ErrorSessionNotFound      = "session_not_found"
	ErrorRateLimited          = "rate_limited"
	ErrorTooManyConnections   = "too_many_connections"
	ErrorTooManyRegistrations = "too_many_registrations"
	ErrorTooManySessions      = "too_many_sessions"
	ErrorMessageTooLarge      = "message_too_large"
	ErrorFrameTooLarge        = "frame_too_large"
	ErrorQueueFull            = "queue_full"
	ErrorPeerUnreachable      = "peer_unreachable"
	ErrorSessionClosed        = "session_closed"
	ErrorInternal             = "internal_error"
)

var (
	// ErrMessageTooLarge is returned for oversized control messages.
	ErrMessageTooLarge = errors.New("relay control message too large")
	// ErrBadMessage is returned for malformed control messages.
	ErrBadMessage = errors.New("malformed relay control message")
	// ErrFrameTooLarge is returned for oversized relay frames.
	ErrFrameTooLarge = errors.New("relay frame too large")
	// ErrBadFrame is returned for malformed relay frames.
	ErrBadFrame = errors.New("malformed relay frame")
)

// ControlMessage is one relay control request, response, or notification.
type ControlMessage struct {
	Version       int    `json:"version"`
	Type          string `json:"type"`
	Authenticated bool   `json:"authenticated,omitempty"`
	OK            bool   `json:"ok,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
	Error         string `json:"error,omitempty"`
	PeerKey       string `json:"peer_key,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	PublicKey     string `json:"public_key,omitempty"`
}

// Error is a relay protocol error with a stable code.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e == nil {
		return "relay error"
	}
	if e.Message == "" {
		return "relay error: " + e.Code
	}
	return fmt.Sprintf("relay error %s: %s", e.Code, e.Message)
}

// WriteControl writes one length-prefixed JSON control message.
func WriteControl(w io.Writer, msg ControlMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("encode relay control message: %w", err)
	}
	if len(body) > MaxControlMessageSize {
		return ErrMessageTooLarge
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	if err := writeAll(w, header[:]); err != nil {
		return err
	}
	return writeAll(w, body)
}

// ReadControl reads one length-prefixed JSON control message.
func ReadControl(r io.Reader) (ControlMessage, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ControlMessage{}, err
	}
	return readControlBody(r, header)
}

func readControlBody(r io.Reader, header [4]byte) (ControlMessage, error) {
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 {
		return ControlMessage{}, ErrBadMessage
	}
	if size > MaxControlMessageSize {
		return ControlMessage{}, ErrMessageTooLarge
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return ControlMessage{}, err
	}
	var msg ControlMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		return ControlMessage{}, fmt.Errorf("%w: %v", ErrBadMessage, err)
	}
	return msg, nil
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// ValidatePublicKeyHex parses a canonical lower-case 64-character Ed25519 key.
func ValidatePublicKeyHex(value string) ([]byte, error) {
	pub, err := identity.ParsePublicKey(value)
	if err != nil {
		return nil, err
	}
	if hex.EncodeToString(pub) != value {
		return nil, errors.New("public key must be lower-case hex")
	}
	return pub, nil
}

// ValidateSessionIDHex parses a canonical lower-case 32-character session ID.
func ValidateSessionIDHex(value string) ([SessionIDSize]byte, error) {
	var id [SessionIDSize]byte
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != SessionIDSize {
		return id, errors.New("session_id must be 32 lower-case hex characters")
	}
	if hex.EncodeToString(raw) != value {
		return id, errors.New("session_id must be lower-case hex")
	}
	copy(id[:], raw)
	return id, nil
}

// SessionIDString returns the canonical lower-case hex session ID.
func SessionIDString(id [SessionIDSize]byte) string {
	return hex.EncodeToString(id[:])
}

// Frame is one relay data-stream frame. Payload is either an E2E handshake
// message or an E2E ciphertext record; the relay never interprets it.
type Frame struct {
	Version   byte
	Type      byte
	SessionID [SessionIDSize]byte
	Sequence  uint64
	Payload   []byte
}

// WriteFrame writes one length-prefixed relay frame.
func WriteFrame(w io.Writer, frame Frame) error {
	bodyLen := FrameHeaderSize + len(frame.Payload)
	if bodyLen > MaxFrameSize {
		return ErrFrameTooLarge
	}
	body := make([]byte, bodyLen)
	body[0] = frame.Version
	body[1] = frame.Type
	copy(body[2:18], frame.SessionID[:])
	binary.BigEndian.PutUint64(body[18:26], frame.Sequence)
	binary.BigEndian.PutUint32(body[26:30], uint32(len(frame.Payload)))
	copy(body[30:], frame.Payload)
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(bodyLen))
	if err := writeAll(w, header[:]); err != nil {
		return err
	}
	return writeAll(w, body)
}

// ReadFrame reads one length-prefixed relay frame.
func ReadFrame(r io.Reader) (Frame, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Frame{}, err
	}
	bodyLen := binary.BigEndian.Uint32(header[:])
	if bodyLen < FrameHeaderSize {
		return Frame{}, ErrBadFrame
	}
	if bodyLen > MaxFrameSize {
		return Frame{}, ErrFrameTooLarge
	}
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return Frame{}, err
	}
	payloadLen := binary.BigEndian.Uint32(body[26:30])
	if uint64(payloadLen) != uint64(bodyLen-FrameHeaderSize) {
		return Frame{}, ErrBadFrame
	}
	frame := Frame{
		Version:  body[0],
		Type:     body[1],
		Sequence: binary.BigEndian.Uint64(body[18:26]),
		Payload:  append([]byte(nil), body[30:]...),
	}
	copy(frame.SessionID[:], body[2:18])
	return frame, nil
}

// WriteDataStreamHeader writes the magic and session ID that begin a
// per-session data stream.
func WriteDataStreamHeader(w io.Writer, sessionID [SessionIDSize]byte) error {
	header := make([]byte, len(DataStreamMagic)+SessionIDSize)
	copy(header, DataStreamMagic)
	copy(header[len(DataStreamMagic):], sessionID[:])
	return writeAll(w, header)
}

// ReadDataStreamHeader reads the magic and session ID that begin a
// per-session data stream.
func ReadDataStreamHeader(r io.Reader) ([SessionIDSize]byte, error) {
	var id [SessionIDSize]byte
	header := make([]byte, len(DataStreamMagic)+SessionIDSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return id, err
	}
	if string(header[:len(DataStreamMagic)]) != DataStreamMagic {
		return id, errors.New("invalid relay data stream magic")
	}
	copy(id[:], header[len(DataStreamMagic):])
	return id, nil
}

func errorControl(code, message string) ControlMessage {
	return ControlMessage{
		Version:       Version,
		Type:          TypeError,
		Authenticated: true,
		OK:            false,
		ErrorCode:     code,
		Error:         message,
	}
}
