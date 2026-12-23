package p2p

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"ltmesh/internal/identity"
	"ltmesh/internal/tunnel"
)

const (
	DefaultPunchTimeout     = 20 * time.Second
	DefaultProbeInterval    = 250 * time.Millisecond
	DefaultDialTimeout      = 3 * time.Second
	DefaultHandshakeTimeout = 10 * time.Second
	DefaultPunchDelay       = 200 * time.Millisecond
	DefaultRetryInterval    = 500 * time.Millisecond
)

// ErrDirectConnectionFailed indicates that hole punching or the direct QUIC
// connection did not complete before the deadline. P2A has no relay fallback.
var ErrDirectConnectionFailed = errors.New("direct connection failed")

// Candidate is one possible peer UDP endpoint.
type Candidate struct {
	Addr   *net.UDPAddr
	Source string // "observed", "listen", or "reflexive"
}

// DirectOptions tunes hole punching and direct QUIC establishment.
type DirectOptions struct {
	PunchTimeout     time.Duration
	ProbeInterval    time.Duration
	DialTimeout      time.Duration
	HandshakeTimeout time.Duration
	PunchDelay       time.Duration
	RetryInterval    time.Duration
	Logf             func(format string, args ...any)
	OnListening      func()
}

func (o *DirectOptions) applyDefaults() {
	if o.PunchTimeout <= 0 {
		o.PunchTimeout = DefaultPunchTimeout
	}
	if o.ProbeInterval <= 0 {
		o.ProbeInterval = DefaultProbeInterval
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = DefaultDialTimeout
	}
	if o.HandshakeTimeout <= 0 {
		o.HandshakeTimeout = DefaultHandshakeTimeout
	}
	if o.PunchDelay == 0 {
		o.PunchDelay = DefaultPunchDelay
	}
	if o.PunchDelay < 0 {
		o.PunchDelay = 0
	}
	if o.RetryInterval <= 0 {
		o.RetryInterval = DefaultRetryInterval
	}
}

// SelectCandidates turns rendezvous metadata into an ordered, deduplicated
// list of peer UDP endpoints. IPv4 is preferred; the server-observed address
// is preferred over the advertised listen address within each family.
func SelectCandidates(observed, listen, observedFamily string) ([]Candidate, error) {
	type ranked struct {
		candidate Candidate
		priority  int
	}
	var rankedCandidates []ranked
	seen := make(map[string]struct{})
	add := func(addr, source string, allowUnspecified bool, expectedFamily string, priority int) error {
		if addr == "" {
			return nil
		}
		udpAddr, family, usable, err := parseCandidateAddress(addr, allowUnspecified)
		if err != nil {
			return fmt.Errorf("%s candidate %q: %w", source, addr, err)
		}
		if expectedFamily != "" && family != expectedFamily {
			return fmt.Errorf("%s candidate family %q does not match %q", source, family, expectedFamily)
		}
		if !usable {
			return nil
		}
		key := udpAddr.String()
		if _, ok := seen[key]; ok {
			return nil
		}
		seen[key] = struct{}{}
		rankedCandidates = append(rankedCandidates, ranked{
			candidate: Candidate{Addr: udpAddr, Source: source},
			priority:  priority,
		})
		return nil
	}
	if err := add(observed, "observed", false, observedFamily, 0); err != nil {
		return nil, err
	}
	if err := add(listen, "listen", true, "", 1); err != nil {
		return nil, err
	}
	// Re-rank IPv6 candidates after IPv4 candidates.
	for i := range rankedCandidates {
		if rankedCandidates[i].candidate.Addr.IP.To4() == nil {
			rankedCandidates[i].priority += 2
		}
	}
	sort.SliceStable(rankedCandidates, func(i, j int) bool {
		return rankedCandidates[i].priority < rankedCandidates[j].priority
	})
	if len(rankedCandidates) == 0 {
		return nil, errors.New("no usable peer UDP candidates")
	}
	result := make([]Candidate, 0, len(rankedCandidates))
	for _, item := range rankedCandidates {
		result = append(result, item.candidate)
	}
	return result, nil
}

