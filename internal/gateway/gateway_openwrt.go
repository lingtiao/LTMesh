//go:build linux && openwrt

package gateway

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"ltmesh/internal/config"
)

// The OpenWrt backend is deliberately isolated behind the "openwrt" build tag.
// It writes nftables snippets that fw4 includes directly in its forward and
// srcnat chains, then reloads fw4. Desktop/server Linux keeps the iptables
// backend in gateway_linux.go.

type gatewayRoute struct {
	cidr       string
	allowed    []string // authorized peer virtual IPv4 addresses
	masquerade bool
}

type nftRuleRunner interface {
	Run(name string, args ...string) error
}

type execNFTRunner struct{}

func (execNFTRunner) Run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

const nftInactiveComment = "# Managed by ltmesh; inactive. Runtime rules are installed only while the gateway core is running.\n"

var (
	openwrtStateDir = "/etc/ltmesh"
	fw4SetupPath    = "/usr/lib/ltmesh/ltmesh-fw4-setup"
)

// Manager owns one fw4/nftables gateway rule set and the ip_forward value
// changed by this process. Rules are installed through fw4 includes so they
// are part of fw4's real forward/srcnat chains rather than an independent
// base chain that fw4's policy could later drop.
type Manager struct {
	lanInterface string
	tunName      string
	peerIPs      []string
	routes       []gatewayRoute
	forwardPath  string
	srcnatPath   string
	setupPath    string
	runner       nftRuleRunner

	lanMu sync.Mutex

	changedForward  bool
	originalForward string

	closeOnce sync.Once
	closeErr  error
}

// without modifying firewall state.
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

// Open installs the OpenWrt fw4 include snippets. Nodes without lan_routes
// receive a nil manager.
func Open(cfg *config.Config) (*Manager, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}
	if len(cfg.LANRoutes) == 0 {
		return nil, nil
	}
	routes, peerIPs, hasAllocated, err := validateGatewayConfig(cfg)
	if err != nil {
		return nil, err
	}
	fw4Path, err := exec.LookPath("fw4")
	if err != nil {
		return nil, fmt.Errorf("OpenWrt LAN gateway forwarding/NAT requires firewall4 (fw4): %w", err)
	}
	if _, err := exec.LookPath("ip"); err != nil {
		return nil, fmt.Errorf("OpenWrt LAN gateway requires the ip command (install ip-full): %w", err)
	}
	script := fw4SetupPath
	if _, err := os.Stat(script); err != nil {
		return nil, fmt.Errorf("OpenWrt LAN gateway requires %s (reinstall the ltmesh OpenWrt package): %w", script, err)
	}
	manager := &Manager{
		lanInterface: cfg.LANInterface,
		tunName:      cfg.TUN,
		peerIPs:      peerIPs,
		routes:       routes,
		forwardPath:  filepath.Join(openwrtStateDir, "fw4-forward.nft"),
		srcnatPath:   filepath.Join(openwrtStateDir, "fw4-srcnat.nft"),
		setupPath:    script,
		runner:       execNFTRunner{},
	}

	// Ensure the persistent UCI include sections point at the ltmesh files.
	// The helper only touches firewall.ltmesh_* sections.
	if err := manager.runHelper("ensure"); err != nil {
		return nil, err
	}
	if manager.runner == nil {
		manager.runner = execNFTRunner{}
	}
	if err := manager.installRules(fw4Path, hasAllocated); err != nil {
		return nil, err
	}
	return manager, nil
}

func (m *Manager) runHelper(action string, extra ...string) error {
	if m.runner == nil {
		m.runner = execNFTRunner{}
	}
	args := append([]string{action}, extra...)
	if err := m.runner.Run(m.setupPath, args...); err != nil {
		return fmt.Errorf("prepare fw4 includes: %w", err)
	}
	return nil
}

func (m *Manager) runFW4(fw4Path string) error {
	if fw4Path == "" {
		path, err := exec.LookPath("fw4")
		if err != nil {
			return fmt.Errorf("fw4 is required: %w", err)
		}
		fw4Path = path
	}
	return m.runner.Run(fw4Path, "reload")
}

