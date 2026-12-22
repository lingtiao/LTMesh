package tun

import "errors"

// ErrUnsupported indicates the current platform does not have a TUN
// implementation in this milestone.
var ErrUnsupported = errors.New("TUN device is not supported on this platform")

// Config configures a point-to-point TUN interface.
type Config struct {
	Name      string
	LocalIP   string
	PeerIP    string
	MTU       int
	WintunDLL string // Windows only: optional path to the user-supplied wintun.dll
}

// Device is a minimal packet-oriented TUN device.
type Device interface {
	Name() string
	MTU() int
	ReadPacket(buf []byte) (int, error)
	WritePacket(packet []byte) (int, error)
	Close() error
}
