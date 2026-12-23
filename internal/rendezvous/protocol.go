// Package rendezvous implements ltmesh's self-hosted discovery service and
// its client. The service exchanges only node metadata (public key, name,
// observed and advertised UDP addresses); it never relays peer IP traffic.
package rendezvous

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"unicode"
	"unicode/utf8"

	"ltmesh/internal/identity"
)

const (
	// ALPN is deliberately distinct from the peer data-plane ALPN ltmesh/0.
	ALPN = "ltmesh-rendezvous/1"

	// Version is the rendezvous control protocol version.
	Version = 1

	// MaxMessageSize bounds one length-prefixed JSON control message.
	MaxMessageSize = 4096

	// MaxNameLength is the maximum node display name length in Unicode code points.
	MaxNameLength = 64
)

// Request types.
const (
	TypeRegister = "register"
	TypeQuery    = "query"
)

// Response types.
const (
	TypeRegistered = "registered"
	TypePeer       = "peer"
	TypeError      = "error"
)

// Protocol error codes carried in Response.ErrorCode.
const (
	ErrorBadVersion           = "bad_version"
	ErrorBadRequest           = "bad_request"
	ErrorInvalidPublicKey     = "invalid_public_key"
	ErrorInvalidAddress       = "invalid_address"
	ErrorInvalidName          = "invalid_name"
	ErrorNotRegistered        = "not_registered"
	ErrorPeerNotFound         = "peer_not_found"
	ErrorRateLimited          = "rate_limited"
	ErrorTooManyConnections   = "too_many_connections"
	ErrorTooManyRegistrations = "too_many_registrations"
	ErrorMessageTooLarge      = "message_too_large"
	ErrorInternal             = "internal_error"
)

var (
	// ErrMessageTooLarge is returned when a framed message exceeds MaxMessageSize.
	ErrMessageTooLarge = errors.New("rendezvous message too large")
	// ErrBadMessage is returned for malformed framed messages.
	ErrBadMessage = errors.New("malformed rendezvous message")
)

// Request is one rendezvous control request. The node public key is never
// carried in Request: the server derives it from the authenticated TLS client
// certificate.
type Request struct {
	Version int    `json:"version"`
	Type    string `json:"type"`
	Name    string `json:"name,omitempty"`
	Listen  string `json:"listen,omitempty"`
	PeerKey string `json:"peer_key,omitempty"`
}

// Response is one rendezvous control response. Authenticated is true only
// after the TLS client certificate has been validated by the server.
type Response struct {
	Version       int       `json:"version"`
	Type          string    `json:"type"`
	Authenticated bool      `json:"authenticated"`
	OK            bool      `json:"ok"`
	ErrorCode     string    `json:"error_code,omitempty"`
	Error         string    `json:"error,omitempty"`
	Node          *NodeInfo `json:"node,omitempty"`
	Peer          *NodeInfo `json:"peer,omitempty"`
}

// NodeInfo is the metadata exchanged by the rendezvous service.
type NodeInfo struct {
	PublicKey      string `json:"public_key"`
	Name           string `json:"name"`
	Listen         string `json:"listen"`
	ListenFamily   string `json:"listen_family"`
	Observed       string `json:"observed"`
	ObservedFamily string `json:"observed_family"`
}

// ServerError is a protocol-level error response or a local validation error
// carrying a stable error code.
type ServerError struct {
	Code    string
	Message string
}

func (e *ServerError) Error() string {
	if e == nil {
		return "rendezvous error"
	}
	if e.Message == "" {
		return "rendezvous error: " + e.Code
	}
	return fmt.Sprintf("rendezvous error %s: %s", e.Code, e.Message)
}

// WriteMessage writes one 4-byte big-endian length-prefixed JSON message.
func WriteMessage(w io.Writer, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode rendezvous message: %w", err)
	}
	if len(body) > MaxMessageSize {
		return ErrMessageTooLarge
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	if err := writeAll(w, header[:]); err != nil {
		return err
	}
	return writeAll(w, body)
}

