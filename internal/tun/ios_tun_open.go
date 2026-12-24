//go:build ios

package tun

import "fmt"

// Open is unavailable on iOS: the PacketTunnel extension creates the packet
// socketpair and supplies one fd through OpenIOSPacketFD. This prevents an
// accidental /dev/net/tun or ip-command implementation on iOS.
func Open(cfg Config) (Device, error) {
	_ = cfg
	return nil, fmt.Errorf("%w: iOS packet fd must be supplied by NEPacketTunnelFlow", ErrUnsupported)
}