func parseCandidateAddress(addr string, allowUnspecified bool) (*net.UDPAddr, string, bool, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "", false, err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return nil, "", false, errors.New("host must be an IP literal")
	}
	if ip.Zone() != "" {
		return nil, "", false, errors.New("IPv6 zones are not supported")
	}
	if ip.IsMulticast() {
		return nil, "", false, errors.New("multicast is not allowed")
	}
	if ip.Is4() && ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return nil, "", false, errors.New("broadcast is not allowed")
	}
	if ip.IsUnspecified() {
		if !allowUnspecified {
			return nil, "", false, errors.New("unspecified address is not allowed")
		}
		return nil, AddressFamily(ip), false, nil
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return nil, "", false, errors.New("port must be 1..65535")
	}
	family := AddressFamily(ip)
	dialIP := ip.Unmap()
	return &net.UDPAddr{IP: net.IP(dialIP.AsSlice()), Port: port}, family, true, nil
}

// AddressFamily classifies an address as IPv4, IPv6, or IPv4-mapped IPv6.
func AddressFamily(ip netip.Addr) string {
	switch {
	case ip.Is4():
		return "ipv4"
	case ip.Is4In6():
		return "ipv4-mapped-ipv6"
	case ip.Is6():
		return "ipv6"
	default:
		return "unknown"
	}
}

// selectInitiator deterministically chooses the QUIC initiator: the node with
// the lexicographically smaller Ed25519 public key dials, the other accepts.
func selectInitiator(local, peer ed25519.PublicKey) (bool, error) {
	if len(local) != ed25519.PublicKeySize || len(peer) != ed25519.PublicKeySize {
		return false, errors.New("valid local and peer public keys are required")
	}
	if bytes.Equal(local, peer) {
		return false, errors.New("local and peer public keys are identical")
	}
	return bytes.Compare(local, peer) < 0, nil
}

// PeerDirectOptions configures one peer's direct attempt on a shared socket
// and shared multi-peer listener.
type PeerDirectOptions struct {
	DirectOptions
	// Inbound receives authenticated links from the shared listener. It is
	// required when the local node is the deterministic responder.
	Inbound <-chan *tunnel.Link
	// ProbeEvents receives probe source addresses for this peer only.
	ProbeEvents <-chan *net.UDPAddr
}

// PeerDirect performs hole punching for one peer on a shared UDP socket and
// shared multi-peer listener. It never creates a listener of its own: the node
// owns one listener and dispatches accepted links by authenticated peer key.
// The caller owns the socket and must keep it open for the lifetime of the
// returned link.
func PeerDirect(ctx context.Context, socket *Socket, id *identity.Identity, peerKey ed25519.PublicKey, candidates []Candidate, opts PeerDirectOptions) (*tunnel.Link, error) {
	if socket == nil || socket.transport == nil {
		return nil, errors.New("shared UDP socket is required")
	}
	if id == nil || len(id.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	if len(peerKey) != ed25519.PublicKeySize {
		return nil, errors.New("peer public key is required")
	}
	if !bytes.Equal(id.Public, socket.localKey) {
		return nil, errors.New("socket identity does not match direct connection")
	}
	if !socket.AllowsPeer(peerKey) {
		return nil, errors.New("peer public key is not allowed by the shared socket")
	}
	initiator, err := selectInitiator(id.Public, peerKey)
	if err != nil {
		return nil, err
	}
	if initiator && len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no peer candidates", ErrDirectConnectionFailed)
	}
	if !initiator && opts.Inbound == nil {
		return nil, errors.New("responder requires an inbound link channel")
	}
	opts.applyDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.PunchTimeout)
	defer cancel()

	tracker := newCandidateTracker(candidates)
	probeCtx, cancelProbes := context.WithCancel(ctx)
	defer cancelProbes()
	if len(candidates) > 0 {
		go sendProbesForPeer(probeCtx, socket, peerKey, tracker, opts.DirectOptions)
	}
	if opts.ProbeEvents != nil {
		go collectPeerProbeEvents(probeCtx, opts.ProbeEvents, tracker, opts.DirectOptions)
	}

	logf(opts.DirectOptions, "hole punching: local_initiator=%v peer=%s candidates=%s", initiator, hex.EncodeToString(peerKey), formatCandidates(candidates))

	if initiator {
		if opts.PunchDelay > 0 {
			if err := sleepContext(ctx, opts.PunchDelay); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, err)
			}
		}
		link, err := dialCandidates(ctx, socket, id, peerKey, tracker, opts.DirectOptions)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, err)
		}
		logf(opts.DirectOptions, "direct: connected remote=%s", link.RemoteAddr())
		return link, nil
	}

	expectedRemote := hex.EncodeToString(peerKey)
	for {
		select {
		case link, ok := <-opts.Inbound:
			if !ok {
				return nil, fmt.Errorf("%w: inbound link channel closed", ErrDirectConnectionFailed)
			}
			if link == nil {
				continue
			}
			if ctx.Err() != nil {
				_ = link.Close()
				return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, ctx.Err())
			}
			if link.RemoteKey() != expectedRemote {
				_ = link.Close()
				continue
			}
			logf(opts.DirectOptions, "direct: accepted remote=%s", link.RemoteAddr())
			return link, nil
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, ctx.Err())
		}
	}
}

