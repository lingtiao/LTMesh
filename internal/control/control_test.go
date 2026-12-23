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

func serviceIndex(services []Service) map[string]Service {
	out := make(map[string]Service, len(services))
	for _, svc := range services {
		out[svc.OwnerPublicKey+"|"+svc.Name] = svc
	}
	return out
}

func TestServicesPublishDiscoveryPersistenceAndRevocation(t *testing.T) {
	idA, idB, idC, idD := mustIdentity(t), mustIdentity(t), mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB, idC)
	statePath := filepath.Join(t.TempDir(), "state.json")
	ctx := testContext(t)
	srv1 := newControlServer(t, cfg, statePath)
	clientA := dialTestClient(t, srv1, idA)
	clientB := dialTestClient(t, srv1, idB)
	clientC := dialTestClient(t, srv1, idC)
	clientD := dialTestClient(t, srv1, idD)

	bServices := []Service{
		{Name: "web", Protocol: "tcp", Port: 8080, AllowedPeers: []string{idA.PublicKeyHex()}},
		{Name: "dns-lab", Protocol: "udp", Port: 5353, AllowedPeers: []string{idA.PublicKeyHex(), idC.PublicKeyHex()}},
		{Name: "private", Protocol: "tcp", Port: 7070},
	}
	if err := clientB.PublishServices(ctx, "net-a", bServices); err != nil {
		t.Fatalf("publish B services: %v", err)
	}
	if err := clientA.PublishServices(ctx, "net-a", []Service{{
		Name: "api", Protocol: "tcp", Port: 9090, AllowedPeers: []string{idB.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("publish A services: %v", err)
	}

	discoveredA, err := clientA.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexA := serviceIndex(discoveredA)
	for _, key := range []string{idB.PublicKeyHex() + "|web", idB.PublicKeyHex() + "|dns-lab", idA.PublicKeyHex() + "|api"} {
		if _, ok := indexA[key]; !ok {
			t.Fatalf("A discovery missing %s: %+v", key, discoveredA)
		}
	}
	if _, ok := indexA[idB.PublicKeyHex()+"|private"]; ok {
		t.Fatal("A discovery leaked B's private service")
	}
	for _, svc := range discoveredA {
		if len(svc.AllowedPeers) != 0 {
			t.Fatalf("discovery leaked allowed_peers: %+v", svc)
		}
	}

	discoveredC, err := clientC.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexC := serviceIndex(discoveredC)
	if _, ok := indexC[idB.PublicKeyHex()+"|dns-lab"]; !ok {
		t.Fatalf("C discovery missing allowed dns-lab: %+v", discoveredC)
	}
	if _, ok := indexC[idB.PublicKeyHex()+"|web"]; ok {
		t.Fatal("C discovery leaked B's web service")
	}
	if _, ok := indexC[idA.PublicKeyHex()+"|api"]; ok {
		t.Fatal("C discovery leaked A's api service")
	}

	discoveredB, err := clientB.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexB := serviceIndex(discoveredB)
	for _, key := range []string{idB.PublicKeyHex() + "|web", idB.PublicKeyHex() + "|dns-lab", idB.PublicKeyHex() + "|private", idA.PublicKeyHex() + "|api"} {
		if _, ok := indexB[key]; !ok {
			t.Fatalf("B discovery missing %s: %+v", key, discoveredB)
		}
	}
	if _, err := clientD.SyncServices(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("outsider service sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}

	state, err := loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Networks["net-a"].Services[idB.PublicKeyHex()]) != 3 {
		t.Fatalf("state B services = %+v", state.Networks["net-a"].Services[idB.PublicKeyHex()])
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []*identity.Identity{idA, idB, idC} {
		if bytes.Contains(data, []byte(hex.EncodeToString(id.Private))) {
			t.Fatal("service state contains a private key")
		}
	}

	// Owner disconnect does not silently revoke persisted metadata; the owner
	// replaces it on restart. An empty publish removes all old services.
	_ = clientB.Close()
	discoveredA, err = clientA.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredA)[idB.PublicKeyHex()+"|web"]; !ok {
		t.Fatal("owner disconnect unexpectedly removed persisted service metadata")
	}
	clientB = dialTestClient(t, srv1, idB)
	if err := clientB.PublishServices(ctx, "net-a", nil); err != nil {
		t.Fatalf("empty publish: %v", err)
	}
	discoveredA, err = clientA.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredA)[idB.PublicKeyHex()+"|web"]; ok {
		t.Fatal("empty publish left an old service visible")
	}
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Networks["net-a"].Services[idB.PublicKeyHex()]) != 0 {
		t.Fatalf("empty publish left state services: %+v", state.Networks["net-a"].Services[idB.PublicKeyHex()])
	}

	// Republish a replacement list; old services must not remain.
	if err := clientB.PublishServices(ctx, "net-a", []Service{{
		Name: "dns-lab", Protocol: "udp", Port: 5353, AllowedPeers: []string{idA.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("replacement publish: %v", err)
	}
	discoveredA, err = clientA.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexA = serviceIndex(discoveredA)
	if _, ok := indexA[idB.PublicKeyHex()+"|dns-lab"]; !ok {
		t.Fatal("replacement service missing")
	}
	if _, ok := indexA[idB.PublicKeyHex()+"|web"]; ok {
		t.Fatal("replacement left old web service")
	}

	// Owner field cannot be used to modify another node's services.
	_, err = clientB.request(ctx, Message{
		Version: Version, Type: TypePublishServices, Network: "net-a",
		OwnerPublicKey: idA.PublicKeyHex(),
		Services:       []Service{{Name: "hijack", Protocol: "tcp", Port: 9999}},
	})
	if errorCode(err) != ErrorForbidden {
		t.Fatalf("owner mismatch code = %q, want %q", errorCode(err), ErrorForbidden)
	}
	discoveredA, err = clientA.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredA)[idA.PublicKeyHex()+"|hijack"]; ok {
		t.Fatal("owner mismatch modified another node's services")
	}

	invalid := []struct {
		name     string
		services []Service
		code     string
	}{
		{"duplicate name", []Service{{Name: "x", Protocol: "tcp", Port: 1}, {Name: "x", Protocol: "udp", Port: 2}}, ErrorInvalidService},
		{"duplicate endpoint", []Service{{Name: "x", Protocol: "tcp", Port: 1}, {Name: "y", Protocol: "tcp", Port: 1}}, ErrorInvalidService},
		{"bad protocol", []Service{{Name: "x", Protocol: "icmp", Port: 1}}, ErrorInvalidService},
		{"bad port", []Service{{Name: "x", Protocol: "tcp", Port: 0}}, ErrorInvalidService},
		{"unknown allowed peer", []Service{{Name: "x", Protocol: "tcp", Port: 1, AllowedPeers: []string{idD.PublicKeyHex()}}}, ErrorUnauthorizedPeer},
		{"duplicate allowed peer", []Service{{Name: "x", Protocol: "tcp", Port: 1, AllowedPeers: []string{idA.PublicKeyHex(), idA.PublicKeyHex()}}}, ErrorInvalidService},
		{"owner in allowed peers", []Service{{Name: "x", Protocol: "tcp", Port: 1, AllowedPeers: []string{idB.PublicKeyHex()}}}, ErrorUnauthorizedPeer},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := clientB.PublishServices(ctx, "net-a", tc.services); errorCode(err) != tc.code {
				t.Fatalf("error code = %q, want %q (err=%v)", errorCode(err), tc.code, err)
			}
		})
	}
	tooMany := make([]Service, 0, config.MaxServices+1)
	for i := 0; i <= config.MaxServices; i++ {
		tooMany = append(tooMany, Service{Name: fmt.Sprintf("svc-%d", i), Protocol: "tcp", Port: 8000 + i})
	}
	if err := clientB.PublishServices(ctx, "net-a", tooMany); errorCode(err) != ErrorTooManyServices {
		t.Fatalf("too many services code = %q, want %q", errorCode(err), ErrorTooManyServices)
	}
	// Rejected publishes must leave the previous service set intact.
	discoveredA, err = clientA.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredA)[idB.PublicKeyHex()+"|dns-lab"]; !ok {
		t.Fatal("rejected publish removed the previous service")
	}

	// Restart the control service; service metadata persists.
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	srv2 := newControlServer(t, cfg, statePath)
	clientA2 := dialTestClient(t, srv2, idA)
	clientB2 := dialTestClient(t, srv2, idB)
	clientC2 := dialTestClient(t, srv2, idC)
	discoveredA, err = clientA2.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredA)[idB.PublicKeyHex()+"|dns-lab"]; !ok {
		t.Fatal("service metadata did not survive control restart")
	}
	if _, err := clientB2.SyncServices(ctx, "net-a"); err != nil {
		t.Fatal(err)
	}

	// Removing a member filters it out of allowed_peers and revokes its
	// service discovery access; removing the owner drops its services.
	cfgWithoutA := cfg
	cfgWithoutA.Networks = append([]NetworkConfig(nil), cfg.Networks...)
	cfgWithoutA.Networks[0].Members = append([]MemberConfig(nil), cfg.Networks[0].Members[1:]...)
	if err := srv2.Reload(cfgWithoutA); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA2.SyncServices(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member service sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	discoveredC, err = clientC2.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredC)[idB.PublicKeyHex()+"|dns-lab"]; ok {
		t.Fatal("removed allowed peer still saw the service")
	}
	discoveredB, err = clientB2.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredB)[idB.PublicKeyHex()+"|dns-lab"]; !ok {
		t.Fatal("owner lost its own service after allowed peer removal")
	}
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Networks["net-a"].Services[idB.PublicKeyHex()]) != 1 ||
		len(state.Networks["net-a"].Services[idB.PublicKeyHex()][0].AllowedPeers) != 0 {
		t.Fatalf("removed allowed peer remained in state: %+v", state.Networks["net-a"].Services[idB.PublicKeyHex()])
	}
	if err := clientB2.PublishServices(ctx, "net-a", []Service{{
		Name: "dns-lab", Protocol: "udp", Port: 5353, AllowedPeers: []string{idC.PublicKeyHex()},
	}}); err != nil {
		t.Fatal(err)
	}
	discoveredC, err = clientC2.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredC)[idB.PublicKeyHex()+"|dns-lab"]; !ok {
		t.Fatal("newly authorized peer did not see the service")
	}

	cfgWithoutB := cfg
	cfgWithoutB.Networks = append([]NetworkConfig(nil), cfg.Networks...)
	cfgWithoutB.Networks[0].Members = []MemberConfig{
		cfg.Networks[0].Members[0],
		cfg.Networks[0].Members[2],
	}
	if err := srv2.Reload(cfgWithoutB); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB2.SyncServices(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed owner service sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	discoveredC, err = clientC2.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredC)[idB.PublicKeyHex()+"|dns-lab"]; ok {
		t.Fatal("removed owner's service remained visible")
	}
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Networks["net-a"].Services[idB.PublicKeyHex()]) != 0 {
		t.Fatalf("removed owner's service remained in state: %+v", state.Networks["net-a"].Services[idB.PublicKeyHex()])
	}
}

