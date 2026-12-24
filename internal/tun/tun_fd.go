//go:build linux && !openwrt && !android

package tun

import (
	"errors"
	"fmt"
	"io"
	"sync"

	"golang.org/x/sys/unix"
)

// OpenFD wraps a packet-oriented file descriptor supplied by Android's
// VpnService.Builder.establish() (or a Unix socketpair in tests). It never
// opens /dev/net/tun and never configures addresses/routes with ip; Android's
// VpnService Builder owns address, MTU and route setup. The returned Device
// owns fd and closes it on Close.
func OpenFD(fd int, mtu int) (Device, error) {
	if fd < 0 {
		return nil, errors.New("TUN fd must be non-negative")
	}
	if mtu <= 0 {
		mtu = defaultMTU
	}
	if mtu < 68 || mtu > 65535 {
		return nil, fmt.Errorf("invalid TUN MTU %d", mtu)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, fmt.Errorf("set TUN fd nonblocking: %w", err)
	}
	return &fdDevice{fd: fd, mtu: mtu}, nil
}

type fdDevice struct {
	fd     int
	mtu    int
	mu     sync.RWMutex
	closed bool
}

func (d *fdDevice) Name() string { return "android-vpn-fd" }
func (d *fdDevice) MTU() int     { return d.mtu }

func (d *fdDevice) ReadPacket(buf []byte) (int, error) {
	for {
		d.mu.RLock()
		if d.closed {
			d.mu.RUnlock()
			return 0, io.EOF
		}
		fds := []unix.PollFd{{Fd: int32(d.fd), Events: unix.POLLIN}}
		_, pollErr := unix.Poll(fds, 100)
		d.mu.RUnlock()
		if pollErr != nil {
			if errors.Is(pollErr, unix.EINTR) {
				continue
			}
			d.mu.RLock()
			closed := d.closed
			d.mu.RUnlock()
			if closed {
				return 0, io.EOF
			}
			return 0, pollErr
		}
		if fds[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
			return 0, io.EOF
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			continue
		}
		d.mu.RLock()
		if d.closed {
			d.mu.RUnlock()
			return 0, io.EOF
		}
		n, err := unix.Read(d.fd, buf)
		d.mu.RUnlock()
		if err == nil {
			return n, nil
		}
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
			continue
		}
		d.mu.RLock()
		closed := d.closed
		d.mu.RUnlock()
		if closed {
			return 0, io.EOF
		}
		return 0, err
	}
}

func (d *fdDevice) WritePacket(packet []byte) (int, error) {
	for {
		d.mu.RLock()
		if d.closed {
			d.mu.RUnlock()
			return 0, io.ErrClosedPipe
		}
		n, err := unix.Write(d.fd, packet)
		d.mu.RUnlock()
		if err == nil {
			return n, nil
		}
		if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
			fds := []unix.PollFd{{Fd: int32(d.fd), Events: unix.POLLOUT}}
			_, pollErr := unix.Poll(fds, 100)
			if errors.Is(pollErr, unix.EINTR) {
				continue
			}
			if pollErr != nil {
				return 0, pollErr
			}
			continue
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return 0, err
	}
}

func (d *fdDevice) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return unix.Close(d.fd)
}
