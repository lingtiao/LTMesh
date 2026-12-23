package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"ltmesh/internal/identity"
)

func mustIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func peerFor(t *testing.T, id *identity.Identity, name, ip string) Peer {
	t.Helper()
	return Peer{Name: name, PublicKey: id.PublicKeyHex(), VirtualIP: ip}
}

func validConfig(t *testing.T, local *identity.Identity) *Config {
	t.Helper()
	peer := mustIdentity(t)
	return &Config{
		Name:       "node-a",
		VirtualIP:  "10.200.0.1",
		Rendezvous: "203.0.113.10:7778",
		ServerKey:  mustIdentity(t).PublicKeyHex(),
		Relay:      "203.0.113.10:7779",
		RelayKey:   mustIdentity(t).PublicKeyHex(),
		Peers:      []Peer{peerFor(t, peer, "node-b", "10.200.0.2")},
	}
}

func TestValidateDefaultsAndCanonicalization(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	cfg := &Config{
		Name:       "  node-a  ",
		VirtualIP:  " 10.200.0.1 ",
		Rendezvous: "203.0.113.10:7778",
		ServerKey:  strings.ToUpper(mustIdentity(t).PublicKeyHex()),
		Peers: []Peer{{
			Name:      " node-b ",
			PublicKey: strings.ToUpper(peer.PublicKeyHex()),
			VirtualIP: " 10.200.0.2 ",
		}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "node-a" || cfg.VirtualIP != "10.200.0.1" {
		t.Fatalf("canonical node fields = %q, %q", cfg.Name, cfg.VirtualIP)
	}
	if cfg.TUN != DefaultTUN || cfg.MTU != DefaultMTU || cfg.UDPListen != DefaultUDPListen {
		t.Fatalf("defaults = tun=%q mtu=%d udp=%q", cfg.TUN, cfg.MTU, cfg.UDPListen)
	}
	if cfg.RendezvousWait.Duration() != DefaultRendezvousWait ||
		cfg.PunchTimeout.Duration() != DefaultPunchTimeout ||
		cfg.RelayWait.Duration() != DefaultRelayWait {
		t.Fatalf("duration defaults = %s, %s, %s", cfg.RendezvousWait.Duration(), cfg.PunchTimeout.Duration(), cfg.RelayWait.Duration())
	}
	if cfg.Peers[0].Name != "node-b" || cfg.Peers[0].PublicKey != peer.PublicKeyHex() || cfg.Peers[0].VirtualIP != "10.200.0.2" {
		t.Fatalf("peer canonicalization = %+v", cfg.Peers[0])
	}
	if cfg.ServerKey != strings.ToLower(cfg.ServerKey) {
		t.Fatalf("server key was not canonicalized: %q", cfg.ServerKey)
	}
}

func TestParseJSONAndUnknownField(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	text := `{
		"name": "node-a",
		"virtual_ip": "10.200.0.1",
		"rendezvous": "203.0.113.10:7778",
		"server_key": "` + mustIdentity(t).PublicKeyHex() + `",
		"relay": "203.0.113.10:7779",
		"relay_key": "` + mustIdentity(t).PublicKeyHex() + `",
		"rendezvous_wait": "12s",
		"punch_timeout": 7,
		"relay_wait": "9s",
		"peers": [{"name":"node-b","public_key":"` + peer.PublicKeyHex() + `","virtual_ip":"10.200.0.2","relay":false}]
	}`
	cfg, err := Parse([]byte(text), local.Public)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RendezvousWait.Duration().Seconds() != 12 || cfg.PunchTimeout.Duration().Seconds() != 7 || cfg.RelayWait.Duration().Seconds() != 9 {
		t.Fatalf("durations = %s, %s, %s", cfg.RendezvousWait.Duration(), cfg.PunchTimeout.Duration(), cfg.RelayWait.Duration())
	}
	if cfg.Peers[0].Relay == nil || *cfg.Peers[0].Relay {
		t.Fatalf("peer relay = %v, want false", cfg.Peers[0].Relay)
	}

	if _, err := Parse([]byte(`{"name":"node-a","virtual_ip":"10.200.0.1","unknown":1}`), local.Public); err == nil {
		t.Fatal("unknown field was accepted")
	}
	if _, err := Parse([]byte(`{"name":"node-a","virtual_ip":"10.200.0.1"} {}`), local.Public); err == nil {
		t.Fatal("trailing JSON was accepted")
	}
	if _, err := Parse([]byte(``), local.Public); err == nil {
		t.Fatal("empty config was accepted")
	}
}

func TestRejectDuplicateAndLocalPeer(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	base := validConfig(t, local)

	cfg := *base
	cfg.Peers = []Peer{
		peerFor(t, peer, "node-b", "10.200.0.2"),
		peerFor(t, peer, "node-c", "10.200.0.3"),
	}
	if err := cfg.Validate(local.Public); err == nil || !strings.Contains(err.Error(), "duplicates") {
		t.Fatalf("duplicate peer key error = %v", err)
	}

	cfg = *base
	cfg.Peers = []Peer{
		peerFor(t, peer, "node-b", "10.200.0.2"),
		peerFor(t, mustIdentity(t), "node-c", "10.200.0.2"),
	}
	if err := cfg.Validate(local.Public); err == nil || !strings.Contains(err.Error(), "duplicates") {
		t.Fatalf("duplicate peer IP error = %v", err)
	}

	cfg = *base
	cfg.Peers = []Peer{{
		Name:      "node-b",
		PublicKey: local.PublicKeyHex(),
		VirtualIP: "10.200.0.2",
	}}
	if err := cfg.Validate(local.Public); err == nil || !strings.Contains(err.Error(), "local public key") {
		t.Fatalf("local peer key error = %v", err)
	}

	cfg = *base
	cfg.Peers = []Peer{{
		Name:      "node-b",
		PublicKey: peer.PublicKeyHex(),
		VirtualIP: "10.200.0.1",
	}}
	if err := cfg.Validate(local.Public); err == nil || !strings.Contains(err.Error(), "local virtual_ip") {
		t.Fatalf("local peer IP error = %v", err)
	}
}

func TestRejectInvalidVirtualIPs(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	for _, ip := range []string{"", "not-an-ip", "fd00::1", "127.0.0.1", "224.0.0.1", "255.255.255.255", "0.0.0.0"} {
		cfg := validConfig(t, local)
		cfg.Peers = []Peer{{Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: ip}}
		if err := cfg.Validate(local.Public); err == nil {
			t.Fatalf("invalid peer virtual_ip %q was accepted", ip)
		}
		cfg = validConfig(t, local)
		cfg.VirtualIP = ip
		if err := cfg.Validate(local.Public); err == nil {
			t.Fatalf("invalid node virtual_ip %q was accepted", ip)
		}
	}
}

func TestRejectPeerLimit(t *testing.T) {
	local := mustIdentity(t)
	cfg := validConfig(t, local)
	cfg.Peers = make([]Peer, MaxPeers+1)
	for i := range cfg.Peers {
		cfg.Peers[i] = peerFor(t, mustIdentity(t), "peer-"+string(rune('a'+i%26))+"-"+string(rune('0'+i/26)), "10.201."+string(rune('0'+i/26))+".1")
	}
	if err := cfg.Validate(local.Public); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Fatalf("peer limit error = %v", err)
	}
}

func TestRejectInvalidDurationsAndMTU(t *testing.T) {
	local := mustIdentity(t)
	cfg := validConfig(t, local)
	cfg.PunchTimeout = Duration(-1)
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("negative duration was accepted")
	}
	cfg = validConfig(t, local)
	cfg.MTU = 4097
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("MTU above E2E maximum was accepted")
	}
	cfg = validConfig(t, local)
	cfg.MTU = 67
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("MTU below minimum was accepted")
	}
	var d Duration
	if err := json.Unmarshal([]byte(`"not-a-duration"`), &d); err == nil {
		t.Fatal("invalid duration string was accepted")
	}
	if err := json.Unmarshal([]byte(`{"x":1}`), &d); err == nil {
		t.Fatal("object duration was accepted")
	}
}

