//go:build ios || (linux && iostest)

package tun

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const defaultIOSMTU = 1200

var ErrInvalidIOSFD = errors.New("invalid iOS packet socket fd")

// IOSPacketDevice wraps one end of the AF_UNIX SOCK_DGRAM socketpair created
// by the PacketTunnel extension. It is only a packet fd adapter: addresses,
// routes and MTU are set by NEPacketTunnelNetworkSettings in Swift. The Go
// core never opens /dev/net/tun or invokes ip on iOS.
type IOSPacketDevice struct {
	fd     int
	name   string
	mtu    int
	closed bool
	mu     sync.RWMutex

	closeOnce sync.Once
	closeErr  error
}

func (d *IOSPacketDevice) Name() string { return d.name }
func (d *IOSPacketDevice) MTU() int     { return d.mtu }

func (d *IOSPacketDevice) ReadPacket(buf []byte) (int, error) {
	for {
		d.mu.RLock()
		if d.closed {
			d.mu.RUnlock()
			return 0, os.ErrClosed
		}
		n, err := unix.Read(d.fd, buf)
		if err == nil {
			d.mu.RUnlock()
			return n, nil
		}
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			fds := []unix.PollFd{{Fd: int32(d.fd), Events: unix.POLLIN}}
			_, pollErr := unix.Poll(fds, 100)
			d.mu.RUnlock()
			if pollErr == nil {
				continue
			}
			if errors.Is(pollErr, unix.EINTR) {
				continue
			}
			d.mu.RLock()
			closed := d.closed
			d.mu.RUnlock()
			if closed {
				return 0, os.ErrClosed
			}
			return 0, pollErr
		}
		d.mu.RUnlock()
		if errors.Is(err, unix.EINTR) {
			continue
		}
		d.mu.RLock()
		closed := d.closed
		d.mu.RUnlock()
		if closed {
			return 0, os.ErrClosed
		}
		return 0, err
	}
}

func (d *IOSPacketDevice) WritePacket(packet []byte) (int, error) {
	for {
		d.mu.RLock()
		if d.closed {
			d.mu.RUnlock()
			return 0, os.ErrClosed
		}
		n, err := unix.Write(d.fd, packet)
		if err == nil {
			d.mu.RUnlock()
			return n, nil
		}
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			fds := []unix.PollFd{{Fd: int32(d.fd), Events: unix.POLLOUT}}
			_, pollErr := unix.Poll(fds, 100)
			d.mu.RUnlock()
			if pollErr == nil {
				continue
			}
			if errors.Is(pollErr, unix.EINTR) {
				continue
			}
			d.mu.RLock()
			closed := d.closed
			d.mu.RUnlock()
			if closed {
				return 0, os.ErrClosed
			}
			return 0, pollErr
		}
		d.mu.RUnlock()
		if errors.Is(err, unix.EINTR) {
			continue
		}
		d.mu.RLock()
		closed := d.closed
		d.mu.RUnlock()
		if closed {
			return 0, os.ErrClosed
		}
		return 0, err
	}
}

func (d *IOSPacketDevice) Close() error {
	if d == nil {
		return nil
	}
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		err := unix.Close(d.fd)
		d.mu.Unlock()
		d.closeErr = err
	})
	return d.closeErr
}

// OpenIOSPacketFD wraps the Go end of the packet socketpair. The descriptor is
// packet-oriented: a datagram read is one IPv4/IPv6 packet. The caller must
// not close the fd separately after this call; the Device owns it.
func OpenIOSPacketFD(fd int, mtu int) (Device, error) {
	if fd < 0 {
		return nil, ErrInvalidIOSFD
	}
	if mtu <= 0 {
		mtu = defaultIOSMTU
	}
	if mtu < 68 || mtu > 65535 {
		return nil, fmt.Errorf("invalid iOS packet MTU %d", mtu)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, fmt.Errorf("set iOS packet fd nonblocking: %w", err)
	}
	return &IOSPacketDevice{fd: fd, name: "ios-packet", mtu: mtu}, nil
}

// ValidateIOSBuilderConfig validates the NEPacketTunnelNetworkSettings route
// list without adding a default route. DNS is intentionally untouched.
func ValidateIOSBuilderConfig(localIP string, peerIPs []string, lanRoutes []string, mtu int) ([]string, int, error) {
	ip := net.ParseIP(strings.TrimSpace(localIP))
	if ip == nil || ip.To4() == nil {
		return nil, 0, errors.New("iOS virtual IPv4 address is required")
	}
	if mtu <= 0 {
		mtu = defaultIOSMTU
	}
	if mtu < 68 || mtu > 65535 {
		return nil, 0, fmt.Errorf("invalid iOS packet MTU %d", mtu)
	}
	routes := make([]string, 0, len(peerIPs)+len(lanRoutes))
	seen := make(map[string]struct{})
	add := func(cidr string) error {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			return errors.New("empty iOS route")
		}
		if cidr == "0.0.0.0/0" {
			return errors.New("default route is not allowed on iOS")
		}
		_, network, err := net.ParseCIDR(cidr)
		if err != nil || network.IP.To4() == nil {
			return fmt.Errorf("iOS route %q must be an IPv4 CIDR", cidr)
		}
		key := network.String()
		if _, ok := seen[key]; ok {
			return nil
		}
		seen[key] = struct{}{}
		routes = append(routes, key)
		return nil
	}
	for _, peer := range peerIPs {
		peerIP := net.ParseIP(strings.TrimSpace(peer))
		if peerIP == nil || peerIP.To4() == nil {
			return nil, 0, fmt.Errorf("iOS peer IPv4 %q is invalid", peer)
		}
		if err := add(peerIP.To4().String() + "/32"); err != nil {
			return nil, 0, err
		}
	}
	for _, route := range lanRoutes {
		if err := add(route); err != nil {
			return nil, 0, err
		}
	}
	return routes, mtu, nil
}
