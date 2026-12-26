// Package mesh implements the single-TUN, multi-peer P3A runtime. One node
// owns one TUN device, one shared UDP socket/QUIC transport, one rendezvous
// connection, one relay connection with multiple sessions, and one shared
// multi-peer direct listener. Each configured peer has its own link, virtual
// IP, route, send queue, probe stream, and cleanup path.
package mesh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/gateway"
	"ltmesh/internal/identity"
	"ltmesh/internal/p2p"
	"ltmesh/internal/relay"
	"ltmesh/internal/rendezvous"
	"ltmesh/internal/tun"
	"ltmesh/internal/tunnel"
)

const (
	rendezvousPeerPoll        = 500 * time.Millisecond
	rendezvousRefreshInterval = 30 * time.Second
	relayPeerPoll             = 500 * time.Millisecond
	relayRefreshInterval      = 30 * time.Second

	tunWriteQueueSize  = 256
	peerSendQueueSize  = 256
	peerProbeQueueSize = 64
	inboundQueueSize   = 1
)

// Link is the packet link abstraction implemented by direct QUIC links and
// relay E2E sessions.
type Link interface {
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

type peerStats struct {
	txPackets atomic.Uint64
	txBytes   atomic.Uint64
	txDrops   atomic.Uint64
	rxPackets atomic.Uint64
	rxBytes   atomic.Uint64
	rxDrops   atomic.Uint64
}

type peerState struct {
	node *Node

	cfg        config.Peer
	name       string
	key        ed25519.PublicKey
	keyHex     string
	ip         [4]byte
	relay      bool
	forceRelay bool

	inboundDirect chan *tunnel.Link
	inboundRelay  chan *relay.Session
	probeCh       chan *net.UDPAddr
	sendCh        chan []byte

	mu     sync.RWMutex
	active bool
	link   Link

	stats peerStats
}

func (p *peerState) getLink() Link {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.link
}

func (p *peerState) hasLink() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.link != nil
}

func (p *peerState) setLink(link Link) {
	p.mu.Lock()
	old := p.link
	p.link = link
	p.mu.Unlock()
	if old != nil && old != link {
		_ = old.Close()
	}
}

func (p *peerState) clearLink(link Link) {
	p.mu.Lock()
	if p.link == link {
		p.link = nil
	}
	p.mu.Unlock()
}

func (p *peerState) deliverDirect(link *tunnel.Link) {
	p.mu.Lock()
	if !p.active || p.link != nil {
		p.mu.Unlock()
		if link != nil {
			_ = link.Close()
		}
		return
	}
	select {
	case p.inboundDirect <- link:
		p.mu.Unlock()
	default:
		p.mu.Unlock()
		if link != nil {
			_ = link.Close()
		}
	}
}

func (p *peerState) deliverRelay(sess *relay.Session) {
	p.mu.Lock()
	if !p.active || p.link != nil {
		p.mu.Unlock()
		if sess != nil {
			_ = sess.Close()
		}
		return
	}
	select {
	case p.inboundRelay <- sess:
		p.mu.Unlock()
	default:
		p.mu.Unlock()
		if sess != nil {
			_ = sess.Close()
		}
	}
}

func (p *peerState) finish() {
	p.mu.Lock()
	p.active = false
	p.mu.Unlock()
	p.closeInbound()
}

func (p *peerState) closeLink() {
	p.mu.Lock()
	link := p.link
	p.link = nil
	p.mu.Unlock()
	if link != nil {
		_ = link.Close()
	}
}

func (p *peerState) closeInbound() {
	for {
		select {
		case link := <-p.inboundDirect:
			if link != nil {
				_ = link.Close()
			}
		default:
			goto relay
		}
	}
relay:
	for {
		select {
		case sess := <-p.inboundRelay:
			if sess != nil {
				_ = sess.Close()
			}
		default:
			return
		}
	}
}

func (p *peerState) enqueue(packet []byte) bool {
	if p.getLink() == nil {
		p.stats.txDrops.Add(1)
		return false
	}
	select {
	case p.sendCh <- packet:
		return true
	default:
		p.stats.txDrops.Add(1)
		return false
	}
}

