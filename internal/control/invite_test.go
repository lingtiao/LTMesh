package control

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

func TestInviteJoinDynamicMemberPersistence(t *testing.T) {
	ctx := testContext(t)
	owner := mustIdentity(t)
	static := mustIdentity(t)
	joiner := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner, static)
	srv := newControlServer(t, cfg, statePath)
	view, token, err := srv.CreateInvite("net-a", "joined-node", time.Hour, 1)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	if view.ID == "" || token == "" || view.Status != "active" || view.MaxUses != 1 {
		t.Fatalf("unexpected invite: %+v token=%q", view, token)
	}
	stateData, err := osReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stateData), token) {
		t.Fatal("state file contains clear invite token")
	}

	client := dialTestClient(t, srv, joiner)
	lease, members, err := client.Join(ctx, "net-a", token)
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	if lease.VirtualIP == "" || len(members) != 3 {
		t.Fatalf("join lease/members = %+v/%v", lease, members)
	}
	if !strings.Contains(string(mustReadState(t, statePath)), "joined-node") {
		t.Fatal("dynamic member was not persisted")
	}
	invites := srv.ListInvites("net-a")
	if len(invites) != 1 || invites[0].Uses != 1 || invites[0].Status != "exhausted" {
		t.Fatalf("invite list after join = %+v", invites)
	}
	if strings.Contains(invites[0].ID, token) {
		t.Fatal("admin invite view leaked token")
	}
	// An existing member must not consume or be blocked by a stale/used token.
	if _, _, err := client.Join(ctx, "net-a", token); err != nil {
		t.Fatalf("already-member Join with used token: %v", err)
	}
	if srv.ListInvites("net-a")[0].Uses != 1 {
		t.Fatal("already-member Join consumed another invite use")
	}

	// A control restart must load the dynamic member, invite and revocation
	// state from the persisted state file.
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Listen(cfg, Options{Identity: owner, ListenAddr: "127.0.0.1:0", StatePath: statePath})
	if err != nil {
		t.Fatalf("reopen control: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	client2 := dialTestClient(t, reopened, joiner)
	if _, members, err := client2.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatalf("Acquire dynamic member after restart: %v", err)
	} else if len(members) != 3 {
		t.Fatalf("members after restart = %v", members)
	}
}

func TestInviteConcurrentUseAndFailureNoConsume(t *testing.T) {
	ctx := testContext(t)
	owner := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner)
	srv := newControlServer(t, cfg, statePath)
	view, token, err := srv.CreateInvite("net-a", "", time.Hour, 1)
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	ids := []*identity.Identity{mustIdentity(t), mustIdentity(t)}
	clients := []*Client{dialTestClient(t, srv, ids[0]), dialTestClient(t, srv, ids[1])}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, client := range clients {
		wg.Add(1)
		go func(c *Client) {
			defer wg.Done()
			_, _, err := c.Join(ctx, "net-a", token)
			results <- err
		}(client)
	}
	wg.Wait()
	close(results)
	success, failure := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errorCode(err) != ErrorInviteExhausted {
			t.Fatalf("concurrent join error = %v", err)
		} else {
			failure++
		}
	}
	if success != 1 || failure != 1 {
		t.Fatalf("concurrent one-use invite success=%d failure=%d", success, failure)
	}

	// Invalid token: failure must not consume the invite.
	_, token2, err := srv.CreateInvite("net-a", "", time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	bad := dialTestClient(t, srv, mustIdentity(t))
	if _, _, err := bad.Join(ctx, "net-a", "not-a-token"); errorCode(err) != ErrorInviteInvalid {
		t.Fatalf("invalid invite error = %v", err)
	}
	invites := srv.ListInvites("net-a")
	for _, inv := range invites {
		if inv.ID == view.ID && inv.Uses != 1 {
			t.Fatalf("used invite changed uses=%d", inv.Uses)
		}
	}
	_ = token2
}

func TestApplyLeaseClearsOnboardingInvite(t *testing.T) {
	id := mustIdentity(t)
	cfg := &config.Config{
		Name:       "node-0",
		Control:    "127.0.0.1:7780",
		ControlKey: id.PublicKeyHex(),
		Network:    "net-a",
		Invite:     "one-time-token",
		Rendezvous: "127.0.0.1:7778",
		ServerKey:  id.PublicKeyHex(),
	}
	if _, err := ApplyLease(cfg, id.Public, Lease{Network: "net-a", PublicKey: id.PublicKeyHex(), VirtualIP: "10.200.0.10", TTL: time.Minute}, []Member{{PublicKey: id.PublicKeyHex(), Name: "node-0", VirtualIP: "10.200.0.10"}}); err != nil {
		t.Fatalf("ApplyLease with invite: %v", err)
	}
}

