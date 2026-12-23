//go:build windows

package tun

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"

	"ltmesh/internal/wintun"
)

const (
	defaultName       = "ltmesh0"
	defaultMTU        = 1200
	maxAdapterNameLen = 127 // Wintun MAX_ADAPTER_NAME-1 UTF-16 code units
	minMTU            = 68
	maxMTU            = 65535
)

type windowsPrefixRoute struct {
	ip        net.IP
	prefixLen int
}

type windowsConfig struct {
	name      string
	localIP   net.IP
	peerIP    net.IP
	peerIPs   []net.IP
	lanRoutes []windowsPrefixRoute
	mtu       int
}

type windowsDevice struct {
	session *wintun.Session
	adapter *wintun.Adapter
	lib     *wintun.Library

	name    string
	mtu     int
	localIP net.IP
	peerIPs []net.IP
	luid    uint64

	addressAdded bool
	routesAdded  []windowsPrefixRoute

	driverVersion uint32

	closeOnce sync.Once
	closeErr  error
}

var _ Device = (*windowsDevice)(nil)

// Open creates a Windows Wintun adapter, configures its /32 virtual IPv4
// address, peer /32 route, and MTU through the IP Helper API. Creating the
// adapter and changing IP configuration require Administrator privileges.
// The user-supplied wintun.dll is loaded dynamically; ltmesh does not contain
// or install Wintun.
func Open(cfg Config) (Device, error) {
	c, err := normalizeWindowsConfig(cfg)
	if err != nil {
		return nil, err
	}
	lib, err := wintun.Load(cfg.WintunDLL)
	if err != nil {
		return nil, fmt.Errorf("load Wintun: %w", err)
	}
	adapter, err := lib.CreateAdapter(c.name)
	if err != nil {
		return nil, fmt.Errorf("create Wintun adapter: %w", err)
	}

	d := &windowsDevice{
		adapter: adapter,
		lib:     lib,
		name:    c.name,
		mtu:     c.mtu,
		localIP: c.localIP,
		peerIPs: c.peerIPs,
	}
	fail := func(err error) (Device, error) {
		if cleanupErr := d.Close(); cleanupErr != nil {
			return nil, errors.Join(err, fmt.Errorf("cleanup after failed TUN setup: %w", cleanupErr))
		}
		return nil, err
	}

	luid, err := adapter.LUID()
	if err != nil {
		return fail(fmt.Errorf("get Wintun adapter LUID: %w", err))
	}
	d.luid = luid

	if err := setInterfaceMTU(luid, c.mtu); err != nil {
		return fail(err)
	}
	if err := addInterfaceAddress(luid, c.localIP); err != nil {
		return fail(err)
	}
	d.addressAdded = true
	for _, peerIP := range c.peerIPs {
		if err := addPrefixRoute(luid, peerIP, 32); err != nil {
			return fail(err)
		}
		d.routesAdded = append(d.routesAdded, windowsPrefixRoute{ip: append(net.IP(nil), peerIP...), prefixLen: 32})
	}
	for _, route := range c.lanRoutes {
		if err := addPrefixRoute(luid, route.ip, route.prefixLen); err != nil {
			return fail(err)
		}
		d.routesAdded = append(d.routesAdded, windowsPrefixRoute{ip: append(net.IP(nil), route.ip...), prefixLen: route.prefixLen})
	}

	session, err := adapter.StartSession(wintun.DefaultSessionCapacity)
	if err != nil {
		return fail(fmt.Errorf("start Wintun session: %w", err))
	}
	d.session = session

	if version, err := lib.RunningDriverVersion(); err == nil {
		d.driverVersion = version
	}
	return d, nil
}

func (d *windowsDevice) Name() string { return d.name }
func (d *windowsDevice) MTU() int     { return d.mtu }

// Info returns non-secret Wintun diagnostic fields for the startup log.
func (d *windowsDevice) Info() string {
	version := "unknown"
	if d.driverVersion != 0 {
		version = fmt.Sprintf("0x%08x", d.driverVersion)
	}
	return fmt.Sprintf("dll=%q running_driver_version=%s adapter_luid=0x%x", d.lib.Path(), version, d.luid)
}

func (d *windowsDevice) ReadPacket(buf []byte) (int, error) {
	n, err := d.session.ReadPacket(buf)
	if errors.Is(err, wintun.ErrPacketTooLarge) {
		// Session.ReadPacket already released the Wintun receive buffer.
		// Drop an oversized frame instead of tearing down the link.
		return 0, nil
	}
	return n, err
}

func (d *windowsDevice) WritePacket(packet []byte) (int, error) {
	n, err := d.session.WritePacket(packet)
	if errors.Is(err, wintun.ErrQueueFull) {
		// Wintun's documented behavior for a full send ring is to drop the
		// packet. IP/TCP handles loss; do not tear down the daemon.
		return 0, nil
	}
	return n, err
}

