package manage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
	"ltmesh/internal/version"
)

var (
	// ErrConfigNotFound means the configured node config does not exist yet.
	ErrConfigNotFound = errors.New("config file not found")
	// ErrConfigInvalid means the config failed JSON/schema validation.
	ErrConfigInvalid = errors.New("config invalid")
)

// CoreRunner starts the local core and blocks until ctx is canceled or the core
// exits. report is safe to call from any goroutine and can be called frequently.
type CoreRunner func(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string, report func(CoreStatus)) error

// Options configures one Management server.
type Options struct {
	Identity     *identity.Identity
	IdentityPath string
	ConfigPath   string
	StateDir     string
	ListenAddr   string
	TokenFile    string
	Token        string // optional explicit token (mainly for tests)
	WintunDLL    string
	Logs         *LogRing
	StartCore    CoreRunner
	AutoStart    bool
	// DisableWebUI keeps the API available but returns 404 for the legacy
	// browser UI. Native desktop clients do not need the embedded web page.
	DisableWebUI bool
	// AutoRestart retries a failed or unexpectedly exited core after a short
	// delay. Explicit stop requests do not trigger a restart.
	AutoRestart bool
}

type coreRun struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Manager owns one loopback management server and the in-process core.
type Manager struct {
	identity     *identity.Identity
	identityPath string
	configPath   string
	stateDir     string
	listenAddr   string
	token        string
	tokenFile    string
	settingsPath string
	logs         *LogRing
	startCore    CoreRunner
	autoStart    bool
	autoRestart  bool
	disableWebUI bool

	mu             sync.Mutex
	cfg            *config.Config
	configErr      string
	running        bool
	core           *coreRun
	startedAt      time.Time
	lastAction     string
	lastActionAt   time.Time
	lastError      string
	coreStatus     CoreStatus
	hasStatus      bool
	wintunDLL      string
	server         *http.Server
	stopRequested  bool
	retryScheduled bool
}

// NewManager validates options, loads settings/token material, and returns a
// manager. It never writes or replaces an identity file.
func NewManager(opts Options) (*Manager, error) {
	if opts.Identity == nil {
		return nil, errors.New("management identity is required")
	}
	if strings.TrimSpace(opts.ConfigPath) == "" {
		return nil, errors.New("management requires a config path")
	}
	if opts.StartCore == nil {
		return nil, errors.New("management core runner is required")
	}
	configPath, err := filepath.Abs(opts.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("resolve config path: %w", err)
	}
	identityPath := opts.IdentityPath
	if identityPath != "" {
		if identityPath, err = filepath.Abs(identityPath); err != nil {
			return nil, fmt.Errorf("resolve identity path: %w", err)
		}
	}
	listenAddr := opts.ListenAddr
	if listenAddr == "" {
		listenAddr = "127.0.0.1:7781"
	}
	if err := validateLoopbackAddr(listenAddr); err != nil {
		return nil, err
	}
	stateDir := opts.StateDir
	if stateDir == "" {
		stateDir = filepath.Dir(configPath)
	}
	if stateDir, err = filepath.Abs(stateDir); err != nil {
		return nil, fmt.Errorf("resolve management state directory: %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create management state directory: %w", err)
	}
	_ = os.Chmod(stateDir, 0o700)
	tokenFile := opts.TokenFile
	if tokenFile == "" {
		tokenFile = filepath.Join(stateDir, "management.token")
	} else if tokenFile, err = filepath.Abs(tokenFile); err != nil {
		return nil, fmt.Errorf("resolve management token file: %w", err)
	}
	m := &Manager{
		identity: opts.Identity, identityPath: identityPath, configPath: configPath,
		stateDir: stateDir, listenAddr: listenAddr, tokenFile: tokenFile,
		settingsPath: filepath.Join(stateDir, "settings.json"),
		logs:         opts.Logs, startCore: opts.StartCore, autoStart: opts.AutoStart,
		autoRestart: opts.AutoRestart, wintunDLL: opts.WintunDLL, disableWebUI: opts.DisableWebUI,
	}
	if m.logs == nil {
		m.logs = NewLogRing(1000, hex.EncodeToString(opts.Identity.Private))
	}
	if opts.Token != "" {
		m.token = opts.Token
	} else {
		token, err := loadOrCreateToken(tokenFile)
		if err != nil {
			return nil, err
		}
		m.token = token
	}
	if err := m.loadSettings(); err != nil {
		return nil, err
	}
	if cfg, err := config.Load(configPath, opts.Identity.Public); err == nil {
		m.cfg = cfg
	} else {
		m.configErr = err.Error()
	}
	return m, nil
}

