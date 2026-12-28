package control

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

const (
	// DefaultLeaseTTLSeconds is the default virtual IP lease lifetime.
	DefaultLeaseTTLSeconds = 300
	minLeaseTTLSeconds     = 1
	maxLeaseTTLSeconds     = 24 * 60 * 60
)

// Config is the ltmesh-control JSON configuration.
type Config struct {
	LeaseTTLSeconds int             `json:"lease_ttl_seconds,omitempty"`
	Networks        []NetworkConfig `json:"networks"`
}

// NetworkConfig describes one isolated virtual network.
type NetworkConfig struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	CIDR      string         `json:"cidr"`
	PoolStart string         `json:"pool_start"`
	PoolEnd   string         `json:"pool_end"`
	Reserved  []string       `json:"reserved,omitempty"`
	Members   []MemberConfig `json:"members"`
}

// MemberConfig is one explicitly authorized network member.
type MemberConfig struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	FixedIP   string `json:"fixed_ip,omitempty"`
}

type parsedNetwork struct {
	cfg       NetworkConfig
	cidr      *net.IPNet
	network   uint32
	broadcast uint32
	poolStart uint32
	poolEnd   uint32
	reserved  map[uint32]struct{}
	members   map[string]MemberConfig
	order     []string
}

// LeaseTTL returns the configured lease duration.
func (c *Config) LeaseTTL() time.Duration {
	seconds := c.LeaseTTLSeconds
	if seconds == 0 {
		seconds = DefaultLeaseTTLSeconds
	}
	return time.Duration(seconds) * time.Second
}

// LoadConfig reads, parses, and validates a control service configuration.
func LoadConfig(path string) (*Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open control config %q: %w", path, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read control config %q: %w", path, err)
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("control config %q exceeds %d bytes", path, maxConfigBytes)
	}
	return ParseConfig(data)
}

