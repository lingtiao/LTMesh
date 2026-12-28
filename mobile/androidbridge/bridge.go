//go:build android || (linux && androidtest)

// Package androidbridge is the in-process Go core API for the Android
// VpnService app. It exposes only public identity material and safe status/log
// data; private keys stay in the app-private identity file.
package androidbridge

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"ltmesh/internal/config"
	"ltmesh/internal/control"
	"ltmesh/internal/gateway"
	"ltmesh/internal/identity"
	"ltmesh/internal/joinprofile"
	"ltmesh/internal/manage"
	"ltmesh/internal/mesh"
	"ltmesh/internal/tun"
)

// Lifecycle states exposed to the Android foreground service/UI.
const (
	StateStopped    = "disconnected"
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateError      = "error"
)

// Options configure the process-local Android core.
type Options struct {
	ConfigPath   string
	IdentityPath string
	Name         string
}

// Engine is the single in-process core owned by the Android VpnService.
// It is intentionally a process singleton in the Android service (only one
// active VPN session is supported), but each instance is independently
// startable/stoppable so tests can create one per test.
type Engine struct {
	opts Options

	mu             sync.Mutex
	state          string
	lastErr        string
	running        bool
	acquiring      bool
	publicKey      string
	logs           *manage.LogRing
	status         manage.CoreStatus
	cancel         context.CancelFunc
	done           chan struct{}
	acquireCancel  context.CancelFunc
	stopRequested  bool
	ctrl           *control.Client
	controlNetwork string
	controlLease   *control.Lease
	controlMembers []control.Member
	controlRoutes  []control.Route
	controlCfg     *config.Config
	// restartRequested asks the service wrapper to rebuild the fd-bound
	// TUN/core after a control membership or name change.
	restartRequested bool
	generation       uint64
}

// New creates an Engine and loads (or creates) the app-private identity. It
// does not read a config yet; SaveConfig/LoadConfig and the start methods do.
func New(opts Options) (*Engine, error) {
	if strings.TrimSpace(opts.IdentityPath) == "" {
		return nil, errors.New("identity path is required")
	}
	id, err := identity.LoadOrCreate(opts.IdentityPath)
	if err != nil {
		return nil, fmt.Errorf("load identity: %w", err)
	}
	if err := os.Chmod(opts.IdentityPath, 0o600); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("secure identity permissions: %w", err)
	}
	e := &Engine{
		opts:      opts,
		state:     StateStopped,
		publicKey: id.PublicKeyHex(),
		logs:      manage.NewLogRing(2000, hex.EncodeToString(id.Private)),
	}
	log.SetOutput(e.logs)
	log.Printf("android bridge ready public_key=%s", id.PublicKeyHex())
	return e, nil
}

// NewEngine is a gomobile-friendly exported constructor.
func NewEngine(configPath, identityPath, name string) (*Engine, error) {
	return New(Options{ConfigPath: configPath, IdentityPath: identityPath, Name: name})
}

// State returns the current lifecycle state.
func (e *Engine) State() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

// ErrorMessage returns the last safe error text.
func (e *Engine) ErrorMessage() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastErr
}

// PublicKey returns only the public identity. Private keys are never exposed
// to Java or logs.
func (e *Engine) PublicKey() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.publicKey
}

// ExportPublicKey is an explicit alias used by the Android UI.
func (e *Engine) ExportPublicKey() string { return e.PublicKey() }

// ParseJoinLink validates the same profile as other clients. The returned JSON
// contains the invite and is for in-memory import only. Never echo parser errors.
func ParseJoinLink(link string) (string, error) {
	profile, err := joinprofile.ParseLink(link)
	if err != nil {
		return "", errors.New("invalid join link")
	}
	data, err := json.Marshal(profile)
	return string(data), err
}

// LoadConfig reads the app-private config JSON. A missing file is reported as
// an empty string so a first-run UI can create one.
func (e *Engine) LoadConfig() (string, error) {
	if strings.TrimSpace(e.opts.ConfigPath) == "" {
		return "", errors.New("config path is required")
	}
	data, err := os.ReadFile(e.opts.ConfigPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read config: %w", err)
	}
	return string(data), nil
}

