package control

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ltmesh/internal/joinprofile"
)

func adminRequest(t *testing.T, method, url, token, body, origin string, csrf bool) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	if csrf {
		req.Header.Set("X-LTmesh-CSRF", "1")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func TestAdminAuthCSRFAndInviteProfile(t *testing.T) {
	owner := mustIdentity(t)
	relayID := mustIdentity(t)
	statePath := t.TempDir() + "/control-state.json"
	cfg := testControlConfig(300, owner)
	srv := newControlServer(t, cfg, statePath)
	admin, err := srv.StartAdmin(AdminOptions{
		ListenAddr:    "127.0.0.1:0",
		Token:         "admin-test-token",
		PublicControl: "198.51.100.10:7780",
		Relay:         "198.51.100.10:7779",
		RelayKey:      relayID.PublicKeyHex(),
	})
	if err != nil {
		t.Fatalf("StartAdmin: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(testContext(t)) })
	base := "http://" + admin.Addr()

	resp, data := adminRequest(t, http.MethodGet, base+"/api/status", "", "", "", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d %s", resp.StatusCode, data)
	}
	resp, _ = adminRequest(t, http.MethodGet, base+"/api/status", "wrong", "", "", false)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", resp.StatusCode)
	}
	resp, data = adminRequest(t, http.MethodGet, base+"/api/status", "admin-test-token", "", "", false)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(data), "net-a") {
		t.Fatalf("status = %d %s", resp.StatusCode, data)
	}
	resp, data = adminRequest(t, http.MethodGet, base+"/api/networks/net-a", "admin-test-token", "", "", false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("network detail = %d %s", resp.StatusCode, data)
	}

	// A write without CSRF is rejected, including a same-origin browser POST.
	body := `{"name":"phone","ttl_seconds":3600,"max_uses":1}`
	resp, _ = adminRequest(t, http.MethodPost, base+"/api/networks/net-a/invites", "admin-test-token", body, base, false)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without CSRF = %d, want 403", resp.StatusCode)
	}
	resp, _ = adminRequest(t, http.MethodPost, base+"/api/networks/net-a/invites", "admin-test-token", body, "http://evil.example", true)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", resp.StatusCode)
	}
	resp, data = adminRequest(t, http.MethodPost, base+"/api/networks/net-a/invites", "admin-test-token", body, base, true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create invite = %d %s", resp.StatusCode, data)
	}
	var created struct {
		Invite      InviteView `json:"invite"`
		Token       string     `json:"token"`
		Link        string     `json:"link"`
		QRPNGBase64 string     `json:"qr_png_base64"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	if created.Token == "" || created.QRPNGBase64 == "" || !strings.HasPrefix(created.Link, joinprofile.LinkPrefix) {
		t.Fatalf("incomplete created invite response: %s", data)
	}
	profile, err := joinprofile.ParseLink(created.Link)
	if err != nil {
		t.Fatalf("parse invite link: %v", err)
	}
	if profile.Network != "net-a" || profile.Invite != created.Token || profile.Name != "phone" || profile.Relay == "" || profile.ControlKey == "" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	// The invite detail/list must never expose the token, and state must keep
	// only a hash.
	resp, data = adminRequest(t, http.MethodGet, base+"/api/networks/net-a", "admin-test-token", "", "", false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail after invite = %d", resp.StatusCode)
	}
	if strings.Contains(string(data), created.Token) {
		t.Fatal("network detail leaked the clear invite token")
	}
	state := string(mustReadState(t, statePath))
	if strings.Contains(state, created.Token) {
		t.Fatal("control state leaked the clear invite token")
	}
	// Admin UI must have a restrictive CSP and must not contain the admin
	// token in its HTML/JS.
	resp, ui := adminRequest(t, http.MethodGet, base+"/", "", "", "", false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin UI = %d", resp.StatusCode)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("admin UI CSP = %q", csp)
	}
	if strings.Contains(string(ui), "admin-test-token") {
		t.Fatal("admin UI leaked admin token")
	}
}