func TestServicesNetworkIsolationAndLimits(t *testing.T) {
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
	if err := clientA.PublishServices(ctx, "net-a", []Service{{
		Name: "api", Protocol: "tcp", Port: 8080, AllowedPeers: []string{idB.PublicKeyHex()},
	}}); err != nil {
		t.Fatal(err)
	}
	discoveredB, err := clientB.SyncServices(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredB)[idA.PublicKeyHex()+"|api"]; !ok {
		t.Fatal("net-a service missing for authorized member")
	}
	discoveredA, err := clientA.SyncServices(ctx, "net-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := serviceIndex(discoveredA)[idA.PublicKeyHex()+"|api"]; ok {
		t.Fatal("net-a service leaked into net-b")
	}
	if _, err := clientB.SyncServices(ctx, "net-b"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("cross-network service sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	if _, err := clientC.SyncServices(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("cross-network service sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
}

func TestServicesNetworkLimit(t *testing.T) {
	ids := make([]*identity.Identity, 17)
	for i := range ids {
		ids[i] = mustIdentity(t)
	}
	cfg := testControlConfig(300, ids...)
	srv := newControlServer(t, cfg, filepath.Join(t.TempDir(), "state.json"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	clients := make([]*Client, len(ids))
	for i, id := range ids {
		clients[i] = dialTestClient(t, srv, id)
	}
	for i := 0; i < 16; i++ {
		services := make([]Service, 0, config.MaxServices)
		for j := 0; j < config.MaxServices; j++ {
			services = append(services, Service{Name: fmt.Sprintf("svc-%d", j), Protocol: "tcp", Port: 8000 + j})
		}
		if err := clients[i].PublishServices(ctx, "net-a", services); err != nil {
			t.Fatalf("owner %d publish: %v", i, err)
		}
	}
	if err := clients[16].PublishServices(ctx, "net-a", []Service{{Name: "overflow", Protocol: "tcp", Port: 9000}}); errorCode(err) != ErrorTooManyServices {
		t.Fatalf("network service limit code = %q, want %q", errorCode(err), ErrorTooManyServices)
	}
}

func routeIndex(routes []Route) map[string]Route {
	out := make(map[string]Route, len(routes))
	for _, route := range routes {
		out[route.OwnerPublicKey+"|"+route.Name] = route
	}
	return out
}

func waitRouteVisible(t *testing.T, ctx context.Context, client *Client, network, key string, want bool) []Route {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		routes, err := client.SyncRoutes(ctx, network)
		if err != nil {
			t.Fatal(err)
		}
		_, present := routeIndex(routes)[key]
		if present == want {
			return routes
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("route %s visibility = %v, want %v: %+v", key, present, want, routes)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRoutesPublishDiscoveryPersistenceAndRevocation(t *testing.T) {
	idA, idB, idC, idD := mustIdentity(t), mustIdentity(t), mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB, idC)
	statePath := filepath.Join(t.TempDir(), "state.json")
	ctx := testContext(t)
	srv1 := newControlServer(t, cfg, statePath)
	clientA := dialTestClient(t, srv1, idA)
	clientB := dialTestClient(t, srv1, idB)
	clientC := dialTestClient(t, srv1, idC)
	clientD := dialTestClient(t, srv1, idD)

	bRoutes := []Route{
		{Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{idA.PublicKeyHex()}, Masquerade: true},
		{Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{idA.PublicKeyHex(), idC.PublicKeyHex()}},
		{Name: "private", CIDR: "192.168.9.0/24"},
	}
	if err := clientB.PublishRoutes(ctx, "net-a", "eth1", bRoutes); err != nil {
		t.Fatalf("publish B routes: %v", err)
	}
	if err := clientA.PublishRoutes(ctx, "net-a", "eth0", []Route{{
		Name: "office-a", CIDR: "10.50.0.0/24", AllowedPeers: []string{idB.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("publish A routes: %v", err)
	}
	discoveredA, err := clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexA := routeIndex(discoveredA)
	for _, key := range []string{idB.PublicKeyHex() + "|office", idB.PublicKeyHex() + "|lab", idA.PublicKeyHex() + "|office-a"} {
		if _, ok := indexA[key]; !ok {
			t.Fatalf("A route discovery missing %s: %+v", key, discoveredA)
		}
	}
	if _, ok := indexA[idB.PublicKeyHex()+"|private"]; ok {
		t.Fatal("A discovery leaked B's private route")
	}
	for _, route := range discoveredA {
		if len(route.AllowedPeers) != 0 {
			t.Fatalf("route discovery leaked allowed_peers: %+v", route)
		}
	}
	discoveredC, err := clientC.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexC := routeIndex(discoveredC)
	if _, ok := indexC[idB.PublicKeyHex()+"|lab"]; !ok {
		t.Fatalf("C discovery missing lab route: %+v", discoveredC)
	}
	if _, ok := indexC[idB.PublicKeyHex()+"|office"]; ok {
		t.Fatal("C discovery leaked B's office route")
	}
	if _, ok := indexC[idA.PublicKeyHex()+"|office-a"]; ok {
		t.Fatal("C discovery leaked A's route")
	}
	discoveredB, err := clientB.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	indexB := routeIndex(discoveredB)
	for _, key := range []string{idB.PublicKeyHex() + "|office", idB.PublicKeyHex() + "|lab", idB.PublicKeyHex() + "|private", idA.PublicKeyHex() + "|office-a"} {
		if _, ok := indexB[key]; !ok {
			t.Fatalf("B route discovery missing %s: %+v", key, discoveredB)
		}
	}
	if _, err := clientD.SyncRoutes(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("outsider route sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	state, err := loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	gateway := state.Networks["net-a"].Gateways[idB.PublicKeyHex()]
	if gateway.LANInterface != "eth1" || len(gateway.Routes) != 3 {
		t.Fatalf("state gateway = %+v", gateway)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []*identity.Identity{idA, idB, idC} {
		if bytes.Contains(data, []byte(hex.EncodeToString(id.Private))) {
			t.Fatal("route state contains a private key")
		}
	}

	// Owner disconnect removes current route visibility immediately but keeps
	// the last-published metadata in state; a reconnect starts unpublished
	// until it republishes. An empty publish removes all old metadata.
	_ = clientB.Close()
	waitRouteVisible(t, ctx, clientA, "net-a", idB.PublicKeyHex()+"|office", false)
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Networks["net-a"].Gateways[idB.PublicKeyHex()]; len(got.Routes) != 3 {
		t.Fatalf("owner disconnect lost persisted route metadata: %+v", got)
	}
	clientB = dialTestClient(t, srv1, idB)
	discoveredA, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idB.PublicKeyHex()+"|office"]; ok {
		t.Fatal("reconnected gateway was visible before it republished routes")
	}
	if err := clientB.PublishRoutes(ctx, "net-a", "", nil); err != nil {
		t.Fatalf("empty route publish: %v", err)
	}
	discoveredA, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idB.PublicKeyHex()+"|office"]; ok {
		t.Fatal("empty route publish left an old route visible")
	}
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Networks["net-a"].Gateways[idB.PublicKeyHex()].Routes) != 0 {
		t.Fatalf("empty route publish left state: %+v", state.Networks["net-a"].Gateways[idB.PublicKeyHex()])
	}
	if err := clientB.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{idA.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("replacement route publish: %v", err)
	}
	_, err = clientB.request(ctx, Message{
		Version: Version, Type: TypePublishRoutes, Network: "net-a",
		OwnerPublicKey: idA.PublicKeyHex(), LANInterface: "eth1",
		Routes: []Route{{Name: "hijack", CIDR: "198.18.0.0/15"}},
	})
	if errorCode(err) != ErrorForbidden {
		t.Fatalf("route owner mismatch code = %q, want %q", errorCode(err), ErrorForbidden)
	}
	discoveredA, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idA.PublicKeyHex()+"|hijack"]; ok {
		t.Fatal("route owner mismatch modified another node's routes")
	}

	invalid := []struct {
		name         string
		lanInterface string
		routes       []Route
		code         string
	}{
		{"missing interface", "", []Route{{Name: "x", CIDR: "192.168.20.0/24"}}, ErrorInvalidRoute},
		{"default route", "eth1", []Route{{Name: "x", CIDR: "0.0.0.0/0"}}, ErrorInvalidRoute},
		{"reserved route", "eth1", []Route{{Name: "x", CIDR: "224.0.0.0/4"}}, ErrorInvalidRoute},
		{"duplicate name", "eth1", []Route{{Name: "x", CIDR: "192.168.20.0/24"}, {Name: "x", CIDR: "192.168.21.0/24"}}, ErrorInvalidRoute},
		{"duplicate own CIDR", "eth1", []Route{{Name: "x", CIDR: "192.168.20.0/24"}, {Name: "y", CIDR: "192.168.20.0/24"}}, ErrorRouteConflict},
		{"unknown allowed peer", "eth1", []Route{{Name: "x", CIDR: "192.168.20.0/24", AllowedPeers: []string{idD.PublicKeyHex()}}}, ErrorUnauthorizedPeer},
		{"duplicate allowed peer", "eth1", []Route{{Name: "x", CIDR: "192.168.20.0/24", AllowedPeers: []string{idA.PublicKeyHex(), idA.PublicKeyHex()}}}, ErrorInvalidRoute},
		{"owner allowed peer", "eth1", []Route{{Name: "x", CIDR: "192.168.20.0/24", AllowedPeers: []string{idB.PublicKeyHex()}}}, ErrorUnauthorizedPeer},
		{"overlay overlap", "eth1", []Route{{Name: "x", CIDR: "10.200.0.0/25"}}, ErrorRouteConflict},
		{"other gateway overlap", "eth1", []Route{{Name: "x", CIDR: "10.50.0.0/24"}}, ErrorRouteConflict},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := clientB.PublishRoutes(ctx, "net-a", tc.lanInterface, tc.routes); errorCode(err) != tc.code {
				t.Fatalf("error code = %q, want %q (err=%v)", errorCode(err), tc.code, err)
			}
		})
	}
	tooMany := make([]Route, 0, config.MaxLANRoutes+1)
	for i := 0; i <= config.MaxLANRoutes; i++ {
		tooMany = append(tooMany, Route{Name: fmt.Sprintf("r-%d", i), CIDR: fmt.Sprintf("10.%d.0.0/16", i+100)})
	}
	if err := clientB.PublishRoutes(ctx, "net-a", "eth1", tooMany); errorCode(err) != ErrorTooManyRoutes {
		t.Fatalf("too many routes code = %q, want %q", errorCode(err), ErrorTooManyRoutes)
	}
	discoveredA, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idB.PublicKeyHex()+"|lab"]; !ok {
		t.Fatal("rejected route publish removed the previous route")
	}

	// Restart preserves last-published route metadata but not active
	// authorization: no gateway is connected yet, so sync_routes is empty
	// until the gateway reconnects and publishes on its current connection.
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	srv2 := newControlServer(t, cfg, statePath)
	clientA2 := dialTestClient(t, srv2, idA)
	clientB2 := dialTestClient(t, srv2, idB)
	clientC2 := dialTestClient(t, srv2, idC)
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Networks["net-a"].Gateways[idB.PublicKeyHex()]; len(got.Routes) != 1 || got.Routes[0].CIDR != "172.16.5.0/24" {
		t.Fatalf("route metadata did not survive control restart: %+v", got)
	}
	discoveredA, err = clientA2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idB.PublicKeyHex()+"|lab"]; ok {
		t.Fatal("persisted route was returned as active after control restart")
	}
	discoveredB, err = clientB2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredB)[idB.PublicKeyHex()+"|lab"]; ok {
		t.Fatal("gateway reconnected before publish but already saw its old route as active")
	}
	discoveredC, err = clientC2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredC)[idB.PublicKeyHex()+"|lab"]; ok {
		t.Fatal("persisted route was returned to C after control restart before gateway republished")
	}
	if err := clientB2.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{idA.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("republish after reconnect: %v", err)
	}
	discoveredA, err = clientA2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idB.PublicKeyHex()+"|lab"]; !ok {
		t.Fatal("current publication after reconnect was not visible")
	}
	discoveredC, err = clientC2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredC)[idB.PublicKeyHex()+"|lab"]; ok {
		t.Fatal("old C authorization from persisted metadata survived replacement publication")
	}

	// Removing a member filters it from allowed_peers and its route ownership;
	// removing the gateway removes its routes.
	cfgWithoutA := cfg
	cfgWithoutA.Networks = append([]NetworkConfig(nil), cfg.Networks...)
	cfgWithoutA.Networks[0].Members = append([]MemberConfig(nil), cfg.Networks[0].Members[1:]...)
	if err := srv2.Reload(cfgWithoutA); err != nil {
		t.Fatal(err)
	}
	if _, err := clientA2.SyncRoutes(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member route sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	discoveredC, err = clientC2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredC)[idB.PublicKeyHex()+"|lab"]; ok {
		t.Fatal("removed allowed peer still saw the route")
	}
	discoveredB, err = clientB2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredB)[idB.PublicKeyHex()+"|lab"]; !ok {
		t.Fatal("owner lost its own route after allowed peer removal")
	}
	state, err = loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Networks["net-a"].Gateways[idB.PublicKeyHex()]; len(got.Routes) != 1 || len(got.Routes[0].AllowedPeers) != 0 {
		t.Fatalf("removed allowed peer remained in route state: %+v", got)
	}
	if _, ok := state.Networks["net-a"].Gateways[idA.PublicKeyHex()]; ok {
		t.Fatal("removed gateway's routes remained in state")
	}
	if err := clientB2.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{idC.PublicKeyHex()},
	}}); err != nil {
		t.Fatal(err)
	}
	discoveredC, err = clientC2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredC)[idB.PublicKeyHex()+"|lab"]; !ok {
		t.Fatal("newly authorized peer did not see the route")
	}
	cfgWithoutB := cfg
	cfgWithoutB.Networks = append([]NetworkConfig(nil), cfg.Networks...)
	cfgWithoutB.Networks[0].Members = []MemberConfig{
		cfg.Networks[0].Members[0],
		cfg.Networks[0].Members[2],
	}
	if err := srv2.Reload(cfgWithoutB); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB2.SyncRoutes(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed gateway route sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	discoveredC, err = clientC2.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredC)[idB.PublicKeyHex()+"|lab"]; ok {
		t.Fatal("removed gateway's route remained visible")
	}
}

