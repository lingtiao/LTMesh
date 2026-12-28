package control

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"ltmesh/internal/joinprofile"
)

//go:embed adminui/*
var adminAssets embed.FS

// AdminOptions configures the control-service administrative web/API server.
type AdminOptions struct {
	ListenAddr     string
	Token          string
	PublicControl  string
	Relay          string
	RelayKey       string
	Rendezvous     string
	ServerKey      string
	ForceRelay     bool
	AdminTokenFile string
}

// AdminServer serves the control admin API/UI. It is independent from the
// node manage token and from the control QUIC protocol.
type AdminServer struct {
	server *Server
	http   *http.Server
	ln     net.Listener
	token  string
	opts   AdminOptions
}

// LoadOrCreateAdminToken reads or creates a 0600 admin token file. The token
// is never written to logs or returned by any API.
func LoadOrCreateAdminToken(path string) (string, error) {
	if path == "" {
		return "", errors.New("control admin token path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create control admin token directory: %w", err)
	}
	if data, err := os.ReadFile(path); err == nil {
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("control admin token file %q is empty", path)
		}
		_ = os.Chmod(path, 0o600)
		return token, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read control admin token file: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate control admin token: %w", err)
	}
	token := hex.EncodeToString(raw)
	temp, err := os.CreateTemp(filepath.Dir(path), ".ltmesh-control-admin-*")
	if err != nil {
		return "", fmt.Errorf("create control admin token temp file: %w", err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return "", err
	}
	if _, err := temp.WriteString(token + "\n"); err != nil {
		_ = temp.Close()
		return "", err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return "", err
	}
	if err := temp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tempName, path); err != nil {
		return "", err
	}
	_ = os.Chmod(path, 0o600)
	return token, nil
}

// StartAdmin starts the control admin HTTP server. A non-loopback listen
// address is allowed for explicit LAN administration and logs a warning.
func (s *Server) StartAdmin(opts AdminOptions) (*AdminServer, error) {
	if s == nil {
		return nil, errors.New("control server is nil")
	}
	if opts.Token == "" {
		return nil, errors.New("control admin token is required")
	}
	if opts.ListenAddr == "" {
		opts.ListenAddr = "127.0.0.1:7782"
	}
	ln, err := net.Listen("tcp", opts.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("listen control admin HTTP %s: %w", opts.ListenAddr, err)
	}
	host, _, _ := net.SplitHostPort(ln.Addr().String())
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		log.Printf("control admin UI listening on http://%s (LAN/WAN exposure is explicitly enabled; token required)", ln.Addr().String())
	} else {
		log.Printf("control admin UI listening on http://%s", ln.Addr().String())
	}
	a := &AdminServer{server: s, ln: ln, token: opts.Token, opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", a.handleIndex)
	mux.HandleFunc("GET /admin.js", a.handleAdminJS)
	mux.HandleFunc("GET /admin.css", a.handleAdminCSS)
	mux.HandleFunc("GET /logo.svg", func(w http.ResponseWriter, r *http.Request) {
		a.serveAsset(w, r, "adminui/logo.svg", "image/svg+xml")
	})
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/health", a.handleHealth)
	mux.HandleFunc("GET /api/status", a.auth(a.handleStatus))
	mux.HandleFunc("POST /api/networks", a.auth(a.handleCreateNetwork))
	mux.HandleFunc("GET /api/join-codes/{code}", a.handleJoinCode)
	mux.HandleFunc("GET /api/networks/{id}", a.auth(a.handleNetwork))
	mux.HandleFunc("POST /api/networks/{id}/invites", a.auth(a.handleCreateInvite))
	mux.HandleFunc("POST /api/networks/{id}/invites/{invite}/revoke", a.auth(a.handleRevokeInvite))
	mux.HandleFunc("POST /api/networks/{id}/members", a.auth(a.handleAddMember))
	mux.HandleFunc("POST /api/networks/{id}/members/remove", a.auth(a.handleRemoveMember))
	mux.HandleFunc("POST /api/networks/{id}/members/rename", a.auth(a.handleRenameMember))
	mux.HandleFunc("POST /api/networks/{id}/members/fixed-ip", a.auth(a.handleSetMemberFixedIP))
	mux.HandleFunc("DELETE /api/networks/{id}", a.auth(a.handleRemoveNetwork))
	a.http = &http.Server{Handler: mux}
	go func() {
		if err := a.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("control admin HTTP: %v", err)
		}
	}()
	return a, nil
}

