package control

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

// Options configures the control server process.
type Options struct {
	Identity   *identity.Identity
	ListenAddr string
	StatePath  string
	ConfigPath string
}

type lease struct {
	publicKey string
	ip        uint32
	expiresAt time.Time
}

type networkRuntime struct {
	parsed   *parsedNetwork
	leases   map[string]*lease
	byIP     map[uint32]string
	services map[string][]Service
	gateways map[string]gatewayRuntime
	// Effective membership is static config plus dynamicMembers minus
	// revoked. The parsed.members/order fields are kept in sync with this
	// effective view; dynamic/revoked/invites are persisted in state.
	dynamicMembers map[string]MemberConfig
	revoked        map[string]struct{}
	invites        map[string]*inviteRuntime
}

type gatewayRuntime struct {
	lanInterface string
	routes       []Route
	// activeConn binds the published routes to the control connection that
	// published them. It is runtime-only and is never written to state.
	activeConn uint64
}

type gatewaySeed struct {
	lanInterface string
	routes       []Route
	activeConn   uint64
}

type leaseSeed struct {
	virtualIP string
	expiresAt time.Time
}

// Server is one authenticated control service managing IPAM and membership.
type Server struct {
	cfg        Config
	ttl        time.Duration
	identity   *identity.Identity
	statePath  string
	configPath string
	ln         *quic.Listener
	transport  *quic.Transport
	udp        *net.UDPConn
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup

	mu         sync.Mutex
	networks   map[string]*networkRuntime
	order      []string
	nextConnID uint64
	latestConn map[string]uint64

	connMu sync.Mutex
	conns  map[*quic.Conn]struct{}

	closeOnce sync.Once
	closeErr  error
}

// Listen starts a control service. The caller owns Close.
func Listen(cfg Config, opts Options) (*Server, error) {
	if opts.Identity == nil {
		return nil, errors.New("control server identity is required")
	}
	if opts.StatePath == "" {
		return nil, errors.New("control state path is required")
	}
	if opts.ListenAddr == "" {
		opts.ListenAddr = "0.0.0.0:7780"
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	parsed, order, err := parseConfiguredNetworks(&cfg)
	if err != nil {
		return nil, err
	}
	state, err := loadState(opts.StatePath)
	if err != nil {
		return nil, err
	}
	if err := applyStateMembership(parsed, state); err != nil {
		return nil, err
	}
	seeds := seedsFromState(state)
	serviceSeeds := serviceSeedsFromState(state)
	routeSeeds := routeSeedsFromState(state)
	runtimes, err := buildRuntimes(parsed, order, cfg.LeaseTTL(), seeds, serviceSeeds, routeSeeds, time.Now())
	if err != nil {
		return nil, err
	}
	for id, rt := range runtimes {
		if sn, ok := state.Networks[id]; ok {
			if err := applyRuntimeMembership(rt, sn); err != nil {
				return nil, fmt.Errorf("apply state membership for %s: %w", id, err)
			}
		}
	}
	server := &Server{
		cfg:        cfg,
		ttl:        cfg.LeaseTTL(),
		identity:   opts.Identity,
		statePath:  opts.StatePath,
		configPath: opts.ConfigPath,
		networks:   runtimes,
		order:      order,
		latestConn: make(map[string]uint64),
		conns:      make(map[*quic.Conn]struct{}),
	}
	server.mu.Lock()
	err = server.persistLocked()
	server.mu.Unlock()
	if err != nil {
		return nil, err
	}

	addr, err := net.ResolveUDPAddr("udp", opts.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve control listen address %q: %w", opts.ListenAddr, err)
	}
	udp, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen control UDP %s: %w", opts.ListenAddr, err)
	}
	transport := &quic.Transport{Conn: udp}
	tlsConf, err := opts.Identity.ServerTLSConfig(ALPN)
	if err != nil {
		_ = udp.Close()
		return nil, err
	}
	ln, err := transport.Listen(tlsConf, serverQUICConfig())
	if err != nil {
		_ = transport.Close()
		_ = udp.Close()
		return nil, fmt.Errorf("listen control QUIC: %w", err)
	}
	server.ctx, server.cancel = context.WithCancel(context.Background())
	server.ln = ln
	server.transport = transport
	server.udp = udp
	server.wg.Add(2)
	go server.acceptLoop()
	go server.cleanupLoop(cleanupInterval(cfg.LeaseTTL()))
	networks := make([]string, 0, len(order))
	for _, id := range order {
		if rt, ok := runtimes[id]; ok {
			networks = append(networks, fmt.Sprintf("%s(%d members, pool %s-%s)", id, len(rt.parsed.members), uint32ToIP(rt.parsed.poolStart), uint32ToIP(rt.parsed.poolEnd)))
		}
	}
	log.Printf("control listening on %s publicKey=%s networks=%v lease_ttl=%s", ln.Addr(), opts.Identity.PublicKeyHex(), networks, cfg.LeaseTTL())
	return server, nil
}

