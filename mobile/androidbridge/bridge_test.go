//go:build android || (linux && androidtest)

package androidbridge

import (
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ltmesh/internal/config"
	"ltmesh/internal/control"
	"ltmesh/internal/identity"
)

func testAndroidConfig(t *testing.T, local, peer *identity.Identity) string {
	t.Helper()
	cfg := config.Config{
		Name: "android-test", VirtualIP: "10.200.0.10", TUN: "ltmesh0", MTU: 1200,
		UDPListen: "127.0.0.1:0", Rendezvous: "127.0.0.1:7778", ServerKey: peer.PublicKeyHex(),
		Peers: []config.Peer{{Name: "peer", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.11"}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("fixture config invalid: %v", err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEngineConfigAndPrepareVPN(t *testing.T) {
	dir := t.TempDir()
	identityPath := filepath.Join(dir, "identity.json")
	configPath := filepath.Join(dir, "config.json")
	engine, err := New(Options{IdentityPath: identityPath, ConfigPath: configPath, Name: "android-test"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := identity.LoadOrCreate(identityPath)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := engine.LoadConfig(); err != nil || got != "" {
		t.Fatalf("missing config = %q, %v", got, err)
	}
	raw := testAndroidConfig(t, id, peer)
	if err := engine.SaveConfig(raw); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o", info.Mode().Perm())
	}
	if got, err := engine.LoadConfig(); err != nil || got != raw {
		t.Fatalf("config roundtrip = %q, %v", got, err)
	}
	if _, err := engine.ValidateConfig(raw); err != nil {
		t.Fatal(err)
	}
	preparedJSON, err := engine.PrepareVPN(raw)
	if err != nil {
		t.Fatal(err)
	}
	var prepared struct {
		VirtualIP string   `json:"virtual_ip"`
		MTU       int      `json:"mtu"`
		Routes    []string `json:"routes"`
	}
	if err := json.Unmarshal([]byte(preparedJSON), &prepared); err != nil {
		t.Fatal(err)
	}
	if prepared.VirtualIP != "10.200.0.10" || prepared.MTU != 1200 || len(prepared.Routes) != 1 || prepared.Routes[0] != "10.200.0.11/32" {
		t.Fatalf("prepared = %+v", prepared)
	}
	if engine.ExportPublicKey() != id.PublicKeyHex() {
		t.Fatalf("public key mismatch")
	}
	// A LAN gateway config is explicitly rejected on Android.
	var lanCfg config.Config
	if err := json.Unmarshal([]byte(raw), &lanCfg); err != nil {
		t.Fatal(err)
	}
	lanCfg.LANInterface = "lan0"
	lanCfg.LANRoutes = []config.LANRoute{{Name: "lab", CIDR: "192.168.2.0/24", AllowedPeers: []string{peer.PublicKeyHex()}}}
	lanRaw, _ := json.Marshal(lanCfg)
	if _, err := engine.ValidateConfig(string(lanRaw)); err == nil {
		t.Fatal("LAN gateway config was accepted on Android")
	}
	privateHex := hex.EncodeToString(id.Private)
	log.Printf("private_key=%s", privateHex)
	logs := engine.LogsJSON(200)
	if strings.Contains(logs, privateHex) || strings.Contains(logs, "private_key="+privateHex) {
		t.Fatalf("private key leaked in logs: %s", logs)
	}
	status := engine.StatusJSON()
	if strings.Contains(status, privateHex) {
		t.Fatalf("private key leaked in status: %s", status)
	}
}

func TestControlAcquireAndStartStop(t *testing.T) {
	dir := t.TempDir()
	controlIdentity, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	androidIdentityPath := filepath.Join(dir, "android.identity")
	engine, err := New(Options{IdentityPath: androidIdentityPath, ConfigPath: filepath.Join(dir, "config.json"), Name: "android-test"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := identity.LoadOrCreate(androidIdentityPath)
	if err != nil {
		t.Fatal(err)
	}
	controlCfg := control.Config{
		LeaseTTLSeconds: 60,
		Networks: []control.NetworkConfig{{
			ID: "net-a", Name: "Android Test", CIDR: "10.200.0.0/24",
			PoolStart: "10.200.0.10", PoolEnd: "10.200.0.20",
			Members: []control.MemberConfig{{Name: "android-test", PublicKey: id.PublicKeyHex()}},
		}},
	}
	server, err := control.Listen(controlCfg, control.Options{
		Identity: controlIdentity, ListenAddr: "127.0.0.1:0", StatePath: filepath.Join(dir, "control-state.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	peer, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	clientRaw := `{"name":"android-test","udp_listen":"127.0.0.1:0","control":` + quote(server.Addr()) +
		`,"control_key":` + quote(controlIdentity.PublicKeyHex()) +
		`,"network":"net-a","rendezvous":"127.0.0.1:7778","server_key":` + quote(peer.PublicKeyHex()) + `}`
	if _, err := engine.ValidateConfig(clientRaw); err != nil {
		t.Fatal(err)
	}
	effective, err := engine.ControlAcquireConfig(clientRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(effective, "10.200.0.10") {
		t.Fatalf("effective config missing virtual IP: %s", effective)
	}
	prepared, err := engine.PrepareVPN(effective)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prepared, "0.0.0.0/0") {
		t.Fatalf("default route in Android prepared config: %s", prepared)
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Skipf("socketpair unavailable: %v", err)
	}
	defer unix.Close(fds[1])
	if err := engine.StartWithFD(effective, fds[0]); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for engine.State() != StateConnected && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if engine.State() != StateConnected {
		t.Fatalf("state = %s, error = %s", engine.State(), engine.ErrorMessage())
	}
	status := engine.StatusJSON()
	if !strings.Contains(status, `"state":"connected"`) || !strings.Contains(status, `"mode":"control"`) {
		t.Fatalf("status = %s", status)
	}
	if err := engine.Stop(); err != nil {
		t.Fatal(err)
	}
	if engine.State() != StateStopped {
		t.Fatalf("state after stop = %s", engine.State())
	}
}

func TestControlAcquireMissingServerFails(t *testing.T) {
	dir := t.TempDir()
	engine, err := New(Options{IdentityPath: filepath.Join(dir, "identity.json"), Name: "android-test"})
	if err != nil {
		t.Fatal(err)
	}
	peer, _ := identity.Generate()
	raw := `{"name":"android-test","control":"bad host:7780","control_key":` + quote(peer.PublicKeyHex()) +
		`,"network":"net-a","rendezvous":"127.0.0.1:7778","server_key":` + quote(peer.PublicKeyHex()) + `}`
	if _, err := engine.ControlAcquireConfig(raw); err == nil {
		t.Fatal("control acquire unexpectedly succeeded without a server")
	}
	if engine.State() != StateStopped {
		t.Fatalf("state after failed acquire = %s", engine.State())
	}
}

func quote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
