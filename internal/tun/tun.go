package tun

import (
	"errors"
	"strings"
)

// ErrUnsupported indicates the current platform does not have a TUN
// implementation in this milestone.
var ErrUnsupported = errors.New("TUN device is not supported on this platform")

// Config configures a point-to-point TUN interface.
type Config struct {
	Name string
	// LocalIP is the node's virtual IPv4 address.
	LocalIP string
	// PeerIP is the legacy single-peer virtual IPv4 address.
	PeerIP string
	// PeerIPs lists multiple peer virtual IPv4 addresses. PeerIP and PeerIPs
	// are combined and deduplicated, preserving single-peer compatibility.
	PeerIPs   []string
	MTU       int
	WintunDLL string // Windows only: optional path to the user-supplied wintun.dll
	// AllowNoPeers permits a local-only TUN (used by a control-mode network
	// whose current member list has no other peer).
	AllowNoPeers bool
}

func peerIPStrings(cfg Config) ([]string, error) {
	var peers []string
	seen := make(map[string]struct{})
	add := func(value string) error {
		value = strings.TrimSpace(value)
		if value == "" {
			return errors.New("peer IP is required")
		}
		if _, exists := seen[value]; exists {
			return nil
		}
		seen[value] = struct{}{}
		peers = append(peers, value)
		return nil
	}
	if cfg.PeerIP != "" {
		if err := add(cfg.PeerIP); err != nil {
			return nil, err
		}
	}
	for _, value := range cfg.PeerIPs {
		if err := add(value); err != nil {
			return nil, err
		}
	}
	if len(peers) == 0 && !cfg.AllowNoPeers {
		return nil, errors.New("local IP and peer IP are required")
	}
	return peers, nil
}

// Device is a minimal packet-oriented TUN device.
type Device interface {
	Name() string
	MTU() int
	ReadPacket(buf []byte) (int, error)
	WritePacket(packet []byte) (int, error)
	Close() error
}
