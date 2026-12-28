package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/control"
	"ltmesh/internal/gateway"
	"ltmesh/internal/identity"
	"ltmesh/internal/manage"
	"ltmesh/internal/mesh"
	"ltmesh/internal/p2p"
	"ltmesh/internal/relay"
	"ltmesh/internal/rendezvous"
	"ltmesh/internal/tun"
	"ltmesh/internal/tunnel"
	"ltmesh/internal/version"
)

const (
	rendezvousPeerPoll        = 500 * time.Millisecond
	rendezvousRefreshInterval = 30 * time.Second
	relayPeerPoll             = 500 * time.Millisecond
	relayRefreshInterval      = 30 * time.Second
)

type packetLink interface {
	SendDatagram(packet []byte) error
	ReceiveDatagram(ctx context.Context) ([]byte, error)
	Close() error
	RemoteAddr() string
	LocalKey() string
	RemoteKey() string
}

type relayLink struct {
	sess      *relay.Session
	localKey  string
	remoteKey string
}

func (l *relayLink) SendDatagram(packet []byte) error { return l.sess.SendPacket(packet) }
func (l *relayLink) ReceiveDatagram(ctx context.Context) ([]byte, error) {
	return l.sess.ReceivePacket(ctx)
}
func (l *relayLink) Close() error       { return l.sess.Close() }
func (l *relayLink) RemoteAddr() string { return "relay:" + l.sess.ID() }
func (l *relayLink) LocalKey() string   { return l.localKey }
func (l *relayLink) RemoteKey() string  { return l.remoteKey }

func main() {
	if err := run(); err != nil {
		log.Printf("%v", err)
		os.Exit(1)
	}
}

var errControlMembershipChanged = errors.New("control membership changed")

func runControlMode(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string, report func(manage.CoreStatus)) error {
	for {
		err := runControlModeOnce(ctx, cfg, id, wintunDLL, report)
		if errors.Is(err, errControlMembershipChanged) {
			log.Printf("control membership changed; reloading peer list")
			continue
		}
		return err
	}
}

func runControlModeOnce(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string, report func(manage.CoreStatus)) error {
	serverKey, err := identity.ParsePublicKey(cfg.ControlKey)
	if err != nil {
		return fmt.Errorf("parse control_key: %w", err)
	}
	ctrl, err := control.DialAddress(ctx, cfg.Control, id, serverKey)
	if err != nil {
		return fmt.Errorf("connect control: %w", err)
	}
	defer ctrl.Close()
	network := cfg.Network
	lease, members, err := control.AcquireOrJoin(ctx, ctrl, network, cfg.PreferredVirtualIP, cfg.Invite)
	if err != nil {
		return fmt.Errorf("control acquire network %s: %w", network, err)
	}
	effective, err := control.ApplyLease(cfg, id.Public, lease, members)
	if err != nil {
		return fmt.Errorf("control sync network %s: %w", network, err)
	}
	log.Printf("control lease network=%s virtual_ip=%s lease_ttl=%s members=%d", network, lease.VirtualIP, lease.TTL, len(members))
	if err := ctrl.PublishServices(ctx, network, controlServicesFromConfig(effective.Services)); err != nil {
		return fmt.Errorf("publish control services network %s: %w", network, err)
	}
	discovered, err := ctrl.SyncServices(ctx, network)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("control service discovery unavailable network=%s: %v", network, err)
		}
		discovered = nil
	} else {
		log.Printf("control services discovered network=%s count=%d", network, len(discovered))
	}
	if err := ctrl.PublishRoutes(ctx, network, effective.LANInterface, controlRoutesFromConfig(effective.LANRoutes)); err != nil {
		return fmt.Errorf("publish control LAN routes network %s: %w", network, err)
	}
	discoveredRoutes, err := syncControlRoutesWithGrace(ctx, ctrl, network, members)
	if err != nil {
		return fmt.Errorf("control LAN route sync network %s: %w", network, err)
	}
	effective, err = control.ApplyRoutes(effective, id.Public, discoveredRoutes)
	if err != nil {
		return fmt.Errorf("control LAN route apply network %s: %w", network, err)
	}
	log.Printf("control LAN routes discovered network=%s count=%d", network, len(discoveredRoutes))
	hub := newCoreStatusHub(effective, id, report)
	hub.setLease(&lease, members)
	hub.emit()
	return runWithControl(ctx, effective, id, ctrl, network, lease, members, discovered, discoveredRoutes, wintunDLL, hub)
}