func TestRelayAndForceRelayValidation(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	base := validConfig(t, local)

	// No rendezvous and no relay is unusable.
	cfg := *base
	cfg.Rendezvous, cfg.ServerKey = "", ""
	cfg.Relay, cfg.RelayKey = "", ""
	cfg.Peers = []Peer{peerFor(t, peer, "node-b", "10.200.0.2")}
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("peer without rendezvous or relay was accepted")
	}

	// Relay-only without rendezvous is allowed.
	cfg = *base
	cfg.Rendezvous, cfg.ServerKey = "", ""
	cfg.Peers = []Peer{peerFor(t, peer, "node-b", "10.200.0.2")}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("relay-only config rejected: %v", err)
	}
	if !cfg.EffectivePeerRelay(cfg.Peers[0]) || cfg.EffectivePeerForceRelay(cfg.Peers[0]) {
		t.Fatalf("relay-only effective flags = relay %v force %v", cfg.EffectivePeerRelay(cfg.Peers[0]), cfg.EffectivePeerForceRelay(cfg.Peers[0]))
	}

	// Peer relay=false disables relay; with rendezvous it is direct-only.
	cfg = *base
	relayFalse := false
	cfg.Peers = []Peer{{Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.2", Relay: &relayFalse}}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("direct-only peer rejected: %v", err)
	}
	if cfg.EffectivePeerRelay(cfg.Peers[0]) {
		t.Fatal("relay=false did not disable relay")
	}

	// relay=true requires relay configuration.
	cfg = *base
	cfg.Relay, cfg.RelayKey = "", ""
	relayTrue := true
	cfg.Peers = []Peer{{Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.2", Relay: &relayTrue}}
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("relay=true without relay config was accepted")
	}

	// force_relay requires relay configuration and conflicts with relay=false.
	cfg = *base
	cfg.Relay, cfg.RelayKey = "", ""
	cfg.Peers = []Peer{{Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.2", ForceRelay: true}}
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("force_relay without relay config was accepted")
	}
	cfg = *base
	cfg.Peers = []Peer{{Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.2", ForceRelay: true, Relay: &relayFalse}}
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("force_relay with relay=false was accepted")
	}

	// Node-level force_relay forces all peers and requires relay.
	cfg = *base
	cfg.ForceRelay = true
	cfg.Peers = []Peer{peerFor(t, peer, "node-b", "10.200.0.2")}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("node force_relay rejected: %v", err)
	}
	if !cfg.EffectivePeerForceRelay(cfg.Peers[0]) {
		t.Fatal("node force_relay did not force peer")
	}
	cfg = *base
	cfg.ForceRelay = true
	cfg.Peers = []Peer{{Name: "node-b", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.2", Relay: &relayFalse}}
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("node force_relay with peer relay=false was accepted")
	}
}

func TestEndpointPairValidation(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	base := validConfig(t, local)
	for _, mutate := range []func(*Config){
		func(c *Config) { c.ServerKey = "" },
		func(c *Config) { c.Rendezvous = "" },
		func(c *Config) { c.RelayKey = "" },
		func(c *Config) { c.Relay = "" },
		func(c *Config) { c.ServerKey = "not-a-key" },
		func(c *Config) { c.Relay = "not-an-address" },
	} {
		cfg := *base
		cfg.Peers = []Peer{peerFor(t, peer, "node-b", "10.200.0.2")}
		mutate(&cfg)
		if err := cfg.Validate(local.Public); err == nil {
			t.Fatalf("invalid endpoint/key pair was accepted: %+v", cfg)
		}
	}
}

func TestPeerKeyHelperAndCanonicalDuplicate(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	cfg := &Config{
		Name:      "node-a",
		VirtualIP: "10.200.0.1",
		Relay:     "203.0.113.10:7779",
		RelayKey:  mustIdentity(t).PublicKeyHex(),
		Peers: []Peer{
			{Name: "node-b", PublicKey: strings.ToUpper(peer.PublicKeyHex()), VirtualIP: "10.200.0.2"},
			{Name: "node-c", PublicKey: peer.PublicKeyHex(), VirtualIP: "10.200.0.3"},
		},
	}
	if err := cfg.Validate(local.Public); err == nil || !strings.Contains(err.Error(), "duplicates") {
		t.Fatalf("case-insensitive duplicate key error = %v", err)
	}
	cfg.Peers = cfg.Peers[:1]
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Peers[0].PeerKey(); err != nil {
		t.Fatalf("PeerKey helper failed: %v", err)
	}
	if _, err := cfg.Peers[0].PeerIP(); err != nil {
		t.Fatalf("PeerIP helper failed: %v", err)
	}
}

func TestControlModeValidationAndExclusivity(t *testing.T) {
	local := mustIdentity(t)
	serverID := mustIdentity(t)
	controlBase := func() *Config {
		return &Config{
			Name:       "node-a",
			VirtualIP:  " 10.200.0.10 ",
			Rendezvous: "203.0.113.10:7778",
			ServerKey:  serverID.PublicKeyHex(),
			Control:    "203.0.113.10:7780",
			ControlKey: strings.ToUpper(serverID.PublicKeyHex()),
			Network:    "net-a",
		}
	}
	cfg := controlBase()
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("domain control config rejected: %v", err)
	}
	if cfg.VirtualIP != "" || cfg.PreferredVirtualIP != "10.200.0.10" {
		t.Fatalf("control preferred fields = virtual %q preferred %q", cfg.VirtualIP, cfg.PreferredVirtualIP)
	}
	if cfg.ControlKey != serverID.PublicKeyHex() || cfg.ControlKey != strings.ToLower(cfg.ControlKey) {
		t.Fatalf("control key canonicalization = %q", cfg.ControlKey)
	}

	relayOnly := &Config{
		Name:               "node-a",
		PreferredVirtualIP: "10.200.0.10",
		Relay:              "203.0.113.10:7779",
		RelayKey:           serverID.PublicKeyHex(),
		Control:            "203.0.113.10:7780",
		ControlKey:         serverID.PublicKeyHex(),
		Network:            "net-a",
	}
	if err := relayOnly.Validate(local.Public); err != nil {
		t.Fatalf("relay-only control config rejected: %v", err)
	}

	bad := []struct {
		name string
		fn   func(*Config)
	}{
		{"missing control", func(c *Config) { c.Control = "" }},
		{"missing control_key", func(c *Config) { c.ControlKey = "" }},
		{"missing network", func(c *Config) { c.Network = "" }},
		{"bad control_key", func(c *Config) { c.ControlKey = "abc" }},
		{"bad network id", func(c *Config) { c.Network = "bad network!" }},
		{"bad control address", func(c *Config) { c.Control = "203.0.113.10" }},
		{"static peers in control mode", func(c *Config) {
			peer := mustIdentity(t)
			c.Peers = []Peer{peerFor(t, peer, "node-b", "10.200.0.11")}
		}},
		{"virtual and preferred together", func(c *Config) {
			c.PreferredVirtualIP = "10.200.0.11"
		}},
		{"no direct or relay path", func(c *Config) {
			c.Rendezvous = ""
			c.ServerKey = ""
		}},
		{"preferred with no control", func(c *Config) {
			c.Control = ""
			c.ControlKey = ""
			c.Network = ""
			c.PreferredVirtualIP = "10.200.0.10"
		}},
		{"invalid preferred", func(c *Config) { c.VirtualIP = "127.0.0.1" }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			c := controlBase()
			tc.fn(c)
			if err := c.Validate(local.Public); err == nil {
				t.Fatal("invalid control config was accepted")
			}
		})
	}

	// A control-mode network with no remote peers is internally representable
	// after synchronization (AllowEmptyPeers) but static JSON still requires a
	// peer.
	effective := &Config{
		Name:            "node-a",
		VirtualIP:       "10.200.0.10",
		Rendezvous:      "203.0.113.10:7778",
		ServerKey:       serverID.PublicKeyHex(),
		AllowEmptyPeers: true,
	}
	if err := effective.Validate(local.Public); err != nil {
		t.Fatalf("empty synced peer config rejected: %v", err)
	}
	effective.AllowEmptyPeers = false
	if err := effective.Validate(local.Public); err == nil {
		t.Fatal("static config with no peers was accepted")
	}
}

func TestServicesValidation(t *testing.T) {
	local := mustIdentity(t)
	peerB := mustIdentity(t)
	peerC := mustIdentity(t)
	peerOther := mustIdentity(t)
	base := func() *Config {
		return &Config{
			Name:       "node-a",
			VirtualIP:  "10.200.0.10",
			Rendezvous: "203.0.113.10:7778",
			ServerKey:  mustIdentity(t).PublicKeyHex(),
			Relay:      "203.0.113.10:7779",
			RelayKey:   mustIdentity(t).PublicKeyHex(),
			Peers: []Peer{
				peerFor(t, peerB, "node-b", "10.200.0.11"),
				peerFor(t, peerC, "node-c", "10.200.0.12"),
			},
		}
	}

	cfg := base()
	cfg.Services = []Service{
		{Name: " web ", Protocol: " TCP ", Port: 8080, AllowedPeers: []string{strings.ToUpper(peerB.PublicKeyHex())}},
		{Name: "dns-lab", Protocol: "udp", Port: 8080, AllowedPeers: []string{peerB.PublicKeyHex(), peerC.PublicKeyHex()}},
		{Name: "private", Protocol: "tcp", Port: 9000},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("valid services rejected: %v", err)
	}
	if cfg.Services[0].Name != "web" || cfg.Services[0].Protocol != "tcp" || cfg.Services[0].AllowedPeers[0] != peerB.PublicKeyHex() {
		t.Fatalf("service canonicalization = %+v", cfg.Services[0])
	}
	if len(cfg.Services[2].AllowedPeers) != 0 {
		t.Fatalf("empty allowed_peers changed: %+v", cfg.Services[2])
	}

	cases := []struct {
		name string
		fn   func(*Config)
	}{
		{"invalid protocol", func(c *Config) { c.Services = []Service{{Name: "x", Protocol: "icmp", Port: 1}} }},
		{"invalid port low", func(c *Config) { c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 0}} }},
		{"invalid port high", func(c *Config) { c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 65536}} }},
		{"duplicate name", func(c *Config) {
			c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 1}, {Name: " x ", Protocol: "udp", Port: 2}}
		}},
		{"duplicate endpoint", func(c *Config) {
			c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 8080}, {Name: "y", Protocol: "TCP", Port: 8080}}
		}},
		{"allowed peer not configured", func(c *Config) {
			c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 8080, AllowedPeers: []string{peerOther.PublicKeyHex()}}}
		}},
		{"duplicate allowed peer", func(c *Config) {
			c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 8080, AllowedPeers: []string{peerB.PublicKeyHex(), strings.ToUpper(peerB.PublicKeyHex())}}}
		}},
		{"local key in allowed peers", func(c *Config) {
			c.Services = []Service{{Name: "x", Protocol: "tcp", Port: 8080, AllowedPeers: []string{local.PublicKeyHex()}}}
		}},
		{"too many services", func(c *Config) {
			c.Services = make([]Service, 0, MaxServices+1)
			for i := 0; i <= MaxServices; i++ {
				c.Services = append(c.Services, Service{Name: "svc-" + string(rune('a'+i)), Protocol: "tcp", Port: 8000 + i})
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			tc.fn(c)
			if err := c.Validate(local.Public); err == nil {
				t.Fatal("invalid service config was accepted")
			}
		})
	}
}