// Addr returns the bound admin HTTP address.
func (a *AdminServer) Addr() string {
	if a == nil || a.ln == nil {
		return ""
	}
	return a.ln.Addr().String()
}

// Close shuts down the admin HTTP server.
func (a *AdminServer) Close(ctx context.Context) error {
	if a == nil || a.http == nil {
		return nil
	}
	return a.http.Shutdown(ctx)
}

func (a *AdminServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := ""
		if value := r.Header.Get("Authorization"); strings.HasPrefix(value, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(value, "Bearer "))
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(a.token)) != 1 {
			writeAdminError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-LTmesh-CSRF") != "1" {
				writeAdminError(w, http.StatusForbidden, "CSRF header required")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				parsed, err := url.Parse(origin)
				scheme := "http"
				if r.TLS != nil {
					scheme = "https"
				}
				if err != nil || parsed.Host != r.Host || parsed.Scheme != scheme {
					writeAdminError(w, http.StatusForbidden, "cross-origin write rejected")
					return
				}
			}
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
				writeAdminError(w, http.StatusForbidden, "cross-site write rejected")
				return
			}
		}
		next(w, r)
	}
}

func writeAdminJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeAdminError(w http.ResponseWriter, status int, message string) {
	writeAdminJSON(w, status, map[string]any{"error": message})
}

func (a *AdminServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := adminAssets.ReadFile("adminui/index.html")
	if err != nil {
		http.Error(w, "admin UI unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (a *AdminServer) handleAdminJS(w http.ResponseWriter, r *http.Request) {
	a.serveAsset(w, r, "adminui/admin.js", "application/javascript")
}

func (a *AdminServer) handleAdminCSS(w http.ResponseWriter, r *http.Request) {
	a.serveAsset(w, r, "adminui/admin.css", "text/css")
}

func (a *AdminServer) serveAsset(w http.ResponseWriter, r *http.Request, name, contentType string) {
	data, err := adminAssets.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType+"; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (a *AdminServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeAdminJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

type adminAdvertised struct {
	Control    string `json:"control"`
	Relay      string `json:"relay,omitempty"`
	RelayKey   string `json:"relay_key,omitempty"`
	Rendezvous string `json:"rendezvous,omitempty"`
	ServerKey  string `json:"server_key,omitempty"`
	ForceRelay bool   `json:"force_relay,omitempty"`
}

type adminNetworkSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	CIDR        string `json:"cidr"`
	PoolStart   string `json:"pool_start"`
	PoolEnd     string `json:"pool_end"`
	MemberCount int    `json:"member_count"`
	LeaseCount  int    `json:"lease_count"`
	InviteCount int    `json:"invite_count"`
}

type adminMember struct {
	Name         string    `json:"name"`
	PublicKey    string    `json:"public_key"`
	FixedIP      string    `json:"fixed_ip,omitempty"`
	VirtualIP    string    `json:"virtual_ip,omitempty"`
	LeaseExpires time.Time `json:"lease_expires_at,omitempty"`
	LeaseTTL     int64     `json:"lease_ttl_seconds,omitempty"`
	Dynamic      bool      `json:"dynamic"`
	HasLease     bool      `json:"has_lease"`
}

type adminNetworkDetail struct {
	adminNetworkSummary
	Members  []adminMember `json:"members_detail"`
	Revoked  []string      `json:"revoked"`
	Services []Service     `json:"services"`
	Routes   []Route       `json:"routes"`
	Invites  []InviteView  `json:"invites"`
}

func (a *AdminServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	now := time.Now()
	a.server.mu.Lock()
	networks := make([]adminNetworkSummary, 0, len(a.server.order))
	for _, id := range a.server.order {
		rt, ok := a.server.networks[id]
		if !ok {
			continue
		}
		networks = append(networks, adminNetworkSummary{
			ID:          id,
			Name:        rt.parsed.cfg.Name,
			CIDR:        rt.parsed.cfg.CIDR,
			PoolStart:   rt.parsed.cfg.PoolStart,
			PoolEnd:     rt.parsed.cfg.PoolEnd,
			MemberCount: len(rt.parsed.members),
			LeaseCount:  len(rt.leases),
			InviteCount: len(rt.invites),
		})
	}
	a.server.mu.Unlock()
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"version":    Version,
		"public_key": a.server.identity.PublicKeyHex(),
		"advertised": adminAdvertised{
			Control: a.opts.PublicControl, Relay: a.opts.Relay, RelayKey: a.opts.RelayKey,
			Rendezvous: a.opts.Rendezvous, ServerKey: a.opts.ServerKey, ForceRelay: a.opts.ForceRelay,
		},
		"networks": networks,
		"now":      now,
	})
}