func syncControlRoutesWithGrace(ctx context.Context, ctrl *control.Client, network string, members []control.Member) ([]control.Route, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		routes, err := ctrl.SyncRoutes(ctx, network)
		if err != nil {
			return nil, err
		}
		if len(routes) > 0 || len(members) <= 1 || !time.Now().Before(deadline) {
			return routes, nil
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func controlServicesFromConfig(services []config.Service) []control.Service {
	converted := make([]control.Service, 0, len(services))
	for _, svc := range services {
		converted = append(converted, control.Service{
			Name:         svc.Name,
			Protocol:     svc.Protocol,
			Port:         svc.Port,
			AllowedPeers: append([]string(nil), svc.AllowedPeers...),
		})
	}
	return converted
}

func controlRoutesFromConfig(routes []config.LANRoute) []control.Route {
	converted := make([]control.Route, 0, len(routes))
	for _, route := range routes {
		converted = append(converted, control.Route{
			Name:         route.Name,
			CIDR:         route.CIDR,
			AllowedPeers: append([]string(nil), route.AllowedPeers...),
			Masquerade:   route.Masquerade,
		})
	}
	return converted
}

func runWithControl(ctx context.Context, cfg *config.Config, id *identity.Identity, ctrl *control.Client, network string, lease control.Lease, members []control.Member, services []control.Service, routes []control.Route, wintunDLL string, hub *coreStatusHub) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	meshErrCh := make(chan error, 1)
	go func() {
		meshErrCh <- mesh.RunWithStatus(runCtx, cfg, id, wintunDLL, hub.setMesh)
	}()
	controlErrCh := make(chan error, 1)
	go func() {
		controlErrCh <- renewControlLoop(runCtx, ctrl, network, lease, members, services, routes, hub)
	}()

	select {
	case meshErr := <-meshErrCh:
		cancel()
		controlErr := <-controlErrCh
		if meshErr != nil {
			return meshErr
		}
		return controlErr
	case controlErr := <-controlErrCh:
		cancel()
		meshErr := <-meshErrCh
		if controlErr != nil {
			return controlErr
		}
		return meshErr
	}
}

func renewControlLoop(ctx context.Context, ctrl *control.Client, network string, lease control.Lease, members []control.Member, services []control.Service, routes []control.Route, hub *coreStatusHub) error {
	for {
		interval := controlRenewInterval(lease.TTL)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-ctrl.Done():
			timer.Stop()
			return errors.New("control connection closed")
		case <-timer.C:
		}
		nextLease, nextMembers, err := ctrl.Renew(ctx, network)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("control renew network %s: %w", network, err)
		}
		if nextLease.VirtualIP != lease.VirtualIP {
			return fmt.Errorf("control lease changed virtual IP from %s to %s", lease.VirtualIP, nextLease.VirtualIP)
		}
		if !control.MembersEqual(members, nextMembers) {
			log.Printf("control membership changed; reloading core peer list")
			return errControlMembershipChanged
		}
		lease = nextLease
		if hub != nil {
			hub.setLease(&nextLease, members)
		}
		nextRoutes, routeErr := ctrl.SyncRoutes(ctx, network)
		if routeErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("control LAN route sync network %s: %w", network, routeErr)
		}
		if !control.RoutesEqual(routes, nextRoutes) {
			return fmt.Errorf("control LAN routes changed; restart required to apply the new route set")
		}
		routes = nextRoutes
		nextServices, discoveryErr := ctrl.SyncServices(ctx, network)
		if discoveryErr != nil {
			if ctx.Err() == nil {
				log.Printf("control service discovery failed: %v", discoveryErr)
			}
		} else if !control.ServicesEqual(services, nextServices) {
			log.Printf("control service metadata changed; local ACL remains authoritative (discovered=%d)", len(nextServices))
			services = nextServices
		}
	}
}