func (p *peerState) sendLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case packet := <-p.sendCh:
			link := p.getLink()
			if link == nil {
				p.stats.txDrops.Add(1)
				continue
			}
			if err := link.SendDatagram(packet); err != nil {
				p.stats.txDrops.Add(1)
				log.Printf("peer %s send failed: %v", p.name, err)
				continue
			}
			p.stats.txPackets.Add(1)
			p.stats.txBytes.Add(uint64(len(packet)))
		}
	}
}

func (p *peerState) receiveLoop(ctx context.Context, link Link) error {
	for {
		packet, err := link.ReceiveDatagram(ctx)
		if err != nil {
			return err
		}
		if len(packet) == 0 {
			continue
		}
		if p.node.acl != nil {
			allowed, drop := p.node.acl.allowInbound(p, packet)
			if !allowed {
				p.stats.rxDrops.Add(1)
				p.node.noteACLDrop(p, drop)
				continue
			}
		}
		if p.node.enqueueTun(packet) {
			p.stats.rxPackets.Add(1)
			p.stats.rxBytes.Add(uint64(len(packet)))
		} else {
			p.stats.rxDrops.Add(1)
		}
	}
}

func (p *peerState) establish(ctx context.Context) (Link, error) {
	n := p.node
	cfg := n.cfg
	forceRelay := cfg.EffectivePeerForceRelay(p.cfg)
	relayEnabled := cfg.EffectivePeerRelay(p.cfg)
	directAvailable := !forceRelay && cfg.RendezvousEnabled() && n.rv != nil

	if directAvailable {
		link, err := p.tryDirect(ctx)
		if err == nil {
			return link, nil
		}
		log.Printf("peer %s direct failed: %v", p.name, err)
		if !relayEnabled {
			return nil, err
		}
	} else if !relayEnabled {
		switch {
		case forceRelay:
			return nil, errors.New("peer forces relay but relay is not configured")
		case !cfg.RendezvousEnabled():
			return nil, errors.New("peer has no rendezvous or relay path")
		default:
			return nil, errors.New("rendezvous service is unavailable and relay is disabled")
		}
	}

	if !relayEnabled {
		return nil, errors.New("peer has no usable direct or relay path")
	}
	if n.rc == nil {
		return nil, errors.New("relay service is unavailable")
	}
	link, err := p.tryRelay(ctx)
	if err != nil {
		return nil, err
	}
	return link, nil
}

func (p *peerState) tryDirect(ctx context.Context) (*tunnel.Link, error) {
	n := p.node
	initiator := bytes.Compare(n.id.Public, p.key) < 0
	var candidates []p2p.Candidate
	if n.rv != nil {
		info, err := waitForPeer(ctx, n.rv, p.key, n.cfg.RendezvousWait.Duration())
		if err != nil {
			log.Printf("peer %s rendezvous query failed: %v", p.name, err)
			if initiator {
				return nil, err
			}
		} else {
			selected, err := p2p.SelectCandidates(info.Observed, info.Listen, info.ObservedFamily)
			if err != nil {
				log.Printf("peer %s candidate selection failed: %v", p.name, err)
				if initiator {
					return nil, err
				}
			} else {
				candidates = selected
			}
		}
	} else if initiator {
		return nil, errors.New("rendezvous service is unavailable")
	}

	opts := p2p.PeerDirectOptions{
		DirectOptions: p2p.DirectOptions{
			PunchTimeout: n.cfg.PunchTimeout.Duration(),
			Logf:         log.Printf,
		},
		Inbound:     p.inboundDirect,
		ProbeEvents: p.probeCh,
	}
	return p2p.PeerDirect(ctx, n.socket, n.id, p.key, candidates, opts)
}

