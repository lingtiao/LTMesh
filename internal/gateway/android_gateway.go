// Copyright 2026
//go:build android || (linux && androidtest)

package gateway

import (
	"errors"

	"ltmesh/internal/config"
)

// Android is a client-only platform: VpnService routes overlay/LAN traffic
// through the Android TUN fd. There is no host forwarding/NAT backend here.
type Manager struct{}

func Validate(cfg *config.Config) error {
	if cfg == nil {
		return errors.New("config is required")
	}
	if len(cfg.LANRoutes) > 0 || cfg.LANInterface != "" {
		return errors.New("Android is a client only; LAN gateway is not available on Android")
	}
	return nil
}

func Open(cfg *config.Config) (*Manager, error) {
	if err := Validate(cfg); err != nil {
		return nil, err
	}
	return nil, nil
}

func (m *Manager) Close() error { return nil }