func controlRenewInterval(ttl time.Duration) time.Duration {
	interval := ttl / 3
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	return interval
}

func run() (retErr error) {
	var (
		identityPath  = flag.String("identity", "identity.json", "device identity file (created if missing)")
		configPath    = flag.String("config", "", "multi-peer JSON configuration file; mutually exclusive with single-peer flags")
		name          = flag.String("name", hostname(), "node display name")
		listenAddr    = flag.String("listen", "0.0.0.0:7777", "QUIC listen address for manual server mode")
		connectAddr   = flag.String("connect", "", "remote QUIC address; non-empty enables manual client mode")
		peerKeyHex    = flag.String("peer-key", "", "pinned peer Ed25519 public key (64 hex chars)")
		tunName       = flag.String("tun", "ltmesh0", "TUN interface/adapter name")
		localIP       = flag.String("local-ip", "", "local virtual IPv4 address, for example 10.200.0.1")
		peerIP        = flag.String("peer-ip", "", "peer virtual IPv4 address, for example 10.200.0.2")
		mtu           = flag.Int("mtu", 1200, "TUN MTU")
		wintunDLL     = flag.String("wintun-dll", "", "Windows only: path to the user-supplied wintun.dll (default: executable directory, then %SystemRoot%\\System32)")
		printKey      = flag.Bool("print-key", false, "print public key and exit")
		manageMode    = flag.Bool("manage", false, "run the loopback management API/UI and managed core")
		manageAddr    = flag.String("manage-addr", "127.0.0.1:7781", "loopback listen address for the management UI/API")
		manageState   = flag.String("manage-state-dir", "", "management state directory for token/settings (default: config directory)")
		manageToken   = flag.String("manage-token-file", "", "management bearer-token file (default: <state-dir>/management.token)")
		manageLog     = flag.String("manage-log-file", "", "optional rotating redacted management log file (Linux default: stderr/journald)")
		manageNoAuto  = flag.Bool("manage-no-auto-start", false, "do not auto-start the managed core when the management server starts")
		manageAPIOnly = flag.Bool("manage-api-only", false, "serve the management API only; disable the legacy browser UI")
		manageRestart = flag.Bool("manage-auto-restart", false, "retry a failed or unexpectedly exited managed core (service-style)")
		versionFlag   = flag.Bool("version", false, "print version and exit")
		checkConfig   = flag.Bool("check-config", false, "validate --config (and static LAN gateway settings) and exit")

		rendezvousAddr = flag.String("rendezvous", "", "rendezvous server UDP address (host:port); enables rendezvous mode")
		serverKeyHex   = flag.String("server-key", "", "pinned rendezvous server Ed25519 public key (64 hex chars)")
		udpListen      = flag.String("udp-listen", "0.0.0.0:0", "direct UDP listen address in rendezvous/relay mode; shared by rendezvous, probes, and peer QUIC")
		directMode     = flag.Bool("direct", false, "force manual --listen/--connect mode (P0/P1 compatibility)")
		rendezvousWait = flag.Duration("rendezvous-wait", 30*time.Second, "how long to wait for the peer to register in rendezvous mode")
		punchTimeout   = flag.Duration("punch-timeout", p2p.DefaultPunchTimeout, "hole-punch and direct QUIC timeout in rendezvous mode")

		relayAddr   = flag.String("relay", "", "relay server UDP address (host:port); enables relay fallback")
		relayKeyHex = flag.String("relay-key", "", "pinned relay server Ed25519 public key (64 hex chars)")
		forceRelay  = flag.Bool("force-relay", false, "skip direct P2P and use relay (requires --relay)")
		relayWait   = flag.Duration("relay-wait", 30*time.Second, "how long to wait for the peer to register on relay")
	)
	flag.Parse()
	if *versionFlag {
		fmt.Println(version.Version)
		return nil
	}

	id, err := identity.LoadOrCreate(*identityPath)
	if err != nil {
		return fmt.Errorf("load identity: %w", err)
	}
	if *printKey {
		fmt.Println(id.PublicKeyHex())
		return nil
	}
	if *checkConfig {
		if *configPath == "" {
			return errors.New("--check-config requires --config")
		}
		cfg, err := config.Load(*configPath, id.Public)
		if err != nil {
			return fmt.Errorf("config invalid: %w", err)
		}
		if !cfg.ControlEnabled() {
			if err := gateway.Validate(cfg); err != nil {
				return fmt.Errorf("gateway config invalid: %w", err)
			}
		}
		fmt.Println("config OK")
		return nil
	}

	setFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	if *manageMode {
		if *configPath == "" {
			return errors.New("--manage requires --config")
		}
		for _, name := range []string{
			"name", "listen", "connect", "peer-key", "tun", "local-ip", "peer-ip", "mtu",
			"rendezvous", "server-key", "udp-listen", "direct", "rendezvous-wait", "punch-timeout",
			"relay", "relay-key", "force-relay", "relay-wait",
		} {
			if setFlags[name] {
				return fmt.Errorf("--manage cannot be combined with --%s", name)
			}
		}
		return runManage(*configPath, *identityPath, id, *wintunDLL, *manageAddr, *manageState, *manageToken, *manageLog, !*manageNoAuto, *manageRestart, *manageAPIOnly)
	}
	if *configPath != "" {
		for _, name := range []string{
			"name", "listen", "connect", "peer-key", "tun", "local-ip", "peer-ip", "mtu",
			"rendezvous", "server-key", "udp-listen", "direct", "rendezvous-wait", "punch-timeout",
			"relay", "relay-key", "force-relay", "relay-wait",
		} {
			if setFlags[name] {
				return fmt.Errorf("--config cannot be combined with --%s", name)
			}
		}
		cfg, err := config.Load(*configPath, id.Public)
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if cfg.ControlEnabled() {
			return runControlMode(ctx, cfg, id, *wintunDLL, nil)
		}
		return mesh.Run(ctx, cfg, id, *wintunDLL)
	}
	rendezvousMode := *rendezvousAddr != ""
	relayMode := *relayAddr != ""
	forceRelayMode := *forceRelay
	if forceRelayMode {
		if !relayMode {
			return errors.New("--force-relay requires --relay")
		}
		if *directMode {
			return errors.New("--force-relay cannot be combined with --direct")
		}
		if setFlags["listen"] || setFlags["connect"] {
			return errors.New("--force-relay cannot be combined with --listen/--connect")
		}
		if *relayKeyHex == "" {
			return errors.New("--relay-key is required with --relay")
		}
		if *relayWait <= 0 {
			return errors.New("--relay-wait must be positive")
		}
	} else {
		if *directMode && rendezvousMode {
			return errors.New("--direct cannot be combined with --rendezvous")
		}
		if rendezvousMode {
			if *serverKeyHex == "" {
				return errors.New("--server-key is required with --rendezvous")
			}
			if setFlags["listen"] || setFlags["connect"] {
				return errors.New("--listen/--connect are manual-mode flags; use --udp-listen with --rendezvous")
			}
			if *rendezvousWait <= 0 {
				return errors.New("--rendezvous-wait must be positive")
			}
			if *punchTimeout <= 0 {
				return errors.New("--punch-timeout must be positive")
			}
			if relayMode {
				if *relayKeyHex == "" {
					return errors.New("--relay-key is required with --relay")
				}
				if *relayWait <= 0 {
					return errors.New("--relay-wait must be positive")
				}
			}
		} else {
			if *serverKeyHex != "" {
				return errors.New("--server-key requires --rendezvous")
			}
			if setFlags["udp-listen"] {
				return errors.New("--udp-listen requires --rendezvous or --force-relay")
			}
			if relayMode {
				return errors.New("--relay fallback requires --rendezvous or --force-relay")
			}
			if *relayKeyHex != "" {
				return errors.New("--relay-key requires --relay")
			}
		}
	}
	if *relayKeyHex != "" && !relayMode {
		return errors.New("--relay-key requires --relay")
	}
	if relayMode && *relayKeyHex == "" {
		return errors.New("--relay-key is required with --relay")
	}
	if *peerKeyHex == "" {
		return errors.New("--peer-key is required (exchange public keys with --print-key first)")
	}
	peerKey, err := identity.ParsePublicKey(*peerKeyHex)
	if err != nil {
		return fmt.Errorf("invalid --peer-key: %w", err)
	}
	if bytes.Equal(peerKey, id.Public) {
		return errors.New("--peer-key must not be the local public key")
	}
	if *localIP == "" || *peerIP == "" {
		return errors.New("--local-ip and --peer-ip are required")
	}

	var (
		serverKey ed25519.PublicKey
		rvAddr    *net.UDPAddr
	)
	if rendezvousMode && !forceRelayMode {
		serverKey, err = identity.ParsePublicKey(*serverKeyHex)
		if err != nil {
			return fmt.Errorf("invalid --server-key: %w", err)
		}
		rvAddr, err = net.ResolveUDPAddr("udp", *rendezvousAddr)
		if err != nil {
			return fmt.Errorf("invalid --rendezvous address: %w", err)
		}
	}
	var (
		relayKey     ed25519.PublicKey
		relayAddrUDP *net.UDPAddr
	)
	if relayMode {
		relayKey, err = identity.ParsePublicKey(*relayKeyHex)
		if err != nil {
			return fmt.Errorf("invalid --relay-key: %w", err)
		}
		relayAddrUDP, err = net.ResolveUDPAddr("udp", *relayAddr)
		if err != nil {
			return fmt.Errorf("invalid --relay address: %w", err)
		}
	}

	dev, err := tun.Open(tun.Config{
		Name:      *tunName,
		LocalIP:   *localIP,
		PeerIP:    *peerIP,
		MTU:       *mtu,
		WintunDLL: *wintunDLL,
	})
	if err != nil {
		return fmt.Errorf("open TUN: %w", err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close TUN: %w", err))
		}
	}()
	log.Printf("TUN ready name=%s local=%s peer=%s mtu=%d", dev.Name(), *localIP, *peerIP, dev.MTU())
	if info, ok := dev.(interface{ Info() string }); ok {
		if fields := info.Info(); fields != "" {
			log.Printf("TUN backend: %s", fields)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var link packetLink
	if forceRelayMode {
		sock, err := p2p.OpenSocket(p2p.SocketConfig{
			LocalAddr: *udpListen,
			Identity:  id,
			PeerKey:   peerKey,
		})
		if err != nil {
			return fmt.Errorf("open shared UDP socket: %w", err)
		}
		defer func() {
			if err := sock.Close(); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("close shared UDP socket: %w", err))
			}
		}()
		rc, err := relay.Dial(ctx, sock.Transport(), relayAddrUDP, id, relayKey, peerKey)
		if err != nil {
			return fmt.Errorf("relay: %w", err)
		}
		defer func() {
			if err := rc.Close(); err != nil {
				log.Printf("close relay: %v", err)
			}
		}()
		if _, err := rc.Register(ctx); err != nil {
			return fmt.Errorf("relay register: %w", err)
		}
		log.Printf("relay registered node=%s server=%s", id.PublicKeyHex(), rc.RemoteAddr())
		refreshCtx, cancelRefresh := context.WithCancel(ctx)
		defer cancelRefresh()
		go refreshRelay(refreshCtx, rc)
		sess, err := establishRelaySession(ctx, rc, id, peerKey, *relayWait)
		if err != nil {
			return fmt.Errorf("relay session: %w", err)
		}
		if err := sess.Handshake(ctx); err != nil {
			return fmt.Errorf("relay E2E handshake: %w", err)
		}
		log.Printf("relay session ready session=%s initiator=%v peer=%s", sess.ID(), sess.Initiator(), fmt.Sprintf("%x", []byte(peerKey)))
		link = &relayLink{sess: sess, localKey: id.PublicKeyHex(), remoteKey: fmt.Sprintf("%x", []byte(peerKey))}
	} else if rendezvousMode {
		sock, err := p2p.OpenSocket(p2p.SocketConfig{
			LocalAddr: *udpListen,
			Identity:  id,
			PeerKey:   peerKey,
		})
		if err != nil {
			return fmt.Errorf("open shared UDP socket: %w", err)
		}
		defer func() {
			if err := sock.Close(); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("close shared UDP socket: %w", err))
			}
		}()
		log.Printf("UDP socket ready local=%s", sock.LocalAddr())

		rv, err := rendezvous.Dial(ctx, sock.Transport(), rvAddr, id, serverKey)
		if err != nil {
			return fmt.Errorf("rendezvous: %w", err)
		}
		defer func() {
			if err := rv.Close(); err != nil {
				log.Printf("close rendezvous: %v", err)
			}
		}()
		log.Printf("rendezvous connected server=%s", rv.RemoteAddr())

		reg, err := rv.Register(ctx, *name, sock.LocalAddr().String())
		if err != nil {
			return fmt.Errorf("rendezvous register: %w", err)
		}
		log.Printf("rendezvous registered node=%s observed=%s observed_family=%s listen=%s listen_family=%s",
			reg.PublicKey, reg.Observed, reg.ObservedFamily, reg.Listen, reg.ListenFamily)

		refreshCtx, cancelRefresh := context.WithCancel(ctx)
		defer cancelRefresh()
		go refreshRendezvous(refreshCtx, rv, *name, sock.LocalAddr().String())

		peerInfo, err := waitForPeer(ctx, rv, peerKey, *rendezvousWait)
		if err != nil {
			return fmt.Errorf("rendezvous query: %w", err)
		}
		log.Printf("rendezvous peer found peer=%s observed=%s observed_family=%s listen=%s listen_family=%s",
			peerInfo.PublicKey, peerInfo.Observed, peerInfo.ObservedFamily, peerInfo.Listen, peerInfo.ListenFamily)

		candidates, err := p2p.SelectCandidates(peerInfo.Observed, peerInfo.Listen, peerInfo.ObservedFamily)
		if err != nil {
			return fmt.Errorf("select peer candidates: %w", err)
		}
		directLink, directErr := p2p.Direct(ctx, sock, id, peerKey, candidates, p2p.DirectOptions{
			PunchTimeout: *punchTimeout,
			Logf:         log.Printf,
		})
		if directErr == nil {
			link = directLink
			cancelRefresh()
			if err := rv.Close(); err != nil {
				log.Printf("close rendezvous: %v", err)
			}
		} else {
			if !relayMode {
				return directErr
			}
			log.Printf("direct connection failed; falling back to relay: %v", directErr)
			cancelRefresh()
			if err := rv.Close(); err != nil {
				log.Printf("close rendezvous: %v", err)
			}
			rc, err := relay.Dial(ctx, sock.Transport(), relayAddrUDP, id, relayKey, peerKey)
			if err != nil {
				return fmt.Errorf("relay fallback: %w", err)
			}
			defer func() {
				if err := rc.Close(); err != nil {
					log.Printf("close relay: %v", err)
				}
			}()
			if _, err := rc.Register(ctx); err != nil {
				return fmt.Errorf("relay register: %w", err)
			}
			log.Printf("relay registered node=%s server=%s", id.PublicKeyHex(), rc.RemoteAddr())
			relayRefreshCtx, cancelRelayRefresh := context.WithCancel(ctx)
			defer cancelRelayRefresh()
			go refreshRelay(relayRefreshCtx, rc)
			sess, err := establishRelaySession(ctx, rc, id, peerKey, *relayWait)
			if err != nil {
				return fmt.Errorf("relay session: %w", err)
			}
			if err := sess.Handshake(ctx); err != nil {
				return fmt.Errorf("relay E2E handshake: %w", err)
			}
			log.Printf("relay session ready session=%s initiator=%v peer=%s", sess.ID(), sess.Initiator(), fmt.Sprintf("%x", []byte(peerKey)))
			link = &relayLink{sess: sess, localKey: id.PublicKeyHex(), remoteKey: fmt.Sprintf("%x", []byte(peerKey))}
		}
	} else {
		linkCfg := tunnel.Config{Identity: id, PeerKey: peerKey}
		if *connectAddr != "" {
			linkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			directLink, err := tunnel.Dial(linkCtx, *connectAddr, linkCfg)
			cancel()
			if err != nil {
				return fmt.Errorf("dial: %w", err)
			}
			link = directLink
		} else {
			ln, err := tunnel.Listen(*listenAddr, linkCfg)
			if err != nil {
				return fmt.Errorf("listen: %w", err)
			}
			defer func() {
				if err := ln.Close(); err != nil {
					log.Printf("close listener: %v", err)
				}
			}()
			log.Printf("listening on %s publicKey=%s", ln.Addr(), id.PublicKeyHex())
			directLink, err := ln.Accept(ctx)
			if err != nil {
				return fmt.Errorf("accept: %w", err)
			}
			link = directLink
		}
	}
	defer func() {
		if err := link.Close(); err != nil {
			log.Printf("close link: %v", err)
		}
	}()
	log.Printf("peer connected name=%s remote=%s localKey=%s peerKey=%s", *name, link.RemoteAddr(), link.LocalKey(), link.RemoteKey())

	errCh := make(chan error, 2)
	go func() { errCh <- tunToLink(ctx, dev, link) }()
	go func() { errCh <- linkToTun(ctx, dev, link) }()

	select {
	case <-ctx.Done():
		log.Printf("shutting down")
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("forwarding stopped: %v", err)
		}
	}
	return nil
}