// ParseConfig decodes and validates a control service configuration.
func ParseConfig(data []byte) (*Config, error) {
	if len(data) == 0 {
		return nil, errors.New("control config is empty")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("decode control config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("decode control config: trailing JSON value")
		}
		return nil, fmt.Errorf("decode control config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate checks and canonicalizes a control service configuration.
func (c *Config) Validate() error {
	if c == nil {
		return errors.New("control config is nil")
	}
	if c.LeaseTTLSeconds == 0 {
		c.LeaseTTLSeconds = DefaultLeaseTTLSeconds
	}
	if c.LeaseTTLSeconds < minLeaseTTLSeconds || c.LeaseTTLSeconds > maxLeaseTTLSeconds {
		return fmt.Errorf("lease_ttl_seconds must be between %d and %d, got %d", minLeaseTTLSeconds, maxLeaseTTLSeconds, c.LeaseTTLSeconds)
	}
	if len(c.Networks) == 0 {
		return errors.New("networks must contain at least one network")
	}
	if len(c.Networks) > MaxNetworks {
		return fmt.Errorf("networks has %d entries; maximum is %d", len(c.Networks), MaxNetworks)
	}
	seen := make(map[string]string, len(c.Networks))
	for i := range c.Networks {
		nc := &c.Networks[i]
		if _, err := normalizeNetworkConfig(nc); err != nil {
			return fmt.Errorf("networks[%d]: %w", i, err)
		}
		if previous, exists := seen[nc.ID]; exists {
			return fmt.Errorf("networks[%d].id %q duplicates %s", i, nc.ID, previous)
		}
		seen[nc.ID] = fmt.Sprintf("networks[%d]", i)
	}
	return nil
}

func normalizeNetworkConfig(nc *NetworkConfig) (*parsedNetwork, error) {
	if nc == nil {
		return nil, errors.New("network config is nil")
	}
	nc.ID = strings.TrimSpace(nc.ID)
	if err := config.ValidateNetworkID(nc.ID); err != nil {
		return nil, fmt.Errorf("id: %w", err)
	}
	nc.Name = strings.TrimSpace(nc.Name)
	if err := config.ValidateName("name", nc.Name); err != nil {
		return nil, err
	}
	cidrIP, cidr, err := net.ParseCIDR(strings.TrimSpace(nc.CIDR))
	if err != nil {
		return nil, fmt.Errorf("cidr: %w", err)
	}
	ip4 := cidrIP.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("cidr must be IPv4, got %q", nc.CIDR)
	}
	ones, bits := cidr.Mask.Size()
	if bits != 32 || ones < 8 || ones > 30 {
		return nil, fmt.Errorf("cidr must be IPv4 /8../30, got %q", nc.CIDR)
	}
	mask := binary.BigEndian.Uint32(cidr.Mask)
	networkIP := binary.BigEndian.Uint32(ip4) & mask
	broadcastIP := networkIP | ^mask
	nc.CIDR = fmt.Sprintf("%s/%d", uint32ToIP(networkIP), ones)

	startText := strings.TrimSpace(nc.PoolStart)
	endText := strings.TrimSpace(nc.PoolEnd)
	startIP, err := config.ParseVirtualIPv4("pool_start", startText)
	if err != nil {
		return nil, err
	}
	endIP, err := config.ParseVirtualIPv4("pool_end", endText)
	if err != nil {
		return nil, err
	}
	start := binary.BigEndian.Uint32(startIP.To4())
	end := binary.BigEndian.Uint32(endIP.To4())
	if !cidr.Contains(startIP) || !cidr.Contains(endIP) {
		return nil, errors.New("pool_start and pool_end must be inside cidr")
	}
	if start == networkIP || start == broadcastIP || end == networkIP || end == broadcastIP {
		return nil, errors.New("pool_start/pool_end must not be the network or broadcast address")
	}
	if start > end {
		return nil, errors.New("pool_start must not be greater than pool_end")
	}
	count := uint64(end) - uint64(start) + 1
	if count > MaxPoolSize {
		return nil, fmt.Errorf("address pool contains %d addresses; maximum is %d", count, MaxPoolSize)
	}
	nc.PoolStart = uint32ToIP(start).String()
	nc.PoolEnd = uint32ToIP(end).String()

	reserved := make(map[uint32]struct{}, len(nc.Reserved))
	if len(nc.Reserved) > MaxReserved {
		return nil, fmt.Errorf("reserved has %d entries; maximum is %d", len(nc.Reserved), MaxReserved)
	}
	for i, value := range nc.Reserved {
		ip, err := config.ParseVirtualIPv4(fmt.Sprintf("reserved[%d]", i), value)
		if err != nil {
			return nil, err
		}
		if !cidr.Contains(ip) {
			return nil, fmt.Errorf("reserved[%d] %s is outside cidr %s", i, ip, nc.CIDR)
		}
		u := binary.BigEndian.Uint32(ip.To4())
		if u == networkIP || u == broadcastIP {
			return nil, fmt.Errorf("reserved[%d] must not be the network or broadcast address", i)
		}
		if _, exists := reserved[u]; exists {
			return nil, fmt.Errorf("reserved[%d] duplicates another reserved address", i)
		}
		reserved[u] = struct{}{}
		nc.Reserved[i] = uint32ToIP(u).String()
	}

	if len(nc.Members) > MaxMembers {
		return nil, fmt.Errorf("members has %d entries; maximum is %d", len(nc.Members), MaxMembers)
	}
	members := make(map[string]MemberConfig, len(nc.Members))
	order := make([]string, 0, len(nc.Members))
	seenNames := make(map[string]string, len(nc.Members))
	for i := range nc.Members {
		m := &nc.Members[i]
		m.Name = strings.TrimSpace(m.Name)
		if err := config.ValidateName(fmt.Sprintf("members[%d].name", i), m.Name); err != nil {
			return nil, err
		}
		if previous, exists := seenNames[m.Name]; exists {
			return nil, fmt.Errorf("members[%d].name %q duplicates %s", i, m.Name, previous)
		}
		seenNames[m.Name] = fmt.Sprintf("members[%d]", i)
		key, err := identity.ParsePublicKey(strings.TrimSpace(m.PublicKey))
		if err != nil {
			return nil, fmt.Errorf("members[%d].public_key: %w", i, err)
		}
		keyHex := hex.EncodeToString(key)
		m.PublicKey = keyHex
		if m.FixedIP != "" {
			ip, err := config.ParseVirtualIPv4(fmt.Sprintf("members[%d].fixed_ip", i), m.FixedIP)
			if err != nil {
				return nil, err
			}
			value, err := ipToUint32(ip)
			if err != nil {
				return nil, fmt.Errorf("members[%d].fixed_ip: %w", i, err)
			}
			if value < start || value > end {
				return nil, fmt.Errorf("members[%d].fixed_ip must be inside the network address pool", i)
			}
			if _, reserved := reserved[value]; reserved {
				return nil, fmt.Errorf("members[%d].fixed_ip is reserved", i)
			}
			m.FixedIP = ip.String()
			for _, existing := range members {
				if existing.FixedIP == m.FixedIP {
					return nil, fmt.Errorf("members[%d].fixed_ip duplicates member %q", i, existing.Name)
				}
			}
		}
		if previous, exists := members[keyHex]; exists {
			return nil, fmt.Errorf("members[%d].public_key duplicates member %q", i, previous.Name)
		}
		members[keyHex] = *m
		order = append(order, keyHex)
	}
	return &parsedNetwork{
		cfg:       *nc,
		cidr:      cidr,
		network:   networkIP,
		broadcast: broadcastIP,
		poolStart: start,
		poolEnd:   end,
		reserved:  reserved,
		members:   members,
		order:     order,
	}, nil
}

func uint32ToIP(value uint32) net.IP {
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, value)
	return ip
}

func ipToUint32(ip net.IP) (uint32, error) {
	ip4 := ip.To4()
	if ip4 == nil {
		return 0, errors.New("not an IPv4 address")
	}
	return binary.BigEndian.Uint32(ip4), nil
}

// writeControlConfig atomically rewrites the control JSON configuration.
func writeControlConfig(path string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode control config: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".control-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create control config temp file: %w", err)
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return fmt.Errorf("chmod control config temp file: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return fmt.Errorf("write control config temp file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return fmt.Errorf("sync control config temp file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close control config temp file: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("replace control config: %w", err)
	}
	return nil
}