func (p *peerState) tryRelay(ctx context.Context) (Link, error) {
	n := p.node
	if n.rc == nil {
		return nil, errors.New("relay service is unavailable")
	}
	initiator := bytes.Compare(n.id.Public, p.key) < 0
	if initiator {
		sess, err := openRelaySession(ctx, n.rc, n.id, p.key, n.cfg.RelayWait.Duration())
		if err != nil {
			return nil, err
		}
		if err := sess.Handshake(ctx); err != nil {
			_ = sess.Close()
			return nil, err
		}
		log.Printf("peer %s relay session ready session=%s initiator=true", p.name, sess.ID())
		return &relayLink{
			sess:      sess,
			localKey:  n.id.PublicKeyHex(),
			remoteKey: p.keyHex,
		}, nil
	}

	wait := n.cfg.RelayWait.Duration()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case sess, ok := <-p.inboundRelay:
			if !ok {
				return nil, errors.New("relay inbound channel closed")
			}
			if sess == nil {
				continue
			}
			if !bytes.Equal(sess.PeerKey(), p.key) {
				_ = sess.Close()
				continue
			}
			if err := sess.Handshake(ctx); err != nil {
				_ = sess.Close()
				return nil, err
			}
			log.Printf("peer %s relay session ready session=%s initiator=false", p.name, sess.ID())
			return &relayLink{
				sess:      sess,
				localKey:  n.id.PublicKeyHex(),
				remoteKey: p.keyHex,
			}, nil
		case <-timer.C:
			return nil, fmt.Errorf("relay session timeout after %s", wait)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func openRelaySession(ctx context.Context, rc *relay.Client, id *identity.Identity, peerKey ed25519.PublicKey, wait time.Duration) (*relay.Session, error) {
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

type routePrefix struct {
	network *net.IPNet
	ones    int
	peer    *peerState
}

type routingTable struct {
	mu       sync.RWMutex
	local    [4]byte
	byIP     map[[4]byte]*peerState
	prefixes []routePrefix
}

func newRoutingTable(local [4]byte, peers []*peerState) *routingTable {
	table := &routingTable{local: local, byIP: make(map[[4]byte]*peerState, len(peers))}
	for _, peer := range peers {
		if peer == nil || peer.ip == local {
			continue
		}
		table.byIP[peer.ip] = peer
		table.addPeerPrefixesLocked(peer)
	}
	return table
}

func (t *routingTable) addPeerPrefixesLocked(peer *peerState) {
	for _, cidr := range peer.cfg.LANRoutes {
		_, network, err := net.ParseCIDR(strings.TrimSpace(cidr))
		if err != nil || network == nil || network.IP.To4() == nil {
			continue
		}
		ones, bits := network.Mask.Size()
		if bits != 32 || ones < 1 || ones > 32 {
			continue
		}
		duplicate := false
		for _, existing := range t.prefixes {
			if existing.peer == peer && existing.ones == ones && existing.network.String() == network.String() {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		t.prefixes = append(t.prefixes, routePrefix{network: network, ones: ones, peer: peer})
	}
}

func (t *routingTable) lookup(dst [4]byte) *peerState {
	if t == nil || dst == t.local {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	best := t.byIP[dst]
	bestLen := -1
	if best != nil {
		bestLen = 32
	}
	ambiguous := false
	for _, prefix := range t.prefixes {
		if !prefix.network.Contains(dst[:]) {
			continue
		}
		if prefix.ones > bestLen {
			best = prefix.peer
			bestLen = prefix.ones
			ambiguous = false
		} else if prefix.ones == bestLen && prefix.peer != best {
			ambiguous = true
		}
	}
	if ambiguous {
		return nil
	}
	return best
}

func (t *routingTable) set(peer *peerState) {
	if t == nil || peer == nil || peer.ip == t.local {
		return
	}
	t.mu.Lock()
	t.byIP[peer.ip] = peer
	t.addPeerPrefixesLocked(peer)
	t.mu.Unlock()
}

func ipv4Destination(packet []byte) ([4]byte, bool) {
	var dst [4]byte
	if len(packet) < 20 || packet[0]>>4 != 4 {
		return dst, false
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl {
		return dst, false
	}
	copy(dst[:], packet[16:20])
	return dst, true
}

// Node is one multi-peer node runtime.
type Node struct {
	cfg *config.Config
	id  *identity.Identity

	dev      tun.Device
	socket   *p2p.Socket
	listener *tunnel.MultiListener
	rv       *rendezvous.Client
	rc       *relay.Client
	gateway  *gateway.Manager

	peers     []*peerState
	peerByKey map[string]*peerState
	routes    *routingTable
	acl       *packetACL
	local4    [4]byte

	tunWriteCh      chan []byte
	unknownDrops    atomic.Uint64
	aclDropLogCount atomic.Uint64

	ctx    context.Context
	cancel context.CancelFunc

	fatal  chan error
	wg     sync.WaitGroup
	peerWG sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// Run creates a node, runs it until ctx is canceled or all peers fail, and
// closes all resources before returning.
func Run(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string) error {
	return RunWithStatus(ctx, cfg, id, wintunDLL, nil)
}

func newNode(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string) (*Node, error) {
	if cfg == nil {
		return nil, errors.New("config is required")
	}
	if id == nil || len(id.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	if err := cfg.Validate(id.Public); err != nil {
		return nil, err
	}
	localIP, err := cfg.LocalIP()
	if err != nil {
		return nil, err
	}
	local4, err := ipv4Array(localIP)
	if err != nil {
		return nil, err
	}
	nodeCtx, cancel := context.WithCancel(ctx)
	node := &Node{
		cfg:        cfg,
		id:         id,
		local4:     local4,
		peerByKey:  make(map[string]*peerState, len(cfg.Peers)),
		tunWriteCh: make(chan []byte, tunWriteQueueSize),
		ctx:        nodeCtx,
		cancel:     cancel,
		fatal:      make(chan error, 1),
	}
	peerIPs := make([]string, 0, len(cfg.Peers))
	peerKeys := make([]ed25519.PublicKey, 0, len(cfg.Peers))
	for i := range cfg.Peers {
		peerCfg := cfg.Peers[i]
		key, err := peerCfg.PeerKey()
		if err != nil {
			_ = node.Close()
			return nil, fmt.Errorf("peer %q: %w", peerCfg.Name, err)
		}
		ip, err := peerCfg.PeerIP()
		if err != nil {
			_ = node.Close()
			return nil, fmt.Errorf("peer %q: %w", peerCfg.Name, err)
		}
		ip4, err := ipv4Array(ip)
		if err != nil {
			_ = node.Close()
			return nil, fmt.Errorf("peer %q: %w", peerCfg.Name, err)
		}
		peer := &peerState{
			node:          node,
			cfg:           peerCfg,
			name:          peerCfg.Name,
			key:           key,
			keyHex:        hex.EncodeToString(key),
			ip:            ip4,
			relay:         cfg.EffectivePeerRelay(peerCfg),
			forceRelay:    cfg.EffectivePeerForceRelay(peerCfg),
			inboundDirect: make(chan *tunnel.Link, inboundQueueSize),
			inboundRelay:  make(chan *relay.Session, inboundQueueSize),
			probeCh:       make(chan *net.UDPAddr, peerProbeQueueSize),
			sendCh:        make(chan []byte, peerSendQueueSize),
			active:        true,
		}
		node.peers = append(node.peers, peer)
		node.peerByKey[peer.keyHex] = peer
		peerIPs = append(peerIPs, peerCfg.VirtualIP)
		peerKeys = append(peerKeys, key)
	}
	node.routes = newRoutingTable(local4, node.peers)
	node.acl = newPacketACL(local4, node.peers, cfg.Services, cfg.LANRoutes...)
	node.acl.allowAllServices = cfg.AllowAllServicesEnabled()

	lanRoutes := make([]string, 0)
	seenLANRoutes := make(map[string]struct{})
	for _, peer := range node.peers {
		for _, cidr := range peer.cfg.LANRoutes {
			if _, exists := seenLANRoutes[cidr]; exists {
				continue
			}
			seenLANRoutes[cidr] = struct{}{}
			lanRoutes = append(lanRoutes, cidr)
		}
	}
	if err := gateway.Validate(cfg); err != nil {
		_ = node.Close()
		return nil, fmt.Errorf("validate LAN gateway: %w", err)
	}

	dev, err := tun.Open(tun.Config{
		Name:         cfg.TUN,
		LocalIP:      cfg.VirtualIP,
		PeerIPs:      peerIPs,
		Routes:       lanRoutes,
		MTU:          cfg.MTU,
		WintunDLL:    wintunDLL,
		AllowNoPeers: len(node.peers) == 0,
	})
	if err != nil {
		_ = node.Close()
		return nil, fmt.Errorf("open TUN: %w", err)
	}
	node.dev = dev
	if gw, err := gateway.Open(cfg); err != nil {
		_ = node.Close()
		return nil, fmt.Errorf("open LAN gateway: %w", err)
	} else {
		node.gateway = gw
	}
	log.Printf("TUN ready name=%s local=%s peers=%d mtu=%d", dev.Name(), cfg.VirtualIP, len(peerIPs), dev.MTU())
	if info, ok := dev.(interface{ Info() string }); ok {
		if fields := info.Info(); fields != "" {
			log.Printf("TUN backend: %s", fields)
		}
	}
	if len(node.peers) == 0 {
		log.Printf("no peer members; shared UDP socket and peer listeners not started")
		return node, nil
	}

	sock, err := p2p.OpenSocket(p2p.SocketConfig{
		LocalAddr: cfg.UDPListen,
		Identity:  id,
		PeerKeys:  peerKeys,
	})
	if err != nil {
		_ = node.Close()
		return nil, fmt.Errorf("open shared UDP socket: %w", err)
	}
	node.socket = sock
	log.Printf("UDP socket ready local=%s", sock.LocalAddr())

	var directKeys []ed25519.PublicKey
	for _, peer := range node.peers {
		if !peer.forceRelay {
			directKeys = append(directKeys, peer.key)
		}
	}
	if len(directKeys) > 0 {
		listener, err := tunnel.ListenAnyTransport(sock.Transport(), tunnel.MultiConfig{
			Identity:         id,
			AllowedPeerKeys:  directKeys,
			HandshakeTimeout: 10 * time.Second,
		})
		if err != nil {
			_ = node.Close()
			return nil, fmt.Errorf("listen for direct peers: %w", err)
		}
		node.listener = listener
		log.Printf("direct listener ready addr=%s allowedPeers=%d", listener.Addr(), len(directKeys))
	}

	needRendezvous := cfg.RendezvousEnabled()
	if needRendezvous {
		allForceRelay := true
		for _, peer := range node.peers {
			if !peer.forceRelay {
				allForceRelay = false
				break
			}
		}
		if allForceRelay {
			needRendezvous = false
		}
	}
	if needRendezvous {
		rv, err := connectRendezvous(node, cfg)
		if err != nil {
			log.Printf("rendezvous unavailable: %v", err)
		} else {
			node.rv = rv
		}
	}

	needRelay := cfg.RelayEnabled()
	if needRelay {
		relayKeys := make([]ed25519.PublicKey, 0, len(node.peers))
		for _, peer := range node.peers {
			if peer.relay {
				relayKeys = append(relayKeys, peer.key)
			}
		}
		if len(relayKeys) == 0 {
			needRelay = false
		} else {
			rc, err := connectRelay(node, cfg, relayKeys)
			if err != nil {
				log.Printf("relay unavailable: %v", err)
			} else {
				node.rc = rc
			}
		}
	}
	return node, nil
}

func connectRendezvous(node *Node, cfg *config.Config) (*rendezvous.Client, error) {
	addr, err := net.ResolveUDPAddr("udp", cfg.Rendezvous)
	if err != nil {
		return nil, fmt.Errorf("resolve rendezvous address: %w", err)
	}
	serverKey, err := identity.ParsePublicKey(cfg.ServerKey)
	if err != nil {
		return nil, fmt.Errorf("parse rendezvous key: %w", err)
	}
	rv, err := rendezvous.Dial(node.ctx, node.socket.Transport(), addr, node.id, serverKey)
	if err != nil {
		return nil, err
	}
	reg, err := rv.Register(node.ctx, cfg.Name, node.socket.LocalAddr().String())
	if err != nil {
		_ = rv.Close()
		return nil, fmt.Errorf("register: %w", err)
	}
	log.Printf("rendezvous registered node=%s observed=%s observed_family=%s listen=%s listen_family=%s",
		reg.PublicKey, reg.Observed, reg.ObservedFamily, reg.Listen, reg.ListenFamily)
	return rv, nil
}

func connectRelay(node *Node, cfg *config.Config, peerKeys []ed25519.PublicKey) (*relay.Client, error) {
	addr, err := net.ResolveUDPAddr("udp", cfg.Relay)
	if err != nil {
		return nil, fmt.Errorf("resolve relay address: %w", err)
	}
	relayKey, err := identity.ParsePublicKey(cfg.RelayKey)
	if err != nil {
		return nil, fmt.Errorf("parse relay key: %w", err)
	}
	rc, err := relay.DialWithPeers(node.ctx, node.socket.Transport(), addr, node.id, relayKey, peerKeys)
	if err != nil {
		return nil, err
	}
	if _, err := rc.Register(node.ctx); err != nil {
		_ = rc.Close()
		return nil, fmt.Errorf("register: %w", err)
	}
	log.Printf("relay registered node=%s server=%s peers=%d", node.id.PublicKeyHex(), rc.RemoteAddr(), len(peerKeys))
	return rc, nil
}

// Run starts all node goroutines and waits for shutdown, a TUN error, or all
// peers failing.
func (n *Node) Run(ctx context.Context) error {
	if n == nil {
		return errors.New("node is nil")
	}
	if n.ctx.Err() != nil {
		return errors.New("node is closed")
	}
	if n.dev == nil || (len(n.peers) > 0 && n.socket == nil) {
		return errors.New("node is not initialized")
	}

	if n.rv != nil {
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			refreshRendezvous(n.ctx, n.rv, n.cfg.Name, n.socket.LocalAddr().String())
		}()
	}
	if n.rc != nil {
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			refreshRelay(n.ctx, n.rc)
		}()
	}
	if n.listener != nil {
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			n.acceptDirect()
		}()
	}
	if n.rc != nil {
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			n.acceptRelay()
		}()
	}
	if n.socket != nil {
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			n.dispatchProbes()
		}()
	}
	n.wg.Add(2)
	go func() {
		defer n.wg.Done()
		n.runTUNRead()
	}()
	go func() {
		defer n.wg.Done()
		n.runTUNWrite()
	}()

	if len(n.peers) > 0 {
		n.peerWG.Add(len(n.peers))
		n.wg.Add(len(n.peers))
		for _, peer := range n.peers {
			go n.runPeer(n.ctx, peer)
		}
		n.wg.Add(1)
		go func() {
			defer n.wg.Done()
			n.peerWG.Wait()
			if n.ctx.Err() == nil {
				n.sendFatal(errors.New("all peers disconnected"))
			}
		}()
	}

	select {
	case <-n.ctx.Done():
		return n.Close()
	case err := <-n.fatal:
		return errors.Join(err, n.Close())
	}
}

func (n *Node) runPeer(ctx context.Context, peer *peerState) {
	defer n.wg.Done()
	defer n.peerWG.Done()
	defer peer.finish()
	for {
		link, err := peer.establish(ctx)
		if err != nil {
			log.Printf("peer %s failed: %v", peer.name, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
				continue
			}
		}
		peer.setLink(link)
		// A relay session may have arrived while the direct attempt was still
		// running (or vice versa). Close any duplicate inbound link/session now
		// that this peer has its chosen link.
		peer.closeInbound()
		log.Printf("peer connected name=%s remote=%s localKey=%s peerKey=%s", peer.name, link.RemoteAddr(), link.LocalKey(), link.RemoteKey())

		senderCtx, cancelSender := context.WithCancel(ctx)
		var senderWG sync.WaitGroup
		senderWG.Add(1)
		go func() {
			defer senderWG.Done()
			peer.sendLoop(senderCtx)
		}()
		err = peer.receiveLoop(ctx, link)
		cancelSender()
		peer.clearLink(link)
		_ = link.Close()
		senderWG.Wait()
		log.Printf("peer disconnected name=%s err=%v tx=%d rx=%d txDrops=%d rxDrops=%d",
			peer.name, err, peer.stats.txPackets.Load(), peer.stats.rxPackets.Load(), peer.stats.txDrops.Load(), peer.stats.rxDrops.Load())
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (n *Node) acceptDirect() {
	for {
		link, err := n.listener.Accept(n.ctx)
		if err != nil {
			if n.ctx.Err() != nil {
				return
			}
			log.Printf("direct listener stopped: %v", err)
			return
		}
		peer := n.peerByKey[link.RemoteKey()]
		if peer == nil || peer.forceRelay || bytes.Compare(n.id.Public, peer.key) < 0 {
			_ = link.Close()
			continue
		}
		peer.deliverDirect(link)
	}
}

func (n *Node) acceptRelay() {
	for {
		sess, err := n.rc.AcceptSession(n.ctx)
		if err != nil {
			if n.ctx.Err() != nil {
				return
			}
			select {
			case <-n.rc.Done():
				return
			default:
			}
			var relayErr *relay.Error
			if errors.As(err, &relayErr) {
				// One peer's pending relay session was closed/rejected. Keep
				// accepting sessions for other peers.
				log.Printf("relay session error: %v", err)
				continue
			}
			log.Printf("relay accept error: %v", err)
			select {
			case <-n.ctx.Done():
				return
			case <-n.rc.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		peer := n.peerByKey[hex.EncodeToString(sess.PeerKey())]
		if peer == nil || !peer.relay {
			_ = sess.Close()
			continue
		}
		peer.deliverRelay(sess)
	}
}

func (n *Node) dispatchProbes() {
	events := n.socket.PeerProbeEvents()
	for {
		select {
		case <-n.ctx.Done():
			return
		case event := <-events:
			if len(event.PeerKey) != ed25519.PublicKeySize || event.Addr == nil {
				continue
			}
			peer := n.peerByKey[hex.EncodeToString(event.PeerKey)]
			if peer == nil || peer.forceRelay {
				continue
			}
			select {
			case peer.probeCh <- event.Addr:
			default:
			}
		}
	}
}

func (n *Node) runTUNRead() {
	buf := make([]byte, n.dev.MTU()+256)
	for {
		count, err := n.dev.ReadPacket(buf)
		if err != nil {
			if n.ctx.Err() != nil {
				return
			}
			n.sendFatal(fmt.Errorf("read TUN: %w", err))
			return
		}
		if count == 0 {
			continue
		}
		packet := append([]byte(nil), buf[:count]...)
		n.dispatch(packet)
	}
}

func (n *Node) runTUNWrite() {
	for {
		select {
		case <-n.ctx.Done():
			return
		case packet := <-n.tunWriteCh:
			if len(packet) == 0 {
				continue
			}
			if _, err := n.dev.WritePacket(packet); err != nil {
				if n.ctx.Err() != nil {
					return
				}
				n.sendFatal(fmt.Errorf("write TUN: %w", err))
				return
			}
		}
	}
}

func (n *Node) enqueueTun(packet []byte) bool {
	select {
	case n.tunWriteCh <- packet:
		return true
	default:
		return false
	}
}

func (n *Node) dispatch(packet []byte) {
	dst, ok := ipv4Destination(packet)
	if !ok {
		n.unknownDrops.Add(1)
		return
	}
	peer := n.routes.lookup(dst)
	if peer == nil {
		count := n.unknownDrops.Add(1)
		if count <= 5 || count%100 == 0 {
			log.Printf("drop unknown destination %s (count=%d)", net.IP(dst[:]), count)
		}
		return
	}
	if peer.enqueue(packet) && n.acl != nil {
		n.acl.observeOutbound(packet, peer)
	}
}

func (n *Node) sendFatal(err error) {
	if err == nil {
		return
	}
	select {
	case n.fatal <- err:
	default:
	}
}

// Close cancels the node, closes its links and shared resources, and waits for
// all node goroutines.
func (n *Node) Close() error {
	if n == nil {
		return nil
	}
	n.closeOnce.Do(func() {
		if n.cancel != nil {
			n.cancel()
		}
		for _, peer := range n.peers {
			peer.closeLink()
		}
		var errs []error
		if n.listener != nil {
			if err := n.listener.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close direct listener: %w", err))
			}
		}
		if n.rc != nil {
			if err := n.rc.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close relay: %w", err))
			}
		}
		if n.rv != nil {
			if err := n.rv.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close rendezvous: %w", err))
			}
		}
		if n.socket != nil {
			if err := n.socket.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close shared UDP socket: %w", err))
			}
		}
		if n.gateway != nil {
			if err := n.gateway.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close LAN gateway: %w", err))
			}
		}
		if n.dev != nil {
			if err := n.dev.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close TUN: %w", err))
			}
		}
		n.wg.Wait()
		for _, peer := range n.peers {
			peer.closeInbound()
		}
		n.closeErr = errors.Join(errs...)
	})
	return n.closeErr
}

func ipv4Array(ip net.IP) ([4]byte, error) {
	var out [4]byte
	ip4 := ip.To4()
	if ip4 == nil {
		return out, fmt.Errorf("virtual IP %q is not IPv4", ip)
	}
	copy(out[:], ip4)
	return out, nil
}
