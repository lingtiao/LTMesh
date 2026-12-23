package control

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/config"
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

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func newTestTransport(t *testing.T) *quic.Transport {
	t.Helper()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP{127, 0, 0, 1}, Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	transport := &quic.Transport{Conn: udp}
	t.Cleanup(func() {
		_ = transport.Close()
		_ = udp.Close()
	})
	return transport
}

func testControlConfig(ttlSeconds int, ids ...*identity.Identity) Config {
	members := make([]MemberConfig, 0, len(ids))
	for i, id := range ids {
		members = append(members, MemberConfig{
			Name:      fmt.Sprintf("node-%d", i),
			PublicKey: id.PublicKeyHex(),
		})
	}
	return Config{
		LeaseTTLSeconds: ttlSeconds,
		Networks: []NetworkConfig{{
			ID:        "net-a",
			Name:      "Test Network",
			CIDR:      "10.200.0.0/24",
			PoolStart: "10.200.0.10",
			PoolEnd:   "10.200.0.50",
			Reserved:  []string{"10.200.0.1"},
			Members:   members,
		}},
	}
}

func newControlServer(t *testing.T, cfg Config, statePath string) *Server {
	t.Helper()
	srv, err := Listen(cfg, Options{
		Identity:   mustIdentity(t),
		ListenAddr: "127.0.0.1:0",
		StatePath:  statePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func dialTestClient(t *testing.T, srv *Server, id *identity.Identity) *Client {
	t.Helper()
	transport := newTestTransport(t)
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := Dial(ctx, transport, addr, id, srv.identity.Public)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func errorCode(err error) string {
	var controlErr *Error
	if errors.As(err, &controlErr) {
		return controlErr.Code
	}
	return ""
}

func memberMap(members []Member) map[string]Member {
	out := make(map[string]Member, len(members))
	for _, member := range members {
		out[member.PublicKey] = member
	}
	return out
}

func TestConfigValidation(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	base := testControlConfig(300, idA, idB)
	if err := base.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	mutate := func(name string, fn func(*Config)) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			cfg := testControlConfig(300, idA, idB)
			fn(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("invalid config was accepted")
			}
		})
	}
	mutate("empty networks", func(c *Config) { c.Networks = nil })
	mutate("bad ttl", func(c *Config) { c.LeaseTTLSeconds = 0; c.LeaseTTLSeconds = -1 })
	mutate("ttl too large", func(c *Config) { c.LeaseTTLSeconds = maxLeaseTTLSeconds + 1 })
	mutate("ipv6 cidr", func(c *Config) { c.Networks[0].CIDR = "fd00::/64" })
	mutate("small cidr", func(c *Config) { c.Networks[0].CIDR = "10.200.0.0/31" })
	mutate("pool outside cidr", func(c *Config) { c.Networks[0].PoolStart = "10.201.0.10" })
	mutate("pool network address", func(c *Config) {
		c.Networks[0].PoolStart = "10.200.0.0"
		c.Networks[0].PoolEnd = "10.200.0.10"
	})
	mutate("pool broadcast", func(c *Config) {
		c.Networks[0].PoolEnd = "10.200.0.255"
	})
	mutate("pool reversed", func(c *Config) {
		c.Networks[0].PoolStart = "10.200.0.20"
		c.Networks[0].PoolEnd = "10.200.0.10"
	})
	mutate("pool too large", func(c *Config) {
		c.Networks[0].CIDR = "10.0.0.0/8"
		c.Networks[0].PoolStart = "10.0.0.1"
		c.Networks[0].PoolEnd = "10.1.0.1"
	})
	mutate("reserved outside", func(c *Config) { c.Networks[0].Reserved = []string{"10.201.0.1"} })
	mutate("reserved duplicate", func(c *Config) {
		c.Networks[0].Reserved = []string{"10.200.0.2", "10.200.0.2"}
	})
	mutate("reserved network", func(c *Config) { c.Networks[0].Reserved = []string{"10.200.0.0"} })
	mutate("bad member key", func(c *Config) { c.Networks[0].Members[0].PublicKey = "00" })
	mutate("duplicate member key", func(c *Config) {
		c.Networks[0].Members[1].PublicKey = c.Networks[0].Members[0].PublicKey
	})
	mutate("duplicate member name", func(c *Config) {
		c.Networks[0].Members[1].Name = c.Networks[0].Members[0].Name
	})
	mutate("bad member name", func(c *Config) { c.Networks[0].Members[0].Name = "bad\nname" })
	mutate("duplicate network", func(c *Config) {
		second := c.Networks[0]
		c.Networks = append(c.Networks, second)
	})
	mutate("too many networks", func(c *Config) {
		many := make([]NetworkConfig, MaxNetworks+1)
		for i := range many {
			many[i] = c.Networks[0]
			many[i].ID = fmt.Sprintf("net-%d", i)
		}
		c.Networks = many
	})

	tooMany := testControlConfig(300)
	for i := 0; i <= MaxMembers; i++ {
		tooMany.Networks[0].Members = append(tooMany.Networks[0].Members, MemberConfig{
			Name:      fmt.Sprintf("m-%d", i),
			PublicKey: strings.Repeat(fmt.Sprintf("%x", i%16), 64)[:64],
		})
	}
	if err := tooMany.Validate(); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Fatalf("too many members error = %v", err)
	}

	if _, err := ParseConfig([]byte(`{"lease_ttl_seconds":300,"networks":[],"unknown":1}`)); err == nil {
		t.Fatal("unknown config field was accepted")
	}
	validJSON, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig(append(validJSON, []byte(`{"x":1}`)...)); err == nil {
		t.Fatal("trailing JSON was accepted")
	}
}

