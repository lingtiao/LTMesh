//go:build windows

package tun

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The IP Helper functions used here create non-persistent (active-store)
// addresses and routes. They require an elevated Administrator token.
var (
	iphlpapi = windows.NewLazySystemDLL("iphlpapi.dll")

	procInitializeIpInterfaceEntry      = iphlpapi.NewProc("InitializeIpInterfaceEntry")
	procSetIpInterfaceEntry             = iphlpapi.NewProc("SetIpInterfaceEntry")
	procInitializeUnicastIpAddressEntry = iphlpapi.NewProc("InitializeUnicastIpAddressEntry")
	procCreateUnicastIpAddressEntry     = iphlpapi.NewProc("CreateUnicastIpAddressEntry")
	procDeleteUnicastIpAddressEntry     = iphlpapi.NewProc("DeleteUnicastIpAddressEntry")
	procInitializeIpForwardEntry        = iphlpapi.NewProc("InitializeIpForwardEntry")
	procCreateIpForwardEntry2           = iphlpapi.NewProc("CreateIpForwardEntry2")
	procDeleteIpForwardEntry2           = iphlpapi.NewProc("DeleteIpForwardEntry2")
)

// setInterfaceMTU updates the IPv4 interface MTU through the IP Helper API.
func setInterfaceMTU(luid uint64, mtu int) error {
	var row windows.MibIpInterfaceRow
	if err := initializeNetio(procInitializeIpInterfaceEntry, unsafe.Pointer(&row)); err != nil {
		return err
	}
	row.Family = windows.AF_INET
	row.InterfaceLuid = luid
	if err := windows.GetIpInterfaceEntry(&row); err != nil {
		return netConfigError(fmt.Sprintf("get IPv4 interface 0x%x", luid), err)
	}
	row.NlMtu = uint32(mtu)
	// The IP Helper documentation requires SitePrefixLength to be zero for
	// IPv4 when calling SetIpInterfaceEntry.
	row.SitePrefixLength = 0
	if err := callNetio(procSetIpInterfaceEntry, unsafe.Pointer(&row)); err != nil {
		return netConfigError(fmt.Sprintf("set IPv4 interface 0x%x MTU to %d", luid, mtu), err)
	}
	return nil
}

// addInterfaceAddress adds the local /32 virtual IPv4 address to the adapter.
func addInterfaceAddress(luid uint64, ip net.IP) error {
	row, err := newUnicastAddressRow(luid, ip)
	if err != nil {
		return err
	}
	if err := callNetio(procCreateUnicastIpAddressEntry, unsafe.Pointer(&row)); err != nil {
		return netConfigError(fmt.Sprintf("add virtual IPv4 address %s", ip), err)
	}
	return nil
}

// deleteInterfaceAddress removes only the exact address created for this
// process. A missing entry is treated as already cleaned up.
func deleteInterfaceAddress(luid uint64, ip net.IP) error {
	row, err := newUnicastAddressRow(luid, ip)
	if err != nil {
		return err
	}
	if err := callNetio(procDeleteUnicastIpAddressEntry, unsafe.Pointer(&row)); err != nil {
		if errors.Is(err, windows.ERROR_NOT_FOUND) {
			return nil
		}
		return netConfigError(fmt.Sprintf("remove virtual IPv4 address %s", ip), err)
	}
	return nil
}

// addPeerRoute adds an on-link /32 route for the peer virtual IPv4 address.
func addPeerRoute(luid uint64, peerIP net.IP) error {
	return addPrefixRoute(luid, peerIP, 32)
}

// addPrefixRoute adds one on-link IPv4 prefix route through the adapter.
func addPrefixRoute(luid uint64, network net.IP, prefixLen int) error {
	row, err := newPrefixRouteRow(luid, network, prefixLen)
	if err != nil {
		return err
	}
	ip4 := network.To4()
	if ip4 == nil {
		return fmt.Errorf("route address %q is not IPv4", network)
	}
	if err := callNetio(procCreateIpForwardEntry2, unsafe.Pointer(&row)); err != nil {
		return netConfigError(fmt.Sprintf("add virtual route %s/%d", ip4, prefixLen), err)
	}
	return nil
}

// deletePeerRoute removes only the exact /32 peer route created for this
// process. A missing entry is treated as already cleaned up.
func deletePeerRoute(luid uint64, peerIP net.IP) error {
	return deletePrefixRoute(luid, peerIP, 32)
}

// deletePrefixRoute removes only the exact prefix route created for this
// process. A missing entry is treated as already cleaned up.
func deletePrefixRoute(luid uint64, network net.IP, prefixLen int) error {
	row, err := newPrefixRouteRow(luid, network, prefixLen)
	if err != nil {
		return err
	}
	ip4 := network.To4()
	if ip4 == nil {
		return fmt.Errorf("route address %q is not IPv4", network)
	}
	if err := callNetio(procDeleteIpForwardEntry2, unsafe.Pointer(&row)); err != nil {
		if errors.Is(err, windows.ERROR_NOT_FOUND) {
			return nil
		}
		return netConfigError(fmt.Sprintf("remove virtual route %s/%d", ip4, prefixLen), err)
	}
	return nil
}

