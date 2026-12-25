package manage

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

func testIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func testConfig(t *testing.T, id, peer *identity.Identity) *config.Config {
	t.Helper()
	relay := "203.0.113.10:7779"
	rendezvous := "203.0.113.10:7778"
	force := false
	cfg := &config.Config{
		Name: "node-a", VirtualIP: "10.200.0.10", TUN: "ltmesh0", MTU: 1200,
		UDPListen: "0.0.0.0:0", Rendezvous: rendezvous, ServerKey: peer.PublicKeyHex(),
		Relay: relay, RelayKey: peer.PublicKeyHex(), ForceRelay: force,
		Peers: []config.Peer{{
			Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.11",
		}},
		Services: []config.Service{{
			Name: "web", Protocol: "tcp", Port: 8080,
			AllowedPeers: []string{peer.PublicKeyHex()},
		}},
		LANInterface: "eth1",
		LANRoutes: []config.LANRoute{{
			Name: "office", CIDR: "192.168.2.0/24",
			AllowedPeers: []string{peer.PublicKeyHex()}, Masquerade: true,
		}},
	}
	if err := cfg.Validate(id.Public); err != nil {
		t.Fatalf("test config invalid: %v", err)
	}
	return cfg
}

func writeConfig(t *testing.T, path string, cfg *config.Config) []byte {
	t.Helper()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return data
}

type fakeCore struct {
	mu      sync.Mutex
	starts  int
	cfgName string
}

func (f *fakeCore) run(ctx context.Context, cfg *config.Config, id *identity.Identity, dll string, report func(CoreStatus)) error {
	f.mu.Lock()
	f.starts++
	f.cfgName = cfg.Name
	f.mu.Unlock()
	report(CoreStatus{
		Mode: "static", Name: cfg.Name, PublicKey: id.PublicKeyHex(), VirtualIP: cfg.VirtualIP,
		ControlConnected: true,
		Lease:            &LeaseStatus{Network: "net-a", VirtualIP: "10.200.0.10", TTLSeconds: 300, ExpiresAt: time.Now().Add(5 * time.Minute)},
		Peers: []PeerStatus{{
			Name: "node-b", PublicKey: cfg.Peers[0].PublicKey, VirtualIP: cfg.Peers[0].VirtualIP,
			Connected: true, Path: "relay", TxPackets: 7, RxPackets: 5, TxDrops: 1, RxDrops: 2,
		}},
		Services:  []ServiceStatus{{Name: "web", Protocol: "tcp", Port: 8080, AllowedPeers: []string{cfg.Peers[0].PublicKey}}},
		LANRoutes: []LANRouteStatus{{Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{cfg.Peers[0].PublicKey}, Masquerade: true}},
	})
	<-ctx.Done()
	return nil
}

