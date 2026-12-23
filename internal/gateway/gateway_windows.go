//go:build windows

package gateway

import (
	"errors"

	"ltmesh/internal/config"
)

// Manager is a no-op placeholder: Windows client LAN routes are installed by
// the TUN layer, but Windows gateway IPv4 forwarding/NAT is not implemented.
type Manager struct{}

// Validate rejects gateway configurations explicitly on Windows before TUN
// creation; Windows only supports client-side LAN route installation.
func Validate(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("config is required")
	}
	if len(cfg.LANRoutes) > 0 {
		return errors.New("LAN gateway IPv4 forwarding/NAT is not implemented on Windows; configure Windows only as a client")
	}
	return nil
}

// Open rejects gateway configurations explicitly on Windows instead of
// pretending that LAN forwarding works.
func Open(cfg *config.Config) (*Manager, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	return nil, nil
}

func (m *Manager) Close() error { return nil }
