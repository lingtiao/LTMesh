// Package config parses and validates the multi-peer JSON configuration used
// by ltmeshd. It intentionally uses only the standard library and does not
// depend on YAML or any external configuration format.
package config

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ltmesh/internal/e2e"
	"ltmesh/internal/identity"
)

const (
	// MaxPeers bounds the number of configured peers in one node.
	MaxPeers = 64
	// MaxServices bounds the number of locally published services in one node.
	MaxServices = 16
	// MaxLANRoutes bounds the number of locally published LAN routes in one node.
	MaxLANRoutes = 16

	// DefaultTUN is the default TUN/Wintun adapter name.
	DefaultTUN = "ltmesh0"
	// DefaultMTU is the default TUN MTU.
	DefaultMTU = 1200
	// DefaultUDPListen is the default shared UDP bind address.
	DefaultUDPListen = "0.0.0.0:0"
	// DefaultRendezvousWait is how long a peer waits for rendezvous metadata.
	DefaultRendezvousWait = 30 * time.Second
	// DefaultPunchTimeout is the default direct/hole-punch timeout.
	DefaultPunchTimeout = 20 * time.Second
	// DefaultRelayWait is how long a peer waits for relay registration/session.
	DefaultRelayWait = 30 * time.Second

	maxConfigBytes = 1 << 20
)

// Duration is a JSON duration that accepts either a Go duration string
// ("30s") or an integer number of seconds.
type Duration time.Duration

// Duration returns the underlying time.Duration.
func (d Duration) Duration() time.Duration { return time.Duration(d) }

// UnmarshalJSON implements json.Unmarshaler.
func (d *Duration) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*d = 0
		return nil
	}
	if len(data) > 0 && data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		value, err := time.ParseDuration(text)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", text, err)
		}
		*d = Duration(value)
		return nil
	}
	var seconds int64
	if err := json.Unmarshal(data, &seconds); err != nil {
		return fmt.Errorf("duration must be a string such as \"30s\" or integer seconds: %w", err)
	}
	*d = Duration(time.Duration(seconds) * time.Second)
	return nil
}

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

// Peer is one configured remote node.
type Peer struct {
	Name       string   `json:"name"`
	PublicKey  string   `json:"public_key"`
	VirtualIP  string   `json:"virtual_ip"`
	Relay      *bool    `json:"relay,omitempty"`
	ForceRelay bool     `json:"force_relay,omitempty"`
	LANRoutes  []string `json:"lan_routes,omitempty"`
}

// Service is one locally published TCP/UDP service. The owner is always the
// local node; allowed_peers lists explicit peer public keys with access.
type Service struct {
	Name         string   `json:"name"`
	Protocol     string   `json:"protocol"`
	Port         int      `json:"port"`
	AllowedPeers []string `json:"allowed_peers,omitempty"`
}

// LANRoute is one subnet behind this gateway and the explicit peers allowed
// to reach it through the overlay.
type LANRoute struct {
	Name         string   `json:"name"`
	CIDR         string   `json:"cidr"`
	AllowedPeers []string `json:"allowed_peers,omitempty"`
	Masquerade   bool     `json:"masquerade,omitempty"`
}

