//go:build ios || (linux && iostest)

package main

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ltmesh/internal/identity"
)

func TestEngineIdentityConfigAndPrepareVPN(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	identityPath := filepath.Join(dir, "identity.json")
	engine, err := New(Options{ConfigPath: configPath, IdentityPath: identityPath, Name: "ios-test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(engine.ExportPublicKey()) != 64 {
		t.Fatalf("public key length = %d, want 64", len(engine.ExportPublicKey()))
	}
	if value, err := engine.LoadConfig(); err != nil || value != "" {
		t.Fatalf("LoadConfig on first run = %q, %v", value, err)
	}
	if _, err := engine.ValidateConfig("{not-json"); err == nil {
		t.Fatal("invalid config was accepted")
	}

	peerID, err := identity.Generate()
	if err != nil {
		t.Fatalf("peer identity: %v", err)
	}
	cfg := map[string]any{
		"name":       "ios-test",
		"virtual_ip": "10.200.0.10",
		"mtu":        1200,
		"udp_listen": "0.0.0.0:0",
		"relay":      "127.0.0.1:7779",
		"relay_key":  peerID.PublicKeyHex(),
		"peers": []map[string]any{{
			"name":       "linux-peer",
			"public_key": peerID.PublicKeyHex(),
			"virtual_ip": "10.200.0.11",
		}},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if value, err := engine.ValidateConfig(string(data)); err != nil || value != "config OK" {
		t.Fatalf("ValidateConfig = %q, %v", value, err)
	}
	if err := engine.SaveConfig(string(data)); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}
	effective, err := engine.LoadConfig()
	if err != nil || !strings.Contains(effective, "linux-peer") {
		t.Fatalf("LoadConfig = %q, %v", effective, err)
	}
	prepared, err := engine.PrepareVPN(string(data))
	if err != nil {
		t.Fatalf("PrepareVPN: %v", err)
	}
	var vpn struct {
		VirtualIP string   `json:"virtual_ip"`
		MTU       int      `json:"mtu"`
		Routes    []string `json:"routes"`
	}
	if err := json.Unmarshal([]byte(prepared), &vpn); err != nil {
		t.Fatalf("decode PrepareVPN: %v", err)
	}
	if vpn.VirtualIP != "10.200.0.10" || vpn.MTU != 1200 || len(vpn.Routes) != 1 || vpn.Routes[0] != "10.200.0.11/32" {
		t.Fatalf("PrepareVPN = %s", prepared)
	}
	// The logger must not leak the identity private key.
	id, err := identity.LoadOrCreate(identityPath)
	if err != nil {
		t.Fatalf("reload identity: %v", err)
	}
	privateHex := hex.EncodeToString(id.Private)
	if strings.Contains(engine.LogsJSON(100), privateHex) {
		t.Fatal("private key leaked in logs")
	}
	if strings.Contains(prepared, privateHex) {
		t.Fatal("private key leaked in prepareVPN")
	}
}