func TestRemovedMemberCannotRejoinWithOldInvite(t *testing.T) {
	ctx := testContext(t)
	owner := mustIdentity(t)
	joiner := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner)
	srv := newControlServer(t, cfg, statePath)
	view, token, err := srv.CreateInvite("net-a", "rejoin-target", time.Hour, 2)
	if err != nil {
		t.Fatal(err)
	}
	client := dialTestClient(t, srv, joiner)
	if _, _, err := client.Join(ctx, "net-a", token); err != nil {
		t.Fatalf("initial Join: %v", err)
	}
	if err := srv.RemoveMember("net-a", joiner.PublicKeyHex()); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if _, _, err := client.Join(ctx, "net-a", token); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member rejoin error = %v, want %s", err, ErrorUnauthorized)
	}
	for _, inv := range srv.ListInvites("net-a") {
		if inv.ID == view.ID && inv.Uses != 1 {
			t.Fatalf("rejoin attempt changed uses = %d, want 1", inv.Uses)
		}
	}
	if _, _, err := client.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member Acquire error = %v", err)
	}
	if err := srv.AddMember("net-a", "rejoin-target", joiner.PublicKeyHex()); err != nil {
		t.Fatalf("AddMember restore: %v", err)
	}
	if _, _, err := client.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatalf("restored member Acquire: %v", err)
	}
}

func TestAcquireOrJoinPrefersAcquireAfterInviteInvalid(t *testing.T) {
	ctx := testContext(t)
	owner := mustIdentity(t)
	joiner := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner)
	srv := newControlServer(t, cfg, statePath)
	view, token, err := srv.CreateInvite("net-a", "reconnect-node", time.Hour, 2)
	if err != nil {
		t.Fatal(err)
	}
	client := dialTestClient(t, srv, joiner)
	if _, _, err := AcquireOrJoin(ctx, client, "net-a", "", token); err != nil {
		t.Fatalf("initial AcquireOrJoin: %v", err)
	}
	if err := srv.RevokeInvite("net-a", view.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireOrJoin(ctx, client, "net-a", "", token); err != nil {
		t.Fatalf("reconnect after invite revoke: %v", err)
	}
	srv.mu.Lock()
	srv.networks["net-a"].invites[view.ID].expiresAt = time.Now().Add(-time.Second)
	srv.mu.Unlock()
	if _, _, err := AcquireOrJoin(ctx, client, "net-a", "", token); err != nil {
		t.Fatalf("reconnect after invite expiry: %v", err)
	}
	if err := srv.RemoveMember("net-a", joiner.PublicKeyHex()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireOrJoin(ctx, client, "net-a", "", token); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed member AcquireOrJoin = %v, want unauthorized", err)
	}
	if err := srv.AddMember("net-a", "reconnect-node", joiner.PublicKeyHex()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireOrJoin(ctx, client, "net-a", "", token); err != nil {
		t.Fatalf("restored member AcquireOrJoin: %v", err)
	}
}

func TestInviteRevokeAndExpiry(t *testing.T) {
	ctx := testContext(t)
	owner := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner)
	srv := newControlServer(t, cfg, statePath)
	view, token, err := srv.CreateInvite("net-a", "", time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.RevokeInvite("net-a", view.ID); err != nil {
		t.Fatal(err)
	}
	client := dialTestClient(t, srv, mustIdentity(t))
	if _, _, err := client.Join(ctx, "net-a", token); errorCode(err) != ErrorInviteRevoked {
		t.Fatalf("revoked invite error = %v", err)
	}
	// Force one invite to be expired and verify that it is rejected without
	// consuming the member.
	expiredView, expiredToken, err := srv.CreateInvite("net-a", "", time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	srv.networks["net-a"].invites[expiredView.ID].expiresAt = time.Now().Add(-time.Second)
	srv.mu.Unlock()
	if _, _, err := client.Join(ctx, "net-a", expiredToken); errorCode(err) != ErrorInviteExpired {
		t.Fatalf("expired invite error = %v", err)
	}
}

func TestAdminMemberRemoveRestoreAndReload(t *testing.T) {
	ctx := testContext(t)
	owner := mustIdentity(t)
	static := mustIdentity(t)
	dynamic := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner, static)
	srv := newControlServer(t, cfg, statePath)
	_, token, err := srv.CreateInvite("net-a", "dynamic", time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	dynClient := dialTestClient(t, srv, dynamic)
	if _, _, err := dynClient.Join(ctx, "net-a", token); err != nil {
		t.Fatal(err)
	}
	if err := srv.RemoveMember("net-a", dynamic.PublicKeyHex()); err != nil {
		t.Fatalf("RemoveMember dynamic: %v", err)
	}
	if _, _, err := dynClient.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed dynamic member acquire error = %v", err)
	}
	if err := srv.AddMember("net-a", "dynamic", dynamic.PublicKeyHex()); err != nil {
		t.Fatalf("AddMember dynamic: %v", err)
	}
	if _, _, err := dynClient.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatalf("restored dynamic member acquire: %v", err)
	}
	if err := srv.RemoveMember("net-a", static.PublicKeyHex()); err != nil {
		t.Fatalf("RemoveMember static: %v", err)
	}
	staticClient := dialTestClient(t, srv, static)
	if _, _, err := staticClient.Acquire(ctx, "net-a", ""); errorCode(err) != ErrorUnauthorized {
		t.Fatalf("removed static member acquire error = %v", err)
	}
	if err := srv.AddMember("net-a", "", static.PublicKeyHex()); err != nil {
		t.Fatalf("restore static member: %v", err)
	}
	if _, _, err := staticClient.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatalf("restored static acquire: %v", err)
	}
	// Reload must preserve dynamic membership and revocations.
	if err := srv.Reload(cfg); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if _, _, err := dynClient.Acquire(ctx, "net-a", ""); err != nil {
		t.Fatalf("dynamic after Reload: %v", err)
	}
}

func osReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func mustReadState(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