func validateLoopbackAddr(addr string) error {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("management listen address must be host:port: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("management listen address %q must be a literal loopback IP such as 127.0.0.1", addr)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 0 || port > 65535 {
		return fmt.Errorf("management listen port must be 0..65535")
	}
	return nil
}

func loadOrCreateToken(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("management token file %q is empty", path)
		}
		_ = os.Chmod(path, 0o600)
		return token, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read management token file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", fmt.Errorf("create management token directory: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate management token: %w", err)
	}
	token := hex.EncodeToString(raw)
	if err := writeFileAtomic(path, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write management token: %w", err)
	}
	return token, nil
}

func (m *Manager) loadSettings() error {
	data, err := os.ReadFile(m.settingsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read management settings: %w", err)
	}
	var settings Settings
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		return fmt.Errorf("decode management settings: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("decode management settings: trailing JSON value")
	}
	if m.wintunDLL == "" {
		m.wintunDLL = settings.WintunDLL
	}
	return nil
}

func (m *Manager) saveSettingsLocked() error {
	data, err := json.MarshalIndent(Settings{WintunDLL: m.wintunDLL}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(m.settingsPath, data, 0o600)
}

// TokenFile returns the path of the local management token file.
func (m *Manager) TokenFile() string {
	if m == nil {
		return ""
	}
	return m.tokenFile
}

// ListenerAddr returns the configured management listen address.
func (m *Manager) ListenerAddr() string {
	if m == nil {
		return ""
	}
	return m.listenAddr
}

// Run serves the management API/UI and manages the core lifecycle. It
// auto-starts the core when configured and stops it before returning.
func (m *Manager) Run(ctx context.Context) error {
	if m == nil {
		return errors.New("manager is nil")
	}
	if err := validateLoopbackAddr(m.listenAddr); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", m.listenAddr)
	if err != nil {
		return fmt.Errorf("listen management interface %s: %w", m.listenAddr, err)
	}
	m.mu.Lock()
	m.server = &http.Server{
		Handler:           m.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	server := m.server
	m.mu.Unlock()
	if m.autoStart {
		if err := m.StartCore(); err != nil {
			log.Printf("management core auto-start failed: %v", err)
			if m.autoRestart {
				m.scheduleCoreRetry()
			}
		}
	}
	log.Printf("management UI listening on http://%s (token file: %s)", ln.Addr().String(), m.tokenFile)
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(ln) }()
	select {
	case <-ctx.Done():
		if err := m.StopCore(); err != nil {
			log.Printf("management core stop: %v", err)
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		<-serveErr
		return nil
	case err := <-serveErr:
		if stopErr := m.StopCore(); stopErr != nil {
			log.Printf("management core stop: %v", stopErr)
		}
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// Handler returns the loopback HTTP handler. It is exposed for tests and for
// embedding; callers must not bind it to a non-loopback listener.
func (m *Manager) Handler() http.Handler {
	return newHTTPHandler(m)
}

// StartCore loads the current config and starts the in-process core.
func (m *Manager) StartCore() error {
	return m.startCoreInternal(false)
}

// startCoreInternal loads the current config and starts the in-process core.
// When keepStopped is set (the auto-restart path), an explicit stop request
// made before the core is created wins and cancels the start.
func (m *Manager) startCoreInternal(keepStopped bool) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("core is already running")
	}
	if keepStopped && m.stopRequested {
		m.mu.Unlock()
		return errors.New("core start cancelled by stop")
	}
	m.mu.Unlock()
	cfg, err := config.Load(m.configPath, m.identity.Public)
	if err != nil {
		werr := err
		if errors.Is(err, os.ErrNotExist) {
			werr = fmt.Errorf("%w: %s", ErrConfigNotFound, m.configPath)
		} else {
			werr = fmt.Errorf("%w: %v", ErrConfigInvalid, err)
		}
		m.mu.Lock()
		m.configErr = err.Error()
		m.cfg = nil
		m.lastError = werr.Error()
		m.lastAction = "start"
		m.lastActionAt = time.Now()
		m.mu.Unlock()
		if m.autoRestart {
			m.scheduleCoreRetry()
		}
		return werr
	}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("core is already running")
	}
	if keepStopped && m.stopRequested {
		m.mu.Unlock()
		return errors.New("core start cancelled by stop")
	}
	run := &coreRun{cancel: nil, done: make(chan struct{})}
	coreCtx, cancel := context.WithCancel(context.Background())
	run.cancel = cancel
	m.core = run
	m.running = true
	if !keepStopped {
		m.stopRequested = false
	}
	m.startedAt = time.Now()
	m.lastError = ""
	m.lastAction = "start"
	m.lastActionAt = time.Now()
	m.cfg = cfg
	m.configErr = ""
	m.coreStatus = CoreStatus{}
	m.hasStatus = false
	dll := m.wintunDLL
	m.mu.Unlock()
	go func() {
		runErr := m.startCore(coreCtx, cfg, m.identity, dll, func(status CoreStatus) {
			m.updateCoreStatus(status)
		})
		retry := false
		m.mu.Lock()
		if m.core == run {
			m.running = false
			m.core = nil
			m.hasStatus = false
			if runErr != nil {
				m.lastError = runErr.Error()
			}
			retry = m.autoRestart && !m.stopRequested
		}
		m.mu.Unlock()
		close(run.done)
		if retry {
			m.scheduleCoreRetry()
		}
	}()
	select {
	case <-run.done:
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.lastError != "" {
			return errors.New(m.lastError)
		}
		return errors.New("core exited immediately")
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}

const coreRetryDelay = 3 * time.Second

// scheduleCoreRetry retries an unexpectedly exited or failed core when the
// manager was configured for service-style auto-restart. Explicit stop
// requests and manager shutdown set stopRequested and prevent a retry.
func (m *Manager) scheduleCoreRetry() {
	m.mu.Lock()
	if !m.autoRestart || m.stopRequested || m.retryScheduled {
		m.mu.Unlock()
		return
	}
	m.retryScheduled = true
	m.mu.Unlock()
	go func() {
		timer := time.NewTimer(coreRetryDelay)
		<-timer.C
		m.mu.Lock()
		m.retryScheduled = false
		shouldStart := m.autoRestart && !m.stopRequested && !m.running && m.core == nil
		m.mu.Unlock()
		if !shouldStart {
			return
		}
		if err := m.startCoreInternal(true); err != nil {
			log.Printf("management core retry failed: %v", err)
			m.scheduleCoreRetry()
		}
	}()
}

// StopCore cancels and waits for the managed core. TUN, routes, gateway rules
// and peer links are cleaned by the core before this returns.
func (m *Manager) StopCore() error {
	m.mu.Lock()
	m.stopRequested = true
	run := m.core
	if run == nil {
		m.mu.Unlock()
		return nil
	}
	m.lastAction = "stop"
	m.lastActionAt = time.Now()
	run.cancel()
	m.mu.Unlock()
	<-run.done
	return nil
}

// RestartCore stops and restarts the managed core.
func (m *Manager) RestartCore() error {
	if err := m.StopCore(); err != nil {
		return err
	}
	if err := m.StartCore(); err != nil {
		return err
	}
	m.mu.Lock()
	m.lastAction = "restart"
	m.lastActionAt = time.Now()
	m.mu.Unlock()
	return nil
}

func (m *Manager) updateCoreStatus(status CoreStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.coreStatus = status
	m.hasStatus = true
}

// Status returns the safe management status document.
func (m *Manager) Status() Status {
	m.mu.Lock()
	identityView := IdentityView{Path: m.identityPath, PublicKey: m.identity.PublicKeyHex()}
	running := m.running
	startedAt := m.startedAt
	lastAction := m.lastAction
	lastActionAt := m.lastActionAt
	lastError := m.lastError
	cfg := m.cfg
	configErr := m.configErr
	coreStatus := m.coreStatus
	hasStatus := m.hasStatus
	configExists := false
	if _, err := os.Stat(m.configPath); err == nil {
		configExists = true
	}
	m.mu.Unlock()

	status := Status{
		Version:  version.Version,
		Identity: identityView,
		Node: NodeView{
			PublicKey: identityView.PublicKey, ConfigPath: m.configPath,
			ConfigExists: configExists, ConfigError: configErr,
		},
		Core:  CoreView{Running: running, StartedAt: startedAt, LastAction: lastAction, LastActionAt: lastActionAt, LastError: lastError},
		Peers: []PeerStatus{}, Services: []ServiceStatus{}, LANRoutes: []LANRouteStatus{},
	}
	if cfg != nil {
		status.Node.Name = cfg.Name
		status.Node.VirtualIP = cfg.VirtualIP
		if cfg.ControlEnabled() {
			status.Node.Mode = "control"
		} else {
			status.Node.Mode = "static"
		}
		status.Peers = configPeerStatuses(cfg)
		status.Services = configServiceStatuses(cfg)
		status.LANRoutes = configLANRouteStatuses(cfg)
	}
	status.Control.Enabled = cfg != nil && cfg.ControlEnabled()
	if cfg != nil {
		status.Control.Network = cfg.Network
	}
	if hasStatus {
		if coreStatus.Name != "" {
			status.Node.Name = coreStatus.Name
		}
		if coreStatus.VirtualIP != "" {
			status.Node.VirtualIP = coreStatus.VirtualIP
		}
		if coreStatus.Mode != "" {
			status.Node.Mode = coreStatus.Mode
		}
		status.Peers = coreStatus.Peers
		status.Services = coreStatus.Services
		status.LANRoutes = coreStatus.LANRoutes
		status.UnknownDrops = coreStatus.UnknownDrops
		if status.Peers == nil {
			status.Peers = []PeerStatus{}
		}
		if status.Services == nil {
			status.Services = []ServiceStatus{}
		}
		if status.LANRoutes == nil {
			status.LANRoutes = []LANRouteStatus{}
		}
		if running {
			status.Control.Connected = coreStatus.ControlConnected
			if coreStatus.Lease != nil {
				lease := *coreStatus.Lease
				lease.RemainingSeconds = remainingSeconds(lease.ExpiresAt)
				status.Control.Lease = &lease
				status.Control.Network = lease.Network
			}
		}
	}
	if !running {
		status.Control.Connected = false
		status.Control.Lease = nil
		for i := range status.Peers {
			status.Peers[i].Connected = false
			status.Peers[i].Path = ""
		}
	}
	return status
}

func remainingSeconds(expires time.Time) int64 {
	if expires.IsZero() {
		return 0
	}
	remaining := time.Until(expires)
	if remaining <= 0 {
		return 0
	}
	return int64(remaining / time.Second)
}

// GetConfig reads and validates the current node config for the API.
func (m *Manager) GetConfig() ConfigView {
	view := ConfigView{Path: m.configPath, BackupPath: m.configPath + ".bak"}
	if _, err := os.Stat(view.BackupPath); err == nil {
		view.BackupExists = true
	}
	data, err := os.ReadFile(m.configPath)
	if errors.Is(err, os.ErrNotExist) {
		return view
	}
	if err != nil {
		view.Error = err.Error()
		return view
	}
	view.Exists = true
	if len(data) > 1<<20 {
		view.Error = "config exceeds 1 MiB limit"
		return view
	}
	cfg, err := config.Parse(data, m.identity.Public)
	if err != nil {
		view.Error = err.Error()
		return view
	}
	normalized, err := json.Marshal(cfg)
	if err != nil {
		view.Error = err.Error()
		return view
	}
	view.Valid = true
	view.Config = normalized
	return view
}

// ValidateConfig validates candidate config bytes without writing anything.
func (m *Manager) ValidateConfig(data []byte) (*config.Config, error) {
	cfg, err := config.Parse(data, m.identity.Public)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfigInvalid, err)
	}
	return cfg, nil
}

