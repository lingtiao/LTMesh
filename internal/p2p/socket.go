package p2p

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/identity"
)

// SocketConfig configures the single UDP socket shared by rendezvous, probes,
// and direct peer QUIC connections.
type SocketConfig struct {
	LocalAddr string
	Identity  *identity.Identity
	// PeerKey is the legacy single-peer allowed key. PeerKeys adds the
	// multi-peer allow-list. At least one key must be configured.
	PeerKey  ed25519.PublicKey
	PeerKeys []ed25519.PublicKey
}

// ProbeEvent is one authenticated probe observed from an allowed peer.
type ProbeEvent struct {
	PeerKey ed25519.PublicKey
	Addr    *net.UDPAddr
}

// Socket owns one UDP socket, a demultiplexing net.PacketConn, and the
// quic.Transport that uses it. The same local UDP port is therefore visible to
// the rendezvous server and used for peer hole punching and QUIC.
type Socket struct {
	udp       *net.UDPConn
	demux     *demuxPacketConn
	transport *quic.Transport

	id       *identity.Identity
	peerKey  ed25519.PublicKey
	localKey ed25519.PublicKey

	allowedKeys    []ed25519.PublicKey
	peerKeys       map[string]struct{}
	probeCh        chan probeDatagram
	probeEvents    chan *net.UDPAddr
	peerProbeEvent chan ProbeEvent
	done           chan struct{}

	closeOnce sync.Once
	closeErr  error
}

type probeDatagram struct {
	data []byte
	addr net.Addr
}

// OpenSocket binds the shared UDP socket. LocalAddr defaults to 0.0.0.0:0.
func OpenSocket(cfg SocketConfig) (*Socket, error) {
	if cfg.Identity == nil || len(cfg.Identity.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	allowedKeys := make([]ed25519.PublicKey, 0, len(cfg.PeerKeys)+1)
	peerKeys := make(map[string]struct{}, len(cfg.PeerKeys)+1)
	addKey := func(key ed25519.PublicKey) error {
		if len(key) != ed25519.PublicKeySize {
			return errors.New("peer public key is required")
		}
		hexKey := hex.EncodeToString(key)
		if _, exists := peerKeys[hexKey]; exists {
			return nil
		}
		peerKeys[hexKey] = struct{}{}
		allowedKeys = append(allowedKeys, append(ed25519.PublicKey(nil), key...))
		return nil
	}
	if len(cfg.PeerKey) > 0 {
		if err := addKey(cfg.PeerKey); err != nil {
			return nil, err
		}
	}
	for _, key := range cfg.PeerKeys {
		if err := addKey(key); err != nil {
			return nil, err
		}
	}
	if len(allowedKeys) == 0 {
		return nil, errors.New("peer public key is required")
	}
	var legacyPeerKey ed25519.PublicKey
	if len(allowedKeys) == 1 {
		legacyPeerKey = append(ed25519.PublicKey(nil), allowedKeys[0]...)
	}
	if cfg.LocalAddr == "" {
		cfg.LocalAddr = "0.0.0.0:0"
	}
	addr, err := net.ResolveUDPAddr("udp", cfg.LocalAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve UDP listen address %q: %w", cfg.LocalAddr, err)
	}
	network := "udp4"
	if addr.IP != nil && addr.IP.To4() == nil {
		network = "udp6"
	} else if addr.IP != nil {
		addr.IP = addr.IP.To4()
	}
	udpConn, err := net.ListenUDP(network, addr)
	if err != nil {
		return nil, fmt.Errorf("listen UDP %s: %w", cfg.LocalAddr, err)
	}

	probeCh := make(chan probeDatagram, 64)
	demux := &demuxPacketConn{conn: udpConn, probeCh: probeCh}
	s := &Socket{
		udp:            udpConn,
		demux:          demux,
		transport:      &quic.Transport{Conn: demux},
		id:             cfg.Identity,
		peerKey:        legacyPeerKey,
		localKey:       append(ed25519.PublicKey(nil), cfg.Identity.Public...),
		allowedKeys:    allowedKeys,
		peerKeys:       peerKeys,
		probeCh:        probeCh,
		probeEvents:    make(chan *net.UDPAddr, 32),
		peerProbeEvent: make(chan ProbeEvent, 128),
		done:           make(chan struct{}),
	}
	go s.probeLoop()
	return s, nil
}

// Transport returns the quic.Transport bound to the shared UDP socket.
func (s *Socket) Transport() *quic.Transport {
	if s == nil {
		return nil
	}
	return s.transport
}

// LocalAddr returns the bound UDP address. If the socket was bound to a
// wildcard address, the returned address has the wildcard IP and actual port.
func (s *Socket) LocalAddr() *net.UDPAddr {
	if s == nil || s.udp == nil {
		return nil
	}
	addr, _ := s.udp.LocalAddr().(*net.UDPAddr)
	return copyUDPAddr(addr)
}

// ProbeEvents reports authenticated probe source addresses observed from the
// single configured peer. It is the legacy single-peer API. Multi-peer callers
// should use PeerProbeEvents.
func (s *Socket) ProbeEvents() <-chan *net.UDPAddr {
	if s == nil {
		return nil
	}
	return s.probeEvents
}

// PeerProbeEvents reports authenticated probes from any allowed peer, with
// the sender public key included.
func (s *Socket) PeerProbeEvents() <-chan ProbeEvent {
	if s == nil {
		return nil
	}
	return s.peerProbeEvent
}

// AllowsPeer reports whether peerKey is in the configured allow-list.
func (s *Socket) AllowsPeer(peerKey ed25519.PublicKey) bool {
	if s == nil || len(peerKey) != ed25519.PublicKeySize {
		return false
	}
	_, ok := s.peerKeys[hex.EncodeToString(peerKey)]
	return ok
}

// SendProbe sends one authenticated hole-punch request to addr for the legacy
// single-peer socket configuration.
func (s *Socket) SendProbe(addr *net.UDPAddr) error {
	if s == nil || s.transport == nil {
		return errors.New("UDP socket is closed")
	}
	if len(s.peerKey) != ed25519.PublicKeySize {
		return errors.New("socket has multiple peers; use SendProbeTo")
	}
	return s.SendProbeTo(s.peerKey, addr)
}

// SendProbeTo sends one authenticated hole-punch request to addr on behalf of
// the local identity and addressed to the selected allowed peer.
func (s *Socket) SendProbeTo(peerKey ed25519.PublicKey, addr *net.UDPAddr) error {
	if s == nil || s.transport == nil {
		return errors.New("UDP socket is closed")
	}
	if !s.AllowsPeer(peerKey) {
		return errors.New("probe peer is not allowed")
	}
	if addr == nil {
		return errors.New("probe destination is required")
	}
	packet, err := encodeProbe(s.id, peerKey, probeTypeRequest, time.Now())
	if err != nil {
		return err
	}
	if _, err := s.transport.WriteTo(packet, addr); err != nil {
		return fmt.Errorf("send probe to %s: %w", addr, err)
	}
	return nil
}

// Close closes the QUIC transport and the shared UDP socket. It is idempotent.
func (s *Socket) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		close(s.done)
		if s.transport != nil {
			s.closeErr = s.transport.Close()
		}
		if s.udp != nil {
			if err := s.udp.Close(); err != nil && s.closeErr == nil {
				s.closeErr = err
			}
		}
	})
	return s.closeErr
}

