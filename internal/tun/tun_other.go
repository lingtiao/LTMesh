//go:build !linux && !windows && !android && !androidtest && !ios

package tun

import "fmt"

// Open is unavailable on platforms outside the P0 target set.
func Open(cfg Config) (Device, error) {
	return nil, fmt.Errorf("%w: unsupported platform", ErrUnsupported)
}