// SaveConfig validates and atomically stores a node config with 0600
// permissions. Android gateway fields are rejected; only client configs are
// accepted.
func (e *Engine) SaveConfig(configJSON string) error {
	if strings.TrimSpace(e.opts.ConfigPath) == "" {
		return errors.New("config path is required")
	}
	id, err := identity.LoadOrCreate(e.opts.IdentityPath)
	if err != nil {
		return err
	}
	cfg, err := config.Parse([]byte(configJSON), id.Public)
	if err != nil {
		return fmt.Errorf("config invalid: %w", err)
	}
	if cfg.LANInterface != "" || len(cfg.LANRoutes) > 0 {
		return errors.New("Android is a client only; remove lan_interface/lan_routes")
	}
	dir := filepath.Dir(e.opts.ConfigPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	temp, err := os.CreateTemp(dir, ".ltmesh-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	name := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(name)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := temp.WriteString(configJSON); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, e.opts.ConfigPath); err != nil {
		_ = os.Remove(name)
		return err
	}
	_ = os.Chmod(e.opts.ConfigPath, 0o600)
	return nil
}

// ValidateConfig checks a JSON configuration using the normal strict parser.
func (e *Engine) ValidateConfig(configJSON string) (string, error) {
	if strings.TrimSpace(configJSON) == "" {
		return "", errors.New("config JSON is required")
	}
	id, err := identity.LoadOrCreate(e.opts.IdentityPath)
	if err != nil {
		return "", err
	}
	cfg, err := config.Parse([]byte(configJSON), id.Public)
	if err != nil {
		return "", fmt.Errorf("config invalid: %w", err)
	}
	if cfg.LANInterface != "" || len(cfg.LANRoutes) > 0 {
		return "", errors.New("Android is a client only; remove lan_interface/lan_routes")
	}
	if err := gateway.Validate(cfg); err != nil {
		return "", err
	}
	return "config OK", nil
}

// PrepareVPN validates an effective static config and returns the
// VpnService.Builder inputs as JSON:
// {"virtual_ip":"...","mtu":1200,"routes":["..."],"allow_no_peers":false}.
// It never returns a default route. Control configs must first be resolved by
// ControlAcquireConfig.
func (e *Engine) PrepareVPN(configJSON string) (string, error) {
	id, err := identity.LoadOrCreate(e.opts.IdentityPath)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	cached := e.controlCfg
	e.mu.Unlock()
	cfg := cached
	if cfg == nil {
		cfg, err = config.Parse([]byte(configJSON), id.Public)
		if err != nil {
			return "", fmt.Errorf("config invalid: %w", err)
		}
	}
	if cfg != nil && cfg.ControlEnabled() {
		return "", errors.New("control mode: call ControlAcquireConfig, then PrepareVPN with its effective config")
	}
	prepared, err := mesh.PrepareAndroidTUN(cfg, id.Public)
	if err != nil {
		return "", err
	}
	routes, mtu, err := tun.ValidateAndroidBuilderConfig(prepared.VirtualIP, prepared.PeerIPs, prepared.Routes, prepared.MTU)
	if err != nil {
		return "", err
	}
	out := struct {
		VirtualIP    string   `json:"virtual_ip"`
		MTU          int      `json:"mtu"`
		Routes       []string `json:"routes"`
		AllowNoPeers bool     `json:"allow_no_peers"`
	}{
		VirtualIP: prepared.VirtualIP, MTU: mtu, Routes: routes, AllowNoPeers: prepared.AllowNoPeers,
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ControlAcquireConfig connects to the control service, acquires a lease and
// current members, publishes local service/route metadata, and returns the
// effective static JSON config. The control connection is kept open and reused
// by StartWithFD for lease renewal; Stop closes it. This is a blocking network
// call and must run off the UI thread.
func (e *Engine) ControlAcquireConfig(configJSON string) (string, error) {
	e.mu.Lock()
	if e.running || e.acquiring {
		e.mu.Unlock()
		return "", errors.New("another Android VPN operation is in progress")
	}
	e.acquiring = true
	e.mu.Unlock()
	success := false
	defer func() {
		e.mu.Lock()
		e.acquiring = false
		if !success {
			cancel := e.acquireCancel
			e.acquireCancel = nil
			e.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		} else {
			e.mu.Unlock()
		}
	}()

	id, err := identity.LoadOrCreate(e.opts.IdentityPath)
	if err != nil {
		return "", err
	}
	cfg, err := config.Parse([]byte(configJSON), id.Public)
	if err != nil {
		return "", fmt.Errorf("config invalid: %w", err)
	}
	if !cfg.ControlEnabled() {
		return configJSON, nil
	}
	serverKey, err := identity.ParsePublicKey(cfg.ControlKey)
	if err != nil {
		return "", fmt.Errorf("parse control_key: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	e.mu.Lock()
	e.acquireCancel = cancel
	e.mu.Unlock()
	defer cancel()
	ctrl, err := control.DialAddress(ctx, cfg.Control, id, serverKey)
	if err != nil {
		return "", fmt.Errorf("connect control: %w", err)
	}
	lease, members, err := control.AcquireOrJoin(ctx, ctrl, cfg.Network, cfg.PreferredVirtualIP, cfg.Invite)
	if err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("control acquire network %s: %w", cfg.Network, err)
	}
	effective, err := control.ApplyLease(cfg, id.Public, lease, members)
	if err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("control sync network %s: %w", cfg.Network, err)
	}
	if err := ctrl.PublishServices(ctx, cfg.Network, controlServices(effective.Services)); err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("publish control services network %s: %w", cfg.Network, err)
	}
	if _, err := ctrl.SyncServices(ctx, cfg.Network); err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("sync control services network %s: %w", cfg.Network, err)
	}
	if err := ctrl.PublishRoutes(ctx, cfg.Network, effective.LANInterface, controlRoutes(effective.LANRoutes)); err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("publish control LAN routes network %s: %w", cfg.Network, err)
	}
	routes, err := syncRoutesWithGrace(ctx, ctrl, cfg.Network, members)
	if err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("control LAN route sync network %s: %w", cfg.Network, err)
	}
	effective, err = control.ApplyRoutes(effective, id.Public, routes)
	if err != nil {
		_ = ctrl.Close()
		return "", fmt.Errorf("control LAN route apply network %s: %w", cfg.Network, err)
	}
	data, err := json.Marshal(effective)
	if err != nil {
		_ = ctrl.Close()
		return "", err
	}
	e.mu.Lock()
	oldCtrl := e.ctrl
	e.ctrl = ctrl
	e.controlNetwork = cfg.Network
	leaseCopy := lease
	e.controlLease = &leaseCopy
	e.controlMembers = append([]control.Member(nil), members...)
	e.controlRoutes = append([]control.Route(nil), routes...)
	e.controlCfg = effective
	e.acquireCancel = nil
	e.mu.Unlock()
	if oldCtrl != nil {
		_ = oldCtrl.Close()
	}
	success = true
	return string(data), nil
}