func sendProbesForPeer(ctx context.Context, socket *Socket, peerKey ed25519.PublicKey, tracker *candidateTracker, opts DirectOptions) {
	ticker := time.NewTicker(opts.ProbeInterval)
	defer ticker.Stop()
	for {
		for _, candidate := range tracker.Snapshot() {
			_ = socket.SendProbeTo(peerKey, candidate.Addr)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func collectPeerProbeEvents(ctx context.Context, events <-chan *net.UDPAddr, tracker *candidateTracker, opts DirectOptions) {
	for {
		select {
		case <-ctx.Done():
			return
		case addr, ok := <-events:
			if !ok {
				return
			}
			if addr == nil {
				continue
			}
			if tracker.AddReflexive(addr) {
				logf(opts, "hole punching: peer probe from %s", addr)
			}
		}
	}
}

// Direct performs authenticated hole punching and establishes one QUIC/TLS
// peer link on the shared UDP socket. The caller owns the socket and must keep
// it open for the lifetime of the returned link.
func Direct(ctx context.Context, socket *Socket, id *identity.Identity, peerKey ed25519.PublicKey, candidates []Candidate, opts DirectOptions) (*tunnel.Link, error) {
	if socket == nil || socket.transport == nil {
		return nil, errors.New("shared UDP socket is required")
	}
	if id == nil || len(id.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	if len(peerKey) != ed25519.PublicKeySize {
		return nil, errors.New("peer public key is required")
	}
	if !bytes.Equal(id.Public, socket.localKey) || !bytes.Equal(peerKey, socket.peerKey) {
		return nil, errors.New("socket identity or peer key does not match direct connection")
	}
	if len(candidates) == 0 {
		return nil, errors.New("at least one peer candidate is required")
	}
	initiator, err := selectInitiator(id.Public, peerKey)
	if err != nil {
		return nil, err
	}
	opts.applyDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.PunchTimeout)
	defer cancel()

	listener, err := tunnel.ListenTransport(socket.Transport(), tunnel.Config{
		Identity:         id,
		PeerKey:          peerKey,
		HandshakeTimeout: opts.HandshakeTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: listen on shared socket: %v", ErrDirectConnectionFailed, err)
	}
	defer listener.Close()
	if opts.OnListening != nil {
		opts.OnListening()
	}

	tracker := newCandidateTracker(candidates)
	probeCtx, cancelProbes := context.WithCancel(ctx)
	defer cancelProbes()
	go sendProbes(probeCtx, socket, tracker, opts)
	go collectProbeEvents(probeCtx, socket, tracker, opts)

	logf(opts, "hole punching: local_initiator=%v candidates=%s", initiator, formatCandidates(candidates))

	if initiator {
		if opts.PunchDelay > 0 {
			if err := sleepContext(ctx, opts.PunchDelay); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, err)
			}
		}
		link, err := dialCandidates(ctx, socket, id, peerKey, tracker, opts)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, err)
		}
		logf(opts, "direct: connected remote=%s", link.RemoteAddr())
		return link, nil
	}

	link, err := acceptFirstLink(ctx, listener, opts)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDirectConnectionFailed, err)
	}
	logf(opts, "direct: accepted remote=%s", link.RemoteAddr())
	return link, nil
}

