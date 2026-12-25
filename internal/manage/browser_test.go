package manage

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

// TestBrowserFixture is opt-in: use a disposable manager with no TUN or external
// connections. The Playwright driver in testdata launches the compiled test.
func TestBrowserFixture(t *testing.T) {
	port := os.Getenv("LTMESH_BROWSER_PORT")
	if port == "" {
		t.Skip("requires Playwright driver")
	}
	id, peer := testIdentity(t), testIdentity(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	writeConfig(t, path, testConfig(t, id, peer))
	run := func(ctx context.Context, cfg *config.Config, id *identity.Identity, _ string, report func(CoreStatus)) error {
		status := CoreStatus{Name: cfg.Name, Mode: "static", PublicKey: id.PublicKeyHex(), VirtualIP: cfg.VirtualIP,
			Peers: configPeerStatuses(cfg), Services: configServiceStatuses(cfg), LANRoutes: configLANRouteStatuses(cfg)}
		if cfg.Control != "" {
			status.Mode, status.ControlConnected, status.VirtualIP = "control", true, "10.200.0.10"
			status.Lease = &LeaseStatus{Network: cfg.Network, VirtualIP: status.VirtualIP, TTLSeconds: 300, ExpiresAt: time.Now().Add(5 * time.Minute)}
		}
		for i := range status.Peers {
			p := &status.Peers[i]
			p.Connected, p.Path, p.TxBytes, p.RxBytes = true, "relay", 10240, 3072
			p.TxPackets, p.RxPackets = 18, 12
		}
		report(status)
		<-ctx.Done()
		return nil
	}
	var token string
	if _, err := fmt.Scanln(&token); err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(Options{Identity: id, StateDir: dir, ConfigPath: path, ListenAddr: "127.0.0.1:0", StartCore: run, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.StopCore()
	for i := 0; i < 64; i++ {
		fmt.Fprintf(manager.Logs(), "[info] fixture %d token=redaction-canary\n", i)
	}
	server := httptest.NewUnstartedServer(manager.Handler())
	server.Listener.Close()
	server.Listener, err = net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	server.Start()
	defer server.Close()
	fmt.Println("ready")
	var done string
	fmt.Scanln(&done)
}
