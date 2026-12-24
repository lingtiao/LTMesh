//go:build android || (linux && androidtest)

package mesh

import (
	"context"
	"testing"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

func TestPrepareAndroidTUNRoutesAndClientOnly(t *testing.T) {
	local, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	peer, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Name: "android", VirtualIP: "10.200.0.10", MTU: 1200,
		Rendezvous: "127.0.0.1:7778", ServerKey: peer.PublicKeyHex(),
		Peers: []config.Peer{{
			Name: "gateway", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.11",
			LANRoutes: []string{"192.168.2.0/24"},
		}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatal(err)
	}
	prepared, err := PrepareAndroidTUN(cfg, local.Public)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.VirtualIP != "10.200.0.10" || prepared.MTU != 1200 || len(prepared.PeerIPs) != 1 || prepared.PeerIPs[0] != "10.200.0.11" {
		t.Fatalf("prepared = %+v", prepared)
	}
	if len(prepared.Routes) != 1 || prepared.Routes[0] != "192.168.2.0/24" {
		t.Fatalf("routes = %v", prepared.Routes)
	}
	cfg.LANInterface = "lan0"
	cfg.LANRoutes = []config.LANRoute{{Name: "lab", CIDR: "192.168.2.0/24", AllowedPeers: []string{peer.PublicKeyHex()}}}
	if _, err := PrepareAndroidTUN(cfg, local.Public); err == nil {
		t.Fatal("LAN gateway config was accepted for Android")
	}
}

func TestRunWithTUNRejectsNilDevice(t *testing.T) {
	local, _ := identity.Generate()
	peer, _ := identity.Generate()
	cfg := &config.Config{
		Name: "android", VirtualIP: "10.200.0.10", MTU: 1200,
		Rendezvous: "127.0.0.1:7778", ServerKey: peer.PublicKeyHex(),
		Peers: []config.Peer{{Name: "peer", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.11"}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatal(err)
	}
	if err := RunWithTUN(context.Background(), cfg, local, nil, nil); err == nil {
		t.Fatal("nil TUN device accepted")
	}
}