func (m *Manager) installRules(fw4Path string, enableForward bool) error {
	oldForward, forwardExisted, err := readOptionalFile(m.forwardPath)
	if err != nil {
		return err
	}
	oldSrcnat, srcnatExisted, err := readOptionalFile(m.srcnatPath)
	if err != nil {
		return err
	}
	forwardRules, hasAccept := buildNFTForwardRules(m.tunName, m.lanInterface, m.routes, m.peerIPs)
	srcnatRules := buildNFTSrcnatRules(m.lanInterface, m.routes)
	if err := writeNFTFile(m.forwardPath, forwardRules); err != nil {
		return err
	}
	if err := writeNFTFile(m.srcnatPath, srcnatRules); err != nil {
		_ = restoreOptionalFile(m.forwardPath, oldForward, forwardExisted)
		return err
	}
	if hasAccept && enableForward {
		if err := m.enableForwarding(); err != nil {
			_ = restoreOptionalFile(m.forwardPath, oldForward, forwardExisted)
			_ = restoreOptionalFile(m.srcnatPath, oldSrcnat, srcnatExisted)
			return err
		}
	}
	if err := m.runFW4(fw4Path); err != nil {
		_ = restoreOptionalFile(m.forwardPath, oldForward, forwardExisted)
		_ = restoreOptionalFile(m.srcnatPath, oldSrcnat, srcnatExisted)
		_ = m.restoreForwarding()
		_ = m.runFW4(fw4Path)
		return fmt.Errorf("reload fw4 with ltmesh gateway rules: %w", err)
	}
	return nil
}

func readOptionalFile(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

func restoreOptionalFile(path, data string, existed bool) error {
	if !existed {
		_ = os.Remove(path)
		return nil
	}
	return writeNFTFile(path, data)
}

func writeNFTFile(path, contents string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create NFT include directory: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".ltmesh-nft-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(name)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := temp.WriteString(contents); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func nftQuote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

func buildNFTForwardRules(tunName, lanInterface string, routes []gatewayRoute, peerIPs []string) (string, bool) {
	var b strings.Builder
	b.WriteString(nftInactiveComment)
	hasAccept := false
	for _, route := range routes {
		for _, peerIP := range route.allowed {
			hasAccept = true
			fmt.Fprintf(&b, "iifname %s ip saddr %s/32 ip daddr %s oifname %s accept\n",
				nftQuote(tunName), peerIP, route.cidr, nftQuote(lanInterface))
			fmt.Fprintf(&b, "iifname %s ip saddr %s ip daddr %s/32 oifname %s accept\n",
				nftQuote(lanInterface), route.cidr, peerIP, nftQuote(tunName))
		}
	}
	for _, peerIP := range peerIPs {
		fmt.Fprintf(&b, "iifname %s ip saddr %s/32 drop\n", nftQuote(tunName), peerIP)
	}
	return b.String(), hasAccept
}

func buildNFTSrcnatRules(lanInterface string, routes []gatewayRoute) string {
	var b strings.Builder
	b.WriteString(nftInactiveComment)
	for _, route := range routes {
		if !route.masquerade {
			continue
		}
		for _, peerIP := range route.allowed {
			fmt.Fprintf(&b, "ip saddr %s/32 ip daddr %s oifname %s masquerade\n",
				peerIP, route.cidr, nftQuote(lanInterface))
		}
	}
	return b.String()
}

// Close clears this instance's include files, restores fw4 and ip_forward. If
// fw4 reload fails the previous files/forwarding are restored and the error is
// returned rather than silently leaving a different firewall state.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.closeOnce.Do(func() {
		errs := []error{}
		oldForward, forwardExisted, err := readOptionalFile(m.forwardPath)
		if err != nil {
			errs = append(errs, err)
		}
		oldSrcnat, srcnatExisted, err := readOptionalFile(m.srcnatPath)
		if err != nil {
			errs = append(errs, err)
		}
		writeErr := writeNFTFile(m.forwardPath, nftInactiveComment)
		if writeErr == nil {
			writeErr = writeNFTFile(m.srcnatPath, nftInactiveComment)
		}
		if writeErr != nil {
			errs = append(errs, writeErr)
			if err := m.restoreForwarding(); err != nil {
				errs = append(errs, err)
			}
		} else if err := m.runFW4(""); err != nil {
			errs = append(errs, fmt.Errorf("reload fw4 during cleanup: %w", err))
			_ = restoreOptionalFile(m.forwardPath, oldForward, forwardExisted)
			_ = restoreOptionalFile(m.srcnatPath, oldSrcnat, srcnatExisted)
		} else if err := m.restoreForwarding(); err != nil {
			errs = append(errs, err)
		}
		m.closeErr = errors.Join(errs...)
	})
	return m.closeErr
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

func (m *Manager) enableForwarding() error {
	m.lanMu.Lock()
	defer m.lanMu.Unlock()
	data, err := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if err != nil {
		return fmt.Errorf("read ip_forward: %w", err)
	}
	current := strings.TrimSpace(string(data))
	if current == "1" {
		return nil
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0o644); err != nil {
		return fmt.Errorf("enable IPv4 forwarding: %w", err)
	}
	m.originalForward = current
	m.changedForward = true
	return nil
}

func (m *Manager) restoreForwarding() error {
	m.lanMu.Lock()
	defer m.lanMu.Unlock()
	if !m.changedForward {
		return nil
	}
	value := strings.TrimSpace(m.originalForward)
	if value == "" {
		value = "0"
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte(value+"\n"), 0o644); err != nil {
		return fmt.Errorf("restore ip_forward: %w", err)
	}
	m.changedForward = false
	return nil
}