func TestRouteActiveConnectionLifecycle(t *testing.T) {
	idA, idB, idC := mustIdentity(t), mustIdentity(t), mustIdentity(t)
	cfg := testControlConfig(300, idA, idB, idC)
	statePath := filepath.Join(t.TempDir(), "state.json")
	ctx := testContext(t)
	srv := newControlServer(t, cfg, statePath)
	clientA := dialTestClient(t, srv, idA)
	clientC := dialTestClient(t, srv, idC)
	b1 := dialTestClient(t, srv, idB)
	officeForAC := []Route{{
		Name: "office", CIDR: "192.168.2.0/24",
		AllowedPeers: []string{idA.PublicKeyHex(), idC.PublicKeyHex()},
		Masquerade:   true,
	}}
	if err := b1.PublishRoutes(ctx, "net-a", "eth1", officeForAC); err != nil {
		t.Fatal(err)
	}
	discovered, err := clientA.SyncRoutes(ctx, "net-a")
	if err != nil || len(routeIndex(discovered)) != 1 {
		t.Fatalf("initial A discovery = %+v, %v", discovered, err)
	}

	// A new connection for the same gateway supersedes the old connection
	// before it publishes anything: old routes must immediately stop being
	// returned and the old connection may not publish over the new one.
	b2 := dialTestClient(t, srv, idB)
	discovered, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	// The reconnect handshake may complete just before the server's accept
	// handler records the new connection; a request on that connection
	// synchronizes with it. The old route must still be hidden from A.
	if routes, err := b2.SyncRoutes(ctx, "net-a"); err != nil {
		t.Fatal(err)
	} else if _, ok := routeIndex(routes)[idB.PublicKeyHex()+"|office"]; ok {
		t.Fatalf("reconnected gateway saw old route before republishing: %+v", routes)
	}
	for _, client := range []*Client{clientA, clientC} {
		discovered, err = client.SyncRoutes(ctx, "net-a")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := routeIndex(discovered)[idB.PublicKeyHex()+"|office"]; ok {
			t.Fatalf("old route stayed active after gateway reconnect without publish: %+v", discovered)
		}
	}
	if err := b1.PublishRoutes(ctx, "net-a", "eth1", officeForAC); errorCode(err) != ErrorStaleConnection {
		t.Fatalf("old connection publish code = %q, want %q (err=%v)", errorCode(err), ErrorStaleConnection, err)
	}
	if err := b2.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{idA.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("new connection publish: %v", err)
	}
	discovered, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discovered)[idB.PublicKeyHex()+"|office"]; !ok {
		t.Fatal("new connection route was not visible to A")
	}
	discovered, err = clientC.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discovered)[idB.PublicKeyHex()+"|office"]; ok {
		t.Fatal("new allowed_peers list did not revoke C's route")
	}
	_ = b1.Close()
	discovered, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discovered)[idB.PublicKeyHex()+"|office"]; !ok {
		t.Fatal("old connection close removed the new connection's active route")
	}
	_ = b2.Close()
	waitRouteVisible(t, ctx, clientA, "net-a", idB.PublicKeyHex()+"|office", false)
	state, err := loadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Networks["net-a"].Gateways[idB.PublicKeyHex()]; len(got.Routes) != 1 {
		t.Fatalf("persisted route metadata was lost on disconnect: %+v", got)
	}
	rawState, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawState, []byte("activeConn")) || bytes.Contains(rawState, []byte("active_conn")) {
		t.Fatal("active connection state was persisted")
	}

	// A different gateway may publish the same CIDR while the old gateway is
	// disconnected: persisted old metadata must not block current publication.
	if err := clientA.PublishRoutes(ctx, "net-a", "eth0", []Route{{
		Name: "office-a", CIDR: "192.168.2.0/24", AllowedPeers: []string{idB.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("new gateway conflicted with inactive persisted route: %v", err)
	}
	b3 := dialTestClient(t, srv, idB)
	discovered, err = b3.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discovered)[idA.PublicKeyHex()+"|office-a"]; !ok {
		t.Fatal("reconnected B did not see A's active route")
	}
	if err := b3.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{idA.PublicKeyHex()},
	}}); errorCode(err) != ErrorRouteConflict {
		t.Fatalf("publish conflicting with active gateway code = %q, want %q", errorCode(err), ErrorRouteConflict)
	}
	// Its own stale persisted CIDR must not block a different new route.
	if err := b3.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "lab", CIDR: "172.16.5.0/24", AllowedPeers: []string{idA.PublicKeyHex()},
	}}); err != nil {
		t.Fatalf("publish different route after reconnect: %v", err)
	}
	discovered, err = clientA.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	index := routeIndex(discovered)
	if _, ok := index[idB.PublicKeyHex()+"|lab"]; !ok {
		t.Fatal("replacement route after reconnect is missing")
	}
	if _, ok := index[idB.PublicKeyHex()+"|office"]; ok {
		t.Fatal("old persisted route survived replacement publication")
	}
}