// AddNetwork adds an isolated network at runtime and persists it to the
// control configuration file. Existing runtime/state for other networks is
// untouched. The JSON file is written atomically.
func (s *Server) AddNetwork(nc NetworkConfig) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	normalized, err := normalizeNetworkConfig(&nc)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.networks[nc.ID]; exists {
		return errorMessage(ErrorInvalidMessage, "network already exists")
	}
	if len(s.cfg.Networks) >= MaxNetworks {
		return fmt.Errorf("networks has %d entries; maximum is %d", len(s.cfg.Networks)+1, MaxNetworks)
	}
	for i := range s.cfg.Networks {
		existing, err := normalizeNetworkConfig(&s.cfg.Networks[i])
		if err != nil {
			return fmt.Errorf("existing network %q: %w", s.cfg.Networks[i].ID, err)
		}
		if cidrOverlap(existing, normalized) {
			return fmt.Errorf("cidr %s overlaps existing network %q", nc.CIDR, existing.cfg.ID)
		}
	}
	if s.configPath == "" {
		return errors.New("control config path is required to add a network")
	}
	next := s.cfg
	next.Networks = append(append([]NetworkConfig(nil), s.cfg.Networks...), nc)
	if err := next.Validate(); err != nil {
		return err
	}
	if err := writeControlConfig(s.configPath, next); err != nil {
		return err
	}
	rt := &networkRuntime{
		parsed:         normalized,
		leases:         make(map[string]*lease),
		byIP:           make(map[uint32]string),
		services:       make(map[string][]Service),
		gateways:       make(map[string]gatewayRuntime),
		dynamicMembers: make(map[string]MemberConfig),
		revoked:        make(map[string]struct{}),
		invites:        make(map[string]*inviteRuntime),
	}
	s.cfg = next
	s.networks[nc.ID] = rt
	s.order = append(s.order, nc.ID)
	if err := s.persistLocked(); err != nil {
		delete(s.networks, nc.ID)
		s.order = s.order[:len(s.order)-1]
		s.cfg.Networks = s.cfg.Networks[:len(s.cfg.Networks)-1]
		return err
	}
	return nil
}

// RemoveNetwork deletes a configured network and its persisted dynamic state.
// The last configured network cannot be removed because the control config
// requires at least one network.
func (s *Server) RemoveNetwork(network string) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.networks[network]; !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if len(s.cfg.Networks) <= 1 {
		return errorMessage(ErrorInvalidMessage, "cannot remove the last network")
	}
	next := s.cfg
	next.Networks = make([]NetworkConfig, 0, len(s.cfg.Networks)-1)
	for _, item := range s.cfg.Networks {
		if item.ID != network {
			next.Networks = append(next.Networks, item)
		}
	}
	if s.configPath == "" {
		return errors.New("control config path is required to remove a network")
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if err := writeControlConfig(s.configPath, next); err != nil {
		return err
	}
	oldCfg := s.cfg
	oldRuntime := s.networks[network]
	oldOrder := append([]string(nil), s.order...)
	s.cfg = next
	delete(s.networks, network)
	order := make([]string, 0, len(s.order)-1)
	for _, id := range s.order {
		if id != network {
			order = append(order, id)
		}
	}
	s.order = order
	if err := s.persistLocked(); err != nil {
		s.cfg = oldCfg
		s.networks[network] = oldRuntime
		s.order = oldOrder
		_ = writeControlConfig(s.configPath, oldCfg)
		return err
	}
	return nil
}

func cidrOverlap(a, b *parsedNetwork) bool {
	return a.cidr.Contains(b.cidr.IP) || b.cidr.Contains(a.cidr.IP)
}

// Addr returns the bound control service address.
func (s *Server) Addr() string {
	if s == nil || s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Close stops the control service and waits for handlers.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if s.cancel != nil {
			s.cancel()
		}
		if s.ln != nil {
			s.closeErr = s.ln.Close()
		}
		s.connMu.Lock()
		conns := make([]*quic.Conn, 0, len(s.conns))
		for conn := range s.conns {
			conns = append(conns, conn)
		}
		s.connMu.Unlock()
		for _, conn := range conns {
			_ = conn.CloseWithError(0, "control server shutting down")
		}
		if s.transport != nil {
			_ = s.transport.Close()
		}
		if s.udp != nil {
			_ = s.udp.Close()
		}
		s.wg.Wait()
	})
	return s.closeErr
}