func (a *AdminServer) networkDetailLocked(id string, now time.Time) (adminNetworkDetail, error) {
	rt, ok := a.server.networks[id]
	if !ok {
		return adminNetworkDetail{}, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	detail := adminNetworkDetail{
		adminNetworkSummary: adminNetworkSummary{
			ID: id, Name: rt.parsed.cfg.Name, CIDR: rt.parsed.cfg.CIDR,
			PoolStart: rt.parsed.cfg.PoolStart, PoolEnd: rt.parsed.cfg.PoolEnd,
			MemberCount: len(rt.parsed.members), LeaseCount: len(rt.leases), InviteCount: len(rt.invites),
		},
		Services: make([]Service, 0),
		Routes:   make([]Route, 0),
		Invites:  make([]InviteView, 0, len(rt.invites)),
	}
	for _, member := range rt.parsed.members {
		entry := adminMember{
			Name: member.Name, PublicKey: member.PublicKey, FixedIP: member.FixedIP,
			Dynamic: func() bool { _, ok := rt.dynamicMembers[member.PublicKey]; return ok }(),
		}
		if leaseEntry, ok := rt.leases[member.PublicKey]; ok {
			entry.HasLease = true
			entry.VirtualIP = uint32ToIP(leaseEntry.ip).String()
			entry.LeaseExpires = leaseEntry.expiresAt
			entry.LeaseTTL = int64(time.Until(leaseEntry.expiresAt) / time.Second)
		}
		detail.Members = append(detail.Members, entry)
	}
	sort.Slice(detail.Members, func(i, j int) bool {
		return detail.Members[i].Name < detail.Members[j].Name
	})
	for key := range rt.revoked {
		detail.Revoked = append(detail.Revoked, key)
	}
	sort.Strings(detail.Revoked)
	for owner, services := range rt.services {
		for _, service := range services {
			service.OwnerPublicKey = owner
			service.AllowedPeers = append([]string(nil), service.AllowedPeers...)
			detail.Services = append(detail.Services, service)
		}
	}
	sort.Slice(detail.Services, func(i, j int) bool {
		if detail.Services[i].OwnerPublicKey != detail.Services[j].OwnerPublicKey {
			return detail.Services[i].OwnerPublicKey < detail.Services[j].OwnerPublicKey
		}
		if detail.Services[i].Port != detail.Services[j].Port {
			return detail.Services[i].Port < detail.Services[j].Port
		}
		return detail.Services[i].Name < detail.Services[j].Name
	})
	for owner, gateway := range rt.gateways {
		for _, route := range gateway.routes {
			route.OwnerPublicKey = owner
			route.AllowedPeers = append([]string(nil), route.AllowedPeers...)
			detail.Routes = append(detail.Routes, route)
		}
	}
	sort.Slice(detail.Routes, func(i, j int) bool {
		return detail.Routes[i].CIDR < detail.Routes[j].CIDR
	})
	for _, inv := range rt.invites {
		detail.Invites = append(detail.Invites, inv.view(id, now))
	}
	sort.Slice(detail.Invites, func(i, j int) bool {
		return detail.Invites[i].CreatedAt.After(detail.Invites[j].CreatedAt)
	})
	return detail, nil
}

func (a *AdminServer) handleNetwork(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	a.server.mu.Lock()
	detail, err := a.networkDetailLocked(r.PathValue("id"), time.Now())
	a.server.mu.Unlock()
	if err != nil {
		writeAdminError(w, http.StatusNotFound, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, detail)
}

func (a *AdminServer) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	var request struct {
		Name       string `json:"name"`
		TTLSeconds int    `json:"ttl_seconds"`
		MaxUses    int    `json:"max_uses"`
	}
	if err := decodeAdminBody(r, &request); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	network := r.PathValue("id")
	ttl := time.Duration(request.TTLSeconds) * time.Second
	if request.TTLSeconds == 0 {
		ttl = defaultInviteTTL
	}
	// Validate the advertised profile before creating the invite so a
	// misconfigured admin listener cannot create unusable invitations.
	testProfile := joinprofile.Profile{
		V: joinprofile.Version, Network: network,
		Control: a.opts.PublicControl, ControlKey: a.server.identity.PublicKeyHex(),
		Rendezvous: a.opts.Rendezvous, ServerKey: a.opts.ServerKey,
		Relay: a.opts.Relay, RelayKey: a.opts.RelayKey, ForceRelay: a.opts.ForceRelay,
		Invite: strings.Repeat("x", 43), Name: request.Name,
	}
	if err := testProfile.Validate(); err != nil {
		writeAdminError(w, http.StatusBadRequest, "invite profile is not connectable: "+err.Error())
		return
	}
	view, token, err := a.server.CreateInvite(network, request.Name, ttl, request.MaxUses)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	profile := joinprofile.Profile{
		V: joinprofile.Version, Network: network,
		Control: a.opts.PublicControl, ControlKey: a.server.identity.PublicKeyHex(),
		Rendezvous: a.opts.Rendezvous, ServerKey: a.opts.ServerKey,
		Relay: a.opts.Relay, RelayKey: a.opts.RelayKey, ForceRelay: a.opts.ForceRelay,
		Invite: token, Name: request.Name,
	}
	link, err := profile.Link()
	if err != nil {
		writeAdminError(w, http.StatusInternalServerError, "invite link generation failed")
		return
	}
	pngData, err := qrcode.Encode(link, qrcode.Medium, 320)
	if err != nil {
		writeAdminError(w, http.StatusInternalServerError, "invite QR generation failed")
		return
	}
	writeAdminJSON(w, http.StatusCreated, map[string]any{
		"invite":        view,
		"token":         token,
		"code":          token,
		"link":          link,
		"qr_png_base64": base64.StdEncoding.EncodeToString(pngData),
	})
}

// handleCreateNetwork creates a new isolated network at runtime and persists
// its definition to the control configuration file.
func (a *AdminServer) handleCreateNetwork(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	var request struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		CIDR      string `json:"cidr"`
		PoolStart string `json:"pool_start"`
		PoolEnd   string `json:"pool_end"`
	}
	if err := decodeAdminBody(r, &request); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.server.AddNetwork(NetworkConfig{
		ID: request.ID, Name: request.Name, CIDR: request.CIDR,
		PoolStart: request.PoolStart, PoolEnd: request.PoolEnd,
	}); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": request.ID})
}