// Config is the node-level multi-peer configuration.
type Config struct {
	Name       string `json:"name"`
	VirtualIP  string `json:"virtual_ip"`
	TUN        string `json:"tun,omitempty"`
	MTU        int    `json:"mtu,omitempty"`
	UDPListen  string `json:"udp_listen,omitempty"`
	Rendezvous string `json:"rendezvous,omitempty"`
	ServerKey  string `json:"server_key,omitempty"`
	Relay      string `json:"relay,omitempty"`
	RelayKey   string `json:"relay_key,omitempty"`

	// Control enables automatic IPAM and peer synchronization from the
	// ltmesh-control service. Control mode and static peers are mutually
	// exclusive.
	Control            string `json:"control,omitempty"`
	ControlKey         string `json:"control_key,omitempty"`
	Network            string `json:"network,omitempty"`
	PreferredVirtualIP string `json:"preferred_virtual_ip,omitempty"`
	// Invite is an optional one-click onboarding token. It is consumed by a
	// control Join request; it is never part of peer/data-plane traffic.
	Invite string `json:"invite,omitempty"`

	RendezvousWait Duration `json:"rendezvous_wait,omitempty"`
	PunchTimeout   Duration `json:"punch_timeout,omitempty"`
	RelayWait      Duration `json:"relay_wait,omitempty"`
	ForceRelay     bool     `json:"force_relay,omitempty"`

	Peers []Peer `json:"peers"`

	// Services are locally published TCP/UDP services and their per-peer
	// access lists. They are enforced by the local mesh data plane.
	Services []Service `json:"services,omitempty"`

	// LANInterface and LANRoutes describe subnets behind this node when it acts
	// as a LAN gateway. LANRoutes are only enforced by the owning gateway.
	LANInterface string     `json:"lan_interface,omitempty"`
	LANRoutes    []LANRoute `json:"lan_routes,omitempty"`

	// AllowEmptyPeers is only set internally for a validated control-mode
	// result whose network currently has no other members.
	AllowEmptyPeers bool `json:"-"`

	// AllowAllServices opens inbound TCP/UDP ports to every authorized peer in
	// the network. It defaults to true; set allow_all_services=false to restore
	// the explicit per-port service ACL.
	AllowAllServices *bool `json:"allow_all_services,omitempty"`
}

// RendezvousEnabled reports whether a rendezvous server is configured.
func (c *Config) RendezvousEnabled() bool { return c.Rendezvous != "" }

// AllowAllServicesEnabled reports whether every authorized network peer may
// reach local TCP/UDP ports without an explicit services entry. The default
// is open; an explicit allow_all_services=false restores the service ACL.
func (c *Config) AllowAllServicesEnabled() bool {
	return c == nil || c.AllowAllServices == nil || *c.AllowAllServices
}

// RelayEnabled reports whether a relay server is configured.
func (c *Config) RelayEnabled() bool { return c.Relay != "" }

// ControlEnabled reports whether any control-mode field is present.
func (c *Config) ControlEnabled() bool {
	return c.Control != "" || c.ControlKey != "" || c.Network != "" || c.PreferredVirtualIP != "" || c.Invite != ""
}

// EffectivePeerRelay reports whether a peer may use the relay (either as a
// fallback or as its only path).
func (c *Config) EffectivePeerRelay(p Peer) bool {
	if c.ForceRelay || p.ForceRelay {
		return true
	}
	if p.Relay != nil {
		return *p.Relay
	}
	return c.Relay != ""
}

// EffectivePeerForceRelay reports whether a peer must skip direct P2P.
func (c *Config) EffectivePeerForceRelay(p Peer) bool {
	return c.ForceRelay || p.ForceRelay
}

// PeerKey parses a peer's canonical public key.
func (p Peer) PeerKey() (ed25519.PublicKey, error) {
	return identity.ParsePublicKey(p.PublicKey)
}

// PeerIP parses a peer's virtual IPv4 address.
func (p Peer) PeerIP() (net.IP, error) {
	ip, err := ParseVirtualIPv4("peer virtual_ip", p.VirtualIP)
	if err != nil {
		return nil, err
	}
	return ip, nil
}

// LocalIP parses the node's virtual IPv4 address.
func (c *Config) LocalIP() (net.IP, error) {
	return ParseVirtualIPv4("virtual_ip", c.VirtualIP)
}

// Load reads, parses, and validates a configuration file.
func Load(path string, localKey ed25519.PublicKey) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config %q: %w", path, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("config %q exceeds %d bytes", path, maxConfigBytes)
	}
	return Parse(data, localKey)
}