// Reload validates and applies a new control configuration without dropping
// existing control connections. Removed members immediately lose renew/sync
// authorization, and their leases are released.
func (s *Server) Reload(cfg Config) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	parsed, order, err := parseConfiguredNetworks(&cfg)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Preserve runtime-managed membership and invites across a config reload.
	// Static config remains the source for static members; dynamic members and
	// revocations are layered on top just as they are at startup.
	dynamic := make(map[string]map[string]MemberConfig, len(s.networks))
	revoked := make(map[string]map[string]struct{}, len(s.networks))
	invites := make(map[string]map[string]*inviteRuntime, len(s.networks))
	for id, rt := range s.networks {
		dynamic[id] = make(map[string]MemberConfig, len(rt.dynamicMembers))
		for key, member := range rt.dynamicMembers {
			dynamic[id][key] = member
		}
		revoked[id] = make(map[string]struct{}, len(rt.revoked))
		for key := range rt.revoked {
			revoked[id][key] = struct{}{}
		}
		invites[id] = make(map[string]*inviteRuntime, len(rt.invites))
		for key, inv := range rt.invites {
			invites[id][key] = inv
		}
	}
	for id, pn := range parsed {
		for key := range revoked[id] {
			delete(pn.members, key)
			for i, existing := range pn.order {
				if existing == key {
					pn.order = append(pn.order[:i], pn.order[i+1:]...)
					break
				}
			}
		}
		for key, member := range dynamic[id] {
			if _, isRevoked := revoked[id][key]; isRevoked {
				continue
			}
			if _, exists := pn.members[key]; !exists {
				pn.members[key] = MemberConfig{Name: member.Name, PublicKey: key}
				pn.order = append(pn.order, key)
			}
		}
	}
	seeds := seedsFromRuntimes(s.networks)
	serviceSeeds := serviceSeedsFromRuntimes(s.networks)
	routeSeeds := routeSeedsFromRuntimes(s.networks)
	runtimes, err := buildRuntimes(parsed, order, cfg.LeaseTTL(), seeds, serviceSeeds, routeSeeds, time.Now())
	if err != nil {
		return err
	}
	for id, rt := range runtimes {
		rt.dynamicMembers = dynamic[id]
		rt.revoked = revoked[id]
		rt.invites = invites[id]
		if rt.dynamicMembers == nil {
			rt.dynamicMembers = make(map[string]MemberConfig)
		}
		if rt.revoked == nil {
			rt.revoked = make(map[string]struct{})
		}
		if rt.invites == nil {
			rt.invites = make(map[string]*inviteRuntime)
		}
	}
	s.cfg = cfg
	s.ttl = cfg.LeaseTTL()
	s.networks = runtimes
	s.order = order
	return s.persistLocked()
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept(s.ctx)
		if err != nil {
			if s.ctx.Err() != nil {
				return
			}
			log.Printf("control accept: %v", err)
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		s.connMu.Lock()
		s.conns[conn] = struct{}{}
		s.connMu.Unlock()
		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn *quic.Conn) {
	defer s.wg.Done()
	defer func() {
		s.connMu.Lock()
		delete(s.conns, conn)
		s.connMu.Unlock()
		_ = conn.CloseWithError(0, "closed")
	}()
	var peerCertificates [][]byte
	if state := conn.ConnectionState(); state.TLS.PeerCertificates != nil {
		for _, cert := range state.TLS.PeerCertificates {
			peerCertificates = append(peerCertificates, cert.Raw)
		}
	}
	pub, err := identity.PublicKeyFromCertificate(peerCertificates)
	if err != nil {
		_ = conn.CloseWithError(2, "unauthenticated")
		return
	}
	pubHex := hex.EncodeToString(pub)
	s.mu.Lock()
	s.nextConnID++
	connID := s.nextConnID
	s.latestConn[pubHex] = connID
	s.mu.Unlock()
	defer s.connectionClosed(pubHex, connID)
	for {
		stream, err := conn.AcceptStream(s.ctx)
		if err != nil {
			return
		}
		s.handleStream(conn, stream, pubHex, connID)
	}
}

// connectionClosed makes routes published by this connection inactive. It
// never removes a newer connection's active publication for the same owner;
// persisted last-published metadata remains available to the state file.
func (s *Server) connectionClosed(pubHex string, connID uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wasCurrent := s.latestConn[pubHex] == connID
	for networkID, rt := range s.networks {
		gateway, ok := rt.gateways[pubHex]
		if !ok || gateway.activeConn != connID {
			continue
		}
		gateway.activeConn = 0
		rt.gateways[pubHex] = gateway
		if wasCurrent {
			log.Printf("control routes deactivated network=%s owner=%s connection=%d reason=disconnect", networkID, pubHex, connID)
		}
	}
	if wasCurrent {
		delete(s.latestConn, pubHex)
	}
}

// gatewayActiveLocked reports whether the gateway's last published routes
// belong to the owner's current control connection. Persisted route metadata
// from an older or disconnected connection is not current authorization.
func (s *Server) gatewayActiveLocked(owner string, gateway gatewayRuntime) bool {
	return gateway.activeConn != 0 && s.latestConn[owner] == gateway.activeConn
}

func (s *Server) handleStream(_ *quic.Conn, stream *quic.Stream, pubHex string, connID uint64) {
	// One request uses one bidirectional stream. Release the receive side after
	// the response so long-running clients that periodically renew/sync do not
	// exhaust MaxIncomingStreams and stop being able to renew their lease.
	defer stream.CancelRead(0)
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	req, err := ReadMessage(stream, maxRequestBytes)
	if err != nil {
		_ = stream.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_ = WriteMessage(stream, Message{
			Version:   Version,
			OK:        false,
			ErrorCode: ErrorInvalidMessage,
			Error:     "invalid control request",
		})
		return
	}
	resp := s.handleRequest(pubHex, connID, req)
	_ = stream.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := WriteMessage(stream, resp); err != nil {
		log.Printf("control response write: %v", err)
	}
}