// Close ends the session, removes the /32 route and address created by this
// process, and closes the Wintun adapter. It never deletes the Wintun driver,
// and it never touches adapters or routes it did not create.
func (d *windowsDevice) Close() error {
	if d == nil {
		return nil
	}
	d.closeOnce.Do(func() {
		var errs []error
		if d.session != nil {
			if err := d.session.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close Wintun session: %w", err))
			}
		}
		for _, route := range d.routesAdded {
			if err := deletePrefixRoute(d.luid, route.ip, route.prefixLen); err != nil {
				errs = append(errs, err)
			}
		}
		d.routesAdded = nil
		if d.addressAdded {
			if err := deleteInterfaceAddress(d.luid, d.localIP); err != nil {
				errs = append(errs, err)
			} else {
				d.addressAdded = false
			}
		}
		if d.adapter != nil {
			if err := d.adapter.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close Wintun adapter: %w", err))
			}
		}
		d.closeErr = errors.Join(errs...)
	})
	return d.closeErr
}

func normalizeWindowsConfig(cfg Config) (windowsConfig, error) {
	name := cfg.Name
	if name == "" {
		name = defaultName
	}
	if strings.TrimSpace(name) == "" {
		return windowsConfig{}, errors.New("TUN adapter name must not be blank")
	}
	if len(utf16.Encode([]rune(name))) > maxAdapterNameLen {
		return windowsConfig{}, fmt.Errorf("TUN adapter name is too long (maximum %d UTF-16 characters)", maxAdapterNameLen)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return windowsConfig{}, fmt.Errorf("TUN adapter name %q contains a control character", name)
		}
	}

	mtu := cfg.MTU
	if mtu == 0 {
		mtu = defaultMTU
	}
	if mtu < minMTU || mtu > maxMTU {
		return windowsConfig{}, fmt.Errorf("--mtu must be between %d and %d, got %d", minMTU, maxMTU, mtu)
	}

	localIP, err := parseVirtualIPv4("--local-ip", cfg.LocalIP)
	if err != nil {
		return windowsConfig{}, err
	}
	peerTexts, err := peerIPStrings(cfg)
	if err != nil {
		return windowsConfig{}, err
	}
	peerIPs := make([]net.IP, 0, len(peerTexts))
	seen := make(map[string]struct{}, len(peerTexts))
	for _, peerText := range peerTexts {
		peerIP, err := parseVirtualIPv4("--peer-ip", peerText)
		if err != nil {
			return windowsConfig{}, err
		}
		if localIP.Equal(peerIP) {
			return windowsConfig{}, fmt.Errorf("--local-ip and --peer-ip must be different (both are %s)", localIP)
		}
		key := peerIP.String()
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		peerIPs = append(peerIPs, peerIP)
	}
	if len(peerIPs) == 0 && !cfg.AllowNoPeers {
		return windowsConfig{}, errors.New("--peer-ip is required")
	}
	routeTexts, err := routeStrings(cfg)
	if err != nil {
		return windowsConfig{}, err
	}
	lanRoutes := make([]windowsPrefixRoute, 0, len(routeTexts))
	for _, routeText := range routeTexts {
		_, network, err := net.ParseCIDR(routeText)
		if err != nil {
			return windowsConfig{}, fmt.Errorf("route %q: %w", routeText, err)
		}
		ip4 := network.IP.To4()
		ones, _ := network.Mask.Size()
		if ip4 == nil || ones < 1 || ones > 32 {
			return windowsConfig{}, fmt.Errorf("route %q is not a unicast IPv4 prefix", routeText)
		}
		lanRoutes = append(lanRoutes, windowsPrefixRoute{ip: append(net.IP(nil), ip4...), prefixLen: ones})
	}
	var firstPeer net.IP
	if len(peerIPs) > 0 {
		firstPeer = peerIPs[0]
	}
	return windowsConfig{name: name, localIP: localIP, peerIP: firstPeer, peerIPs: peerIPs, lanRoutes: lanRoutes, mtu: mtu}, nil
}

func parseVirtualIPv4(field, value string) (net.IP, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("%s is required", field)
	}
	ip := net.ParseIP(value)
	if ip == nil || ip.To4() == nil {
		return nil, fmt.Errorf("%s must be an IPv4 address, got %q (P1 supports IPv4 only)", field, value)
	}
	ip4 := ip.To4()
	// Reject unspecified, loopback, multicast, broadcast, and reserved ranges.
	if ip4[0] == 0 || ip4[0] >= 224 || ip4.IsLoopback() {
		return nil, fmt.Errorf("%s must be a usable unicast IPv4 address, got %q", field, value)
	}
	return append(net.IP(nil), ip4...), nil
}