// Parse decodes and validates configuration JSON.
func Parse(data []byte, localKey ed25519.PublicKey) (*Config, error) {
	if len(data) == 0 {
		return nil, errors.New("config is empty")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("decode config: trailing JSON value")
		}
		return nil, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.Validate(localKey); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate checks all configuration invariants and canonicalizes keys, IPs,
// durations, and defaults in place.
func (c *Config) Validate(localKey ed25519.PublicKey) error {
	if c == nil {
		return errors.New("config is nil")
	}
	if len(localKey) != ed25519.PublicKeySize {
		return errors.New("valid local public key is required")
	}
	c.Name = strings.TrimSpace(c.Name)
	if err := ValidateName("name", c.Name); err != nil {
		return err
	}

	c.TUN = strings.TrimSpace(c.TUN)
	if c.TUN == "" {
		c.TUN = DefaultTUN
	}
	if err := validateInterfaceName("tun", c.TUN); err != nil {
		return err
	}
	c.LANInterface = strings.TrimSpace(c.LANInterface)
	if c.LANInterface != "" {
		if err := ValidateLANInterface(c.LANInterface); err != nil {
			return err
		}
		if c.LANInterface == c.TUN {
			return errors.New("lan_interface must not equal the TUN interface name")
		}
	}
	if len(c.LANRoutes) > 0 && c.LANInterface == "" {
		return errors.New("lan_interface is required when lan_routes is non-empty")
	}
	if len(c.LANRoutes) == 0 && c.LANInterface != "" {
		return errors.New("lan_interface requires at least one lan_routes entry")
	}

	if c.MTU == 0 {
		c.MTU = DefaultMTU
	}
	if c.MTU < 68 || c.MTU > e2e.MaxPlaintext {
		return fmt.Errorf("mtu must be between 68 and %d, got %d", e2e.MaxPlaintext, c.MTU)
	}

	c.UDPListen = strings.TrimSpace(c.UDPListen)
	if c.UDPListen == "" {
		c.UDPListen = DefaultUDPListen
	}
	if err := validateUDPAddress("udp_listen", c.UDPListen, true); err != nil {
		return err
	}

	if err := validateEndpointPair("rendezvous", c.Rendezvous, "server_key", c.ServerKey, &c.Rendezvous, &c.ServerKey); err != nil {
		return err
	}
	if err := validateEndpointPair("relay", c.Relay, "relay_key", c.RelayKey, &c.Relay, &c.RelayKey); err != nil {
		return err
	}

	c.RendezvousWait = durationOrDefault(c.RendezvousWait, DefaultRendezvousWait)
	c.PunchTimeout = durationOrDefault(c.PunchTimeout, DefaultPunchTimeout)
	c.RelayWait = durationOrDefault(c.RelayWait, DefaultRelayWait)
	for _, item := range []struct {
		field string
		value Duration
	}{
		{"rendezvous_wait", c.RendezvousWait},
		{"punch_timeout", c.PunchTimeout},
		{"relay_wait", c.RelayWait},
	} {
		if item.value < 0 {
			return fmt.Errorf("%s must not be negative", item.field)
		}
	}
	if c.ForceRelay && c.Relay == "" {
		return errors.New("force_relay requires relay and relay_key")
	}

	if c.ControlEnabled() {
		return c.validateControl(localKey)
	}

	localIP, err := ParseVirtualIPv4("virtual_ip", c.VirtualIP)
	if err != nil {
		return err
	}
	c.VirtualIP = localIP.String()

	if len(c.Peers) == 0 && !c.AllowEmptyPeers {
		return errors.New("peers must contain at least one peer")
	}
	if len(c.Peers) > MaxPeers {
		return fmt.Errorf("peers has %d entries; maximum is %d", len(c.Peers), MaxPeers)
	}

	localKeyHex := hex.EncodeToString(localKey)
	seenKeys := make(map[string]string, len(c.Peers))
	seenIPs := make(map[string]string, len(c.Peers))
	seenNames := make(map[string]string, len(c.Peers))
	for i := range c.Peers {
		peer := &c.Peers[i]
		field := fmt.Sprintf("peers[%d]", i)
		peer.Name = strings.TrimSpace(peer.Name)
		if err := ValidateName(field+".name", peer.Name); err != nil {
			return err
		}
		if previous, exists := seenNames[peer.Name]; exists {
			return fmt.Errorf("%s.name %q duplicates %s", field, peer.Name, previous)
		}
		seenNames[peer.Name] = field

		key, err := identity.ParsePublicKey(strings.TrimSpace(peer.PublicKey))
		if err != nil {
			return fmt.Errorf("%s.public_key: %w", field, err)
		}
		keyHex := hex.EncodeToString(key)
		peer.PublicKey = keyHex
		if keyHex == localKeyHex {
			return fmt.Errorf("%s.public_key must not equal the local public key", field)
		}
		if previous, exists := seenKeys[keyHex]; exists {
			return fmt.Errorf("%s.public_key duplicates %s", field, previous)
		}
		seenKeys[keyHex] = field

		ip, err := ParseVirtualIPv4(field+".virtual_ip", peer.VirtualIP)
		if err != nil {
			return err
		}
		peer.VirtualIP = ip.String()
		if ip.Equal(localIP) {
			return fmt.Errorf("%s.virtual_ip must not equal the local virtual_ip %s", field, localIP)
		}
		if previous, exists := seenIPs[ip.String()]; exists {
			return fmt.Errorf("%s.virtual_ip duplicates %s", field, previous)
		}
		seenIPs[ip.String()] = field

		if peer.ForceRelay && peer.Relay != nil && !*peer.Relay {
			return fmt.Errorf("%s.force_relay conflicts with relay=false", field)
		}
		if c.ForceRelay && peer.Relay != nil && !*peer.Relay {
			return fmt.Errorf("%s.relay=false conflicts with node force_relay", field)
		}
		if peer.ForceRelay && c.Relay == "" {
			return fmt.Errorf("%s.force_relay requires relay and relay_key", field)
		}
		if peer.Relay != nil && *peer.Relay && c.Relay == "" {
			return fmt.Errorf("%s.relay=true requires relay and relay_key", field)
		}
		if c.EffectivePeerForceRelay(*peer) && c.Relay == "" {
			return fmt.Errorf("%s requires relay and relay_key for force_relay", field)
		}
		if c.EffectivePeerRelay(*peer) && c.Relay == "" {
			return fmt.Errorf("%s requires relay and relay_key", field)
		}
		if !c.EffectivePeerRelay(*peer) && !c.RendezvousEnabled() {
			return fmt.Errorf("%s has no rendezvous and relay is disabled", field)
		}
	}
	if err := c.validateServices(localKey, seenKeys, true); err != nil {
		return err
	}
	if err := c.validateLANRoutes(localKey, seenKeys, true); err != nil {
		return err
	}
	return nil
}

func (c *Config) validateServices(localKey ed25519.PublicKey, peerKeys map[string]string, checkPeerMembership bool) error {
	if len(c.Services) > MaxServices {
		return fmt.Errorf("services has %d entries; maximum is %d", len(c.Services), MaxServices)
	}
	localKeyHex := hex.EncodeToString(localKey)
	seenNames := make(map[string]string, len(c.Services))
	seenEndpoints := make(map[string]string, len(c.Services))
	for i := range c.Services {
		service := &c.Services[i]
		field := fmt.Sprintf("services[%d]", i)
		service.Name = strings.TrimSpace(service.Name)
		if err := ValidateName(field+".name", service.Name); err != nil {
			return err
		}
		if previous, exists := seenNames[service.Name]; exists {
			return fmt.Errorf("%s.name %q duplicates %s", field, service.Name, previous)
		}
		seenNames[service.Name] = field

		service.Protocol = strings.ToLower(strings.TrimSpace(service.Protocol))
		if service.Protocol != "tcp" && service.Protocol != "udp" {
			return fmt.Errorf("%s.protocol must be tcp or udp, got %q", field, service.Protocol)
		}
		if service.Port < 1 || service.Port > 65535 {
			return fmt.Errorf("%s.port must be 1..65535, got %d", field, service.Port)
		}
		endpoint := fmt.Sprintf("%s/%d", service.Protocol, service.Port)
		if previous, exists := seenEndpoints[endpoint]; exists {
			return fmt.Errorf("%s protocol/port %s duplicates %s", field, endpoint, previous)
		}
		seenEndpoints[endpoint] = field

		if len(service.AllowedPeers) > MaxPeers {
			return fmt.Errorf("%s.allowed_peers has %d entries; maximum is %d", field, len(service.AllowedPeers), MaxPeers)
		}
		seenPeers := make(map[string]string, len(service.AllowedPeers))
		for j := range service.AllowedPeers {
			peerField := fmt.Sprintf("%s.allowed_peers[%d]", field, j)
			key, err := identity.ParsePublicKey(strings.TrimSpace(service.AllowedPeers[j]))
			if err != nil {
				return fmt.Errorf("%s: %w", peerField, err)
			}
			keyHex := hex.EncodeToString(key)
			service.AllowedPeers[j] = keyHex
			if keyHex == localKeyHex {
				return fmt.Errorf("%s must not equal the local public key", peerField)
			}
			if previous, exists := seenPeers[keyHex]; exists {
				return fmt.Errorf("%s duplicates %s", peerField, previous)
			}
			seenPeers[keyHex] = peerField
			if checkPeerMembership {
				if _, ok := peerKeys[keyHex]; !ok {
					return fmt.Errorf("%s is not a configured peer", peerField)
				}
			}
		}
	}
	return nil
}

// ValidateLANInterface checks the structural constraints of a gateway LAN
// interface name. The mesh runtime additionally verifies that the interface
// exists, is up, and has an IPv4 address.
func ValidateLANInterface(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("lan_interface is required")
	}
	if len(value) > 15 {
		return fmt.Errorf("lan_interface %q is too long (maximum 15 characters)", value)
	}
	if value == "lo" {
		return errors.New("lan_interface must not be the loopback interface")
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '/' {
			return fmt.Errorf("lan_interface %q contains an invalid character", value)
		}
	}
	return nil
}