func (s *Server) handleRequest(pubHex string, connID uint64, req Message) Message {
	resp := Message{Version: Version, Type: req.Type}
	if req.Version != Version {
		resp.ErrorCode = ErrorUnsupportedVersion
		resp.Error = fmt.Sprintf("unsupported control version %d", req.Version)
		return resp
	}
	switch req.Type {
	case TypeAcquire:
		lease, ttl, members, err := s.acquire(pubHex, req.Network, req.PreferredVirtualIP)
		if err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		resp.VirtualIP = uint32ToIP(lease.ip).String()
		resp.LeaseTTLSeconds = int(ttl / time.Second)
		resp.LeaseExpiresAt = lease.expiresAt.Unix()
		resp.Members = members
		log.Printf("control acquire network=%s member=%s virtual_ip=%s", req.Network, pubHex, resp.VirtualIP)
		return resp
	case TypeJoin:
		lease, ttl, members, err := s.join(pubHex, req.Network, req.Invite)
		if err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		resp.VirtualIP = uint32ToIP(lease.ip).String()
		resp.LeaseTTLSeconds = int(ttl / time.Second)
		resp.LeaseExpiresAt = lease.expiresAt.Unix()
		resp.Members = members
		log.Printf("control join network=%s member=%s virtual_ip=%s", req.Network, pubHex, resp.VirtualIP)
		return resp
	case TypeRenew:
		lease, ttl, members, err := s.renew(pubHex, req.Network)
		if err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		resp.VirtualIP = uint32ToIP(lease.ip).String()
		resp.LeaseTTLSeconds = int(ttl / time.Second)
		resp.LeaseExpiresAt = lease.expiresAt.Unix()
		resp.Members = members
		return resp
	case TypeSync:
		members, err := s.syncMembers(pubHex, req.Network)
		if err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		resp.Members = members
		return resp
	case TypePublishServices:
		if err := s.publishServices(pubHex, req.Network, req.OwnerPublicKey, req.Services); err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		return resp
	case TypeSyncServices:
		services, err := s.syncServices(pubHex, req.Network)
		if err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		resp.Services = services
		return resp
	case TypePublishRoutes:
		if err := s.publishRoutes(pubHex, connID, req.Network, req.OwnerPublicKey, req.LANInterface, req.Routes); err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		return resp
	case TypeSyncRoutes:
		routes, err := s.syncRoutes(pubHex, req.Network)
		if err != nil {
			setControlError(&resp, err)
			return resp
		}
		resp.OK = true
		resp.Network = req.Network
		resp.PublicKey = pubHex
		resp.Routes = routes
		return resp
	default:
		resp.ErrorCode = ErrorUnknownRequest
		resp.Error = fmt.Sprintf("unknown control request %q", req.Type)
		return resp
	}
}

func setControlError(resp *Message, err error) {
	var controlErr *Error
	if errors.As(err, &controlErr) {
		resp.ErrorCode = controlErr.Code
		resp.Error = controlErr.Message
		return
	}
	log.Printf("control internal error: %v", err)
	resp.ErrorCode = ErrorInternal
	resp.Error = "internal control error"
}

func (s *Server) acquire(pubHex, network, preferred string) (*lease, time.Duration, []Member, error) {
	var preferredIP *uint32
	if preferred != "" {
		ip, err := config.ParseVirtualIPv4("preferred_virtual_ip", preferred)
		if err != nil {
			return nil, 0, nil, errorMessage(ErrorInvalidPreferred, err.Error())
		}
		value, err := ipToUint32(ip)
		if err != nil {
			return nil, 0, nil, errorMessage(ErrorInvalidPreferred, err.Error())
		}
		preferredIP = &value
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return nil, 0, nil, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		netState.cleanupExpired(now)
		return nil, 0, nil, errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	return s.acquireLocked(netState, pubHex, preferredIP, now)
}

// acquireLocked allocates/renews a lease for an already authorized member.
// The caller must hold s.mu and must have checked effective membership.
func (s *Server) acquireLocked(netState *networkRuntime, pubHex string, preferredIP *uint32, now time.Time) (*lease, time.Duration, []Member, error) {
	netState.cleanupExpired(now)
	var fixedIP *uint32
	if member, ok := netState.parsed.members[pubHex]; ok && member.FixedIP != "" {
		if ip, err := config.ParseVirtualIPv4("fixed_ip", member.FixedIP); err == nil {
			if value, err := ipToUint32(ip); err == nil {
				fixedIP = &value
			}
		}
	}
	leaseEntry := netState.leases[pubHex]
	if fixedIP != nil && leaseEntry != nil && leaseEntry.ip != *fixedIP {
		// A newly pinned address takes effect on the next acquire; release
		// the old address first so it cannot be reallocated forever.
		delete(netState.byIP, leaseEntry.ip)
		delete(netState.leases, pubHex)
		leaseEntry = nil
	}
	if leaseEntry == nil || !leaseEntry.expiresAt.After(now) {
		var ip uint32
		var found bool
		if fixedIP != nil {
			value := *fixedIP
			if value >= netState.parsed.poolStart && value <= netState.parsed.poolEnd {
				if _, reserved := netState.parsed.reserved[value]; !reserved {
					if _, taken := netState.byIP[value]; !taken {
						ip, found = value, true
					}
				}
			}
		} else {
			ip, found = netState.allocateLocked(preferredIP)
		}
		if !found {
			_ = s.persistLocked()
			return nil, 0, nil, errorMessage(ErrorPoolExhausted, "no virtual IP is available in this network")
		}
		leaseEntry = &lease{publicKey: pubHex, ip: ip, expiresAt: now.Add(s.ttl)}
		netState.leases[pubHex] = leaseEntry
		netState.byIP[ip] = pubHex
	} else {
		leaseEntry.expiresAt = now.Add(s.ttl)
	}
	if err := s.persistLocked(); err != nil {
		log.Printf("control persist: %v", err)
		return nil, 0, nil, errorMessage(ErrorInternal, "failed to persist control state")
	}
	members := netState.membersLocked()
	return leaseEntry, s.ttl, members, nil
}

func (s *Server) renew(pubHex, network string) (*lease, time.Duration, []Member, error) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return nil, 0, nil, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		netState.cleanupExpired(now)
		return nil, 0, nil, errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	netState.cleanupExpired(now)
	leaseEntry := netState.leases[pubHex]
	if leaseEntry == nil || !leaseEntry.expiresAt.After(now) {
		_ = s.persistLocked()
		return nil, 0, nil, errorMessage(ErrorLeaseExpired, "virtual IP lease has expired")
	}
	leaseEntry.expiresAt = now.Add(s.ttl)
	if err := s.persistLocked(); err != nil {
		log.Printf("control persist: %v", err)
		return nil, 0, nil, errorMessage(ErrorInternal, "failed to persist control state")
	}
	return leaseEntry, s.ttl, netState.membersLocked(), nil
}