func newUnicastAddressRow(luid uint64, ip net.IP) (windows.MibUnicastIpAddressRow, error) {
	ip4 := ip.To4()
	if ip4 == nil {
		return windows.MibUnicastIpAddressRow{}, fmt.Errorf("virtual address %q is not IPv4", ip)
	}
	var row windows.MibUnicastIpAddressRow
	if err := initializeNetio(procInitializeUnicastIpAddressEntry, unsafe.Pointer(&row)); err != nil {
		return row, err
	}
	row.InterfaceLuid = luid
	setUnicastIPv4(&row, ip4)
	// Explicit origins are required by CreateUnicastIpAddressEntry. The
	// lifetimes are infinite for the lifetime of this process and adapter.
	row.PrefixOrigin = windows.IpPrefixOriginManual
	row.SuffixOrigin = windows.IpSuffixOriginManual
	row.ValidLifetime = 0xffffffff
	row.PreferredLifetime = 0xffffffff
	row.OnLinkPrefixLength = 32
	row.SkipAsSource = 0
	// Prefer the address immediately (optimistic DAD on Windows 10+). The
	// adapter is point-to-point and only exists for this process.
	row.DadState = windows.IpDadStatePreferred
	return row, nil
}

func newPeerRouteRow(luid uint64, peerIP net.IP) (windows.MibIpForwardRow2, error) {
	return newPrefixRouteRow(luid, peerIP, 32)
}

func newPrefixRouteRow(luid uint64, network net.IP, prefixLen int) (windows.MibIpForwardRow2, error) {
	var row windows.MibIpForwardRow2
	if prefixLen < 1 || prefixLen > 32 {
		return row, fmt.Errorf("IPv4 route prefix length %d is outside 1..32", prefixLen)
	}
	if err := initializeNetio(procInitializeIpForwardEntry, unsafe.Pointer(&row)); err != nil {
		return row, err
	}
	row.InterfaceLuid = luid
	if err := setIPv4Sockaddr(&row.DestinationPrefix.Prefix, network); err != nil {
		return row, err
	}
	row.DestinationPrefix.PrefixLength = uint8(prefixLen)
	// 0.0.0.0 in AF_INET denotes an on-link route with no gateway.
	if err := setIPv4Sockaddr(&row.NextHop, net.IPv4zero); err != nil {
		return row, err
	}
	row.SitePrefixLength = 0
	row.Metric = 0
	row.Protocol = windows.MIB_IPPROTO_NETMGMT
	row.ValidLifetime = 0xffffffff
	row.PreferredLifetime = 0xffffffff
	return row, nil
}

// setUnicastIPv4 writes the IPv4 member of the SOCKADDR_INET union embedded in
// MIB_UNICASTIPADDRESS_ROW. RawSockaddrInet4 overlays the first 16 bytes of the
// 28-byte union: family, port, IPv4 address, and zero padding.
func setUnicastIPv4(row *windows.MibUnicastIpAddressRow, ip net.IP) {
	ip4 := ip.To4()
	// Clear the whole 28-byte SOCKADDR_INET union, including padding after
	// the 16-byte IPv4 form, before writing the IPv4 member.
	row.Address = windows.RawSockaddrInet6{}
	sa := (*windows.RawSockaddrInet4)(unsafe.Pointer(&row.Address))
	*sa = windows.RawSockaddrInet4{Family: windows.AF_INET}
	copy(sa.Addr[:], ip4)
}

// setIPv4Sockaddr writes the IPv4 member of a SOCKADDR_INET union.
func setIPv4Sockaddr(dst *windows.RawSockaddrInet, ip net.IP) error {
	ip4 := ip.To4()
	if ip4 == nil {
		return fmt.Errorf("address %q is not IPv4", ip)
	}
	*dst = windows.RawSockaddrInet{}
	sa := (*windows.RawSockaddrInet4)(unsafe.Pointer(dst))
	*sa = windows.RawSockaddrInet4{Family: windows.AF_INET}
	copy(sa.Addr[:], ip4)
	return nil
}

func initializeNetio(proc *windows.LazyProc, row unsafe.Pointer) error {
	if err := proc.Find(); err != nil {
		return fmt.Errorf("resolve IP Helper %s: %w", proc.Name, err)
	}
	_, _, _ = proc.Call(uintptr(row))
	runtime.KeepAlive(row)
	return nil
}

func callNetio(proc *windows.LazyProc, row unsafe.Pointer) error {
	if err := proc.Find(); err != nil {
		return fmt.Errorf("resolve IP Helper %s: %w", proc.Name, err)
	}
	result, _, _ := proc.Call(uintptr(row))
	runtime.KeepAlive(row)
	if result != 0 {
		return syscall.Errno(result)
	}
	return nil
}

func netConfigError(action string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%s: %w (access denied; run ltmeshd as Administrator / 'Run as administrator' / 以管理员身份运行)", action, err)
	}
	return fmt.Errorf("%s: %w", action, err)
}