func TestManyControlRequestsDoNotExhaustStreams(t *testing.T) {
	idA := mustIdentity(t)
	idB := mustIdentity(t)
	srv := newControlServer(t, testControlConfig(300, idA, idB), t.TempDir()+"/state.json")
	client := dialTestClient(t, srv, idA)
	ctx := testContext(t)
	if _, _, err := client.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 64; i++ {
		if _, _, err := client.Renew(ctx, "net-a"); err != nil {
			t.Fatalf("renew %d: %v", i, err)
		}
	}
}

func TestAcquireStableMembersAndState(t *testing.T) {
	idA, idB, idC := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB, idC)
	statePath := filepath.Join(t.TempDir(), "control-state.json")
	srv := newControlServer(t, cfg, statePath)
	ctx := testContext(t)
	clientA := dialTestClient(t, srv, idA)

	lease1, members1, err := clientA.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(members1) != 3 {
		t.Fatalf("members = %d, want 3", len(members1))
	}
	ips := make(map[string]string)
	for _, member := range members1 {
		if _, exists := ips[member.VirtualIP]; exists {
			t.Fatalf("duplicate member IP %s", member.VirtualIP)
		}
		ips[member.VirtualIP] = member.PublicKey
	}
	if _, ok := ips[lease1.VirtualIP]; !ok {
		t.Fatalf("own lease IP %s is missing from members", lease1.VirtualIP)
	}
	lease2, _, err := clientA.Acquire(ctx, "net-a", "10.200.0.49")
	if err != nil {
		t.Fatal(err)
	}
	if lease2.VirtualIP != lease1.VirtualIP {
		t.Fatalf("stable acquire changed IP from %s to %s", lease1.VirtualIP, lease2.VirtualIP)
	}
	synced, err := clientA.Sync(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(synced) != 3 {
		t.Fatalf("sync members = %d, want 3", len(synced))
	}
	if _, _, err := clientA.Acquire(ctx, "net-a", "not-an-ip"); errorCode(err) != ErrorInvalidPreferred {
		t.Fatalf("invalid preferred error code = %q, want %q", errorCode(err), ErrorInvalidPreferred)
	}

	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []*identity.Identity{idA, idB, idC} {
		if !bytes.Contains(data, []byte(id.PublicKeyHex())) {
			t.Fatalf("state file is missing member %s", id.PublicKeyHex())
		}
		if bytes.Contains(data, []byte(hex.EncodeToString(id.Private))) {
			t.Fatal("state file contains a private key")
		}
	}
	if bytes.Contains(bytes.ToLower(data), []byte("privatekey")) {
		t.Fatal("state file contains private key material")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(statePath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("state mode = %o, want 600", info.Mode().Perm())
		}
	}
	if leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(statePath), ".ltmesh-control-state-*")); len(leftovers) != 0 {
		t.Fatalf("temporary state files left behind: %v", leftovers)
	}
}

