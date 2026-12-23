package mesh

import (
	"encoding/binary"
	"log"
	"sync"
	"time"

	"ltmesh/internal/config"
)

const (
	aclProtoICMP = 1
	aclProtoTCP  = 6
	aclProtoUDP  = 17

	aclMaxStates       = 4096
	aclTCPTimeout      = 2 * time.Minute
	aclUDPTimeout      = 30 * time.Second
	aclCleanupInterval = 10 * time.Second
)

type aclServiceKey struct {
	protocol uint8
	port     uint16
}

type aclStateKey struct {
	protocol  uint8
	localPort uint16
	peerIP    [4]byte
	peerPort  uint16
}

type aclDirection uint8

const (
	aclOutbound aclDirection = 1
	aclInbound  aclDirection = 2
)

type aclState struct {
	direction aclDirection
	expiresAt time.Time
}

type aclDrop struct {
	reason   string
	protocol uint8
	srcPort  uint16
	dstPort  uint16
}

type aclPacket struct {
	src, dst [4]byte
	protocol uint8
	srcPort  uint16
	dstPort  uint16
	tcpFlags uint8
	icmpType uint8
}

// packetACL is the shared Linux/Windows data-plane access controller. It is
// created from the local node's validated services and configured peer keys.
// Inbound packets are always checked against the current local service ACL;
// the bounded state table only carries return traffic for locally initiated
// connections and established authorized TCP service connections.
type packetACL struct {
	local    [4]byte
	peerIPs  map[[4]byte]struct{}
	services map[aclServiceKey]map[string]struct{}

	mu              sync.Mutex
	states          map[aclStateKey]*aclState
	maxStates       int
	tcpTimeout      time.Duration
	udpTimeout      time.Duration
	cleanupInterval time.Duration
	now             func() time.Time
	lastCleanup     time.Time
}

func newPacketACL(local [4]byte, peers []*peerState, services []config.Service) *packetACL {
	acl := &packetACL{
		local:           local,
		peerIPs:         make(map[[4]byte]struct{}, len(peers)),
		services:        make(map[aclServiceKey]map[string]struct{}, len(services)),
		states:          make(map[aclStateKey]*aclState),
		maxStates:       aclMaxStates,
		tcpTimeout:      aclTCPTimeout,
		udpTimeout:      aclUDPTimeout,
		cleanupInterval: aclCleanupInterval,
		now:             time.Now,
	}
	for _, peer := range peers {
		if peer != nil {
			acl.peerIPs[peer.ip] = struct{}{}
		}
	}
	for _, svc := range services {
		var protocol uint8
		switch svc.Protocol {
		case "tcp":
			protocol = aclProtoTCP
		case "udp":
			protocol = aclProtoUDP
		default:
			continue
		}
		key := aclServiceKey{protocol: protocol, port: uint16(svc.Port)}
		allowed, ok := acl.services[key]
		if !ok {
			allowed = make(map[string]struct{}, len(svc.AllowedPeers))
			acl.services[key] = allowed
		}
		for _, peerKey := range svc.AllowedPeers {
			allowed[peerKey] = struct{}{}
		}
	}
	return acl
}

func (a *packetACL) timeNow() time.Time {
	if a != nil && a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *packetACL) cleanupLocked(now time.Time) {
	for key, state := range a.states {
		if !state.expiresAt.After(now) {
			delete(a.states, key)
		}
	}
}

func (a *packetACL) maybeCleanupLocked(now time.Time) {
	if a.lastCleanup.IsZero() || now.Sub(a.lastCleanup) >= a.cleanupInterval {
		a.cleanupLocked(now)
		a.lastCleanup = now
	}
}

// cleanup removes expired state entries. It is primarily useful for tests and
// for callers that want deterministic cleanup boundaries.
func (a *packetACL) cleanup(now time.Time) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.cleanupLocked(now)
	a.lastCleanup = now
	a.mu.Unlock()
}

func (a *packetACL) stateCount() int {
	if a == nil {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.states)
}

func (a *packetACL) serviceAllowedLocked(protocol uint8, port uint16, peerKey string) (bool, string) {
	allowed, ok := a.services[aclServiceKey{protocol: protocol, port: port}]
	if !ok {
		return false, "unpublished_port"
	}
	if _, ok := allowed[peerKey]; !ok {
		return false, "unauthorized_peer"
	}
	return true, ""
}