func (s *Server) syncMembers(pubHex, network string) ([]Member, error) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return nil, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		netState.cleanupExpired(now)
		return nil, errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	changed := netState.cleanupExpired(now)
	if changed {
		if err := s.persistLocked(); err != nil {
			log.Printf("control persist: %v", err)
		}
	}
	return netState.membersLocked(), nil
}

func (s *Server) publishServices(pubHex, network, requestedOwner string, services []Service) error {
	if requestedOwner != "" && requestedOwner != pubHex {
		return errorMessage(ErrorForbidden, "owner_public_key does not match the authenticated client")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		return errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	normalized, err := normalizeServiceList(pubHex, services, netState.parsed.members, true)
	if err != nil {
		return err
	}
	total := len(normalized)
	for owner, list := range netState.services {
		if owner != pubHex {
			total += len(list)
		}
	}
	if total > MaxNetworkServices {
		return errorMessage(ErrorTooManyServices, fmt.Sprintf("network would have %d services; maximum is %d", total, MaxNetworkServices))
	}
	old, hadOld := netState.services[pubHex]
	if len(normalized) == 0 {
		delete(netState.services, pubHex)
	} else {
		netState.services[pubHex] = normalized
	}
	if err := s.persistLocked(); err != nil {
		if hadOld {
			netState.services[pubHex] = old
		} else {
			delete(netState.services, pubHex)
		}
		return fmt.Errorf("persist published services: %w", err)
	}
	log.Printf("control services published network=%s owner=%s count=%d", network, pubHex, len(normalized))
	return nil
}

func (s *Server) syncServices(pubHex, network string) ([]Service, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return nil, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		return nil, errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	views := make([]Service, 0)
	for owner, list := range netState.services {
		for _, svc := range list {
			if owner != pubHex && !serviceAllows(svc, pubHex) {
				continue
			}
			views = append(views, Service{
				OwnerPublicKey: owner,
				Name:           svc.Name,
				Protocol:       svc.Protocol,
				Port:           svc.Port,
			})
		}
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].OwnerPublicKey != views[j].OwnerPublicKey {
			return views[i].OwnerPublicKey < views[j].OwnerPublicKey
		}
		if views[i].Name != views[j].Name {
			return views[i].Name < views[j].Name
		}
		if views[i].Protocol != views[j].Protocol {
			return views[i].Protocol < views[j].Protocol
		}
		return views[i].Port < views[j].Port
	})
	return views, nil
}

func (s *Server) publishRoutes(pubHex string, connID uint64, network, requestedOwner, lanInterface string, routes []Route) error {
	if requestedOwner != "" && requestedOwner != pubHex {
		return errorMessage(ErrorForbidden, "owner_public_key does not match the authenticated client")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		return errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	if connID == 0 || s.latestConn[pubHex] != connID {
		return errorMessage(ErrorStaleConnection, "control connection has been superseded; reconnect before publishing routes")
	}
	normalized, err := normalizeRouteList(pubHex, routes, netState.parsed.members, true)
	if err != nil {
		return err
	}
	if len(normalized) > 0 {
		lanInterface = strings.TrimSpace(lanInterface)
		if err := config.ValidateLANInterface(lanInterface); err != nil {
			return errorMessage(ErrorInvalidRoute, err.Error())
		}
		_, networkCIDR, err := net.ParseCIDR(netState.parsed.cfg.CIDR)
		if err != nil {
			return fmt.Errorf("parse configured network cidr: %w", err)
		}
		for _, route := range normalized {
			_, routeNet, err := net.ParseCIDR(route.CIDR)
			if err != nil {
				return errorMessage(ErrorInvalidRoute, "route cidr is invalid")
			}
			if config.CIDRsOverlap(routeNet, networkCIDR) {
				return errorMessage(ErrorRouteConflict, "LAN route overlaps the control network CIDR")
			}
			for otherOwner, gateway := range netState.gateways {
				if otherOwner == pubHex || !s.gatewayActiveLocked(otherOwner, gateway) {
					continue
				}
				for _, existing := range gateway.routes {
					if routesOverlap(route.CIDR, existing.CIDR) {
						return errorMessage(ErrorRouteConflict, "LAN route overlaps a current route published by another gateway")
					}
				}
			}
		}
	} else {
		lanInterface = ""
	}
	total := len(normalized)
	for owner, gateway := range netState.gateways {
		if owner == pubHex || !s.gatewayActiveLocked(owner, gateway) {
			continue
		}
		total += len(gateway.routes)
	}
	if total > MaxNetworkRoutes {
		return errorMessage(ErrorTooManyRoutes, fmt.Sprintf("network would have %d active LAN routes; maximum is %d", total, MaxNetworkRoutes))
	}
	old, hadOld := netState.gateways[pubHex]
	if len(normalized) == 0 {
		delete(netState.gateways, pubHex)
	} else {
		netState.gateways[pubHex] = gatewayRuntime{
			lanInterface: lanInterface,
			routes:       normalized,
			activeConn:   connID,
		}
	}
	if err := s.persistLocked(); err != nil {
		if hadOld {
			netState.gateways[pubHex] = old
		} else {
			delete(netState.gateways, pubHex)
		}
		return fmt.Errorf("persist published routes: %w", err)
	}
	log.Printf("control routes published network=%s owner=%s interface=%s count=%d connection=%d", network, pubHex, lanInterface, len(normalized), connID)
	return nil
}

func (s *Server) syncRoutes(pubHex, network string) ([]Route, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return nil, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, authorized := netState.parsed.members[pubHex]; !authorized {
		return nil, errorMessage(ErrorUnauthorized, "node is not an authorized member of this network")
	}
	views := make([]Route, 0)
	for owner, gateway := range netState.gateways {
		if !s.gatewayActiveLocked(owner, gateway) {
			continue
		}
		for _, route := range gateway.routes {
			if owner != pubHex && !routeAllows(route, pubHex) {
				continue
			}
			views = append(views, Route{
				OwnerPublicKey: owner,
				Name:           route.Name,
				CIDR:           route.CIDR,
				Masquerade:     route.Masquerade,
			})
		}
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].OwnerPublicKey != views[j].OwnerPublicKey {
			return views[i].OwnerPublicKey < views[j].OwnerPublicKey
		}
		if views[i].Name != views[j].Name {
			return views[i].Name < views[j].Name
		}
		return views[i].CIDR < views[j].CIDR
	})
	return views, nil
}