// ParseLANCIDR validates and canonicalizes one published LAN IPv4 CIDR. The
// default route, loopback, link-local, multicast, and reserved/special-use
// ranges are rejected.
func ParseLANCIDR(field, value string) (*net.IPNet, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("%s is required", field)
	}
	ip, network, err := net.ParseCIDR(value)
	if err != nil {
		return nil, fmt.Errorf("%s must be an IPv4 CIDR: %w", field, err)
	}
	ip4 := ip.To4()
	if ip4 == nil || network.IP.To4() == nil {
		return nil, fmt.Errorf("%s must be an IPv4 CIDR, got %q", field, value)
	}
	ones, bits := network.Mask.Size()
	if bits != 32 || ones < 1 || ones > 32 {
		return nil, fmt.Errorf("%s prefix length must be 1..32, got /%d", field, ones)
	}
	network.IP = append(net.IP(nil), ip4.Mask(network.Mask)...)
	if ones == 0 {
		return nil, fmt.Errorf("%s must not be the default route 0.0.0.0/0", field)
	}
	for _, forbidden := range forbiddenLANRanges() {
		if CIDRsOverlap(network, forbidden) {
			return nil, fmt.Errorf("%s %s overlaps reserved range %s", field, network.String(), forbidden.String())
		}
	}
	return network, nil
}