func TestConcurrentAcquireUnique(t *testing.T) {
	ids := []*identity.Identity{mustIdentity(t), mustIdentity(t), mustIdentity(t)}
	cfg := testControlConfig(300, ids...)
	statePath := filepath.Join(t.TempDir(), "state.json")
	srv := newControlServer(t, cfg, statePath)
	ctx := testContext(t)
	clients := make([]*Client, len(ids))
	for i, id := range ids {
		clients[i] = dialTestClient(t, srv, id)
	}
	type result struct {
		lease Lease
		err   error
	}
	results := make([]result, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lease, _, err := clients[i].Acquire(ctx, "net-a", "")
			results[i] = result{lease: lease, err: err}
		}(i)
	}
	wg.Wait()
	seen := make(map[string]int)
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("client %d acquire: %v", i, res.err)
		}
		seen[res.lease.VirtualIP]++
	}
	if len(seen) != len(ids) {
		t.Fatalf("unique IPs = %d, want %d: %v", len(seen), len(ids), seen)
	}
}

func TestPoolExhausted(t *testing.T) {
	idA, idB := mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB)
	cfg.Networks[0].PoolEnd = cfg.Networks[0].PoolStart
	srv := newControlServer(t, cfg, filepath.Join(t.TempDir(), "state.json"))
	ctx := testContext(t)
	clientA := dialTestClient(t, srv, idA)
	clientB := dialTestClient(t, srv, idB)
	leaseA, _, err := clientA.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if leaseA.VirtualIP != "10.200.0.10" {
		t.Fatalf("single pool IP = %s, want 10.200.0.10", leaseA.VirtualIP)
	}
	if _, _, err := clientB.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorPoolExhausted {
		t.Fatalf("pool exhausted error code = %q, want %q", errorCode(err), ErrorPoolExhausted)
	}
}