func establishRelaySession(ctx context.Context, rc *relay.Client, id *identity.Identity, peerKey ed25519.PublicKey, wait time.Duration) (*relay.Session, error) {
	if bytes.Compare(id.Public, peerKey) < 0 {
		deadline := time.Now().Add(wait)
		for {
			sess, err := rc.OpenSession(ctx, peerKey)
			if err == nil {
				return sess, nil
			}
			var relayErr *relay.Error
			if !errors.As(err, &relayErr) || relayErr.Code != relay.ErrorPeerNotRegistered {
				return nil, err
			}
			if time.Now().After(deadline) {
				return nil, fmt.Errorf("peer not registered on relay within %s: %w", wait, err)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(relayPeerPoll):
			}
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return rc.AcceptSession(waitCtx)
}

func refreshRelay(ctx context.Context, rc *relay.Client) {
	ticker := time.NewTicker(relayRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := rc.Register(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("relay refresh failed: %v", err)
			}
		}
	}
}

func waitForPeer(ctx context.Context, rv *rendezvous.Client, peerKey ed25519.PublicKey, timeout time.Duration) (rendezvous.NodeInfo, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		info, err := rv.Query(waitCtx, peerKey)
		if err == nil {
			return info, nil
		}
		var serverErr *rendezvous.ServerError
		if !errors.As(err, &serverErr) || serverErr.Code != rendezvous.ErrorPeerNotFound {
			return rendezvous.NodeInfo{}, err
		}
		timer := time.NewTimer(rendezvousPeerPoll)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			return rendezvous.NodeInfo{}, fmt.Errorf("peer not found via rendezvous within %s: %w", timeout, waitCtx.Err())
		case <-timer.C:
		}
	}
}

func refreshRendezvous(ctx context.Context, rv *rendezvous.Client, name, listen string) {
	ticker := time.NewTicker(rendezvousRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := rv.Register(ctx, name, listen); err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("rendezvous refresh failed: %v", err)
			}
		}
	}
}

func tunToLink(ctx context.Context, dev tun.Device, link packetLink) error {
	buf := make([]byte, dev.MTU()+256)
	for {
		n, err := dev.ReadPacket(buf)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("read TUN: %w", err)
		}
		if n == 0 {
			continue
		}
		if err := link.SendDatagram(buf[:n]); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A single oversized/failed datagram must not kill the link.
			log.Printf("drop outgoing packet (%d bytes): %v", n, err)
		}
	}
}

func linkToTun(ctx context.Context, dev tun.Device, link packetLink) error {
	for {
		packet, err := link.ReceiveDatagram(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if len(packet) == 0 {
			continue
		}
		if _, err := dev.WritePacket(packet); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("write TUN: %w", err)
		}
	}
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "ltmesh"
	}
	return h
}
