//go:build android || (linux && androidtest)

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

const defaultMTU = 1200

// Config.VPNFD is intentionally not part of tun.Config: using an unrelated
// integer as a TUN descriptor would be unsafe. Android passes the fd through
// OpenAndroidFD / the Android bridge instead.
var ErrInvalidAndroidFD = errors.New("invalid Android TUN fd")

// AndroidDevice owns the file descriptor returned by
// android.net.VpnService.Builder.establish(). The descriptor is already a
// packet-oriented TUN interface; removing / adding addresses and routes is
// performed by VpnService.Builder, not by shell commands.
type AndroidDevice struct {
	fd     int
	name   string
	mtu    int
	closed bool
	mu     sync.RWMutex

	closeOnce sync.Once
	closeErr  error
}

func (d *AndroidDevice) Name() string { return d.name }
func (d *AndroidDevice) MTU() int     { return d.mtu }

func (d *AndroidDevice) ReadPacket(buf []byte) (int, error) {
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

func (d *AndroidDevice) WritePacket(packet []byte) (int, error) {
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

func (d *AndroidDevice) Close() error {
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

// OpenAndroidFD wraps an fd created by VpnService.Builder.establish(). The
// descriptor remains owned by the returned Device; the caller must not close
// it separately. Only a packet TUN fd (not /dev/net/tun) is accepted. The
// Android app configures addresses, MTU and routes through VpnService.Builder
// before passing the fd here, so no `ip` command is executed.
func OpenAndroidFD(fd int, mtu int) (Device, error) {
	if fd < 0 {
		return nil, ErrInvalidAndroidFD
	}
	if mtu <= 0 {
		mtu = defaultMTU
	}
	if mtu < 68 || mtu > 65535 {
		return nil, fmt.Errorf("invalid Android TUN MTU %d", mtu)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, fmt.Errorf("set Android TUN nonblocking: %w", err)
	}
	return &AndroidDevice{fd: fd, name: "android-tun", mtu: mtu}, nil
}

// Open is unavailable on Android: TUN must be established by VpnService and
// supplied through OpenAndroidFD. This prevents accidental /dev/net/tun or ip
// command use.
func Open(cfg Config) (Device, error) {
	_ = cfg
	return nil, fmt.Errorf("%w: Android TUN must be supplied by VpnService (OpenAndroidFD)", ErrUnsupported)
}

// ValidateAndroidBuilderConfig validates the VpnService.Builder route list
// without adding a default route. DNS is intentionally not managed here: the
// app may set a private DNS address only if it explicitly needs one, but
// ltmesh does not proxy DNS and does not require it for overlay/LAN traffic.
func ValidateAndroidBuilderConfig(localIP string, peerIPs []string, lanRoutes []string, mtu int) ([]string, int, error) {
	ip := net.ParseIP(strings.TrimSpace(localIP))
	if ip == nil || ip.To4() == nil {
		return nil, 0, errors.New("Android virtual IPv4 address is required")
	}
	if mtu <= 0 {
		mtu = defaultMTU
	}
	if mtu < 68 || mtu > 65535 {
		return nil, 0, fmt.Errorf("invalid Android TUN MTU %d", mtu)
	}
	routes := make([]string, 0, len(peerIPs)+len(lanRoutes))
	seen := make(map[string]struct{})
	add := func(cidr string) error {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			return errors.New("empty Android route")
		}
		if cidr == "0.0.0.0/0" {
			return errors.New("default route is not allowed on Android")
		}
		_, network, err := net.ParseCIDR(cidr)
		if err != nil || network.IP.To4() == nil {
			return fmt.Errorf("Android route %q must be an IPv4 CIDR", cidr)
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
			return nil, 0, fmt.Errorf("Android peer IPv4 %q is invalid", peer)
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