func (a *packetACL) addStateLocked(key aclStateKey, direction aclDirection, now time.Time, timeout time.Duration) bool {
	if state, ok := a.states[key]; ok {
		state.direction = direction
		state.expiresAt = now.Add(timeout)
		return true
	}
	if len(a.states) >= a.maxStates {
		a.cleanupLocked(now)
		if len(a.states) >= a.maxStates {
			return false
		}
	}
	a.states[key] = &aclState{direction: direction, expiresAt: now.Add(timeout)}
	return true
}

// allowInbound enforces source identity, destination ownership, ICMP echo
// connectivity, published-service permissions, and bounded TCP/UDP state.
func (a *packetACL) allowInbound(peer *peerState, packet []byte) (bool, aclDrop) {
	if a == nil || peer == nil {
		return false, aclDrop{reason: "invalid_peer"}
	}
	parsed, parseReason, ok := parseACLPacket(packet)
	if !ok {
		return false, aclDrop{reason: parseReason}
	}
	drop := aclDrop{protocol: parsed.protocol, srcPort: parsed.srcPort, dstPort: parsed.dstPort}
	if parsed.src != peer.ip {
		drop.reason = "source_ip"
		return false, drop
	}
	if parsed.dst != a.local {
		drop.reason = "destination_ip"
		return false, drop
	}
	now := a.timeNow()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.maybeCleanupLocked(now)

	switch parsed.protocol {
	case aclProtoICMP:
		if parsed.icmpType == 8 || parsed.icmpType == 0 {
			return true, aclDrop{}
		}
		drop.reason = "icmp_type"
		return false, drop
	case aclProtoTCP:
		return a.allowTCPInboundLocked(peer, parsed, drop, now)
	case aclProtoUDP:
		return a.allowUDPInboundLocked(peer, parsed, drop, now)
	default:
		drop.reason = "protocol"
		return false, drop
	}
}

func (a *packetACL) allowTCPInboundLocked(peer *peerState, parsed aclPacket, drop aclDrop, now time.Time) (bool, aclDrop) {
	key := aclStateKey{
		protocol:  aclProtoTCP,
		localPort: parsed.dstPort,
		peerIP:    parsed.src,
		peerPort:  parsed.srcPort,
	}
	if state, ok := a.states[key]; ok {
		if !state.expiresAt.After(now) {
			delete(a.states, key)
		} else if state.direction == aclOutbound {
			state.expiresAt = now.Add(a.tcpTimeout)
			return true, aclDrop{}
		} else {
			allowed, reason := a.serviceAllowedLocked(aclProtoTCP, parsed.dstPort, peer.keyHex)
			if !allowed {
				delete(a.states, key)
				drop.reason = reason
				return false, drop
			}
			state.expiresAt = now.Add(a.tcpTimeout)
			return true, aclDrop{}
		}
	}
	// A new TCP connection must start with SYN (without ACK) and target an
	// allowed published service. Every later packet still rechecks the ACL.
	if parsed.tcpFlags&0x02 == 0 || parsed.tcpFlags&0x10 != 0 {
		drop.reason = "no_tcp_state"
		return false, drop
	}
	allowed, reason := a.serviceAllowedLocked(aclProtoTCP, parsed.dstPort, peer.keyHex)
	if !allowed {
		drop.reason = reason
		return false, drop
	}
	if !a.addStateLocked(key, aclInbound, now, a.tcpTimeout) {
		drop.reason = "state_limit"
		return false, drop
	}
	return true, aclDrop{}
}

func (a *packetACL) allowUDPInboundLocked(peer *peerState, parsed aclPacket, drop aclDrop, now time.Time) (bool, aclDrop) {
	key := aclStateKey{
		protocol:  aclProtoUDP,
		localPort: parsed.dstPort,
		peerIP:    parsed.src,
		peerPort:  parsed.srcPort,
	}
	if state, ok := a.states[key]; ok {
		if !state.expiresAt.After(now) {
			delete(a.states, key)
		} else if state.direction == aclOutbound {
			// Return datagram for a locally initiated UDP flow.
			state.expiresAt = now.Add(a.udpTimeout)
			return true, aclDrop{}
		}
	}
	// UDP service access is checked per datagram; it is never cached as a
	// blanket permission.
	allowed, reason := a.serviceAllowedLocked(aclProtoUDP, parsed.dstPort, peer.keyHex)
	if !allowed {
		drop.reason = reason
		return false, drop
	}
	return true, aclDrop{}
}