func TestLeaseRenewExpiryReclaimAndPreferred(t *testing.T) {
	idA, idB := mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(2, idA, idB)
	cfg.Networks[0].PoolEnd = cfg.Networks[0].PoolStart
	statePath := filepath.Join(t.TempDir(), "state.json")
	srv := newControlServer(t, cfg, statePath)
	ctx := testContext(t)
	clientA := dialTestClient(t, srv, idA)
	clientB := dialTestClient(t, srv, idB)

	first, _, err := clientA.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	renewed, _, err := clientA.Renew(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if renewed.VirtualIP != first.VirtualIP {
		t.Fatalf("renew changed IP from %s to %s", first.VirtualIP, renewed.VirtualIP)
	}
	if !renewed.ExpiresAt.After(first.ExpiresAt) {
		t.Fatalf("renew did not extend expiry: %v -> %v", first.ExpiresAt, renewed.ExpiresAt)
	}

	srv.cleanupExpired(time.Now().Add(10 * time.Second))
	if _, _, err := clientA.Renew(ctx, "net-a"); errorCode(err) != ErrorLeaseExpired {
		t.Fatalf("expired renew error code = %q, want %q", errorCode(err), ErrorLeaseExpired)
	}
	leaseB, _, err := clientB.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if leaseB.VirtualIP != first.VirtualIP {
		t.Fatalf("reclaimed IP = %s, want %s", leaseB.VirtualIP, first.VirtualIP)
	}
	if _, _, err := clientA.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorPoolExhausted {
		t.Fatalf("expired member acquire error code = %q, want %q", errorCode(err), ErrorPoolExhausted)
	}

	// After B's lease expires, a preferred address is honored when free.
	srv.cleanupExpired(time.Now().Add(10 * time.Second))
	preferred, _, err := clientA.Acquire(ctx, "net-a", "10.200.0.10")
	if err != nil {
		t.Fatal(err)
	}
	if preferred.VirtualIP != "10.200.0.10" {
		t.Fatalf("preferred IP = %s, want 10.200.0.10", preferred.VirtualIP)
	}
	again, _, err := clientA.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if again.VirtualIP != preferred.VirtualIP {
		t.Fatalf("stable preferred acquire changed to %s", again.VirtualIP)
	}
}

func TestNetworkIsolation(t *testing.T) {
	idA, idB, idC := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	cfg := Config{
		LeaseTTLSeconds: 300,
		Networks: []NetworkConfig{
			{
				ID: "net-a", Name: "Network A", CIDR: "10.200.0.0/24",
				PoolStart: "10.200.0.10", PoolEnd: "10.200.0.20",
				Members: []MemberConfig{
					{Name: "node-a", PublicKey: idA.PublicKeyHex()},
					{Name: "node-b", PublicKey: idB.PublicKeyHex()},
				},
			},
			{
				ID: "net-b", Name: "Network B", CIDR: "10.201.0.0/24",
				PoolStart: "10.201.0.10", PoolEnd: "10.201.0.20",
				Members: []MemberConfig{
					{Name: "node-a", PublicKey: idA.PublicKeyHex()},
					{Name: "node-c", PublicKey: idC.PublicKeyHex()},
				},
			},
		},
	}
	srv := newControlServer(t, cfg, filepath.Join(t.TempDir(), "state.json"))
	ctx := testContext(t)
	clientA := dialTestClient(t, srv, idA)
	clientB := dialTestClient(t, srv, idB)
	clientC := dialTestClient(t, srv, idC)
	leaseA, membersA, err := clientA.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if leaseA.VirtualIP != "10.200.0.10" || len(membersA) != 2 {
		t.Fatalf("net-a lease/members = %+v / %+v", leaseA, membersA)
	}
	leaseB, membersB, err := clientA.Acquire(ctx, "net-b", "")
	if err != nil {
		t.Fatal(err)
	}
	if leaseB.VirtualIP != "10.201.0.10" || len(membersB) != 2 {
		t.Fatalf("net-b lease/members = %+v / %+v", leaseB, membersB)
	}
	if leaseA.VirtualIP == leaseB.VirtualIP {
		t.Fatalf("networks shared IP %s", leaseA.VirtualIP)
	}
	if _, _, err := clientB.Acquire(ctx, "net-b", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("B in net-b error code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	if _, _, err := clientC.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("C in net-a error code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	if _, _, err := clientA.Acquire(ctx, "missing", ""); errorCode(err) != ErrorNetworkNotFound {
		t.Fatalf("missing network error code = %q, want %q", errorCode(err), ErrorNetworkNotFound)
	}
}

func TestServerRestartPersistence(t *testing.T) {
	idA, idB := mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB)
	statePath := filepath.Join(t.TempDir(), "state.json")
	ctx := testContext(t)

	srv1 := newControlServer(t, cfg, statePath)
	clientA1 := dialTestClient(t, srv1, idA)
	clientB1 := dialTestClient(t, srv1, idB)
	leaseA1, _, err := clientA1.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	leaseB1, _, err := clientB1.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}

	srv2 := newControlServer(t, cfg, statePath)
	clientA2 := dialTestClient(t, srv2, idA)
	clientB2 := dialTestClient(t, srv2, idB)
	leaseA2, members, err := clientA2.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	leaseB2, _, err := clientB2.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if leaseA2.VirtualIP != leaseA1.VirtualIP || leaseB2.VirtualIP != leaseB1.VirtualIP {
		t.Fatalf("restart changed leases: A %s->%s B %s->%s", leaseA1.VirtualIP, leaseA2.VirtualIP, leaseB1.VirtualIP, leaseB2.VirtualIP)
	}
	if len(members) != 2 {
		t.Fatalf("restart members = %d, want 2", len(members))
	}
}

func TestDuplicateStateIPReallocated(t *testing.T) {
	idA, idB := mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB)
	statePath := filepath.Join(t.TempDir(), "state.json")
	expires := time.Now().Add(time.Hour).Unix()
	state := &stateFile{
		Version: stateVersion,
		Networks: map[string]stateNetwork{"net-a": {Leases: map[string]stateLease{
			idA.PublicKeyHex(): {Name: "node-0", VirtualIP: "10.200.0.10", ExpiresAt: expires},
			idB.PublicKeyHex(): {Name: "node-1", VirtualIP: "10.200.0.10", ExpiresAt: expires},
		}}},
	}
	if err := saveState(statePath, state); err != nil {
		t.Fatal(err)
	}
	srv := newControlServer(t, cfg, statePath)
	ctx := testContext(t)
	leaseA, _, err := dialTestClient(t, srv, idA).Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	leaseB, members, err := dialTestClient(t, srv, idB).Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}
	if leaseA.VirtualIP == leaseB.VirtualIP {
		t.Fatalf("duplicate state IP was retained: %s", leaseA.VirtualIP)
	}
	if len(members) != 2 {
		t.Fatalf("members = %d, want 2", len(members))
	}
}

