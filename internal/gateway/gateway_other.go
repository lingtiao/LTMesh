//go:build !linux && !windows && !android && !androidtest

package gateway

import (
	"errors"

	"ltmesh/internal/config"
)

func Validate(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("config is required")
	}
	if len(cfg.LANRoutes) > 0 {
		return errors.New("LAN gateway IPv4 forwarding/NAT is not implemented on this platform")
	}
	return nil
}

type Manager struct{}

func Open(cfg *config.Config) (*Manager, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	return nil, nil
}

func (m *Manager) Close() error { return nil }
