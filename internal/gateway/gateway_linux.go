//go:build linux && !openwrt && !android && !androidtest

package gateway

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"

	"ltmesh/internal/config"
)

type gatewayRoute struct {
	cidr       string
	allowed    []string // authorized peer virtual IPv4 addresses
	masquerade bool
}

type rulePlan struct {
	filterRules [][]string
	natRules    [][]string
	hasAccept   bool
}

type ruleRunner interface {
	Run(args ...string) error
}

type execRuleRunner struct {
	path string
}

func (r execRuleRunner) Run(args ...string) error {
	cmd := exec.Command(r.path, append([]string{"-w"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("iptables %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Manager owns the Linux forwarding/NAT rules and ip_forward setting installed
// by one gateway process. Close removes only this process's chains/jumps and
// restores ip_forward if this process changed it.
type Manager struct {
	lanInterface string
	tunName      string
	peerIPs      []string
	filterChain  string
	natChain     string
	runner       ruleRunner

	filterCreated bool
	filterJumped  bool
	natCreated    bool
	natJumped     bool

	changedForward  bool
	originalForward string

	closeOnce sync.Once
	closeErr  error
}

var gatewaySequence atomic.Uint64

// Validate checks gateway interface, route and authorization configuration
// without modifying firewall state. It is called before TUN creation so a bad
// gateway configuration fails before installing any forwarding rules.
func Validate(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("config is required")
	}
	if len(cfg.LANRoutes) == 0 {
		return nil
	}
	_, _, _, err := validateGatewayConfig(cfg)
	return err
}

// Open validates the gateway interface/route configuration and installs the
// per-route FORWARD and optional MASQUERADE rules. Nodes without lan_routes
// receive a nil manager. Windows does not implement gateway forwarding.
func Open(cfg *config.Config) (*Manager, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}
	if len(cfg.LANRoutes) == 0 {
		return nil, nil
	}
	routes, peerIPs, hasAllowed, err := validateGatewayConfig(cfg)
	if err != nil {
		return nil, err
	}

	seq := gatewaySequence.Add(1)
	manager := &Manager{
		lanInterface: cfg.LANInterface,
		tunName:      cfg.TUN,
		peerIPs:      peerIPs,
		filterChain:  fmt.Sprintf("LTM3D-F%d-%d", os.Getpid(), seq),
		natChain:     fmt.Sprintf("LTM3D-N%d-%d", os.Getpid(), seq),
	}
	if !hasAllowed {
		return manager, nil
	}
	iptablesPath, err := exec.LookPath("iptables")
	if err != nil {
		return nil, fmt.Errorf("LAN gateway forwarding/NAT requires iptables: %w", err)
	}
	manager.runner = execRuleRunner{path: iptablesPath}
	if err := manager.enableForwarding(); err != nil {
		return nil, err
	}
	if err := manager.installRules(routes); err != nil {
		rollbackErr := manager.restoreForwarding()
		return nil, errors.Join(err, rollbackErr)
	}
	return manager, nil
}

func validateGatewayConfig(cfg *config.Config) ([]gatewayRoute, []string, bool, error) {
	if err := config.ValidateLANInterface(cfg.LANInterface); err != nil {
		return nil, nil, false, err
	}
	iface, err := net.InterfaceByName(cfg.LANInterface)
	if err != nil {
		return nil, nil, false, fmt.Errorf("lan_interface %q does not exist: %w", cfg.LANInterface, err)
	}
	if iface.Flags&net.FlagLoopback != 0 {
		return nil, nil, false, fmt.Errorf("lan_interface %q must not be a loopback interface", cfg.LANInterface)
	}
	if iface.Flags&net.FlagUp == 0 {
		return nil, nil, false, fmt.Errorf("lan_interface %q is down", cfg.LANInterface)
	}
	if !interfaceHasIPv4(iface) {
		return nil, nil, false, fmt.Errorf("lan_interface %q has no IPv4 address", cfg.LANInterface)
	}
	routes, peerIPs, hasAllowed, err := buildGatewayRoutes(cfg)
	if err != nil {
		return nil, nil, false, err
	}
	for _, route := range routes {
		if err := checkRouteViaInterface(cfg.LANInterface, route.cidr); err != nil {
			return nil, nil, false, err
		}
	}
	return routes, peerIPs, hasAllowed, nil
}

// Close removes this process's forwarding/NAT rules and restores ip_forward if
// this manager changed it. It never flushes FORWARD/POSTROUTING or removes
// chains/rules not created by this manager.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.closeOnce.Do(func() {
		errs := []error{}
		if err := m.cleanupRules(); err != nil {
			errs = append(errs, err)
		}
		if err := m.restoreForwarding(); err != nil {
			errs = append(errs, err)
		}
		m.closeErr = errors.Join(errs...)
	})
	return m.closeErr
}