// StartWithFD starts the in-process Go core on an fd returned by
// VpnService.Builder.establish(). The fd is owned by the engine after this
// call and is closed on any error or by Stop. configJSON is the effective
// static node JSON (from ControlAcquireConfig or a static config).
func (e *Engine) StartWithFD(configJSON string, fd int) error {
	return e.start(configJSON, fd, false)
}

func (e *Engine) start(configJSON string, fd int, existed bool) error {
	e.mu.Lock()
	if (e.running && !existed) || e.acquiring {
		e.mu.Unlock()
		closeAndroidFD(fd)
		return errors.New("another Android VPN operation is in progress")
	}
	e.acquiring = true
	e.stopRequested = false
	e.state = StateConnecting
	e.lastErr = ""
	e.generation++
	generation := e.generation
	e.mu.Unlock()
	failed := true
	defer func() {
		e.mu.Lock()
		e.acquiring = false
		if failed {
			e.state = StateError
			cancel := e.acquireCancel
			e.acquireCancel = nil
			closeCtrl := e.ctrl
			e.ctrl = nil
			e.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			if closeCtrl != nil {
				_ = closeCtrl.Close()
			}
		} else {
			e.mu.Unlock()
		}
	}()

	id, err := identity.LoadOrCreate(e.opts.IdentityPath)
	if err != nil {
		e.failWith("load identity", err)
		closeAndroidFD(fd)
		return err
	}
	var cfg *config.Config
	e.mu.Lock()
	if e.controlCfg != nil {
		cfg = e.controlCfg
	}
	e.mu.Unlock()
	if cfg == nil {
		cfg, err = config.Parse([]byte(configJSON), id.Public)
		if err != nil {
			e.failWith("config invalid", err)
			closeAndroidFD(fd)
			return err
		}
	}
	if cfg.ControlEnabled() {
		err = errors.New("control mode requires ControlAcquireConfig before starting")
		e.failWith("start", err)
		closeAndroidFD(fd)
		return err
	}
	if cfg.LANInterface != "" || len(cfg.LANRoutes) > 0 {
		err = errors.New("Android is a client only; LAN gateway fields are not supported")
		e.failWith("start", err)
		closeAndroidFD(fd)
		return err
	}
	dev, err := tun.OpenAndroidFD(fd, cfg.MTU)
	if err != nil {
		e.failWith("open TUN fd", err)
		closeAndroidFD(fd)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.mu.Lock()
	if e.stopRequested {
		e.mu.Unlock()
		cancel()
		closeAndroidFD(fd)
		return errors.New("Android VPN start cancelled by stop")
	}
	if existed {
		oldCancel := e.cancel
		oldDone := e.done
		e.mu.Unlock()
		if oldCancel != nil {
			oldCancel()
		}
		if oldDone != nil {
			<-oldDone
		}
		e.mu.Lock()
		if e.stopRequested {
			e.mu.Unlock()
			cancel()
			closeAndroidFD(fd)
			return errors.New("Android VPN start cancelled by stop")
		}
		ctx, cancel = context.WithCancel(context.Background())
		done = make(chan struct{})
	}
	hasControl := e.ctrl != nil
	e.running = true
	e.cancel = cancel
	e.done = done
	e.mu.Unlock()
	go func() {
		defer close(done)
		runErr := mesh.RunWithTUN(ctx, cfg, id, dev, func(snapshot mesh.Status) {
			e.applyMeshSnapshot(cfg, id, snapshot)
		})
		e.mu.Lock()
		if e.generation != generation {
			e.mu.Unlock()
			_ = dev.Close()
			return
		}
		restart := e.restartRequested && e.ctrl != nil
		if restart {
			e.state = StateConnecting
			e.mu.Unlock()
			_ = dev.Close()
			return
		}
		e.running = false
		e.cancel = nil
		closeCtrl := e.ctrl
		e.ctrl = nil
		e.controlCfg = nil
		if ctx.Err() != nil {
			if e.state != StateError {
				e.state = StateStopped
			}
		} else if runErr != nil {
			e.state = StateError
			e.lastErr = runErr.Error()
			log.Printf("android core stopped: %v", runErr)
		} else {
			e.state = StateStopped
		}
		e.mu.Unlock()
		if closeCtrl != nil {
			_ = closeCtrl.Close()
		}
	}()
	if hasControl {
		go e.runControlLoop(ctx, id)
	}
	failed = false
	return nil
}

// identityPublic returns the public key of the engine identity.
func (e *Engine) identityPublic() ed25519.PublicKey {
	id, err := identity.LoadOrCreate(e.opts.IdentityPath)
	if err != nil {
		return nil
	}
	return id.Public
}

// RestartRequested reports a pending member/name change that requires the
// native VPN wrapper to rebuild its TUN with a fresh fd.
func (e *Engine) RestartRequested() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.restartRequested || e.ctrl == nil || !e.running {
		return false
	}
	return true
}