func routeAllows(route Route, peerHex string) bool {
	for _, key := range route.AllowedPeers {
		if key == peerHex {
			return true
		}
	}
	return false
}

func (s *Server) persistLocked() error {
	state := &stateFile{Version: stateVersion, Networks: make(map[string]stateNetwork, len(s.networks))}
	for id, rt := range s.networks {
		sn := stateNetwork{
			Leases:   make(map[string]stateLease, len(rt.leases)),
			Services: make(map[string][]stateService, len(rt.services)),
			Gateways: make(map[string]stateGateway, len(rt.gateways)),
			Members:  make(map[string]stateMember, len(rt.dynamicMembers)),
			Invites:  stateInvitesFromRuntime(rt),
		}
		for key, member := range rt.dynamicMembers {
			sn.Members[key] = stateMember{Name: member.Name, FixedIP: member.FixedIP}
		}
		for key := range rt.revoked {
			sn.Revoked = append(sn.Revoked, key)
		}
		sort.Strings(sn.Revoked)
		for key, leaseEntry := range rt.leases {
			member, ok := rt.parsed.members[key]
			if !ok {
				continue
			}
			sn.Leases[key] = stateLease{
				Name:      member.Name,
				VirtualIP: uint32ToIP(leaseEntry.ip).String(),
				ExpiresAt: leaseEntry.expiresAt.Unix(),
			}
		}
		for owner, list := range rt.services {
			if _, ok := rt.parsed.members[owner]; !ok || len(list) == 0 {
				continue
			}
			stateList := make([]stateService, 0, len(list))
			for _, svc := range list {
				stateList = append(stateList, stateService{
					Name:         svc.Name,
					Protocol:     svc.Protocol,
					Port:         svc.Port,
					AllowedPeers: append([]string(nil), svc.AllowedPeers...),
				})
			}
			sn.Services[owner] = stateList
		}
		for owner, gateway := range rt.gateways {
			if _, ok := rt.parsed.members[owner]; !ok || len(gateway.routes) == 0 {
				continue
			}
			stateRoutes := make([]stateRoute, 0, len(gateway.routes))
			for _, route := range gateway.routes {
				stateRoutes = append(stateRoutes, stateRoute{
					Name:         route.Name,
					CIDR:         route.CIDR,
					AllowedPeers: append([]string(nil), route.AllowedPeers...),
					Masquerade:   route.Masquerade,
				})
			}
			sn.Gateways[owner] = stateGateway{
				LANInterface: gateway.lanInterface,
				Routes:       stateRoutes,
			}
		}
		state.Networks[id] = sn
	}
	return saveState(s.statePath, state)
}

func cleanupInterval(ttl time.Duration) time.Duration {
	interval := ttl / 2
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	if interval < 100*time.Millisecond {
		interval = 100 * time.Millisecond
	}
	return interval
}

func (s *Server) cleanupLoop(interval time.Duration) {
	defer s.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.cleanupExpired(now)
		}
	}
}

func (s *Server) cleanupExpired(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, rt := range s.networks {
		if rt.cleanupExpired(now) {
			changed = true
		}
	}
	if changed {
		if err := s.persistLocked(); err != nil {
			log.Printf("control persist: %v", err)
		}
	}
}

func parseConfiguredNetworks(cfg *Config) (map[string]*parsedNetwork, []string, error) {
	parsed := make(map[string]*parsedNetwork, len(cfg.Networks))
	order := make([]string, 0, len(cfg.Networks))
	for i := range cfg.Networks {
		nc := cfg.Networks[i]
		pn, err := normalizeNetworkConfig(&nc)
		if err != nil {
			return nil, nil, fmt.Errorf("networks[%d]: %w", i, err)
		}
		cfg.Networks[i] = nc
		parsed[nc.ID] = pn
		order = append(order, nc.ID)
	}
	return parsed, order, nil
}

func seedsFromState(state *stateFile) map[string]map[string]leaseSeed {
	seeds := make(map[string]map[string]leaseSeed, len(state.Networks))
	for networkID, network := range state.Networks {
		networkSeeds := make(map[string]leaseSeed, len(network.Leases))
		for key, lease := range network.Leases {
			networkSeeds[key] = leaseSeed{virtualIP: lease.VirtualIP, expiresAt: time.Unix(lease.ExpiresAt, 0)}
		}
		seeds[networkID] = networkSeeds
	}
	return seeds
}

func seedsFromRuntimes(networks map[string]*networkRuntime) map[string]map[string]leaseSeed {
	seeds := make(map[string]map[string]leaseSeed, len(networks))
	for id, rt := range networks {
		networkSeeds := make(map[string]leaseSeed, len(rt.leases))
		for key, lease := range rt.leases {
			networkSeeds[key] = leaseSeed{virtualIP: uint32ToIP(lease.ip).String(), expiresAt: lease.expiresAt}
		}
		seeds[id] = networkSeeds
	}
	return seeds
}