func dialCandidates(ctx context.Context, socket *Socket, id *identity.Identity, peerKey ed25519.PublicKey, tracker *candidateTracker, opts DirectOptions) (*tunnel.Link, error) {
	tried := make(map[string]time.Time)
	for {
		candidates := tracker.Snapshot()
		for _, candidate := range candidates {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			key := candidate.Addr.String()
			if last, ok := tried[key]; ok && time.Since(last) < opts.RetryInterval {
				continue
			}
			tried[key] = time.Now()
			logf(opts, "direct: dialing candidate %s (%s)", candidate.Addr, candidate.Source)
			link, err := dialCandidate(ctx, socket, id, peerKey, candidate.Addr, opts)
			if err == nil {
				return link, nil
			}
			logf(opts, "direct: candidate %s failed: %v", candidate.Addr, err)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := sleepContext(ctx, opts.RetryInterval); err != nil {
			return nil, err
		}
	}
}

func dialCandidate(ctx context.Context, socket *Socket, id *identity.Identity, peerKey ed25519.PublicKey, addr *net.UDPAddr, opts DirectOptions) (*tunnel.Link, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, opts.DialTimeout)
	defer cancel()
	return tunnel.DialTransport(attemptCtx, socket.Transport(), addr, tunnel.Config{
		Identity:         id,
		PeerKey:          peerKey,
		HandshakeTimeout: opts.HandshakeTimeout,
	})
}

func acceptFirstLink(ctx context.Context, listener *tunnel.Listener, opts DirectOptions) (*tunnel.Link, error) {
	for {
		link, err := listener.Accept(ctx)
		if err == nil {
			return link, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		logf(opts, "direct: accept attempt failed: %v", err)
		if err := sleepContext(ctx, 50*time.Millisecond); err != nil {
			return nil, err
		}
	}
}

func sendProbes(ctx context.Context, socket *Socket, tracker *candidateTracker, opts DirectOptions) {
	ticker := time.NewTicker(opts.ProbeInterval)
	defer ticker.Stop()
	for {
		for _, candidate := range tracker.Snapshot() {
			_ = socket.SendProbe(candidate.Addr)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func collectProbeEvents(ctx context.Context, socket *Socket, tracker *candidateTracker, opts DirectOptions) {
	for {
		select {
		case <-ctx.Done():
			return
		case addr := <-socket.ProbeEvents():
			if addr == nil {
				continue
			}
			if tracker.AddReflexive(addr) {
				logf(opts, "hole punching: peer probe from %s", addr)
			}
		}
	}
}

type candidateTracker struct {
	mu         sync.Mutex
	candidates []Candidate
	seen       map[string]struct{}
}

func newCandidateTracker(initial []Candidate) *candidateTracker {
	tracker := &candidateTracker{seen: make(map[string]struct{})}
	for _, candidate := range initial {
		if candidate.Addr == nil {
			continue
		}
		key := candidate.Addr.String()
		if _, ok := tracker.seen[key]; ok {
			continue
		}
		tracker.seen[key] = struct{}{}
		tracker.candidates = append(tracker.candidates, candidate)
	}
	return tracker
}

func (t *candidateTracker) Snapshot() []Candidate {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Candidate(nil), t.candidates...)
}

func (t *candidateTracker) AddReflexive(addr *net.UDPAddr) bool {
	if addr == nil || addr.Port < 1 || addr.Port > 65535 || addr.IP == nil {
		return false
	}
	ip := addr.IP
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	key := net.JoinHostPort(ip.String(), strconv.Itoa(addr.Port))
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.seen[key]; ok {
		return false
	}
	t.seen[key] = struct{}{}
	t.candidates = append(t.candidates, Candidate{
		Addr:   &net.UDPAddr{IP: append(net.IP(nil), ip...), Port: addr.Port},
		Source: "reflexive",
	})
	return true
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		return nil
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func logf(opts DirectOptions, format string, args ...any) {
	if opts.Logf != nil {
		opts.Logf(format, args...)
	}
}

func formatCandidates(candidates []Candidate) string {
	parts := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		parts = append(parts, fmt.Sprintf("%s(%s)", candidate.Addr, candidate.Source))
	}
	return strings.Join(parts, ", ")
}
