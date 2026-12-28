package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRenameMemberStaticAndDynamic(t *testing.T) {
	owner := mustIdentity(t)
	static := mustIdentity(t)
	dynamic := mustIdentity(t)
	dir := t.TempDir()
	configPath := filepath.Join(dir, "control.json")
	statePath := filepath.Join(dir, "state.json")
	cfg := testControlConfig(300, owner, static)
	if err := writeControlConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	srv, err := Listen(cfg, Options{Identity: owner, ListenAddr: "127.0.0.1:0", StatePath: statePath, ConfigPath: configPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	if err := srv.RenameMember("net-a", static.PublicKeyHex(), "renamed-static"); err != nil {
		t.Fatalf("rename static: %v", err)
	}
	if srv.cfg.Networks[0].Members[1].Name != "renamed-static" {
		t.Fatalf("static config name not updated: %+v", srv.cfg.Networks[0].Members)
	}

	_, token, err := srv.CreateInvite("net-a", "dynamic-old", time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	client := dialTestClient(t, srv, dynamic)
	ctx := testContext(t)
	if _, _, err := client.Join(ctx, "net-a", token); err != nil {
		t.Fatal(err)
	}
	if err := srv.RenameMember("net-a", dynamic.PublicKeyHex(), "renamed-dynamic"); err != nil {
		t.Fatalf("rename dynamic: %v", err)
	}
	if _, members, err := client.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatal(err)
	} else {
		found := false
		for _, member := range members {
			if member.PublicKey == dynamic.PublicKeyHex() && member.Name == "renamed-dynamic" {
				found = true
			}
		}
		if !found {
			t.Fatalf("dynamic member rename not visible: %+v", members)
		}
	}
	if !strings.Contains(string(mustReadState(t, statePath)), "renamed-dynamic") {
		t.Fatal("dynamic rename was not persisted")
	}
}

func TestRemoveNetworkPersistsAndRefusesLast(t *testing.T) {
	owner := mustIdentity(t)
	dir := t.TempDir()
	configPath := filepath.Join(dir, "control.json")
	statePath := filepath.Join(dir, "state.json")
	cfg := testControlConfig(300, owner)
	cfg.Networks = append(cfg.Networks, NetworkConfig{ID: "net-b", Name: "Second", CIDR: "10.201.0.0/24", PoolStart: "10.201.0.10", PoolEnd: "10.201.0.50"})
	if err := writeControlConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	srv, err := Listen(cfg, Options{Identity: owner, ListenAddr: "127.0.0.1:0", StatePath: statePath, ConfigPath: configPath})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.RemoveNetwork("net-b"); err != nil {
		t.Fatalf("remove network: %v", err)
	}
	if _, ok := srv.networks["net-b"]; ok {
		t.Fatal("removed network still in runtime")
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"net-b"`) {
		t.Fatal("removed network still in control config")
	}
	if err := srv.RemoveNetwork("net-a"); err == nil {
		t.Fatal("removed the last network")
	}
}
