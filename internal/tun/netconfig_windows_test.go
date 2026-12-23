//go:build windows

package tun

import (
	"net"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestNewUnicastAddressRow(t *testing.T) {
	const luid = uint64(0x123456789)
	ip := net.ParseIP("10.200.0.2")
	row, err := newUnicastAddressRow(luid, ip)
	if err != nil {
		t.Fatal(err)
	}
	if row.InterfaceLuid != luid {
		t.Fatalf("InterfaceLuid = 0x%x, want 0x%x", row.InterfaceLuid, luid)
	}
	if row.OnLinkPrefixLength != 32 {
		t.Fatalf("OnLinkPrefixLength = %d, want 32", row.OnLinkPrefixLength)
	}
	if row.PrefixOrigin != windows.IpPrefixOriginManual ||
		row.SuffixOrigin != windows.IpSuffixOriginManual {
		t.Fatalf("origins = (%d, %d), want manual", row.PrefixOrigin, row.SuffixOrigin)
	}
	if row.ValidLifetime != 0xffffffff || row.PreferredLifetime != 0xffffffff {
		t.Fatalf("lifetimes = (%d, %d), want infinite", row.ValidLifetime, row.PreferredLifetime)
	}
	if row.DadState != windows.IpDadStatePreferred {
		t.Fatalf("DadState = %d, want preferred", row.DadState)
	}

	sa := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.Address))
	if sa.Family != windows.AF_INET {
		t.Fatalf("address family = %d, want AF_INET", sa.Family)
	}
	if !net.IP(sa.Addr[:]).Equal(ip) {
		t.Fatalf("address = %s, want %s", net.IP(sa.Addr[:]), ip)
	}
}

func TestNewPeerRouteRow(t *testing.T) {
	const luid = uint64(0xabcdef)
	peer := net.ParseIP("10.200.0.1")
	row, err := newPeerRouteRow(luid, peer)
	if err != nil {
		t.Fatal(err)
	}
	if row.InterfaceLuid != luid || row.DestinationPrefix.PrefixLength != 32 {
		t.Fatalf("route identity = (0x%x, /%d)", row.InterfaceLuid, row.DestinationPrefix.PrefixLength)
	}
	if row.Protocol != windows.MIB_IPPROTO_NETMGMT {
		t.Fatalf("Protocol = %d, want network management", row.Protocol)
	}
	if row.ValidLifetime != 0xffffffff || row.PreferredLifetime != 0xffffffff {
		t.Fatalf("lifetimes = (%d, %d), want infinite", row.ValidLifetime, row.PreferredLifetime)
	}

	dst := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.DestinationPrefix.Prefix))
	if dst.Family != windows.AF_INET || !net.IP(dst.Addr[:]).Equal(peer) {
		t.Fatalf("destination = family %d address %s", dst.Family, net.IP(dst.Addr[:]))
	}
	nextHop := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.NextHop))
	if nextHop.Family != windows.AF_INET || !net.IP(nextHop.Addr[:]).Equal(net.IPv4zero) {
		t.Fatalf("next hop = family %d address %s", nextHop.Family, net.IP(nextHop.Addr[:]))
	}
}

func TestNewPrefixRouteRow(t *testing.T) {
	const luid = uint64(0xabcdef)
	network := net.ParseIP("192.168.2.0")
	row, err := newPrefixRouteRow(luid, network, 24)
	if err != nil {
		t.Fatal(err)
	}
	if row.InterfaceLuid != luid || row.DestinationPrefix.PrefixLength != 24 {
		t.Fatalf("route identity = (0x%x, /%d)", row.InterfaceLuid, row.DestinationPrefix.PrefixLength)
	}
	dst := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.DestinationPrefix.Prefix))
	if dst.Family != windows.AF_INET || !net.IP(dst.Addr[:]).Equal(network) {
		t.Fatalf("prefix destination = family %d address %s", dst.Family, net.IP(dst.Addr[:]))
	}
	if _, err := newPrefixRouteRow(luid, network, 0); err == nil {
		t.Fatal("default route prefix length 0 was accepted")
	}
}

func TestSetIPv4SockaddrRejectsIPv6(t *testing.T) {
	var sa windows.RawSockaddrInet
	if err := setIPv4Sockaddr(&sa, net.ParseIP("fd00::1")); err == nil {
		t.Fatal("IPv6 address was accepted")
	}
}