func TestServicesControlModeDefersPeerMembership(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	serverID := mustIdentity(t)
	cfg := &Config{
		Name:       "node-a",
		Rendezvous: "203.0.113.10:7778",
		ServerKey:  serverID.PublicKeyHex(),
		Control:    "203.0.113.10:7780",
		ControlKey: serverID.PublicKeyHex(),
		Network:    "net-a",
		Services: []Service{{
			Name: "web", Protocol: "tcp", Port: 8080,
			AllowedPeers: []string{peer.PublicKeyHex()},
		}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("control-mode services should defer membership: %v", err)
	}

	// The same service must be rejected once the effective peer list is known
	// and does not contain the allowed peer.
	effective := &Config{
		Name:       "node-a",
		VirtualIP:  "10.200.0.10",
		Rendezvous: "203.0.113.10:7778",
		ServerKey:  serverID.PublicKeyHex(),
		Peers:      []Peer{peerFor(t, mustIdentity(t), "node-b", "10.200.0.11")},
		Services:   cfg.Services,
	}
	if err := effective.Validate(local.Public); err == nil {
		t.Fatal("effective config accepted an allowed peer outside the peer list")
	}

	bad := &Config{
		Name:       "node-a",
		Rendezvous: "203.0.113.10:7778",
		ServerKey:  serverID.PublicKeyHex(),
		Control:    "203.0.113.10:7780",
		ControlKey: serverID.PublicKeyHex(),
		Network:    "net-a",
		Services:   []Service{{Name: "web", Protocol: "tcp", Port: 8080, AllowedPeers: []string{local.PublicKeyHex()}}},
	}
	if err := bad.Validate(local.Public); err == nil {
		t.Fatal("control-mode service accepted the local key as a peer")
	}
}

func TestLANRouteValidation(t *testing.T) {
	local := mustIdentity(t)
	peerB := mustIdentity(t)
	peerC := mustIdentity(t)
	base := func() *Config {
		return &Config{
			Name:       "node-a",
			VirtualIP:  "10.200.0.10",
			Rendezvous: "203.0.113.10:7778",
			ServerKey:  mustIdentity(t).PublicKeyHex(),
			Relay:      "203.0.113.10:7779",
			RelayKey:   mustIdentity(t).PublicKeyHex(),
			Peers: []Peer{
				peerFor(t, peerB, "node-b", "10.200.0.11"),
				peerFor(t, peerC, "node-c", "10.200.0.12"),
			},
		}
	}
	cfg := base()
	cfg.LANInterface = "eth1"
	cfg.LANRoutes = []LANRoute{
		{Name: "office", CIDR: "192.168.2.7/24", AllowedPeers: []string{peerB.PublicKeyHex()}, Masquerade: true},
		{Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{peerC.PublicKeyHex()}},
		{Name: "office-nested", CIDR: "192.168.2.128/25", AllowedPeers: []string{peerC.PublicKeyHex()}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("valid LAN config rejected: %v", err)
	}
	if len(cfg.LANRoutes) != 3 || cfg.LANRoutes[0].CIDR != "192.168.2.0/24" || cfg.LANRoutes[2].CIDR != "192.168.2.128/25" {
		t.Fatalf("valid LAN routes = %+v", cfg.LANRoutes)
	}

	cases := []struct {
		name string
		fn   func(*Config)
	}{
		{"missing interface", func(c *Config) { c.LANInterface = "" }},
		{"interface without routes", func(c *Config) { c.LANRoutes = nil }},
		{"loopback interface", func(c *Config) { c.LANInterface = "lo" }},
		{"tun interface", func(c *Config) { c.TUN = "eth1" }},
		{"default route", func(c *Config) { c.LANRoutes[0].CIDR = "0.0.0.0/0" }},
		{"loopback route", func(c *Config) { c.LANRoutes[0].CIDR = "127.0.0.0/8" }},
		{"link-local route", func(c *Config) { c.LANRoutes[0].CIDR = "169.254.0.0/16" }},
		{"multicast route", func(c *Config) { c.LANRoutes[0].CIDR = "224.0.0.0/4" }},
		{"reserved route", func(c *Config) { c.LANRoutes[0].CIDR = "240.0.0.0/4" }},
		{"zero network route", func(c *Config) { c.LANRoutes[0].CIDR = "0.0.0.0/8" }},
		{"shared address route", func(c *Config) { c.LANRoutes[0].CIDR = "100.64.0.0/10" }},
		{"documentation route", func(c *Config) { c.LANRoutes[0].CIDR = "203.0.113.0/24" }},
		{"overlay local IP", func(c *Config) { c.LANRoutes[0].CIDR = "10.200.0.0/24" }},
		{"overlay peer IP", func(c *Config) { c.LANRoutes[0].CIDR = "10.200.0.8/29" }},
		{"endpoint IP", func(c *Config) { c.LANRoutes[0].CIDR = "203.0.113.0/25" }},
		{"duplicate own CIDR", func(c *Config) { c.LANRoutes[1].CIDR = "192.168.2.0/24" }},
		{"duplicate name", func(c *Config) { c.LANRoutes[1].Name = "office" }},
		{"allowed peer unknown", func(c *Config) {
			c.LANRoutes[0].AllowedPeers = []string{peerFor(t, mustIdentity(t), "x", "10.9.9.9").PublicKey}
		}},
		{"allowed peer duplicate", func(c *Config) {
			c.LANRoutes[0].AllowedPeers = []string{peerB.PublicKeyHex(), strings.ToUpper(peerB.PublicKeyHex())}
		}},
		{"allowed peer local", func(c *Config) { c.LANRoutes[0].AllowedPeers = []string{local.PublicKeyHex()} }},
		{"too many routes", func(c *Config) {
			c.LANRoutes = make([]LANRoute, 0, MaxLANRoutes+1)
			for i := 0; i <= MaxLANRoutes; i++ {
				c.LANRoutes = append(c.LANRoutes, LANRoute{Name: "r" + string(rune('a'+i)), CIDR: fmt.Sprintf("10.%d.0.0/16", i)})
			}
		}},
		{"peer route default", func(c *Config) { c.Peers[0].LANRoutes = []string{"0.0.0.0/0"} }},
		{"peer route reserved", func(c *Config) { c.Peers[0].LANRoutes = []string{"169.254.1.0/24"} }},
		{"peer route contains peer IP", func(c *Config) { c.Peers[0].LANRoutes = []string{"10.200.0.0/24"} }},
		{"peer route overlaps own", func(c *Config) { c.Peers[0].LANRoutes = []string{"192.168.2.128/25"} }},
		{"peer routes overlap each other", func(c *Config) {
			c.Peers[0].LANRoutes = []string{"10.10.1.0/24"}
			c.Peers[1].LANRoutes = []string{"10.10.0.0/16"}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			c.LANInterface = "eth1"
			c.LANRoutes = []LANRoute{
				{Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{peerB.PublicKeyHex()}},
				{Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{peerC.PublicKeyHex()}},
			}
			tc.fn(c)
			if err := c.Validate(local.Public); err == nil {
				t.Fatal("invalid LAN config was accepted")
			}
		})
	}
}

func TestLANRoutesControlModeDeferredMembership(t *testing.T) {
	local := mustIdentity(t)
	peer := mustIdentity(t)
	serverID := mustIdentity(t)
	cfg := &Config{
		Name:         "node-a",
		Rendezvous:   "203.0.113.10:7778",
		ServerKey:    serverID.PublicKeyHex(),
		Control:      "203.0.113.10:7780",
		ControlKey:   serverID.PublicKeyHex(),
		Network:      "net-a",
		LANInterface: "eth1",
		LANRoutes: []LANRoute{{
			Name: "office", CIDR: "192.168.2.0/24",
			AllowedPeers: []string{peer.PublicKeyHex()},
		}},
	}
	if err := cfg.Validate(local.Public); err != nil {
		t.Fatalf("control-mode LAN routes should defer peer membership: %v", err)
	}
	effective := &Config{
		Name:         "node-a",
		VirtualIP:    "10.200.0.10",
		Rendezvous:   "203.0.113.10:7778",
		ServerKey:    serverID.PublicKeyHex(),
		LANInterface: "eth1",
		Peers:        []Peer{peerFor(t, mustIdentity(t), "node-b", "10.200.0.11")},
		LANRoutes:    cfg.LANRoutes,
	}
	if err := effective.Validate(local.Public); err == nil {
		t.Fatal("effective config accepted a LAN route allowed peer outside the peer list")
	}
}

func TestEmptyPeersRejected(t *testing.T) {
	local := mustIdentity(t)
	cfg := validConfig(t, local)
	cfg.Peers = nil
	if err := cfg.Validate(local.Public); err == nil {
		t.Fatal("empty peers was accepted")
	}
}