func buildGatewayRoutes(cfg *config.Config) ([]gatewayRoute, []string, bool, error) {
	peerIPByKey := make(map[string]string, len(cfg.Peers))
	peerIPs := make([]string, 0, len(cfg.Peers))
	seenIPs := make(map[string]struct{}, len(cfg.Peers))
	for _, peer := range cfg.Peers {
		key, err := peer.PeerKey()
		if err != nil {
			return nil, nil, false, fmt.Errorf("peer %q key: %w", peer.Name, err)
		}
		ip, err := peer.PeerIP()
		if err != nil {
			return nil, nil, false, fmt.Errorf("peer %q virtual IP: %w", peer.Name, err)
		}
		ipText := ip.To4().String()
		peerIPByKey[hex.EncodeToString(key)] = ipText
		if _, exists := seenIPs[ipText]; !exists {
			seenIPs[ipText] = struct{}{}
			peerIPs = append(peerIPs, ipText)
		}
	}
	routes := make([]gatewayRoute, 0, len(cfg.LANRoutes))
	hasAllowed := false
	for _, route := range cfg.LANRoutes {
		if _, err := config.ParseLANCIDR("lan route", route.CIDR); err != nil {
			return nil, nil, false, err
		}
		allowed := make([]string, 0, len(route.AllowedPeers))
		for _, allowedKey := range route.AllowedPeers {
			ip, ok := peerIPByKey[strings.ToLower(strings.TrimSpace(allowedKey))]
			if !ok {
				return nil, nil, false, fmt.Errorf("LAN route %q allowed peer %s is not a configured peer", route.Name, allowedKey)
			}
			allowed = append(allowed, ip)
		}
		if len(allowed) > 0 {
			hasAllowed = true
		}
		routes = append(routes, gatewayRoute{cidr: route.CIDR, allowed: allowed, masquerade: route.Masquerade})
	}
	return routes, peerIPs, hasAllowed, nil
}

func buildRulePlan(tunName, lanInterface, filterChain, natChain string, routes []gatewayRoute, peerIPs []string) rulePlan {
	plan := rulePlan{}
	for _, route := range routes {
		for _, peerIP := range route.allowed {
			plan.hasAccept = true
			plan.filterRules = append(plan.filterRules, []string{
				"-A", filterChain,
				"-i", tunName, "-s", peerIP + "/32", "-d", route.cidr, "-o", lanInterface, "-j", "ACCEPT",
			})
			plan.filterRules = append(plan.filterRules, []string{
				"-A", filterChain,
				"-i", lanInterface, "-s", route.cidr, "-d", peerIP + "/32", "-o", tunName, "-j", "ACCEPT",
			})
			if route.masquerade {
				plan.natRules = append(plan.natRules, []string{
					"-A", natChain,
					"-s", peerIP + "/32", "-d", route.cidr, "-o", lanInterface, "-j", "MASQUERADE",
				})
			}
		}
	}
	if plan.hasAccept {
		for _, peerIP := range peerIPs {
			plan.filterRules = append(plan.filterRules, []string{
				"-A", filterChain, "-i", tunName, "-s", peerIP + "/32", "-j", "DROP",
			})
		}
	}
	return plan
}

func (m *Manager) installRules(routes []gatewayRoute) error {
	plan := buildRulePlan(m.tunName, m.lanInterface, m.filterChain, m.natChain, routes, m.peerIPs)
	if !plan.hasAccept {
		return nil
	}
	if err := m.runner.Run("-t", "filter", "-N", m.filterChain); err != nil {
		return fmt.Errorf("create LAN gateway filter chain: %w", err)
	}
	m.filterCreated = true
	for _, rule := range plan.filterRules {
		if err := m.runner.Run(append([]string{"-t", "filter"}, rule...)...); err != nil {
			cleanupErr := m.cleanupRules()
			return errors.Join(fmt.Errorf("add LAN gateway filter rule: %w", err), cleanupErr)
		}
	}
	if err := m.runner.Run("-t", "filter", "-I", "FORWARD", "1", "-j", m.filterChain); err != nil {
		cleanupErr := m.cleanupRules()
		return errors.Join(fmt.Errorf("jump to LAN gateway filter chain: %w", err), cleanupErr)
	}
	m.filterJumped = true

	if len(plan.natRules) > 0 {
		if err := m.runner.Run("-t", "nat", "-N", m.natChain); err != nil {
			cleanupErr := m.cleanupRules()
			return errors.Join(fmt.Errorf("create LAN gateway NAT chain: %w", err), cleanupErr)
		}
		m.natCreated = true
		for _, rule := range plan.natRules {
			if err := m.runner.Run(append([]string{"-t", "nat"}, rule...)...); err != nil {
				cleanupErr := m.cleanupRules()
				return errors.Join(fmt.Errorf("add LAN gateway NAT rule: %w", err), cleanupErr)
			}
		}
		if err := m.runner.Run("-t", "nat", "-I", "POSTROUTING", "1", "-j", m.natChain); err != nil {
			cleanupErr := m.cleanupRules()
			return errors.Join(fmt.Errorf("jump to LAN gateway NAT chain: %w", err), cleanupErr)
		}
		m.natJumped = true
	}
	return nil
}