func TestUnauthorizedMemberAndReloadRemoval(t *testing.T) {
	idA, idB, idOutsider := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB)
	statePath := filepath.Join(t.TempDir(), "state.json")
	srv := newControlServer(t, cfg, statePath)
	ctx := testContext(t)
	clientA := dialTestClient(t, srv, idA)
	clientB := dialTestClient(t, srv, idB)
	clientOutsider := dialTestClient(t, srv, idOutsider)
	if _, _, err := clientOutsider.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("outsider acquire code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	if _, err := clientOutsider.Sync(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("outsider sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	leaseB, _, err := clientB.Acquire(ctx, "net-a", "")
	if err != nil {
		t.Fatal(err)
	}

	cfgWithoutB := cfg
	cfgWithoutB.Networks = append([]NetworkConfig(nil), cfg.Networks...)
	cfgWithoutB.Networks[0].Members = append([]MemberConfig(nil), cfg.Networks[0].Members[:1]...)
	if err := srv.Reload(cfgWithoutB); err != nil {
		t.Fatal(err)
	}
	leaseA, members, err := clientA.Renew(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0].PublicKey != idA.PublicKeyHex() {
		t.Fatalf("members after removal = %+v", members)
	}
	if _, _, err := clientB.Renew(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member renew code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	if _, _, err := clientB.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member acquire code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(idB.PublicKeyHex())) {
		t.Fatal("removed member remained in state file")
	}
	if leaseA.VirtualIP == "" || leaseA.VirtualIP == leaseB.VirtualIP {
		t.Fatalf("A lease changed unexpectedly: %s (B %s)", leaseA.VirtualIP, leaseB.VirtualIP)
	}
	if _, err := clientA.Sync(ctx, "net-a"); err != nil {
		t.Fatal(err)
	}
}

func TestAuthenticationFailures(t *testing.T) {
	idA := mustIdentity(t)
	cfg := testControlConfig(300, idA)
	srv := newControlServer(t, cfg, filepath.Join(t.TempDir(), "state.json"))
	addr, err := net.ResolveUDPAddr("udp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	wrongServerKey := mustIdentity(t)
	transport := newTestTransport(t)
	if client, err := Dial(ctx, transport, addr, idA, wrongServerKey.Public); err == nil {
		_ = client.Close()
		t.Fatal("client accepted a wrong control server public key")
	}

	noCertTransport := newTestTransport(t)
	noCertTLS := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		NextProtos:         []string{ALPN},
	}
	if conn, err := noCertTransport.Dial(ctx, addr, noCertTLS, clientQUICConfig()); err == nil {
		// QUIC/TLS 1.3 may surface the server's certificate request rejection
		// asynchronously; a request on this connection must still fail.
		var requestErr error
		if stream, openErr := conn.OpenStreamSync(ctx); openErr == nil {
			_ = WriteMessage(stream, Message{Version: Version, Type: TypeSync, Network: "net-a"})
			_, requestErr = ReadMessage(stream, maxResponseBytes)
			_ = stream.Close()
		} else {
			requestErr = openErr
		}
		_ = conn.CloseWithError(0, "test")
		if requestErr == nil {
			t.Fatal("control server accepted a client without a certificate")
		}
	}
}

