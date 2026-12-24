//go:build linux && !android && !androidtest

package tun

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const defaultMTU = 1200

type linuxDevice struct {
	fd     int
	name   string
	mtu    int
	routes []string

	mu        sync.RWMutex
	closed    bool
	closeOnce sync.Once
	closeErr  error
}

// Open creates a new Linux TUN interface with IFF_TUN|IFF_NO_PI, configures
// its MTU, local /32 address and a /32 route to the peer, and returns it.
func Open(cfg Config) (Device, error) {
	if cfg.Name == "" {
		cfg.Name = "ltmesh0"
	}
	if len(cfg.Name) >= unix.IFNAMSIZ {
		return nil, fmt.Errorf("TUN name too long: %q", cfg.Name)
	}
	if cfg.MTU <= 0 {
		cfg.MTU = defaultMTU
	}
	peerIPs, err := peerIPStrings(cfg)
	if err != nil {
		return nil, err
	}
	lanRoutes, err := routeStrings(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.LocalIP == "" {
		return nil, fmt.Errorf("local IP and peer IP are required")
	}
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/net/tun: %w (run as root and install kmod-tun)", err)
	}
	ifr := make([]byte, 40)
	copy(ifr[:unix.IFNAMSIZ-1], cfg.Name)
	binary.LittleEndian.PutUint16(ifr[unix.IFNAMSIZ:], uint16(unix.IFF_TUN|unix.IFF_NO_PI))
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), uintptr(unix.TUNSETIFF), uintptr(unsafe.Pointer(&ifr[0])))
	runtime.KeepAlive(ifr)
	if errno != 0 {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("TUNSETIFF %s: %w", cfg.Name, errno)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("set TUN nonblocking: %w", err)
	}
	d := &linuxDevice{
		fd:   fd,
		name: cfg.Name,
		mtu:  cfg.MTU,
	}
	cleanup := func(err error) (Device, error) {
		_ = d.Close()
		return nil, err
	}
	if err := runIP("link", "set", "dev", cfg.Name, "mtu", fmt.Sprint(cfg.MTU)); err != nil {
		return cleanup(err)
	}
	if err := runIP("addr", "replace", cfg.LocalIP+"/32", "dev", cfg.Name); err != nil {
		return cleanup(err)
	}
	if err := runIP("link", "set", "dev", cfg.Name, "up"); err != nil {
		return cleanup(err)
	}
	for _, peerIP := range peerIPs {
		route := peerIP + "/32"
		if err := runIP("route", "replace", route, "dev", cfg.Name); err != nil {
			return cleanup(err)
		}
		d.routes = append(d.routes, route)
	}
	for _, route := range lanRoutes {
		if err := runIP("route", "replace", route, "dev", cfg.Name); err != nil {
			return cleanup(err)
		}
		d.routes = append(d.routes, route)
	}
	return d, nil
}

func (d *linuxDevice) Name() string { return d.name }
func (d *linuxDevice) MTU() int     { return d.mtu }

func (d *linuxDevice) ReadPacket(buf []byte) (int, error) {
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

func (d *linuxDevice) WritePacket(packet []byte) (int, error) {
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

func (d *linuxDevice) Close() error {
	if d == nil {
		return nil
	}
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		err := unix.Close(d.fd)
		d.mu.Unlock()
		d.closeErr = err
		for _, route := range d.routes {
			_ = runIP("route", "del", route, "dev", d.name)
		}
		d.routes = nil
	})
	return d.closeErr
}

func runIP(args ...string) error {
	cmd := exec.Command("ip", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
