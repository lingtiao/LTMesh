//go:build windows

package tun

import "fmt"

// Open is a deliberate placeholder until Wintun licensing, DLL distribution
// and adapter/route integration are reviewed and implemented.
func Open(cfg Config) (Device, error) {
	return nil, fmt.Errorf("%w: Windows TUN requires Wintun integration, planned for the next milestone", ErrUnsupported)
}