// RestartWithFD starts the core again on a fresh fd after a membership change.
func (e *Engine) RestartWithFD(fd int) error {
	e.mu.Lock()
	cfgCopy := e.controlCfg
	e.mu.Unlock()
	if cfgCopy == nil {
		closeAndroidFD(fd)
		return errors.New("no control config to restart")
	}
	data, err := json.Marshal(cfgCopy)
	if err != nil {
		closeAndroidFD(fd)
		return err
	}
	err = e.start(string(data), fd, true)
	if err == nil {
		e.mu.Lock()
		e.restartRequested = false
		e.mu.Unlock()
	}
	return err
}

// takeRestartRequest is a no-op hook kept for symmetry with RestartRequested.
func (e *Engine) takeRestartRequest() bool { return false }

func (e *Engine) failWith(prefix string, err error) {
	e.mu.Lock()
	e.state = StateError
	if err != nil {
		e.lastErr = prefix + ": " + err.Error()
	}
	e.mu.Unlock()
}

func closeAndroidFD(fd int) {
	if fd >= 0 {
		_ = unix.Close(fd)
	}
}

func (e *Engine) runControlLoop(ctx context.Context, id *identity.Identity) {
	_ = id
	e.mu.Lock()
	ctrl := e.ctrl
	network := e.controlNetwork
	lease := e.controlLease
	members := append([]control.Member(nil), e.controlMembers...)
	routes := append([]control.Route(nil), e.controlRoutes...)
	e.mu.Unlock()
	if ctrl == nil || lease == nil {
		return
	}
	for {
		interval := controlRenewInterval(lease.TTL)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-ctrl.Done():
			timer.Stop()
			e.failWith("control", errors.New("control connection closed"))
			e.stopCoreFromControl()
			return
		case <-timer.C:
		}
		nextLease, nextMembers, err := ctrl.Renew(ctx, network)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			e.failWith("control renew", err)
			e.stopCoreFromControl()
			return
		}
		if nextLease.VirtualIP != lease.VirtualIP {
			e.failWith("control", fmt.Errorf("lease changed virtual IP from %s to %s", lease.VirtualIP, nextLease.VirtualIP))
			e.stopCoreFromControl()
			return
		}
		nextRoutes, err := ctrl.SyncRoutes(ctx, network)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			e.failWith("control LAN route sync", err)
			e.stopCoreFromControl()
			return
		}
		if !control.RoutesEqual(routes, nextRoutes) {
			e.failWith("control LAN routes changed", errors.New("restart required to apply the new route set"))
			e.stopCoreFromControl()
			return
		}
		membersChanged := !control.MembersEqual(members, nextMembers)
		if membersChanged {
			log.Printf("control membership changed; refreshing peer list")
		}
		e.mu.Lock()
		copied := nextLease
		e.controlLease = &copied
		e.controlMembers = append([]control.Member(nil), nextMembers...)
		if membersChanged {
			// Rebuild an effective static config with the new members. The
			// native service observes RestartRequested() and calls
			// RestartWithFD with a fresh fd; cancel the old mesh only when a
			// valid new config exists.
			if effective, err := control.ApplyLease(e.controlCfg, e.identityPublic(), nextLease, nextMembers); err == nil {
				e.controlCfg = effective
				e.restartRequested = true
			}
		}
		e.mu.Unlock()
		lease = &copied
		members = append([]control.Member(nil), nextMembers...)
		e.updateLeaseStatus(nextLease, nextMembers)
		if membersChanged && e.RestartRequested() {
			// Stop the old mesh so the wrapper's restart can rebuild the
			// peer table. The control connection and config remain intact.
			e.stopCoreFromControl()
		}
		if membersChanged {
			// The service observes this flag and rebuilds the VPN TUN with a
			// fresh fd; no manual restart in the UI is required.
			if e.takeRestartRequest() {
				// The flag stays consumed only by the native wrapper through
				// RestartRequested(); this call keeps the loop non-blocking.
			}
		}
	}
}