func (s *Socket) probeLoop() {
	for {
		select {
		case <-s.done:
			return
		case datagram := <-s.probeCh:
			s.handleProbe(datagram)
		}
	}
}

func (s *Socket) handleProbe(datagram probeDatagram) {
	p, err := decodeProbeAllowed(datagram.data, s.localKey, s.allowedKeys, time.Now())
	if err != nil {
		return
	}
	addr, ok := datagram.addr.(*net.UDPAddr)
	if !ok || addr == nil {
		return
	}
	if p.Type == probeTypeRequest {
		response, err := encodeProbe(s.id, p.Sender, probeTypeResponse, time.Now())
		if err == nil {
			_, _ = s.transport.WriteTo(response, addr)
		}
	}
	event := ProbeEvent{
		PeerKey: append(ed25519.PublicKey(nil), p.Sender...),
		Addr:    copyUDPAddr(addr),
	}
	select {
	case s.peerProbeEvent <- event:
	default:
	}
	// Preserve the legacy single-peer address channel for P2A callers.
	if len(s.peerKey) == ed25519.PublicKeySize && bytes.Equal(p.Sender, s.peerKey) {
		select {
		case s.probeEvents <- copyUDPAddr(addr):
		default:
		}
	}
}

// demuxPacketConn is a net.PacketConn that intercepts ltmesh probe datagrams
// and passes everything else to quic-go. It intentionally does not implement
// OOBCapablePacketConn, so quic-go uses its portable basicConn path.
type demuxPacketConn struct {
	conn    *net.UDPConn
	probeCh chan<- probeDatagram
}

func (d *demuxPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := d.conn.ReadFrom(p)
		if err != nil {
			return 0, nil, err
		}
		if isProbePacket(p[:n]) {
			data := append([]byte(nil), p[:n]...)
			select {
			case d.probeCh <- probeDatagram{data: data, addr: addr}:
			default:
			}
			continue
		}
		return n, addr, nil
	}
}

func (d *demuxPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	return d.conn.WriteTo(p, addr)
}

func (d *demuxPacketConn) Close() error {
	return d.conn.Close()
}

func (d *demuxPacketConn) LocalAddr() net.Addr {
	return d.conn.LocalAddr()
}

func (d *demuxPacketConn) SetDeadline(t time.Time) error {
	return d.conn.SetDeadline(t)
}

func (d *demuxPacketConn) SetReadDeadline(t time.Time) error {
	return d.conn.SetReadDeadline(t)
}

func (d *demuxPacketConn) SetWriteDeadline(t time.Time) error {
	return d.conn.SetWriteDeadline(t)
}

func (d *demuxPacketConn) SetReadBuffer(bytes int) error {
	return d.conn.SetReadBuffer(bytes)
}

func (d *demuxPacketConn) SetWriteBuffer(bytes int) error {
	return d.conn.SetWriteBuffer(bytes)
}

func copyUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	cp := *addr
	cp.IP = append(net.IP(nil), addr.IP...)
	return &cp
}