func TestProtocolLimitsErrorsAndMalformed(t *testing.T) {
	idA := mustIdentity(t)
	cfg := testControlConfig(300, idA)
	srv := newControlServer(t, cfg, filepath.Join(t.TempDir(), "state.json"))
	ctx := testContext(t)
	client := dialTestClient(t, srv, idA)

	rawRequest := func(req Message) Message {
		t.Helper()
		stream, err := client.conn.OpenStreamSync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if err := WriteMessage(stream, req); err != nil {
			t.Fatal(err)
		}
		resp, err := ReadMessage(stream, maxResponseBytes)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := rawRequest(Message{Version: 2, Type: TypeAcquire, Network: "net-a"})
	if resp.OK || resp.ErrorCode != ErrorUnsupportedVersion {
		t.Fatalf("unsupported version response = %+v", resp)
	}
	resp = rawRequest(Message{Version: Version, Type: "bogus"})
	if resp.OK || resp.ErrorCode != ErrorUnknownRequest {
		t.Fatalf("unknown request response = %+v", resp)
	}

	// Malformed JSON and oversized request lengths are rejected.
	for _, raw := range [][]byte{
		[]byte("{not-json"),
		bytes.Repeat([]byte("x"), maxRequestBytes+1),
	} {
		stream, err := client.conn.OpenStreamSync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.SetReadDeadline(time.Now().Add(2 * time.Second))
		_ = stream.SetWriteDeadline(time.Now().Add(2 * time.Second))
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(len(raw)))
		if _, err := stream.Write(append(header[:], raw...)); err != nil {
			t.Fatal(err)
		}
		resp, err := ReadMessage(stream, maxResponseBytes)
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Close()
		if resp.OK || resp.ErrorCode != ErrorInvalidMessage {
			t.Fatalf("malformed request response = %+v", resp)
		}
	}

	var length [4]byte
	binary.BigEndian.PutUint32(length[:], maxRequestBytes+1)
	if _, err := ReadMessage(bytes.NewReader(length[:]), maxRequestBytes); err == nil {
		t.Fatal("ReadMessage accepted an oversized request")
	}
	if err := WriteMessage(&bytes.Buffer{}, Message{Version: Version, Type: "x", Error: strings.Repeat("a", maxResponseBytes)}); err == nil {
		t.Fatal("WriteMessage accepted an oversized response")
	}
}

func TestApplyLeaseValidationAndStaticCompatibility(t *testing.T) {
	idA, idB := mustIdentity(t), mustIdentity(t)
	cfg := config.Config{
		Name:       "node-a",
		VirtualIP:  "10.200.0.10",
		Rendezvous: "203.0.113.10:7778",
		ServerKey:  idB.PublicKeyHex(),
		Control:    "203.0.113.10:7780",
		ControlKey: idA.PublicKeyHex(),
		Network:    "net-a",
	}
	if err := cfg.Validate(idA.Public); err != nil {
		t.Fatalf("control config rejected: %v", err)
	}
	if cfg.VirtualIP != "" || cfg.PreferredVirtualIP != "10.200.0.10" {
		t.Fatalf("control config preferred IP = virtual=%q preferred=%q", cfg.VirtualIP, cfg.PreferredVirtualIP)
	}
	lease := Lease{Network: "net-a", PublicKey: idA.PublicKeyHex(), VirtualIP: "10.200.0.10", TTL: 300 * time.Second}
	members := []Member{
		{PublicKey: idA.PublicKeyHex(), Name: "node-0", VirtualIP: "10.200.0.10"},
		{PublicKey: idB.PublicKeyHex(), Name: "node-1", VirtualIP: "10.200.0.11"},
	}
	effective, err := ApplyLease(&cfg, idA.Public, lease, members)
	if err != nil {
		t.Fatal(err)
	}
	if effective.Control != "" || effective.ControlKey != "" || effective.Network != "" || effective.PreferredVirtualIP != "" {
		t.Fatalf("effective config still has control fields: %+v", effective)
	}
	if effective.VirtualIP != lease.VirtualIP || len(effective.Peers) != 1 || effective.Peers[0].PublicKey != idB.PublicKeyHex() {
		t.Fatalf("effective config = %+v", effective)
	}
	if err := effective.Validate(idA.Public); err != nil {
		t.Fatalf("effective config is not valid: %v", err)
	}

	badMembers := append([]Member(nil), members...)
	badMembers[1].VirtualIP = badMembers[0].VirtualIP
	if _, err := ApplyLease(&cfg, idA.Public, lease, badMembers); err == nil {
		t.Fatal("duplicate member IP was accepted")
	}
	if _, err := ApplyLease(&cfg, idA.Public, lease, members[1:]); err == nil {
		t.Fatal("member list without the local node was accepted")
	}
	badLease := lease
	badLease.PublicKey = idB.PublicKeyHex()
	if _, err := ApplyLease(&cfg, idA.Public, badLease, members); err == nil {
		t.Fatal("lease for another public key was accepted")
	}
}
