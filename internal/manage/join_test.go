package manage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
	"ltmesh/internal/joinprofile"
)

func TestJoinInviteSavesConfigAndStartsCore(t *testing.T) {
	id := testIdentity(t)
	controlID := testIdentity(t)
	relayID := testIdentity(t)
	profile := joinprofile.Profile{
		V: joinprofile.Version, Network: "net-a",
		Control: "198.51.100.10:7780", ControlKey: controlID.PublicKeyHex(),
		Relay: "198.51.100.10:7779", RelayKey: relayID.PublicKeyHex(),
		Invite: "test-one-use-invite-token", Name: "joined-linux",
	}
	link, err := profile.Link()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	var mu sync.Mutex
	starts := 0
	var started config.Config
	runner := func(ctx context.Context, cfg *config.Config, id *identity.Identity, dll string, report func(CoreStatus)) error {
		mu.Lock()
		starts++
		started = *cfg
		mu.Unlock()
		report(CoreStatus{Mode: "control", Name: cfg.Name, PublicKey: id.PublicKeyHex(), ControlConnected: true,
			Lease: &LeaseStatus{Network: cfg.Network, VirtualIP: "10.200.0.10", TTLSeconds: 300, ExpiresAt: time.Now().Add(5 * time.Minute)}})
		<-ctx.Done()
		return nil
	}
	manager, err := NewManager(Options{
		Identity: id, ConfigPath: cfgPath, StateDir: filepath.Join(dir, "state"),
		ListenAddr: "127.0.0.1:0", Token: "token", StartCore: runner,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.JoinInvite(link); err != nil {
		t.Fatalf("JoinInvite: %v", err)
	}
	mu.Lock()
	if starts != 1 || started.Control != profile.Control || started.Invite != profile.Invite ||
		started.Relay != profile.Relay || started.RelayKey != profile.RelayKey || !started.ForceRelay {
		t.Fatalf("started config/starts = %+v / %d", started, starts)
	}
	mu.Unlock()
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved config.Config
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Name != "joined-linux" || saved.Network != "net-a" || saved.Invite != profile.Invite || len(saved.Peers) != 0 {
		t.Fatalf("saved join config = %+v", saved)
	}
	if !manager.Status().Core.Running || !manager.Status().Control.Connected {
		t.Fatalf("core not running/connected after join: %+v", manager.Status())
	}
	if err := manager.StopCore(); err != nil {
		t.Fatal(err)
	}
}