func TestRoutesNetworkIsolationAndLimit(t *testing.T) {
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
	if err := clientA.PublishRoutes(ctx, "net-a", "eth1", []Route{{
		Name: "office", CIDR: "192.168.2.0/24", AllowedPeers: []string{idB.PublicKeyHex()},
	}}); err != nil {
		t.Fatal(err)
	}
	discoveredB, err := clientB.SyncRoutes(ctx, "net-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredB)[idA.PublicKeyHex()+"|office"]; !ok {
		t.Fatal("net-a route missing for authorized member")
	}
	discoveredA, err := clientA.SyncRoutes(ctx, "net-b")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := routeIndex(discoveredA)[idA.PublicKeyHex()+"|office"]; ok {
		t.Fatal("net-a route leaked into net-b")
	}
	if _, err := clientB.SyncRoutes(ctx, "net-b"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("cross-network route sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
	if _, err := clientC.SyncRoutes(ctx, "net-a"); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("cross-network route sync code = %q, want %q", errorCode(err), ErrorUnauthorized)
	}
}

func TestRoutesNetworkLimit(t *testing.T) {
	ids := make([]*identity.Identity, 17)
	for i := range ids {
		ids[i] = mustIdentity(t)
	}
	cfg := testControlConfig(300, ids...)
	srv := newControlServer(t, cfg, filepath.Join(t.TempDir(), "state.json"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	clients := make([]*Client, len(ids))
	for i, id := range ids {
		clients[i] = dialTestClient(t, srv, id)
	}
	for i := 0; i < 16; i++ {
		routes := make([]Route, 0, config.MaxLANRoutes)
		for j := 0; j < config.MaxLANRoutes; j++ {
			routes = append(routes, Route{Name: fmt.Sprintf("r-%d", j), CIDR: fmt.Sprintf("10.%d.%d.0/24", i+1, j)})
		}
		if err := clients[i].PublishRoutes(ctx, "net-a", "eth1", routes); err != nil {
			t.Fatalf("owner %d publish: %v", i, err)
		}
	}
	if err := clients[16].PublishRoutes(ctx, "net-a", "eth1", []Route{{Name: "overflow", CIDR: "10.50.0.0/24"}}); errorCode(err) != ErrorTooManyRoutes {
		t.Fatalf("network route limit code = %q, want %q", errorCode(err), ErrorTooManyRoutes)
	}
}

func TestApplyRoutesValidation(t *testing.T) {
	idA, idB, idC, idD := mustIdentity(t), mustIdentity(t), mustIdentity(t), mustIdentity(t)
	base := config.Config{
		Name:         "node-a",
		VirtualIP:    "10.200.0.10",
		Rendezvous:   "203.0.113.10:7778",
		ServerKey:    idB.PublicKeyHex(),
		Relay:        "203.0.113.10:7779",
		RelayKey:     idB.PublicKeyHex(),
		LANInterface: "eth1",
		Peers: []config.Peer{
			{Name: "node-b", PublicKey: idB.PublicKeyHex(), VirtualIP: "10.200.0.11"},
			{Name: "node-c", PublicKey: idC.PublicKeyHex(), VirtualIP: "10.200.0.12"},
		},
		LANRoutes: []config.LANRoute{{
			Name: "own", CIDR: "10.30.0.0/24", AllowedPeers: []string{idB.PublicKeyHex()},
		}},
	}
	if err := base.Validate(idA.Public); err != nil {
		t.Fatalf("base config: %v", err)
	}
	routes := []Route{
		{OwnerPublicKey: idB.PublicKeyHex(), Name: "office", CIDR: "192.168.2.0/24", Masquerade: true},
		{OwnerPublicKey: idC.PublicKeyHex(), Name: "lab", CIDR: "172.16.5.0/24"},
		{OwnerPublicKey: idA.PublicKeyHex(), Name: "own", CIDR: "10.30.0.0/24", Masquerade: true},
		{OwnerPublicKey: idD.PublicKeyHex(), Name: "unknown-owner", CIDR: "192.168.30.0/24"},
	}
	effective, err := ApplyRoutes(&base, idA.Public, routes)
	if err != nil {
		t.Fatalf("ApplyRoutes: %v", err)
	}
	if len(effective.Peers[0].LANRoutes) != 1 || effective.Peers[0].LANRoutes[0] != "192.168.2.0/24" {
		t.Fatalf("B LAN routes = %v", effective.Peers[0].LANRoutes)
	}
	if len(effective.Peers[1].LANRoutes) != 1 || effective.Peers[1].LANRoutes[0] != "172.16.5.0/24" {
		t.Fatalf("C LAN routes = %v", effective.Peers[1].LANRoutes)
	}
	cleared, err := ApplyRoutes(effective, idA.Public, nil)
	if err != nil {
		t.Fatalf("ApplyRoutes clear: %v", err)
	}
	if len(cleared.Peers[0].LANRoutes) != 0 || len(cleared.Peers[1].LANRoutes) != 0 {
		t.Fatalf("cleared B/C LAN routes = %v / %v", cleared.Peers[0].LANRoutes, cleared.Peers[1].LANRoutes)
	}
	if !RoutesEqual(routes, routes) || RoutesEqual(routes, routes[:2]) || !RoutesEqual(nil, []Route{}) {
		t.Fatal("RoutesEqual route-change detection is incorrect")
	}
	if _, err := ApplyRoutes(&base, idA.Public, []Route{
		{OwnerPublicKey: idB.PublicKeyHex(), Name: "office", CIDR: "192.168.2.0/24"},
		{OwnerPublicKey: idC.PublicKeyHex(), Name: "lab", CIDR: "192.168.2.128/25"},
	}); err == nil {
		t.Fatal("overlapping gateway routes were accepted")
	}
	if _, err := ApplyRoutes(&base, idA.Public, []Route{
		{OwnerPublicKey: idB.PublicKeyHex(), Name: "overlay", CIDR: "10.200.0.0/24"},
	}); err == nil {
		t.Fatal("route overlapping overlay was accepted")
	}
	if _, err := ApplyRoutes(&base, idA.Public, []Route{
		{OwnerPublicKey: idB.PublicKeyHex(), Name: "spoof", CIDR: "192.168.2.0/24", AllowedPeers: []string{idA.PublicKeyHex()}},
	}); err == nil {
		t.Fatal("route discovery with allowed_peers was accepted")
	}
	if _, err := ApplyRoutes(&base, idA.Public, []Route{
		{OwnerPublicKey: idB.PublicKeyHex(), Name: "default", CIDR: "0.0.0.0/0"},
	}); err == nil {
		t.Fatal("default route was accepted")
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

	cfgWithService := cfg
	cfgWithService.Services = []config.Service{{
		Name: "web", Protocol: "tcp", Port: 8080, AllowedPeers: []string{idB.PublicKeyHex()},
	}}
	if _, err := ApplyLease(&cfgWithService, idA.Public, lease, members); err != nil {
		t.Fatalf("service with synced allowed peer rejected: %v", err)
	}
	idC := mustIdentity(t)
	cfgWithService.Services[0].AllowedPeers = []string{idC.PublicKeyHex()}
	if _, err := ApplyLease(&cfgWithService, idA.Public, lease, members); err == nil {
		t.Fatal("service allowed peer outside synced members was accepted")
	}
}