func serviceSeedsFromState(state *stateFile) map[string]map[string][]Service {
	seeds := make(map[string]map[string][]Service, len(state.Networks))
	for networkID, network := range state.Networks {
		networkSeeds := make(map[string][]Service, len(network.Services))
		for owner, list := range network.Services {
			converted := make([]Service, 0, len(list))
			for _, svc := range list {
				converted = append(converted, Service{
					OwnerPublicKey: owner,
					Name:           svc.Name,
					Protocol:       svc.Protocol,
					Port:           svc.Port,
					AllowedPeers:   append([]string(nil), svc.AllowedPeers...),
				})
			}
			networkSeeds[owner] = converted
		}
		seeds[networkID] = networkSeeds
	}
	return seeds
}

func serviceSeedsFromRuntimes(networks map[string]*networkRuntime) map[string]map[string][]Service {
	seeds := make(map[string]map[string][]Service, len(networks))
	for id, rt := range networks {
		networkSeeds := make(map[string][]Service, len(rt.services))
		for owner, list := range rt.services {
			converted := make([]Service, len(list))
			for i, svc := range list {
				converted[i] = svc
				converted[i].AllowedPeers = append([]string(nil), svc.AllowedPeers...)
			}
			networkSeeds[owner] = converted
		}
		seeds[id] = networkSeeds
	}
	return seeds
}

func routeSeedsFromState(state *stateFile) map[string]map[string]gatewaySeed {
	seeds := make(map[string]map[string]gatewaySeed, len(state.Networks))
	for networkID, network := range state.Networks {
		networkSeeds := make(map[string]gatewaySeed, len(network.Gateways))
		for owner, gateway := range network.Gateways {
			routes := make([]Route, 0, len(gateway.Routes))
			for _, route := range gateway.Routes {
				routes = append(routes, Route{
					OwnerPublicKey: owner,
					Name:           route.Name,
					CIDR:           route.CIDR,
					AllowedPeers:   append([]string(nil), route.AllowedPeers...),
					Masquerade:     route.Masquerade,
				})
			}
			networkSeeds[owner] = gatewaySeed{lanInterface: gateway.LANInterface, routes: routes}
		}
		seeds[networkID] = networkSeeds
	}
	return seeds
}

func routeSeedsFromRuntimes(networks map[string]*networkRuntime) map[string]map[string]gatewaySeed {
	seeds := make(map[string]map[string]gatewaySeed, len(networks))
	for id, rt := range networks {
		networkSeeds := make(map[string]gatewaySeed, len(rt.gateways))
		for owner, gateway := range rt.gateways {
			routes := make([]Route, len(gateway.routes))
			for i, route := range gateway.routes {
				routes[i] = route
				routes[i].AllowedPeers = append([]string(nil), route.AllowedPeers...)
			}
			networkSeeds[owner] = gatewaySeed{lanInterface: gateway.lanInterface, routes: routes, activeConn: gateway.activeConn}
		}
		seeds[id] = networkSeeds
	}
	return seeds
}