// CIDRsOverlap reports whether two IPv4 networks overlap.
func CIDRsOverlap(a, b *net.IPNet) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Contains(b.IP) || b.Contains(a.IP)
}

func forbiddenLANRanges() []*net.IPNet {
	cidrs := []string{
		"0.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"224.0.0.0/4", "240.0.0.0/4",
	}
	ranges := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err == nil {
			ranges = append(ranges, network)
		}
	}
	return ranges
}

func (c *Config) validateLANRoutes(localKey ed25519.PublicKey, peerKeys map[string]string, checkPeerMembership bool) error {
	if len(c.LANRoutes) > MaxLANRoutes {
		return fmt.Errorf("lan_routes has %d entries; maximum is %d", len(c.LANRoutes), MaxLANRoutes)
	}
	localKeyHex := hex.EncodeToString(localKey)
	protected := make([]net.IP, 0, len(c.Peers)+4)
	if c.VirtualIP != "" {
		if ip, err := ParseVirtualIPv4("virtual_ip", c.VirtualIP); err == nil {
			protected = append(protected, ip)
		}
	}
	for _, peer := range c.Peers {
		if ip, err := ParseVirtualIPv4("peer virtual_ip", peer.VirtualIP); err == nil {
			protected = append(protected, ip)
		}
	}
	for _, endpoint := range []string{c.Control, c.Rendezvous, c.Relay} {
		if endpoint == "" {
			continue
		}
		host, _, err := net.SplitHostPort(endpoint)
		if err != nil {
			continue
		}
		if ip := net.ParseIP(strings.TrimSpace(host)); ip != nil && ip.To4() != nil {
			protected = append(protected, ip.To4())
		}
	}

	type lanValidationNet struct {
		network *net.IPNet
		group   string
	}
	var networks []lanValidationNet
	addNetwork := func(field string, network *net.IPNet, group string) error {
		for _, ip := range protected {
			if network.Contains(ip) {
				return fmt.Errorf("%s %s overlaps local/peer/endpoint address %s", field, network.String(), ip)
			}
		}
		for _, existing := range networks {
			if !CIDRsOverlap(network, existing.network) {
				continue
			}
			if existing.group == group {
				if existing.network.String() == network.String() {
					return fmt.Errorf("%s %s duplicates another LAN route for the same gateway", field, network.String())
				}
				continue
			}
			return fmt.Errorf("%s %s overlaps LAN route %s from another gateway", field, network.String(), existing.network.String())
		}
		networks = append(networks, lanValidationNet{network: network, group: group})
		return nil
	}

	seenNames := make(map[string]string, len(c.LANRoutes))
	for i := range c.LANRoutes {
		route := &c.LANRoutes[i]
		field := fmt.Sprintf("lan_routes[%d]", i)
		route.Name = strings.TrimSpace(route.Name)
		if err := ValidateName(field+".name", route.Name); err != nil {
			return err
		}
		if previous, exists := seenNames[route.Name]; exists {
			return fmt.Errorf("%s.name %q duplicates %s", field, route.Name, previous)
		}
		seenNames[route.Name] = field
		network, err := ParseLANCIDR(field+".cidr", route.CIDR)
		if err != nil {
			return err
		}
		route.CIDR = network.String()
		if err := addNetwork(field+".cidr", network, "local"); err != nil {
			return err
		}

		if len(route.AllowedPeers) > MaxPeers {
			return fmt.Errorf("%s.allowed_peers has %d entries; maximum is %d", field, len(route.AllowedPeers), MaxPeers)
		}
		seenPeers := make(map[string]string, len(route.AllowedPeers))
		for j := range route.AllowedPeers {
			peerField := fmt.Sprintf("%s.allowed_peers[%d]", field, j)
			key, err := identity.ParsePublicKey(strings.TrimSpace(route.AllowedPeers[j]))
			if err != nil {
				return fmt.Errorf("%s: %w", peerField, err)
			}
			keyHex := hex.EncodeToString(key)
			route.AllowedPeers[j] = keyHex
			if keyHex == localKeyHex {
				return fmt.Errorf("%s must not equal the local public key", peerField)
			}
			if previous, exists := seenPeers[keyHex]; exists {
				return fmt.Errorf("%s duplicates %s", peerField, previous)
			}
			seenPeers[keyHex] = peerField
			if checkPeerMembership {
				if _, ok := peerKeys[keyHex]; !ok {
					return fmt.Errorf("%s is not a configured peer", peerField)
				}
			}
		}
	}

	// Static peer entries may carry local client routes to a remote gateway.
	// In control mode peers are empty and these are populated by ApplyRoutes.
	for i := range c.Peers {
		peer := &c.Peers[i]
		if len(peer.LANRoutes) > MaxLANRoutes {
			return fmt.Errorf("peers[%d].lan_routes has %d entries; maximum is %d", i, len(peer.LANRoutes), MaxLANRoutes)
		}
		for j := range peer.LANRoutes {
			field := fmt.Sprintf("peers[%d].lan_routes[%d]", i, j)
			network, err := ParseLANCIDR(field, peer.LANRoutes[j])
			if err != nil {
				return err
			}
			peer.LANRoutes[j] = network.String()
			if err := addNetwork(field, network, fmt.Sprintf("peer-%d", i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Config) validateControl(localKey ed25519.PublicKey) error {
	c.Control = strings.TrimSpace(c.Control)
	c.ControlKey = strings.TrimSpace(c.ControlKey)
	c.Network = strings.TrimSpace(c.Network)
	c.Invite = strings.TrimSpace(c.Invite)
	if len(c.Invite) > 256 {
		return errors.New("invite must be at most 256 bytes")
	}
	if c.Control == "" {
		return errors.New("control is required when control-mode fields are set")
	}
	if c.ControlKey == "" {
		return errors.New("control_key is required with control")
	}
	if c.Network == "" {
		return errors.New("network is required with control")
	}
	if err := validateUDPAddress("control", c.Control, false); err != nil {
		return err
	}
	key, err := identity.ParsePublicKey(c.ControlKey)
	if err != nil {
		return fmt.Errorf("control_key: %w", err)
	}
	c.ControlKey = hex.EncodeToString(key)
	if err := ValidateNetworkID(c.Network); err != nil {
		return err
	}
	if len(c.Peers) != 0 {
		return errors.New("peers must be omitted in control mode; peers are synced from the control service")
	}
	if c.PreferredVirtualIP != "" && c.VirtualIP != "" {
		return errors.New("virtual_ip and preferred_virtual_ip cannot both be set in control mode")
	}
	if c.PreferredVirtualIP == "" && c.VirtualIP != "" {
		c.PreferredVirtualIP = c.VirtualIP
	}
	c.VirtualIP = ""
	if c.PreferredVirtualIP != "" {
		ip, err := ParseVirtualIPv4("preferred_virtual_ip", c.PreferredVirtualIP)
		if err != nil {
			return err
		}
		c.PreferredVirtualIP = ip.String()
	}
	if !c.RendezvousEnabled() && !c.RelayEnabled() {
		return errors.New("control mode requires rendezvous or relay for peer connectivity")
	}
	if err := c.validateServices(localKey, nil, false); err != nil {
		return err
	}
	if err := c.validateLANRoutes(localKey, nil, false); err != nil {
		return err
	}
	return nil
}

func durationOrDefault(value Duration, defaultValue time.Duration) Duration {
	if value == 0 {
		return Duration(defaultValue)
	}
	return value
}

func validateEndpointPair(addrField, addr, keyField, key string, addrOut, keyOut *string) error {
	addr = strings.TrimSpace(addr)
	key = strings.TrimSpace(key)
	if addr == "" && key == "" {
		*addrOut = ""
		*keyOut = ""
		return nil
	}
	if addr == "" {
		return fmt.Errorf("%s is required when %s is set", addrField, keyField)
	}
	if key == "" {
		return fmt.Errorf("%s is required when %s is set", keyField, addrField)
	}
	if err := validateUDPAddress(addrField, addr, false); err != nil {
		return err
	}
	parsed, err := identity.ParsePublicKey(key)
	if err != nil {
		return fmt.Errorf("%s: %w", keyField, err)
	}
	*addrOut = addr
	*keyOut = hex.EncodeToString(parsed)
	return nil
}

// ValidateName validates a display name and network/member name.
func ValidateName(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	if utf8.RuneCountInString(value) > 64 {
		return fmt.Errorf("%s must be at most 64 Unicode characters", field)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s must not contain control characters", field)
		}
	}
	return nil
}

// ValidateNetworkID validates the stable identifier used to select a control
// network. IDs are ASCII letters, digits, '.', '_' and '-' and start with a
// letter or digit.
func ValidateNetworkID(value string) error {
	if value == "" {
		return errors.New("network is required")
	}
	if len(value) > 64 {
		return errors.New("network must be at most 64 characters")
	}
	for i, r := range value {
		valid := r == '-' || r == '_' || r == '.' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !valid {
			return fmt.Errorf("network %q contains an invalid character", value)
		}
		if i == 0 && (r == '-' || r == '_' || r == '.') {
			return fmt.Errorf("network %q must start with a letter or digit", value)
		}
	}
	return nil
}

func validateInterfaceName(field, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", field)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s must not contain control characters", field)
		}
	}
	return nil
}

func validateUDPAddress(field, value string, allowZeroPort bool) error {
	host, portText, err := net.SplitHostPort(value)
	if err != nil {
		return fmt.Errorf("%s must be host:port: %w", field, err)
	}
	if !allowZeroPort && strings.TrimSpace(host) == "" {
		return fmt.Errorf("%s must include a host", field)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return fmt.Errorf("%s port must be numeric: %w", field, err)
	}
	if allowZeroPort {
		if port < 0 || port > 65535 {
			return fmt.Errorf("%s port must be 0..65535", field)
		}
	} else if port < 1 || port > 65535 {
		return fmt.Errorf("%s port must be 1..65535", field)
	}
	return nil
}

// ParseVirtualIPv4 parses a usable unicast virtual IPv4 address.
func ParseVirtualIPv4(field, value string) (net.IP, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("%s is required", field)
	}
	ip := net.ParseIP(value)
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("%s must be an IPv4 address, got %q", field, value)
	}
	ip4 := ip.To4()
	if ip4[0] == 0 || ip4[0] >= 224 || ip4.IsLoopback() {
		return nil, fmt.Errorf("%s must be a usable unicast IPv4 address, got %q", field, value)
	}
	return append(net.IP(nil), ip4...), nil
}
