// Package control implements ltmesh's self-hosted network control plane:
// member authorization, virtual IPv4 allocation/leases, and peer
// configuration synchronization. It never carries TUN or relay data.
package control

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// Version is the control protocol version.
	Version = 1
	// ALPN is the control-plane ALPN.
	ALPN = "ltmesh-control/1"

	// MaxMembers bounds members in one network (including the requester).
	MaxMembers = 64
	// MaxNetworks bounds networks served by one control service.
	MaxNetworks = 64
	// MaxPoolSize bounds a network's usable address range.
	MaxPoolSize = 65536
	// MaxReserved bounds reserved addresses per network.
	MaxReserved = 1024
	// MaxNetworkServices bounds registered services across all owners in one network.
	MaxNetworkServices = 256
	// MaxNetworkRoutes bounds registered LAN routes across all gateways in one network.
	MaxNetworkRoutes = 256

	maxRequestBytes  = 128 << 10
	maxResponseBytes = 256 << 10
	maxConfigBytes   = 1 << 20
	maxStateBytes    = 4 << 20
)

const (
	TypeAcquire         = "acquire"
	TypeJoin            = "join"
	TypeRenew           = "renew"
	TypeSync            = "sync"
	TypePublishServices = "publish_services"
	TypeSyncServices    = "sync_services"
	TypePublishRoutes   = "publish_routes"
	TypeSyncRoutes      = "sync_routes"
)

const (
	ErrorInvalidMessage     = "invalid_message"
	ErrorUnsupportedVersion = "unsupported_version"
	ErrorUnknownRequest     = "unknown_request"
	ErrorNetworkNotFound    = "network_not_found"
	ErrorUnauthorized       = "unauthorized_member"
	ErrorInvalidPreferred   = "invalid_preferred_ip"
	ErrorLeaseExpired       = "lease_expired"
	ErrorPoolExhausted      = "pool_exhausted"
	ErrorForbidden          = "forbidden"
	ErrorInvalidService     = "invalid_service"
	ErrorTooManyServices    = "too_many_services"
	ErrorInvalidRoute       = "invalid_route"
	ErrorTooManyRoutes      = "too_many_routes"
	ErrorRouteConflict      = "route_conflict"
	ErrorStaleConnection    = "stale_connection"
	ErrorUnauthorizedPeer   = "unauthorized_peer"
	ErrorInviteInvalid      = "invite_invalid"
	ErrorInviteExpired      = "invite_expired"
	ErrorInviteExhausted    = "invite_exhausted"
	ErrorInviteRevoked      = "invite_revoked"
	ErrorMemberLimit        = "member_limit"
	ErrorInternal           = "internal_error"
)

// Member is one authorized network member and its current virtual IP.
type Member struct {
	PublicKey string `json:"public_key"`
	Name      string `json:"name"`
	VirtualIP string `json:"virtual_ip"`
}

// Service is one owner-published TCP/UDP service. In publish requests the
// owner is derived from the authenticated TLS connection; OwnerPublicKey may
// only be empty or equal to the caller. Discovery responses set
// OwnerPublicKey and omit AllowedPeers.
type Service struct {
	OwnerPublicKey string   `json:"owner_public_key,omitempty"`
	Name           string   `json:"name"`
	Protocol       string   `json:"protocol"`
	Port           int      `json:"port"`
	AllowedPeers   []string `json:"allowed_peers,omitempty"`
}

// Route is one gateway-published LAN subnet. Owner and LAN interface are
// derived from authenticated publication state; discovery omits AllowedPeers.
type Route struct {
	OwnerPublicKey string   `json:"owner_public_key,omitempty"`
	Name           string   `json:"name"`
	CIDR           string   `json:"cidr"`
	AllowedPeers   []string `json:"allowed_peers,omitempty"`
	Masquerade     bool     `json:"masquerade,omitempty"`
}

// Lease is a client's assigned virtual IP and lease window.
type Lease struct {
	Network   string
	PublicKey string
	VirtualIP string
	TTL       time.Duration
	ExpiresAt time.Time
}

// Message is one control request or response.
type Message struct {
	Version            int       `json:"version"`
	Type               string    `json:"type"`
	Network            string    `json:"network,omitempty"`
	PreferredVirtualIP string    `json:"preferred_virtual_ip,omitempty"`
	Invite             string    `json:"invite,omitempty"`
	PublicKey          string    `json:"public_key,omitempty"`
	VirtualIP          string    `json:"virtual_ip,omitempty"`
	LeaseTTLSeconds    int       `json:"lease_ttl_seconds,omitempty"`
	LeaseExpiresAt     int64     `json:"lease_expires_at,omitempty"`
	Members            []Member  `json:"members,omitempty"`
	OwnerPublicKey     string    `json:"owner_public_key,omitempty"`
	LANInterface       string    `json:"lan_interface,omitempty"`
	Services           []Service `json:"services,omitempty"`
	Routes             []Route   `json:"routes,omitempty"`
	OK                 bool      `json:"ok,omitempty"`
	ErrorCode          string    `json:"error_code,omitempty"`
	Error              string    `json:"error,omitempty"`
}

// Error is a typed control-plane error.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

func errorMessage(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

func isErrorCode(err error, code string) bool {
	var controlErr *Error
	return errors.As(err, &controlErr) && controlErr.Code == code
}

// IsUnauthorized reports whether err is the control unauthorized-member error.
func IsUnauthorized(err error) bool { return isErrorCode(err, ErrorUnauthorized) }

// WriteMessage writes one length-prefixed JSON control message.
func WriteMessage(w io.Writer, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal control message: %w", err)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("control message is %d bytes; maximum is %d", len(data), maxResponseBytes)
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// ReadMessage reads one length-prefixed JSON control message.
func ReadMessage(r io.Reader, maxBytes int) (Message, error) {
	if maxBytes <= 0 || maxBytes > maxResponseBytes {
		maxBytes = maxResponseBytes
	}
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return Message{}, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 {
		return Message{}, errors.New("empty control message")
	}
	if uint64(n) > uint64(maxBytes) {
		// Drain a bounded oversized payload so a peer that is still writing can
		// finish and read the error response. Never drain an unbounded length.
		if uint64(n) <= uint64(maxBytes)*2 {
			_, _ = io.CopyN(io.Discard, r, int64(n))
		}
		return Message{}, fmt.Errorf("control message is %d bytes; maximum is %d", n, maxBytes)
	}
	data := make([]byte, int(n))
	if _, err := io.ReadFull(r, data); err != nil {
		return Message{}, err
	}
	var msg Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return Message{}, fmt.Errorf("decode control message: %w", err)
	}
	return msg, nil
}