func (e *Engine) stopCoreFromControl() {
	e.mu.Lock()
	cancel := e.cancel
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) updateLeaseStatus(lease control.Lease, members []control.Member) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.status.Lease = &manage.LeaseStatus{
		Network: lease.Network, VirtualIP: lease.VirtualIP,
		TTLSeconds: int64(lease.TTL / time.Second), RemainingSeconds: int64(time.Until(lease.ExpiresAt) / time.Second),
		ExpiresAt: lease.ExpiresAt,
	}
	for _, member := range members {
		e.status.Lease.Members = append(e.status.Lease.Members, manage.MemberStatus{Name: member.Name, PublicKey: member.PublicKey, VirtualIP: member.VirtualIP})
	}
	e.status.ControlConnected = true
}

func controlRenewInterval(ttl time.Duration) time.Duration {
	interval := ttl / 3
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	if interval < time.Second {
		interval = time.Second
	}
	return interval
}

func syncRoutesWithGrace(ctx context.Context, ctrl *control.Client, network string, members []control.Member) ([]control.Route, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		routes, err := ctrl.SyncRoutes(ctx, network)
		if err != nil {
			return nil, err
		}
		if len(routes) > 0 || len(members) <= 1 || !time.Now().Before(deadline) {
			return routes, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func controlServices(services []config.Service) []control.Service {
	out := make([]control.Service, 0, len(services))
	for _, svc := range services {
		out = append(out, control.Service{Name: svc.Name, Protocol: svc.Protocol, Port: svc.Port, AllowedPeers: append([]string(nil), svc.AllowedPeers...)})
	}
	return out
}

func controlRoutes(routes []config.LANRoute) []control.Route {
	out := make([]control.Route, 0, len(routes))
	for _, route := range routes {
		out = append(out, control.Route{Name: route.Name, CIDR: route.CIDR, AllowedPeers: append([]string(nil), route.AllowedPeers...), Masquerade: route.Masquerade})
	}
	return out
}

func (e *Engine) applyMeshSnapshot(cfg *config.Config, id *identity.Identity, snapshot mesh.Status) {
	status := manage.CoreStatus{
		Mode: "static", Name: cfg.Name, PublicKey: id.PublicKeyHex(), VirtualIP: cfg.VirtualIP,
	}
	peersByKey := make(map[string]mesh.PeerStatus, len(snapshot.Peers))
	for _, peer := range snapshot.Peers {
		peersByKey[peer.PublicKey] = peer
	}
	for _, peer := range cfg.Peers {
		entry := manage.PeerStatus{
			Name: peer.Name, PublicKey: peer.PublicKey, VirtualIP: peer.VirtualIP,
			LANRoutes: append([]string(nil), peer.LANRoutes...), RelayAllowed: cfg.EffectivePeerRelay(peer),
			ForceRelay: cfg.EffectivePeerForceRelay(peer),
		}
		if snap, ok := peersByKey[peer.PublicKey]; ok {
			entry.Connected, entry.Path = snap.Connected, snap.Path
			entry.TxPackets, entry.TxBytes, entry.TxDrops = snap.TxPackets, snap.TxBytes, snap.TxDrops
			entry.RxPackets, entry.RxBytes, entry.RxDrops = snap.RxPackets, snap.RxBytes, snap.RxDrops
		}
		status.Peers = append(status.Peers, entry)
	}
	status.Services = make([]manage.ServiceStatus, 0, len(cfg.Services))
	for _, service := range cfg.Services {
		status.Services = append(status.Services, manage.ServiceStatus{Name: service.Name, Protocol: service.Protocol, Port: service.Port, AllowedPeers: append([]string(nil), service.AllowedPeers...)})
	}
	status.LANRoutes = make([]manage.LANRouteStatus, 0, len(cfg.LANRoutes))
	for _, route := range cfg.LANRoutes {
		status.LANRoutes = append(status.LANRoutes, manage.LANRouteStatus{Name: route.Name, CIDR: route.CIDR, AllowedPeers: append([]string(nil), route.AllowedPeers...), Masquerade: route.Masquerade})
	}
	status.UnknownDrops = snapshot.UnknownDrops
	e.mu.Lock()
	if e.ctrl != nil {
		status.Mode = "control"
		status.ControlConnected = true
		if e.controlLease != nil {
			lease := *e.controlLease
			status.Lease = &manage.LeaseStatus{
				Network: lease.Network, VirtualIP: lease.VirtualIP,
				TTLSeconds: int64(lease.TTL / time.Second), RemainingSeconds: int64(time.Until(lease.ExpiresAt) / time.Second), ExpiresAt: lease.ExpiresAt,
			}
			for _, member := range e.controlMembers {
				status.Lease.Members = append(status.Lease.Members, manage.MemberStatus{Name: member.Name, PublicKey: member.PublicKey, VirtualIP: member.VirtualIP})
			}
		}
	}
	e.status = status
	if e.running && e.state == StateConnecting {
		e.state = StateConnected
	}
	e.mu.Unlock()
}

// Stop cancels the core, closes control/TUN resources, and waits for cleanup.
func (e *Engine) Stop() error {
	e.mu.Lock()
	e.stopRequested = true
	e.state = StateStopped
	e.lastErr = ""
	cancel := e.cancel
	done := e.done
	acqCancel := e.acquireCancel
	e.acquireCancel = nil
	ctrl := e.ctrl
	e.ctrl = nil
	e.controlCfg = nil
	e.controlLease = nil
	e.controlMembers = nil
	e.controlRoutes = nil
	e.restartRequested = false
	e.mu.Unlock()
	if acqCancel != nil {
		acqCancel()
	}
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	if ctrl != nil {
		_ = ctrl.Close()
	}
	return nil
}

// StatusJSON returns the latest status document as JSON. It contains only
// public keys and safe counters; no private key, token, or payload is included.
func (e *Engine) StatusJSON() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	status := e.status
	status.Peers = append([]manage.PeerStatus(nil), status.Peers...)
	status.Services = append([]manage.ServiceStatus(nil), status.Services...)
	status.LANRoutes = append([]manage.LANRouteStatus(nil), status.LANRoutes...)
	if e.controlLease != nil {
		var lease manage.LeaseStatus
		lease.Network = e.controlLease.Network
		lease.VirtualIP = e.controlLease.VirtualIP
		lease.TTLSeconds = int64(e.controlLease.TTL / time.Second)
		lease.RemainingSeconds = int64(time.Until(e.controlLease.ExpiresAt) / time.Second)
		lease.ExpiresAt = e.controlLease.ExpiresAt
		for _, member := range e.controlMembers {
			lease.Members = append(lease.Members, manage.MemberStatus{Name: member.Name, PublicKey: member.PublicKey, VirtualIP: member.VirtualIP})
		}
		status.Lease = &lease
		status.Mode = "control"
		status.ControlConnected = e.ctrl != nil
		status.VirtualIP = e.controlLease.VirtualIP
	}
	if status.Name == "" {
		status.Name = e.opts.Name
	}
	status.PublicKey = e.publicKey
	members := []manage.MemberStatus(nil)
	if status.Lease != nil {
		members = append(members, status.Lease.Members...)
	}
	doc := map[string]any{
		"state": e.state, "error": e.lastErr, "public_key": e.publicKey,
		"virtual_ip": status.VirtualIP, "name": status.Name, "mode": status.Mode,
		"lease": status.Lease, "members": members, "peers": status.Peers,
		"services": status.Services, "lan_routes": status.LANRoutes,
		"unknown_drops": status.UnknownDrops,
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return `{"state":"error","error":"encode status"}`
	}
	return string(data)
}

// LogsJSON returns bounded redacted log entries as JSON.
func (e *Engine) LogsJSON(limit int) string {
	if e.logs == nil {
		return `{"entries":[]}`
	}
	entries := e.logs.Entries("all", limit)
	data, err := json.Marshal(map[string]any{"entries": entries})
	if err != nil {
		return `{"entries":[]}`
	}
	return string(data)
}
