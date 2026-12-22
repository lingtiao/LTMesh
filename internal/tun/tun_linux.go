//go:build linux

package tun

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const defaultMTU = 1200

type linuxDevice struct {
	file    *os.File
	name    string
	mtu     int
	peerIP  string
	routeOK bool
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
	if cfg.LocalIP == "" || cfg.PeerIP == "" {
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
	d := &linuxDevice{
		file:   os.NewFile(uintptr(fd), "/dev/net/tun"),
		name:   cfg.Name,
		mtu:    cfg.MTU,
		peerIP: cfg.PeerIP,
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
	if err := runIP("route", "replace", cfg.PeerIP+"/32", "dev", cfg.Name); err != nil {
		return cleanup(err)
	}
	d.routeOK = true
	return d, nil
}

func (d *linuxDevice) Name() string { return d.name }
func (d *linuxDevice) MTU() int     { return d.mtu }

func (d *linuxDevice) ReadPacket(buf []byte) (int, error) {
	return d.file.Read(buf)
}

func (d *linuxDevice) WritePacket(packet []byte) (int, error) {
	return d.file.Write(packet)
}

func (d *linuxDevice) Close() error {
	if d == nil {
		return nil
	}
	if d.routeOK {
		_ = runIP("route", "del", d.peerIP+"/32", "dev", d.name)
		d.routeOK = false
	}
	if d.file != nil {
		err := d.file.Close()
		d.file = nil
		return err
	}
	return nil
}

func runIP(args ...string) error {
	cmd := exec.Command("ip", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