func buildRuntimes(parsed map[string]*parsedNetwork, order []string, ttl time.Duration, seeds map[string]map[string]leaseSeed, serviceSeeds map[string]map[string][]Service, routeSeeds map[string]map[string]gatewaySeed, now time.Time) (map[string]*networkRuntime, error) {
	runtimes := make(map[string]*networkRuntime, len(order))
	for _, id := range order {
		pn, ok := parsed[id]
		if !ok {
			return nil, fmt.Errorf("network %q is missing", id)
		}
		rt := &networkRuntime{
			parsed:         pn,
			leases:         make(map[string]*lease, len(pn.members)),
			byIP:           make(map[uint32]string, len(pn.members)),
			services:       make(map[string][]Service),
			gateways:       make(map[string]gatewayRuntime),
			dynamicMembers: make(map[string]MemberConfig),
			revoked:        make(map[string]struct{}),
			invites:        make(map[string]*inviteRuntime),
		}
		serviceOwners := make([]string, 0, len(serviceSeeds[id]))
		for owner := range serviceSeeds[id] {
			serviceOwners = append(serviceOwners, owner)
		}
		sort.Strings(serviceOwners)
		totalServices := 0
		for _, owner := range serviceOwners {
			if _, authorized := pn.members[owner]; !authorized {
				continue
			}
			normalized, err := normalizeServiceList(owner, serviceSeeds[id][owner], pn.members, false)
			if err != nil || len(normalized) == 0 {
				continue
			}
			remaining := MaxNetworkServices - totalServices
			if remaining <= 0 {
				break
			}
			if len(normalized) > remaining {
				normalized = normalized[:remaining]
			}
			rt.services[owner] = normalized
			totalServices += len(normalized)
		}
		_, networkCIDR, err := net.ParseCIDR(pn.cfg.CIDR)
		if err != nil {
			return nil, fmt.Errorf("network %s cidr: %w", id, err)
		}
		gatewayOwners := make([]string, 0, len(routeSeeds[id]))
		for owner := range routeSeeds[id] {
			gatewayOwners = append(gatewayOwners, owner)
		}
		sort.Strings(gatewayOwners)
		for _, owner := range gatewayOwners {
			if _, authorized := pn.members[owner]; !authorized {
				continue
			}
			seed := routeSeeds[id][owner]
			if len(seed.routes) == 0 {
				continue
			}
			if err := config.ValidateLANInterface(seed.lanInterface); err != nil {
				continue
			}
			normalized, err := normalizeRouteList(owner, seed.routes, pn.members, false)
			if err != nil || len(normalized) == 0 {
				continue
			}
			kept := make([]Route, 0, len(normalized))
			for _, route := range normalized {
				_, routeNet, err := net.ParseCIDR(route.CIDR)
				if err != nil || config.CIDRsOverlap(routeNet, networkCIDR) {
					continue
				}
				kept = append(kept, route)
			}
			if len(kept) > 0 {
				rt.gateways[owner] = gatewayRuntime{
					lanInterface: seed.lanInterface,
					routes:       kept,
					activeConn:   seed.activeConn,
				}
			}
		}
		// Persisted route metadata is retained above, but only publications
		// bound to a live connection may be active. Resolve any active-only
		// overlap or active network route limit deterministically by owner.
		var activeNets []*net.IPNet
		totalActiveRoutes := 0
		for _, owner := range gatewayOwners {
			gateway, ok := rt.gateways[owner]
			if !ok || gateway.activeConn == 0 {
				continue
			}
			deactivate := totalActiveRoutes+len(gateway.routes) > MaxNetworkRoutes
			if !deactivate {
				for _, route := range gateway.routes {
					_, routeNet, err := net.ParseCIDR(route.CIDR)
					if err != nil {
						deactivate = true
						break
					}
					for _, existing := range activeNets {
						if config.CIDRsOverlap(routeNet, existing) {
							deactivate = true
							break
						}
					}
					if deactivate {
						break
					}
				}
			}
			if deactivate {
				gateway.activeConn = 0
				rt.gateways[owner] = gateway
				continue
			}
			for _, route := range gateway.routes {
				_, routeNet, _ := net.ParseCIDR(route.CIDR)
				activeNets = append(activeNets, routeNet)
			}
			totalActiveRoutes += len(gateway.routes)
		}
		networkSeeds := seeds[id]
		// Preserve valid unexpired leases for still-authorized members.
		for _, key := range pn.order {
			seed, ok := networkSeeds[key]
			if !ok || !seed.expiresAt.After(now) {
				continue
			}
			ip, err := config.ParseVirtualIPv4("state virtual_ip", seed.virtualIP)
			if err != nil {
				continue
			}
			value, err := ipToUint32(ip)
			if err != nil || value < pn.poolStart || value > pn.poolEnd {
				continue
			}
			if _, reserved := pn.reserved[value]; reserved {
				continue
			}
			if _, taken := rt.byIP[value]; taken {
				continue
			}
			rt.leases[key] = &lease{publicKey: key, ip: value, expiresAt: seed.expiresAt}
			rt.byIP[value] = key
		}
		// Authorized members without a valid lease get a stable preallocated
		// address so a newly started node can synchronize the full member list.
		for _, key := range pn.order {
			if _, ok := rt.leases[key]; ok {
				continue
			}
			ip, found := rt.allocateLocked(nil)
			if !found {
				member := pn.members[key]
				log.Printf("control: address pool exhausted for network %s while reserving for member %s (%s)", id, key, member.Name)
				continue
			}
			rt.leases[key] = &lease{publicKey: key, ip: ip, expiresAt: now.Add(ttl)}
			rt.byIP[ip] = key
		}
		runtimes[id] = rt
	}
	return runtimes, nil
}

func (n *networkRuntime) cleanupExpired(now time.Time) bool {
	changed := false
	for key, lease := range n.leases {
		if lease.expiresAt.After(now) {
			continue
		}
		if n.byIP[lease.ip] == key {
			delete(n.byIP, lease.ip)
		}
		delete(n.leases, key)
		changed = true
	}
	return changed
}

func (n *networkRuntime) allocateLocked(preferred *uint32) (uint32, bool) {
	if preferred != nil {
		value := *preferred
		if value >= n.parsed.poolStart && value <= n.parsed.poolEnd {
			if _, reserved := n.parsed.reserved[value]; !reserved {
				if _, taken := n.byIP[value]; !taken {
					return value, true
				}
			}
		}
	}
	for value := uint64(n.parsed.poolStart); value <= uint64(n.parsed.poolEnd); value++ {
		ip := uint32(value)
		if _, reserved := n.parsed.reserved[ip]; reserved {
			continue
		}
		if _, taken := n.byIP[ip]; taken {
			continue
		}
		return ip, true
	}
	return 0, false
}

func (n *networkRuntime) membersLocked() []Member {
	members := make([]Member, 0, len(n.leases))
	for key, lease := range n.leases {
		member, ok := n.parsed.members[key]
		if !ok {
			continue
		}
		members = append(members, Member{
			PublicKey: key,
			Name:      member.Name,
			VirtualIP: uint32ToIP(lease.ip).String(),
		})
	}
	sort.Slice(members, func(i, j int) bool {
		a, b := net.ParseIP(members[i].VirtualIP).To4(), net.ParseIP(members[j].VirtualIP).To4()
		if a == nil || b == nil {
			return members[i].VirtualIP < members[j].VirtualIP
		}
		return uint32FromBytes(a) < uint32FromBytes(b)
	})
	return members
}

func uint32FromBytes(ip net.IP) uint32 {
	return uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
}

func serverQUICConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams:       false,
		MaxIdleTimeout:        30 * time.Second,
		KeepAlivePeriod:       5 * time.Second,
		HandshakeIdleTimeout:  20 * time.Second,
		MaxIncomingStreams:    32,
		MaxIncomingUniStreams: -1,
	}
}