func (m *Manager) cleanupRules() error {
	if m == nil || m.runner == nil {
		return nil
	}
	var errs []error
	if m.natJumped {
		m.natJumped = false
		if err := m.runner.Run("-t", "nat", "-D", "POSTROUTING", "-j", m.natChain); err != nil {
			errs = append(errs, fmt.Errorf("remove LAN gateway NAT jump: %w", err))
		}
	}
	if m.filterJumped {
		m.filterJumped = false
		if err := m.runner.Run("-t", "filter", "-D", "FORWARD", "-j", m.filterChain); err != nil {
			errs = append(errs, fmt.Errorf("remove LAN gateway filter jump: %w", err))
		}
	}
	if m.natCreated {
		m.natCreated = false
		if err := m.runner.Run("-t", "nat", "-F", m.natChain); err != nil {
			errs = append(errs, fmt.Errorf("flush LAN gateway NAT chain: %w", err))
		}
		if err := m.runner.Run("-t", "nat", "-X", m.natChain); err != nil {
			errs = append(errs, fmt.Errorf("delete LAN gateway NAT chain: %w", err))
		}
	}
	if m.filterCreated {
		m.filterCreated = false
		if err := m.runner.Run("-t", "filter", "-F", m.filterChain); err != nil {
			errs = append(errs, fmt.Errorf("flush LAN gateway filter chain: %w", err))
		}
		if err := m.runner.Run("-t", "filter", "-X", m.filterChain); err != nil {
			errs = append(errs, fmt.Errorf("delete LAN gateway filter chain: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) enableForwarding() error {
	data, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if err != nil {
		return fmt.Errorf("read ip_forward: %w", err)
	}
	value := strings.TrimSpace(string(data))
	if value == "1" {
		return nil
	}
	if value != "0" {
		return fmt.Errorf("unexpected ip_forward value %q", value)
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644); err != nil {
		return fmt.Errorf("enable ip_forward: %w", err)
	}
	m.changedForward = true
	m.originalForward = value
	return nil
}

func (m *Manager) restoreForwarding() error {
	if m == nil || !m.changedForward {
		return nil
	}
	value := m.originalForward
	if value == "" {
		value = "0"
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte(value+"\n"), 0o644); err != nil {
		return fmt.Errorf("restore ip_forward: %w", err)
	}
	m.changedForward = false
	return nil
}

func interfaceHasIPv4(iface *net.Interface) bool {
	addrs, err := iface.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		var ip net.IP
		switch value := addr.(type) {
		case *net.IPNet:
			ip = value.IP
		case *net.IPAddr:
			ip = value.IP
		}
		if ip != nil && ip.To4() != nil {
			return true
		}
	}
	return false
}

func checkRouteViaInterface(lanInterface, cidr string) error {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return fmt.Errorf("parse LAN CIDR %s: %w", cidr, err)
	}
	probe := routeProbeIP(network)
	cmd := exec.Command("ip", "-4", "route", "get", probe.String())
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("LAN route %s is not reachable through %s: ip route get %s: %w: %s",
			cidr, lanInterface, probe.String(), err, strings.TrimSpace(string(out)))
	}
	fields := strings.Fields(string(out))
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "dev" {
			if fields[i+1] == lanInterface {
				return nil
			}
			return fmt.Errorf("LAN route %s resolves via dev %s, want lan_interface %s", cidr, fields[i+1], lanInterface)
		}
	}
	return fmt.Errorf("LAN route %s did not resolve to a device: %s", cidr, strings.TrimSpace(string(out)))
}

func routeProbeIP(network *net.IPNet) net.IP {
	return append(net.IP(nil), network.IP.To4()...)
}
