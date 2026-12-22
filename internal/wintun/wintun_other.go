//go:build !windows

package wintun

import "errors"

// ErrUnsupported is returned on platforms where Wintun is unavailable.
var ErrUnsupported = errors.New("Wintun is only available on Windows")
