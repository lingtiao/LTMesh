//go:build windows

package gateway

import (
	"strings"
	"testing"

	"ltmesh/internal/config"
)

func TestWindowsGatewayIsExplicitlyUnsupported(t *testing.T) {
	cfg := &config.Config{
		Name:         "node-a",
		LANInterface: "eth1",
		LANRoutes:    []config.LANRoute{{Name: "office", CIDR: "192.168.2.0/24"}},
	}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "not implemented on Windows") {
		t.Fatalf("Validate error = %v", err)
	}
	if _, err := Open(cfg); err == nil || !strings.Contains(err.Error(), "not implemented on Windows") {
		t.Fatalf("Open error = %v", err)
	}
	if err := Validate(&config.Config{Name: "client"}); err != nil {
		t.Fatalf("client config rejected: %v", err)
	}
}