// ReadMessage reads one length-prefixed JSON message, rejecting oversized or
// malformed frames before allocating the body.
func ReadMessage(r io.Reader, value any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 {
		return ErrBadMessage
	}
	if size > MaxMessageSize {
		return ErrMessageTooLarge
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		return err
	}
	if err := json.Unmarshal(body, value); err != nil {
		return fmt.Errorf("%w: %v", ErrBadMessage, err)
	}
	return nil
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

// ValidateName validates a node display name.
func ValidateName(name string) error {
	if !utf8.ValidString(name) {
		return errors.New("name is not valid UTF-8")
	}
	if name == "" {
		return errors.New("name is required")
	}
	if utf8.RuneCountInString(name) > MaxNameLength {
		return fmt.Errorf("name is longer than %d characters", MaxNameLength)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("name contains a control character")
		}
	}
	return nil
}

// ValidateListenAddress validates an advertised direct UDP listen address.
// Unspecified addresses such as 0.0.0.0:port are allowed because a client may
// bind a wildcard socket; the server-observed address remains the primary
// candidate.
func ValidateListenAddress(addr string) (canonical, family string, err error) {
	return parseAddress(addr, true)
}

// ValidateObservedAddress validates a server-observed source address. It must
// be a concrete unicast address, not an unspecified or multicast address.
func ValidateObservedAddress(addr string) (canonical, family string, err error) {
	return parseAddress(addr, false)
}

func parseAddress(addr string, allowUnspecified bool) (string, string, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("invalid address %q: %w", addr, err)
	}
	if host == "" {
		return "", "", fmt.Errorf("invalid address %q: missing host", addr)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "", "", fmt.Errorf("invalid address %q: host must be an IP literal", addr)
	}
	if ip.Zone() != "" {
		return "", "", fmt.Errorf("invalid address %q: IPv6 zones are not supported", addr)
	}
	if ip.IsMulticast() {
		return "", "", fmt.Errorf("invalid address %q: multicast is not allowed", addr)
	}
	if ip.IsUnspecified() && !allowUnspecified {
		return "", "", fmt.Errorf("invalid address %q: unspecified address is not allowed", addr)
	}
	if ip.Is4() && ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return "", "", fmt.Errorf("invalid address %q: broadcast is not allowed", addr)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", "", fmt.Errorf("invalid address %q: port must be 1..65535", addr)
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(port)), AddressFamily(ip), nil
}

// AddressFamily distinguishes IPv4, IPv6, and IPv4-mapped IPv6 addresses.
func AddressFamily(ip netip.Addr) string {
	switch {
	case ip.Is4():
		return "ipv4"
	case ip.Is4In6():
		return "ipv4-mapped-ipv6"
	case ip.Is6():
		return "ipv6"
	default:
		return "unknown"
	}
}

// AddressFamilyFromIP classifies a net.IP as IPv4, IPv6, or IPv4-mapped IPv6.
func AddressFamilyFromIP(ip net.IP) string {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return "unknown"
	}
	return AddressFamily(addr)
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

// ValidateNodeInfo validates metadata returned by a rendezvous server.
func ValidateNodeInfo(info NodeInfo) error {
	pub, err := ValidatePublicKeyHex(info.PublicKey)
	if err != nil {
		return fmt.Errorf("invalid node public key: %w", err)
	}
	if len(pub) != 32 {
		return errors.New("invalid node public key length")
	}
	if err := ValidateName(info.Name); err != nil {
		return fmt.Errorf("invalid node name: %w", err)
	}
	listen, listenFamily, err := ValidateListenAddress(info.Listen)
	if err != nil {
		return fmt.Errorf("invalid node listen address: %w", err)
	}
	if listen != info.Listen {
		return fmt.Errorf("node listen address is not canonical: %q", info.Listen)
	}
	if info.ListenFamily != listenFamily {
		return fmt.Errorf("node listen family %q does not match address %q", info.ListenFamily, info.Listen)
	}
	observed, observedFamily, err := ValidateObservedAddress(info.Observed)
	if err != nil {
		return fmt.Errorf("invalid node observed address: %w", err)
	}
	if observed != info.Observed {
		return fmt.Errorf("node observed address is not canonical: %q", info.Observed)
	}
	if info.ObservedFamily != observedFamily {
		return fmt.Errorf("node observed family %q does not match address %q", info.ObservedFamily, info.Observed)
	}
	return nil
}

func errorResponse(code, message string) Response {
	return Response{
		Version:       Version,
		Type:          TypeError,
		Authenticated: true,
		OK:            false,
		ErrorCode:     code,
		Error:         message,
	}
}
