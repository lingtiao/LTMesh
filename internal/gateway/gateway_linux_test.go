//go:build linux && !openwrt && !android && !androidtest

package gateway

import (
	"errors"
	"strings"
	"testing"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

type fakeRuleRunner struct {
	calls  [][]string
	failAt int
}

func (f *fakeRuleRunner) Run(args ...string) error {
	copied := append([]string(nil), args...)
	f.calls = append(f.calls, copied)
	if f.failAt > 0 && len(f.calls) == f.failAt {
		return errors.New("injected iptables failure")
	}
	return nil
}

func (f *fakeRuleRunner) hasCall(prefix string) bool {
	for _, call := range f.calls {
		if strings.HasPrefix(strings.Join(call, " "), prefix) {
			return true
		}
	}
	return false
}

func TestBuildRulePlanRestrictsPeersAndSupportsMasquerade(t *testing.T) {
	routes := []gatewayRoute{
		{cidr: "192.168.2.0/24", allowed: []string{"10.200.0.10"}, masquerade: true},
		{cidr: "172.16.5.0/24", allowed: []string{"10.200.0.12"}},
	}
	plan := buildRulePlan("ltmesh0", "eth1", "F", "N", routes, []string{"10.200.0.10", "10.200.0.12", "10.200.0.13"})
	if !plan.hasAccept {
		t.Fatal("authorized routes produced no accept rules")
	}
	if len(plan.filterRules) != 7 {
		t.Fatalf("filter rule count = %d, want 7 (4 accepts + 3 peer drops)", len(plan.filterRules))
	}
	if len(plan.natRules) != 1 {
		t.Fatalf("NAT rule count = %d, want 1", len(plan.natRules))
	}
	joined := ""
	for _, rule := range plan.filterRules {
		joined += strings.Join(rule, " ") + "\n"
	}
	for _, want := range []string{
		"-i ltmesh0 -s 10.200.0.10/32 -d 192.168.2.0/24 -o eth1 -j ACCEPT",
		"-i eth1 -s 192.168.2.0/24 -d 10.200.0.10/32 -o ltmesh0 -j ACCEPT",
		"-i ltmesh0 -s 10.200.0.10/32 -j DROP",
		"-i ltmesh0 -s 10.200.0.13/32 -j DROP",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("filter plan missing %q:\n%s", want, joined)
		}
	}
	if !strings.Contains(strings.Join(plan.natRules[0], " "), "-s 10.200.0.10/32 -d 192.168.2.0/24 -o eth1 -j MASQUERADE") {
		t.Fatalf("NAT rule = %v", plan.natRules[0])
	}
	if strings.Contains(joined, "0.0.0.0/0") {
		t.Fatalf("plan contains default route: %s", joined)
	}
}

func TestManagerRollbackAndCleanup(t *testing.T) {
	routes := []gatewayRoute{{cidr: "192.168.2.0/24", allowed: []string{"10.200.0.10"}, masquerade: true}}
	manager := &Manager{
		lanInterface: "eth1",
		tunName:      "ltmesh0",
		peerIPs:      []string{"10.200.0.10"},
		filterChain:  "F",
		natChain:     "N",
	}
	runner := &fakeRuleRunner{failAt: 6}
	manager.runner = runner
	if err := manager.installRules(routes); err == nil {
		t.Fatal("injected failure was not returned")
	}
	for _, want := range []string{
		"-t filter -D FORWARD -j F",
		"-t filter -F F",
		"-t filter -X F",
	} {
		if !runner.hasCall(want) {
			t.Fatalf("rollback missing %q: %v", want, runner.calls)
		}
	}
	if manager.filterCreated || manager.filterJumped || manager.natCreated || manager.natJumped {
		t.Fatal("rollback left ownership flags set")
	}

	manager2 := &Manager{
		lanInterface: "eth1",
		tunName:      "ltmesh0",
		peerIPs:      []string{"10.200.0.10"},
		filterChain:  "F2",
		natChain:     "N2",
	}
	runner2 := &fakeRuleRunner{}
	manager2.runner = runner2
	if err := manager2.installRules(routes); err != nil {
		t.Fatal(err)
	}
	if err := manager2.Close(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"-t nat -D POSTROUTING -j N2",
		"-t filter -D FORWARD -j F2",
		"-t nat -F N2",
		"-t nat -X N2",
		"-t filter -F F2",
		"-t filter -X F2",
	} {
		if !runner2.hasCall(want) {
			t.Fatalf("cleanup missing %q: %v", want, runner2.calls)
		}
	}
}

func mustGatewayIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBuildGatewayRoutesMapsAllowedPeers(t *testing.T) {
	idA := mustGatewayIdentity(t)
	idB := mustGatewayIdentity(t)
	peerB := config.Peer{Name: "node-b", PublicKey: idB.PublicKeyHex(), VirtualIP: "10.200.0.11"}
	cfg := &config.Config{
		Name:         "node-a",
		LANInterface: "eth1",
		Peers:        []config.Peer{peerB},
		LANRoutes:    []config.LANRoute{{Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{idB.PublicKeyHex()}}},
	}
	routes, peerIPs, allowed, err := buildGatewayRoutes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !allowed || len(routes) != 1 || len(routes[0].allowed) != 1 || routes[0].allowed[0] != "10.200.0.11" {
		t.Fatalf("routes = %+v peerIPs=%v allowed=%v", routes, peerIPs, allowed)
	}
	if len(peerIPs) != 1 || peerIPs[0] != "10.200.0.11" {
		t.Fatalf("peerIPs = %v", peerIPs)
	}
	cfg.LANRoutes[0].AllowedPeers = []string{idA.PublicKeyHex()}
	if _, _, _, err := buildGatewayRoutes(cfg); err == nil {
		t.Fatal("unknown allowed peer was accepted")
	}
}

func TestOpenRejectsMissingInterface(t *testing.T) {
	idB := mustGatewayIdentity(t)
	cfg := &config.Config{
		Name:         "node-a",
		LANInterface: "no-such-if0",
		Peers:        []config.Peer{{Name: "node-b", PublicKey: idB.PublicKeyHex(), VirtualIP: "10.200.0.11"}},
		LANRoutes:    []config.LANRoute{{Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{idB.PublicKeyHex()}}},
	}
	if _, err := Open(cfg); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing interface error = %v", err)
	}
}