// handleJoinCode is the unauthenticated, read-only short-code resolver used by
// mobile onboarding. The code is the invitation credential, so the response is
// the same public join profile that would otherwise be embedded in a link.
func (a *AdminServer) handleJoinCode(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	code := r.PathValue("code")
	network, err := a.server.InviteNetworkByCode(code)
	if err != nil {
		writeAdminError(w, http.StatusNotFound, "join code is not available")
		return
	}
	profile := joinprofile.Profile{
		V: joinprofile.Version, Network: network,
		Control: a.opts.PublicControl, ControlKey: a.server.identity.PublicKeyHex(),
		Rendezvous: a.opts.Rendezvous, ServerKey: a.opts.ServerKey,
		Relay: a.opts.Relay, RelayKey: a.opts.RelayKey, ForceRelay: a.opts.ForceRelay,
		Invite: code, Name: "",
	}
	if err := profile.Validate(); err != nil {
		writeAdminError(w, http.StatusServiceUnavailable, "join profile is not configured")
		return
	}
	writeAdminJSON(w, http.StatusOK, profile)
}

func (a *AdminServer) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	if err := a.server.RevokeInvite(r.PathValue("id"), r.PathValue("invite")); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleAddMember(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	var request struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if err := decodeAdminBody(r, &request); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.server.AddMember(r.PathValue("id"), request.Name, request.PublicKey); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	var request struct {
		PublicKey string `json:"public_key"`
	}
	if err := decodeAdminBody(r, &request); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.server.RemoveMember(r.PathValue("id"), request.PublicKey); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleSetMemberFixedIP(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	var request struct {
		FixedIP   string `json:"fixed_ip"`
		PublicKey string `json:"public_key"`
	}
	if err := decodeAdminBody(r, &request); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.server.SetMemberFixedIP(r.PathValue("id"), request.PublicKey, request.FixedIP); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleRenameMember(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	var request struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if err := decodeAdminBody(r, &request); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.server.RenameMember(r.PathValue("id"), request.PublicKey, request.Name); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleRemoveNetwork(w http.ResponseWriter, r *http.Request) {
	if a.server == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "control server unavailable")
		return
	}
	if err := a.server.RemoveNetwork(r.PathValue("id")); err != nil {
		writeAdminError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func decodeAdminBody(r *http.Request, target any) error {
	if r.Body == nil {
		return errors.New("request body is required")
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

// Request bodies are bounded JSON objects with no unknown fields.
