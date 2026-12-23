//go:build windows

package tun

import (
	"net"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestNormalizeWindowsConfig(t *testing.T) {
	longName := strings.Repeat("a", maxAdapterNameLen+1)
	if _, err := normalizeWindowsConfig(Config{
		Name:    longName,
		LocalIP: "10.200.0.1",
		PeerIP:  "10.200.0.2",
	}); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("long adapter name error = %v", err)
	}

	nameWithControl := "ltmesh\n"
	if _, err := normalizeWindowsConfig(Config{
		Name:    nameWithControl,
		LocalIP: "10.200.0.1",
		PeerIP:  "10.200.0.2",
	}); err == nil || !strings.Contains(err.Error(), "control") {
		t.Fatalf("control-character adapter name error = %v", err)
	}

	for _, mtu := range []int{minMTU - 1, maxMTU + 1} {
		if _, err := normalizeWindowsConfig(Config{
			LocalIP: "10.200.0.1",
			PeerIP:  "10.200.0.2",
			MTU:     mtu,
		}); err == nil || !strings.Contains(err.Error(), "between") {
			t.Fatalf("MTU %d error = %v", mtu, err)
		}
	}

	for _, tc := range []struct {
		name    string
		localIP string
		peerIP  string
		wantErr string
	}{
		{"missing local", "", "10.200.0.2", "required"},
		{"missing peer", "10.200.0.1", "", "required"},
		{"garbage local", "not-an-ip", "10.200.0.2", "IPv4"},
		{"IPv6 local", "fd00::1", "10.200.0.2", "IPv4"},
		{"loopback local", "127.0.0.1", "10.200.0.2", "usable unicast"},
		{"unspecified peer", "10.200.0.1", "0.0.0.0", "usable unicast"},
		{"multicast peer", "10.200.0.1", "224.0.0.1", "usable unicast"},
		{"broadcast peer", "10.200.0.1", "255.255.255.255", "usable unicast"},
		{"same addresses", "10.200.0.1", "10.200.0.1", "must be different"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeWindowsConfig(Config{LocalIP: tc.localIP, PeerIP: tc.peerIP})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}

	c, err := normalizeWindowsConfig(Config{
		LocalIP:      " 10.200.0.1 ",
		AllowNoPeers: true,
	})
	if err != nil {
		t.Fatalf("local-only control TUN config rejected: %v", err)
	}
	if len(c.peerIPs) != 0 || c.peerIP != nil {
		t.Fatalf("local-only config has peer IPs: %+v", c)
	}

	c, err = normalizeWindowsConfig(Config{
		LocalIP: " 10.200.0.1 ",
		PeerIP:  "10.200.0.2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.name != defaultName || c.mtu != defaultMTU {
		t.Fatalf("defaults = (%q, %d), want (%q, %d)", c.name, c.mtu, defaultName, defaultMTU)
	}
	if !c.localIP.Equal(net.ParseIP("10.200.0.1")) || !c.peerIP.Equal(net.ParseIP("10.200.0.2")) {
		t.Fatalf("parsed IPs = %s, %s", c.localIP, c.peerIP)
	}

	c, err = normalizeWindowsConfig(Config{
		LocalIP: " 10.200.0.1 ",
		PeerIP:  "10.200.0.2",
		Routes:  []string{"192.168.2.5/24", "192.168.2.0/24"},
	})
	if err != nil {
		t.Fatalf("LAN routes rejected: %v", err)
	}
	if len(c.lanRoutes) != 1 || c.lanRoutes[0].prefixLen != 24 || !c.lanRoutes[0].ip.Equal(net.ParseIP("192.168.2.0")) {
		t.Fatalf("normalized LAN routes = %+v", c.lanRoutes)
	}
	if _, err := normalizeWindowsConfig(Config{
		LocalIP: "10.200.0.1",
		PeerIP:  "10.200.0.2",
		Routes:  []string{"0.0.0.0/0"},
	}); err == nil {
		t.Fatal("default route was accepted")
	}

	c, err = normalizeWindowsConfig(Config{
		Name:    strings.Repeat("a", maxAdapterNameLen),
		LocalIP: "10.200.0.1",
		PeerIP:  "10.200.0.2",
		MTU:     maxMTU,
	})
	if err != nil {
		t.Fatalf("boundary config rejected: %v", err)
	}
	if c.mtu != maxMTU {
		t.Fatalf("mtu = %d, want %d", c.mtu, maxMTU)
	}
}

func TestNetConfigErrorAccessDeniedHint(t *testing.T) {
	err := netConfigError("set IPv4 interface MTU", windows.ERROR_ACCESS_DENIED)
	if err == nil {
		t.Fatal("nil error")
	}
	for _, want := range []string{"access denied", "Administrator", "以管理员身份运行"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q lacks %q", err, want)
		}
	}
}