// SaveConfig validates, backs up, and atomically replaces the node config.
func (m *Manager) SaveConfig(data []byte) (ConfigView, error) {
	cfg, err := m.ValidateConfig(data)
	if err != nil {
		return ConfigView{Path: m.configPath}, err
	}
	normalized, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return ConfigView{Path: m.configPath}, err
	}
	normalized = append(normalized, '\n')
	if err := writeFileAtomicWithBackup(m.configPath, normalized); err != nil {
		return ConfigView{Path: m.configPath}, err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.configErr = ""
	running := m.running
	m.lastAction = "config_save"
	m.lastActionAt = time.Now()
	m.mu.Unlock()
	view := m.GetConfig()
	view.RestartRequired = running
	return view, nil
}

// RollbackConfig restores the previous config backup and then swaps the
// current file into the backup slot.
func (m *Manager) RollbackConfig() (ConfigView, error) {
	backupPath := m.configPath + ".bak"
	data, err := os.ReadFile(backupPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ConfigView{Path: m.configPath}, errors.New("no config backup is available")
		}
		return ConfigView{Path: m.configPath}, err
	}
	cfg, err := m.ValidateConfig(data)
	if err != nil {
		return ConfigView{Path: m.configPath}, fmt.Errorf("backup is not valid: %w", err)
	}
	normalized, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return ConfigView{Path: m.configPath}, err
	}
	normalized = append(normalized, '\n')
	if err := writeFileAtomicWithBackup(m.configPath, normalized); err != nil {
		return ConfigView{Path: m.configPath}, err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.configErr = ""
	running := m.running
	m.lastAction = "config_rollback"
	m.lastActionAt = time.Now()
	m.mu.Unlock()
	view := m.GetConfig()
	view.RestartRequired = running
	return view, nil
}

