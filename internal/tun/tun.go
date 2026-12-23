package tun

import (
	"errors"
	"fmt"
	"net"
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
	PeerIPs []string
	// Routes lists LAN CIDRs routed through this TUN to gateway peers. Each
	// entry must be an IPv4 CIDR with prefix length 1..32; 0.0.0.0/0 is rejected.
	Routes    []string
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

func routeStrings(cfg Config) ([]string, error) {
	var routes []string
	seen := make(map[string]struct{})
	for _, raw := range cfg.Routes {
		value := strings.TrimSpace(raw)
		if value == "" {
			return nil, errors.New("LAN route CIDR must not be empty")
		}
		ip, network, err := net.ParseCIDR(value)
		if err != nil || ip.To4() == nil || network.IP.To4() == nil {
			return nil, fmt.Errorf("route %q must be an IPv4 CIDR", value)
		}
		ones, bits := network.Mask.Size()
		if bits != 32 || ones < 1 || ones > 32 {
			return nil, fmt.Errorf("route %q must have prefix length 1..32 (default route is not allowed)", value)
		}
		canonical := network.String()
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		routes = append(routes, canonical)
	}
	return routes, nil
}

// Device is a minimal packet-oriented TUN device.
type Device interface {
	Name() string
	MTU() int
	ReadPacket(buf []byte) (int, error)
	WritePacket(packet []byte) (int, error)
	Close() error
}