func (f *fakeCore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func TestManagerAutoRestartRetriesFailedCore(t *testing.T) {
	id := testIdentity(t)
	peer := testIdentity(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeConfig(t, cfgPath, testConfig(t, id, peer))
	fc := &failingCore{}
	manager, err := NewManager(Options{
		Identity: id, ConfigPath: cfgPath, StateDir: filepath.Join(dir, "state"),
		ListenAddr: "127.0.0.1:0", Token: "token", StartCore: fc.run, AutoRestart: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.StartCore(); err == nil {
		t.Fatal("failing core unexpectedly started")
	}
	deadline := time.Now().Add(6 * time.Second)
	for fc.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if fc.count() < 2 {
		t.Fatalf("auto-restart did not retry failed core: starts=%d", fc.count())
	}
	if err := manager.StopCore(); err != nil {
		t.Fatal(err)
	}
	// An explicit stop must stop further retries.
	time.Sleep(200 * time.Millisecond)
	afterStop := fc.count()
	time.Sleep(500 * time.Millisecond)
	if fc.count() != afterStop {
		t.Fatalf("auto-restart continued after explicit stop: %d -> %d", afterStop, fc.count())
	}
}

type failingCore struct {
	mu     sync.Mutex
	starts int
}

func (f *failingCore) run(context.Context, *config.Config, *identity.Identity, string, func(CoreStatus)) error {
	f.mu.Lock()
	f.starts++
	f.mu.Unlock()
	return errors.New("intentional core failure")
}

func (f *failingCore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func newTestManager(t *testing.T, autoStart bool) (*Manager, *fakeCore, *identity.Identity, string, string) {
	t.Helper()
	id := testIdentity(t)
	peer := testIdentity(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	identityPath := filepath.Join(dir, "identity.json")
	writeConfig(t, cfgPath, testConfig(t, id, peer))
	fc := &fakeCore{}
	manager, err := NewManager(Options{
		Identity: id, IdentityPath: identityPath, ConfigPath: cfgPath,
		StateDir: filepath.Join(dir, "state"), ListenAddr: "127.0.0.1:0",
		Token:     "test-management-token",
		StartCore: fc.run, AutoStart: autoStart,
	})
	if err != nil {
		t.Fatal(err)
	}
	return manager, fc, peer, cfgPath, identityPath
}

func TestManagerLoopbackAndConfigSafety(t *testing.T) {
	id := testIdentity(t)
	peer := testIdentity(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	identityPath := filepath.Join(dir, "identity.json")
	identityData := []byte(`{"privateKey":"sentinel","publicKey":"sentinel"}`)
	if err := os.WriteFile(identityPath, identityData, 0o600); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, cfgPath, testConfig(t, id, peer))
	fc := &fakeCore{}
	for _, addr := range []string{"0.0.0.0:7781", ":7781", "[::]:7781", "203.0.113.1:7781"} {
		if _, err := NewManager(Options{
			Identity: id, IdentityPath: identityPath, ConfigPath: cfgPath,
			ListenAddr: addr, Token: "token", StartCore: fc.run,
		}); err == nil {
			t.Fatalf("non-loopback management address %q was accepted", addr)
		}
	}
	manager, err := NewManager(Options{
		Identity: id, IdentityPath: identityPath, ConfigPath: cfgPath,
		StateDir: filepath.Join(dir, "state"), ListenAddr: "127.0.0.1:0",
		Token: "test-management-token", StartCore: fc.run,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Unknown fields and invalid configs must be rejected without touching the
	// old file. Identity and config permissions must remain private.
	oldData, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SaveConfig([]byte(`{"name":"node-a","unknown_field":1}`)); err == nil {
		t.Fatal("unknown config field was accepted")
	}
	if _, err := manager.SaveConfig([]byte(`{"name":"node-a","virtual_ip":"not-an-ip"}`)); err == nil {
		t.Fatal("invalid config was accepted")
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(oldData, after) {
		t.Fatal("rejected config changed the existing file")
	}

	// A valid save creates a backup; a second save retains the previous version.
	saved, err := manager.SaveConfig([]byte(`{"name":"updated","virtual_ip":"10.200.0.10","rendezvous":"203.0.113.10:7778","server_key":"` + peer.PublicKeyHex() + `","relay":"203.0.113.10:7779","relay_key":"` + peer.PublicKeyHex() + `","peers":[{"name":"node-b","public_key":"` + peer.PublicKeyHex() + `","virtual_ip":"10.200.0.11"}]}`))
	if err != nil {
		t.Fatalf("valid save: %v", err)
	}
	if !saved.Valid || !saved.BackupExists {
		t.Fatalf("save view = %+v", saved)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("config permissions = %o", info.Mode().Perm())
		}
	}
	view := manager.GetConfig()
	if !view.Valid || !strings.Contains(string(view.Config), `"updated"`) {
		t.Fatalf("saved config view = %+v", view)
	}
	rolled, err := manager.RollbackConfig()
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if !rolled.Valid || !strings.Contains(string(rolled.Config), `"node-a"`) {
		t.Fatalf("rollback view = %+v", rolled)
	}
	identityAfter, err := os.ReadFile(identityPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(identityData, identityAfter) {
		t.Fatal("configuration operations changed the identity file")
	}
}

func TestManagerStatusAndCoreLifecycle(t *testing.T) {
	manager, fc, peer, _, _ := newTestManager(t, false)
	status := manager.Status()
	if status.Node.Name != "node-a" || !status.Node.ConfigExists || status.Core.Running {
		t.Fatalf("initial status = %+v", status)
	}
	if len(status.Peers) != 1 || len(status.Services) != 1 || len(status.LANRoutes) != 1 {
		t.Fatalf("initial status arrays = %+v", status)
	}
	if status.Peers[0].PublicKey != peer.PublicKeyHex() {
		t.Fatalf("initial peer = %+v", status.Peers[0])
	}
	if err := manager.StartCore(); err != nil {
		t.Fatalf("start: %v", err)
	}
	status = manager.Status()
	if !status.Core.Running || !status.Control.Connected || status.Control.Lease == nil {
		t.Fatalf("running status = %+v", status)
	}
	if status.Control.Lease.RemainingSeconds <= 0 || status.Control.Lease.TTLSeconds != 300 {
		t.Fatalf("lease status = %+v", status.Control.Lease)
	}
	if len(status.Peers) != 1 || !status.Peers[0].Connected || status.Peers[0].Path != "relay" || status.Peers[0].TxDrops != 1 {
		t.Fatalf("peer runtime status = %+v", status.Peers)
	}
	// The status JSON must not contain identity private material.
	data, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(hex.EncodeToString(manager.identity.Private))) {
		t.Fatal("status leaked identity private key")
	}
	if err := manager.StopCore(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	status = manager.Status()
	if status.Core.Running || status.Control.Connected || status.Control.Lease != nil {
		t.Fatalf("stopped status = %+v", status)
	}
	if err := manager.RestartCore(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if !manager.Status().Core.Running || fc.count() != 2 {
		t.Fatalf("restart status / starts = %+v / %d", manager.Status().Core, fc.count())
	}
	if err := manager.StopCore(); err != nil {
		t.Fatal(err)
	}
}

func TestManagerSettingsPersistenceAndValidation(t *testing.T) {
	id := testIdentity(t)
	peer := testIdentity(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	writeConfig(t, cfgPath, testConfig(t, id, peer))
	fc := &fakeCore{}
	stateDir := filepath.Join(dir, "state")
	opts := Options{
		Identity: id, ConfigPath: cfgPath, StateDir: stateDir,
		ListenAddr: "127.0.0.1:0", Token: "token",
		StartCore: fc.run,
	}
	manager, err := NewManager(opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.UpdateSettings(Settings{WintunDLL: "C:\\Program Files\\ltmesh\\wintun.dll"}); err != nil {
		t.Fatal(err)
	}
	if view := manager.GetSettings(); view.WintunDLL != `C:\Program Files\ltmesh\wintun.dll` {
		t.Fatalf("settings view = %+v", view)
	}
	manager2, err := NewManager(opts)
	if err != nil {
		t.Fatal(err)
	}
	if view := manager2.GetSettings(); view.WintunDLL != `C:\Program Files\ltmesh\wintun.dll` {
		t.Fatalf("persisted settings = %+v", view)
	}
	info, err := os.Stat(filepath.Join(stateDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("settings permissions = %o", info.Mode().Perm())
	}
}

func TestLogsRedactionFilteringAndRotation(t *testing.T) {
	secret := "test-secret-value"
	ring := NewLogRing(5, secret)
	_, _ = ring.Write([]byte("private key " + secret + "\n"))
	_, _ = ring.Write([]byte("session_key=abc123 token=xyz\n"))
	_, _ = ring.Write([]byte("peer failed: timeout\n"))
	_, _ = ring.Write([]byte("peer connected\n"))
	_, _ = ring.Write([]byte("one\n"))
	_, _ = ring.Write([]byte("two\n"))
	entries := ring.Entries("all", 100)
	if len(entries) != 5 {
		t.Fatalf("ring length = %d", len(entries))
	}
	joined := ""
	for _, entry := range entries {
		joined += entry.Message + "\n"
	}
	for _, leaked := range []string{secret, "abc123", "xyz"} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("log ring leaked %q: %s", leaked, joined)
		}
	}
	if got := ring.Entries("error", 100); len(got) != 1 || got[0].Level != "error" {
		t.Fatalf("error filter = %+v", got)
	}
	if got := ring.Entries("warn", 1); len(got) != 1 || !strings.Contains(got[0].Message, "failed") {
		t.Fatalf("limited warn filter = %+v", got)
	}
	path := filepath.Join(t.TempDir(), "logs", "ltmesh.log")
	writer, err := OpenRotatingLog(path, 80, 2, secret)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(writer, "private key "+secret+"\nsession_key=abc\n")
	_, _ = io.WriteString(writer, strings.Repeat("x", 200)+"\n")
	_, _ = io.WriteString(writer, strings.Repeat("y", 200)+"\n")
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("log permissions = %o", info.Mode().Perm())
		}
	}
	logData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), secret) || strings.Contains(string(logData), "abc") {
		t.Fatal("rotating log leaked secrets")
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatalf("rotated log missing: %v", err)
	}
}

func TestHTTPAuthCSRFAndAPI(t *testing.T) {
	manager, fc, peer, _, _ := newTestManager(t, false)
	server := httptest.NewServer(manager.Handler())
	defer server.Close()
	const token = "test-management-token"
	client := server.Client()

	request := func(method, path, body, tok, csrf, confirm, origin, fetchSite string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if csrf != "" {
			req.Header.Set("X-LTmesh-CSRF", csrf)
		}
		if confirm != "" {
			req.Header.Set("X-LTmesh-Confirm", confirm)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", fetchSite)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("management API emitted a CORS header")
		}
		return resp, data
	}

	if resp, _ := request("GET", "/api/status", "", "", "", "", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d", resp.StatusCode)
	}
	if resp, _ := request("GET", "/api/status", "", "wrong", "", "", "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", resp.StatusCode)
	}
	if resp, _ := request("GET", "/api/health", "", "", "", "", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", resp.StatusCode)
	}
	if resp, data := request("GET", "/", "", "", "", "", "", ""); resp.StatusCode != http.StatusOK || !strings.Contains(string(data), "LTMesh") {
		t.Fatalf("UI status = %d", resp.StatusCode)
	}
	if resp, _ := request("OPTIONS", "/api/status", "", "", "", "", "", ""); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("OPTIONS status = %d", resp.StatusCode)
	}
	if resp, _ := request("GET", "/api/status", "", token, "", "", "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("token status = %d", resp.StatusCode)
	}
	if resp, _ := request("POST", "/api/core/start", "", token, "", "", "", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d", resp.StatusCode)
	}
	if resp, _ := request("POST", "/api/core/start", "", token, "1", "", "", "http://evil.example"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d", resp.StatusCode)
	}
	if resp, _ := request("POST", "/api/core/start", "", token, "1", "", "", "cross-site"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site fetch status = %d", resp.StatusCode)
	}
	if resp, _ := request("POST", "/api/core/stop", "", token, "1", "", server.URL, "same-origin"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("stop without confirm status = %d", resp.StatusCode)
	}
	if resp, _ := request("POST", "/api/core/start", "", token, "1", "", server.URL, "same-origin"); resp.StatusCode != http.StatusOK {
		t.Fatalf("start status = %d", resp.StatusCode)
	}
	if fc.count() != 1 {
		t.Fatalf("fake core starts = %d", fc.count())
	}
	if resp, data := request("GET", "/api/status", "", token, "", "", "", ""); resp.StatusCode != http.StatusOK || !strings.Contains(string(data), peer.PublicKeyHex()) {
		t.Fatalf("running status = %d %s", resp.StatusCode, data)
	}
	if resp, data := request("POST", "/api/core/stop", "", token, "1", "true", server.URL, "same-origin"); resp.StatusCode != http.StatusOK {
		t.Fatalf("confirmed stop = %d %s", resp.StatusCode, data)
	}
	if manager.Status().Core.Running {
		t.Fatal("core still running after API stop")
	}

	// Configuration writes need CSRF and reject unknown fields; identity has no
	// write endpoint and remains untouched.
	if resp, _ := request("PUT", "/api/config", `{"name":"new"}`, token, "", "", "", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("config PUT without CSRF status = %d", resp.StatusCode)
	}
	if resp, _ := request("PUT", "/api/config", `{"name":"new","unknown":1}`, token, "1", "", server.URL, "same-origin"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field PUT status = %d", resp.StatusCode)
	}
	if resp, data := request("PUT", "/api/config", `{"name":"new-name","virtual_ip":"10.200.0.10","rendezvous":"203.0.113.10:7778","server_key":"`+peer.PublicKeyHex()+`","relay":"203.0.113.10:7779","relay_key":"`+peer.PublicKeyHex()+`","peers":[{"name":"node-b","public_key":"`+peer.PublicKeyHex()+`","virtual_ip":"10.200.0.11"}]}`, token, "1", "", server.URL, "same-origin"); resp.StatusCode != http.StatusOK {
		t.Fatalf("valid config PUT status = %d %s", resp.StatusCode, data)
	}
	if resp, _ := request("PUT", "/api/identity", `{"public_key":"x"}`, token, "1", "", server.URL, "same-origin"); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("identity write status = %d", resp.StatusCode)
	}
	if resp, data := request("GET", "/api/status", "", token, "", "", "", ""); resp.StatusCode != http.StatusOK || strings.Contains(string(data), hex.EncodeToString(manager.identity.Private)) {
		t.Fatalf("status after save = %d %s", resp.StatusCode, data)
	}
}

func TestNoSecretsInConfigViewOrHTTPStatus(t *testing.T) {
	manager, _, _, _, _ := newTestManager(t, false)
	privateHex := hex.EncodeToString(manager.identity.Private)
	cfg := manager.GetConfig()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(privateHex)) {
		t.Fatal("config view leaked private key")
	}
	if strings.Contains(strings.ToLower(string(data)), "privatekey") || strings.Contains(strings.ToLower(string(data)), "session_key") {
		t.Fatal("config view contains unexpected private/session material")
	}
	status, err := json.Marshal(manager.Status())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(status, []byte(privateHex)) {
		t.Fatal("status leaked private key")
	}
}