// GetSettings returns management-only settings.
func (m *Manager) GetSettings() SettingsView {
	m.mu.Lock()
	defer m.mu.Unlock()
	return SettingsView{WintunDLL: m.wintunDLL}
}

// UpdateSettings validates and persists management-only settings.
func (m *Manager) UpdateSettings(settings Settings) (SettingsView, error) {
	settings.WintunDLL = strings.TrimSpace(settings.WintunDLL)
	if len(settings.WintunDLL) > 4096 {
		return SettingsView{}, errors.New("wintun_dll path is too long")
	}
	for _, r := range settings.WintunDLL {
		if unicode.IsControl(r) {
			return SettingsView{}, errors.New("wintun_dll path contains control characters")
		}
	}
	m.mu.Lock()
	old := m.wintunDLL
	m.wintunDLL = settings.WintunDLL
	if err := m.saveSettingsLocked(); err != nil {
		m.wintunDLL = old
		m.mu.Unlock()
		return SettingsView{}, err
	}
	running := m.running
	m.lastAction = "settings_save"
	m.lastActionAt = time.Now()
	view := SettingsView{WintunDLL: m.wintunDLL, RestartRequired: running && old != m.wintunDLL}
	m.mu.Unlock()
	return view, nil
}

// Logs exposes the bounded redacted log ring.
func (m *Manager) Logs() *LogRing {
	if m == nil {
		return nil
	}
	return m.logs
}

// writeFileAtomicWithBackup copies the existing file to .bak, then atomically
// replaces the target. If any step fails, the old target remains intact.
func writeFileAtomicWithBackup(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil {
		if err := writeFileAtomic(path+".bak", old, 0o600); err != nil {
			return fmt.Errorf("write config backup: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read existing config for backup: %w", err)
	}
	return writeFileAtomic(path, data, 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".ltmesh-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if err := temp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	_ = os.Chmod(path, mode)
	if dirFile, err := os.Open(dir); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}
