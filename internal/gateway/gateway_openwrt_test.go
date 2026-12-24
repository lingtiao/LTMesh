//go:build linux && openwrt

package gateway

import (
	"strings"
	"testing"
)

func TestOpenWrtNFTForwardAndSrcnatRules(t *testing.T) {
	routes := []gatewayRoute{
		{cidr: "192.168.2.0/24", allowed: []string{"10.200.0.10", "10.200.0.12"}, masquerade: true},
		{cidr: "172.16.5.0/24", allowed: []string{"10.200.0.12"}},
	}
	forward, hasAccept := buildNFTForwardRules("ltmesh0", "lan0", routes, []string{"10.200.0.10", "10.200.0.12", "10.200.0.13"})
	if !hasAccept {
		t.Fatal("authorized route produced no accept rules")
	}
	for _, want := range []string{
		`iifname "ltmesh0" ip saddr 10.200.0.10/32 ip daddr 192.168.2.0/24 oifname "lan0" accept`,
		`iifname "lan0" ip saddr 192.168.2.0/24 ip daddr 10.200.0.10/32 oifname "ltmesh0" accept`,
		`iifname "ltmesh0" ip saddr 10.200.0.13/32 drop`,
	} {
		if !strings.Contains(forward, want) {
			t.Fatalf("forward rules missing %q:\n%s", want, forward)
		}
	}
	if strings.Contains(forward, "0.0.0.0/0") {
		t.Fatalf("default route leaked into forward rules:\n%s", forward)
	}
	// The drop fallback must appear after every accept so authorized traffic is
	// not dropped before forwarding.
	firstDrop := strings.Index(forward, `ip saddr 10.200.0.10/32 drop`)
	firstAccept := strings.Index(forward, `ip daddr 192.168.2.0/24 oifname "lan0" accept`)
	if firstDrop < 0 || firstAccept < 0 || firstDrop < firstAccept {
		t.Fatalf("drop fallback order is unsafe:\n%s", forward)
	}
	srcnat := buildNFTSrcnatRules("lan0", routes)
	if strings.Count(srcnat, "masquerade") != 2 {
		t.Fatalf("srcnat rules = %s", srcnat)
	}
	if !strings.Contains(srcnat, `ip saddr 10.200.0.10/32 ip daddr 192.168.2.0/24 oifname "lan0" masquerade`) {
		t.Fatalf("masquerade rule missing: %s", srcnat)
	}
	if strings.Contains(srcnat, "10.200.0.12/32 ip daddr 172.16.5.0/24") {
		t.Fatalf("non-masquerade route got NAT: %s", srcnat)
	}
}

func TestNFTQuoteEscapes(t *testing.T) {
	if got := nftQuote(`lan"0`); got != `"lan\"0"` {
		t.Fatalf("nftQuote = %s", got)
	}
}