// observeOutbound records locally initiated TCP/UDP flows after the packet has
// been accepted by the peer send queue. Only return traffic matching one of
// these bounded entries may enter an unpublished local port.
func (a *packetACL) observeOutbound(packet []byte) {
	if a == nil {
		return
	}
	parsed, _, ok := parseACLPacket(packet)
	if !ok {
		return
	}
	if parsed.src != a.local {
		return
	}
	if _, ok := a.peerIPs[parsed.dst]; !ok {
		return
	}
	now := a.timeNow()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.maybeCleanupLocked(now)
	switch parsed.protocol {
	case aclProtoTCP:
		key := aclStateKey{
			protocol:  aclProtoTCP,
			localPort: parsed.srcPort,
			peerIP:    parsed.dst,
			peerPort:  parsed.dstPort,
		}
		if parsed.tcpFlags&0x02 != 0 && parsed.tcpFlags&0x10 == 0 {
			a.addStateLocked(key, aclOutbound, now, a.tcpTimeout)
			return
		}
		if state, ok := a.states[key]; ok && state.expiresAt.After(now) {
			state.expiresAt = now.Add(a.tcpTimeout)
		}
	case aclProtoUDP:
		key := aclStateKey{
			protocol:  aclProtoUDP,
			localPort: parsed.srcPort,
			peerIP:    parsed.dst,
			peerPort:  parsed.dstPort,
		}
		a.addStateLocked(key, aclOutbound, now, a.udpTimeout)
	}
}

// parseACLPacket parses an already source/destination-checked IPv4 packet. It
// drops fragments deliberately: non-initial fragments cannot be authorized by
// ports, and initial fragments would require fragment reassembly state.
func parseACLPacket(packet []byte) (aclPacket, string, bool) {
	if len(packet) < 20 {
		return aclPacket{}, "malformed", false
	}
	if packet[0]>>4 != 4 {
		return aclPacket{}, "malformed", false
	}
	ihl := int(packet[0]&0x0f) * 4
	if ihl < 20 || len(packet) < ihl {
		return aclPacket{}, "malformed", false
	}
	totalLen := int(binary.BigEndian.Uint16(packet[2:4]))
	if totalLen < ihl || totalLen > len(packet) {
		return aclPacket{}, "malformed", false
	}
	fragment := binary.BigEndian.Uint16(packet[6:8])
	if fragment&0x3fff != 0 {
		return aclPacket{}, "fragment", false
	}
	parsed := aclPacket{
		protocol: packet[9],
	}
	copy(parsed.src[:], packet[12:16])
	copy(parsed.dst[:], packet[16:20])
	switch parsed.protocol {
	case aclProtoICMP:
		if totalLen < ihl+2 {
			return aclPacket{}, "malformed", false
		}
		parsed.icmpType = packet[ihl]
	case aclProtoTCP:
		if totalLen < ihl+20 {
			return aclPacket{}, "malformed", false
		}
		parsed.srcPort = binary.BigEndian.Uint16(packet[ihl : ihl+2])
		parsed.dstPort = binary.BigEndian.Uint16(packet[ihl+2 : ihl+4])
		parsed.tcpFlags = packet[ihl+13]
	case aclProtoUDP:
		if totalLen < ihl+8 {
			return aclPacket{}, "malformed", false
		}
		parsed.srcPort = binary.BigEndian.Uint16(packet[ihl : ihl+2])
		parsed.dstPort = binary.BigEndian.Uint16(packet[ihl+2 : ihl+4])
	}
	return parsed, "", true
}

func aclProtocolName(protocol uint8) string {
	switch protocol {
	case aclProtoICMP:
		return "icmp"
	case aclProtoTCP:
		return "tcp"
	case aclProtoUDP:
		return "udp"
	default:
		return "other"
	}
}

// noteACLDrop logs only bounded metadata and rate-limits repeated drops.
func (n *Node) noteACLDrop(peer *peerState, drop aclDrop) {
	if n == nil || peer == nil {
		return
	}
	count := n.aclDropLogCount.Add(1)
	if count <= 5 || count%1000 == 0 {
		log.Printf("drop inbound peer=%s reason=%s protocol=%s src_port=%d dst_port=%d (count=%d)",
			peer.name, drop.reason, aclProtocolName(drop.protocol), drop.srcPort, drop.dstPort, count)
	}
}
