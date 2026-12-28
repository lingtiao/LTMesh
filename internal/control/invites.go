package control

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

const (
	defaultInviteTTL = time.Hour
	minInviteTTL     = time.Minute
	maxInviteTTL     = 7 * 24 * time.Hour
	maxInviteUses    = 100
)

// InviteUse records one public key that consumed an invite.
type InviteUse struct {
	PublicKey string    `json:"public_key"`
	UsedAt    time.Time `json:"used_at"`
}

// InviteView is the safe admin/list projection of an invite. It never
// contains the token or its hash.
type InviteView struct {
	ID        string      `json:"id"`
	Network   string      `json:"network"`
	Name      string      `json:"name,omitempty"`
	Status    string      `json:"status"`
	ExpiresAt time.Time   `json:"expires_at"`
	MaxUses   int         `json:"max_uses"`
	Uses      int         `json:"uses"`
	Revoked   bool        `json:"revoked,omitempty"`
	UsedBy    []InviteUse `json:"used_by,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
}

type inviteRuntime struct {
	id        string
	hash      string
	name      string
	expiresAt time.Time
	maxUses   int
	uses      int
	revoked   bool
	usedBy    []InviteUse
	createdAt time.Time
}

func inviteTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newInviteToken() (string, error) {
	// A 10-digit numeric code is easier to read aloud/type than a long link
	// while retaining a large search space for short-lived, limited-use invites.
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate invite token: %w", err)
	}
	n := uint64(raw[0])<<56 | uint64(raw[1])<<48 | uint64(raw[2])<<40 | uint64(raw[3])<<32 |
		uint64(raw[4])<<24 | uint64(raw[5])<<16 | uint64(raw[6])<<8 | uint64(raw[7])
	return fmt.Sprintf("%010d", n%10000000000), nil
}

func newInviteID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate invite id: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func inviteStatus(inv *inviteRuntime, now time.Time) string {
	if inv == nil {
		return "invalid"
	}
	if inv.revoked {
		return "revoked"
	}
	if !inv.expiresAt.After(now) {
		return "expired"
	}
	if inv.maxUses > 0 && inv.uses >= inv.maxUses {
		return "exhausted"
	}
	return "active"
}

func (inv *inviteRuntime) view(network string, now time.Time) InviteView {
	view := InviteView{
		ID:        inv.id,
		Network:   network,
		Name:      inv.name,
		Status:    inviteStatus(inv, now),
		ExpiresAt: inv.expiresAt,
		MaxUses:   inv.maxUses,
		Uses:      inv.uses,
		Revoked:   inv.revoked,
		UsedBy:    append([]InviteUse(nil), inv.usedBy...),
		CreatedAt: inv.createdAt,
	}
	return view
}

// CreateInvite creates a one-time (or limited-use) invite for a network. The
// returned token is the only time the clear token is available; state stores
// only its SHA-256 hash.
func (s *Server) CreateInvite(network, name string, ttl time.Duration, maxUses int) (InviteView, string, error) {
	if s == nil {
		return InviteView{}, "", errors.New("control server is nil")
	}
	if ttl == 0 {
		ttl = defaultInviteTTL
	}
	if ttl < minInviteTTL || ttl > maxInviteTTL {
		return InviteView{}, "", fmt.Errorf("invite ttl must be between %s and %s", minInviteTTL, maxInviteTTL)
	}
	if maxUses == 0 {
		maxUses = 1
	}
	if maxUses < 1 || maxUses > maxInviteUses {
		return InviteView{}, "", fmt.Errorf("invite max uses must be between 1 and %d", maxInviteUses)
	}
	name = strings.TrimSpace(name)
	if name != "" {
		if err := config.ValidateName("invite name", name); err != nil {
			return InviteView{}, "", err
		}
	}
	token, err := newInviteToken()
	if err != nil {
		return InviteView{}, "", err
	}
	id, err := newInviteID()
	if err != nil {
		return InviteView{}, "", err
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.networks[network]
	if !ok {
		return InviteView{}, "", errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	inv := &inviteRuntime{
		id:        id,
		hash:      inviteTokenHash(token),
		name:      name,
		expiresAt: now.Add(ttl),
		maxUses:   maxUses,
		revoked:   false,
		createdAt: now,
	}
	rt.invites[id] = inv
	if err := s.persistLocked(); err != nil {
		delete(rt.invites, id)
		return InviteView{}, "", err
	}
	return inv.view(network, now), token, nil
}

// ListInvites returns safe invite metadata for one network or all networks.
// The clear token and its hash are never returned.
func (s *Server) ListInvites(network string) []InviteView {
	if s == nil {
		return nil
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []InviteView
	for id, rt := range s.networks {
		if network != "" && id != network {
			continue
		}
		for _, inv := range rt.invites {
			result = append(result, inv.view(id, now))
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Network != result[j].Network {
			return result[i].Network < result[j].Network
		}
		return result[i].CreatedAt.After(result[j].CreatedAt)
	})
	return result
}

// RevokeInvite revokes an invite. It does not remove members already created
// through that invite.
func (s *Server) RevokeInvite(network, inviteID string) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	inv, ok := rt.invites[inviteID]
	if !ok {
		return errorMessage(ErrorInviteInvalid, "invite not found")
	}
	if inv.revoked {
		return nil
	}
	inv.revoked = true
	if err := s.persistLocked(); err != nil {
		inv.revoked = false
		return err
	}
	return nil
}

// join consumes an invite or returns the current lease for an already
// effective member. The control mutex and persistence make consumption
// atomic; failures never consume the invite.
func (s *Server) join(pubHex, network, token string) (*lease, time.Duration, []Member, error) {
	now := time.Now()
	token = strings.TrimSpace(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	netState, ok := s.networks[network]
	if !ok {
		return nil, 0, nil, errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, revoked := netState.revoked[pubHex]; revoked {
		// Removing a member creates a tombstone that an old invite must not
		// clear. Only an explicit admin AddMember/restore can lift it.
		return nil, 0, nil, errorMessage(ErrorUnauthorized, "member has been removed from this network")
	}
	if _, authorized := netState.parsed.members[pubHex]; authorized {
		// An existing member never consumes an invite, even if the supplied
		// token is stale, expired, revoked or already exhausted.
		return s.acquireLocked(netState, pubHex, nil, now)
	}
	if token == "" {
		return nil, 0, nil, errorMessage(ErrorInviteInvalid, "invite is required")
	}
	hash := inviteTokenHash(token)
	var invite *inviteRuntime
	for _, candidate := range netState.invites {
		if len(candidate.hash) == len(hash) &&
			subtle.ConstantTimeCompare([]byte(candidate.hash), []byte(hash)) == 1 {
			invite = candidate
			break
		}
	}
	if invite == nil {
		return nil, 0, nil, errorMessage(ErrorInviteInvalid, "invite is not valid")
	}
	if invite.revoked {
		return nil, 0, nil, errorMessage(ErrorInviteRevoked, "invite has been revoked")
	}
	if !invite.expiresAt.After(now) {
		return nil, 0, nil, errorMessage(ErrorInviteExpired, "invite has expired")
	}
	if invite.uses >= invite.maxUses {
		return nil, 0, nil, errorMessage(ErrorInviteExhausted, "invite has no remaining uses")
	}
	if len(netState.parsed.members) >= MaxMembers {
		return nil, 0, nil, errorMessage(ErrorMemberLimit, "network member limit reached")
	}
	name, err := netState.uniqueMemberName(invite.name, pubHex)
	if err != nil {
		return nil, 0, nil, err
	}
	ip, found := netState.allocateLocked(nil)
	if !found {
		return nil, 0, nil, errorMessage(ErrorPoolExhausted, "no virtual IP is available in this network")
	}
	// Apply the membership and consumption in memory, then persist. On a
	// persistence failure, roll the membership/lease/invite changes back.
	member := MemberConfig{Name: name, PublicKey: pubHex}
	netState.dynamicMembers[pubHex] = member
	delete(netState.revoked, pubHex)
	netState.addEffectiveMember(pubHex, member)
	leaseEntry := &lease{publicKey: pubHex, ip: ip, expiresAt: now.Add(s.ttl)}
	netState.leases[pubHex] = leaseEntry
	netState.byIP[ip] = pubHex
	invite.uses++
	invite.usedBy = append(invite.usedBy, InviteUse{PublicKey: pubHex, UsedAt: now})
	if err := s.persistLocked(); err != nil {
		delete(netState.leases, pubHex)
		delete(netState.byIP, ip)
		delete(netState.dynamicMembers, pubHex)
		netState.removeEffectiveMember(pubHex)
		invite.uses--
		if len(invite.usedBy) > 0 {
			invite.usedBy = invite.usedBy[:len(invite.usedBy)-1]
		}
		return nil, 0, nil, errorMessage(ErrorInternal, "failed to persist control state")
	}
	members := netState.membersLocked()
	return leaseEntry, s.ttl, members, nil
}

// AddMember adds a dynamic member or restores a revoked static member. It is
// the admin equivalent of an accepted invite and persists membership in state.
func (s *Server) AddMember(network, name, publicKey string) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	key, err := identity.ParsePublicKey(strings.TrimSpace(publicKey))
	if err != nil {
		return fmt.Errorf("public_key: %w", err)
	}
	pubHex := hex.EncodeToString(key)
	name = strings.TrimSpace(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, effective := rt.parsed.members[pubHex]; effective {
		return errorMessage(ErrorInvalidMessage, "member already exists")
	}
	if len(rt.parsed.members) >= MaxMembers {
		return errorMessage(ErrorMemberLimit, "network member limit reached")
	}
	// Clear a revocation and restore the static member when one exists.
	if _, revoked := rt.revoked[pubHex]; revoked {
		delete(rt.revoked, pubHex)
		if static, ok := findStaticMember(rt.parsed.cfg, pubHex); ok {
			if name == "" {
				name = static.Name
			}
			if err := config.ValidateName("member name", name); err != nil {
				rt.revoked[pubHex] = struct{}{}
				return err
			}
			if rt.memberNameTaken(name, pubHex) {
				rt.revoked[pubHex] = struct{}{}
				return errorMessage(ErrorInvalidMessage, "member name already exists")
			}
			rt.addEffectiveMember(pubHex, MemberConfig{Name: name, PublicKey: pubHex, FixedIP: static.FixedIP})
			if err := s.persistLocked(); err != nil {
				rt.removeEffectiveMember(pubHex)
				rt.revoked[pubHex] = struct{}{}
				return err
			}
			return nil
		}
	}
	if name == "" {
		generated, err := rt.uniqueMemberName("", pubHex)
		if err != nil {
			return err
		}
		name = generated
	}
	if err := config.ValidateName("member name", name); err != nil {
		return err
	}
	if rt.memberNameTaken(name, "") {
		return errorMessage(ErrorInvalidMessage, "member name already exists")
	}
	rt.dynamicMembers[pubHex] = MemberConfig{Name: name, PublicKey: pubHex}
	rt.addEffectiveMember(pubHex, MemberConfig{Name: name, PublicKey: pubHex})
	if err := s.persistLocked(); err != nil {
		delete(rt.dynamicMembers, pubHex)
		rt.removeEffectiveMember(pubHex)
		return err
	}
	return nil
}

// RenameMember changes a member's display name. Static members are updated in
// the control config; dynamic members are updated in the persisted state.
func (s *Server) RenameMember(network, publicKey, name string) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	key, err := identity.ParsePublicKey(strings.TrimSpace(publicKey))
	if err != nil {
		return fmt.Errorf("public_key: %w", err)
	}
	pubHex := hex.EncodeToString(key)
	name = strings.TrimSpace(name)
	if err := config.ValidateName("member name", name); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, effective := rt.parsed.members[pubHex]; !effective {
		return errorMessage(ErrorUnauthorized, "node is not a member of this network")
	}
	if rt.memberNameTaken(name, pubHex) {
		return errorMessage(ErrorInvalidMessage, "member name already exists")
	}
	if _, dynamic := rt.dynamicMembers[pubHex]; dynamic {
		old := rt.dynamicMembers[pubHex]
		oldParsed := rt.parsed.members[pubHex]
		rt.dynamicMembers[pubHex] = MemberConfig{Name: name, PublicKey: pubHex, FixedIP: old.FixedIP}
		rt.parsed.members[pubHex] = MemberConfig{Name: name, PublicKey: pubHex, FixedIP: oldParsed.FixedIP}
		if err := s.persistLocked(); err != nil {
			rt.dynamicMembers[pubHex] = old
			rt.parsed.members[pubHex] = oldParsed
			return err
		}
		return nil
	}
	// Static member: update the JSON config and the effective runtime view.
	index := -1
	for i := range s.cfg.Networks {
		if s.cfg.Networks[i].ID != network {
			continue
		}
		index = i
		break
	}
	if index < 0 {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	next := s.cfg
	next.Networks = append([]NetworkConfig(nil), s.cfg.Networks...)
	next.Networks[index].Members = append([]MemberConfig(nil), s.cfg.Networks[index].Members...)
	found := false
	for i := range next.Networks[index].Members {
		key, err := identity.ParsePublicKey(next.Networks[index].Members[i].PublicKey)
		if err == nil && hex.EncodeToString(key) == pubHex {
			next.Networks[index].Members[i].Name = name
			found = true
			break
		}
	}
	if !found {
		return errorMessage(ErrorUnauthorized, "member is not a static member")
	}
	if s.configPath == "" {
		return errors.New("control config path is required to rename a static member")
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if err := writeControlConfig(s.configPath, next); err != nil {
		return err
	}
	oldParsed := rt.parsed.members[pubHex]
	oldCfg := s.cfg
	s.cfg = next
	rt.parsed.members[pubHex] = MemberConfig{Name: name, PublicKey: pubHex, FixedIP: oldParsed.FixedIP}
	if err := s.persistLocked(); err != nil {
		s.cfg = oldCfg
		rt.parsed.members[pubHex] = oldParsed
		return err
	}
	return nil
}

// SetMemberFixedIP pins an effective member to a fixed virtual IP in the
// server-side control config/state. An empty fixedIP clears the pin.
func (s *Server) SetMemberFixedIP(network, publicKey, fixedIP string) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	key, err := identity.ParsePublicKey(strings.TrimSpace(publicKey))
	if err != nil {
		return fmt.Errorf("public_key: %w", err)
	}
	pubHex := hex.EncodeToString(key)
	fixedIP = strings.TrimSpace(fixedIP)
	var value uint32
	if fixedIP != "" {
		ip, err := config.ParseVirtualIPv4("fixed_ip", fixedIP)
		if err != nil {
			return err
		}
		value, err = ipToUint32(ip)
		if err != nil {
			return err
		}
		fixedIP = ip.String()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, effective := rt.parsed.members[pubHex]; !effective {
		return errorMessage(ErrorUnauthorized, "node is not a member of this network")
	}
	if fixedIP != "" {
		if value < rt.parsed.poolStart || value > rt.parsed.poolEnd {
			return errorMessage(ErrorInvalidPreferred, "fixed_ip must be inside the network address pool")
		}
		if _, reserved := rt.parsed.reserved[value]; reserved {
			return errorMessage(ErrorInvalidPreferred, "fixed_ip is reserved")
		}
		for key, member := range rt.parsed.members {
			if key != pubHex && member.FixedIP == fixedIP {
				return errorMessage(ErrorInvalidMessage, "fixed_ip is already assigned to another member")
			}
		}
		if owner, taken := rt.byIP[value]; taken && owner != pubHex {
			return errorMessage(ErrorInvalidMessage, "fixed_ip is currently leased by another member")
		}
	}
	if _, dynamic := rt.dynamicMembers[pubHex]; dynamic {
		old := rt.dynamicMembers[pubHex]
		oldParsed := rt.parsed.members[pubHex]
		updated := old
		updated.FixedIP = fixedIP
		rt.dynamicMembers[pubHex] = updated
		rt.parsed.members[pubHex] = MemberConfig{Name: updated.Name, PublicKey: pubHex, FixedIP: fixedIP}
		if err := s.persistLocked(); err != nil {
			rt.dynamicMembers[pubHex] = old
			rt.parsed.members[pubHex] = oldParsed
			return err
		}
		return nil
	}
	index := -1
	for i := range s.cfg.Networks {
		if s.cfg.Networks[i].ID == network {
			index = i
			break
		}
	}
	if index < 0 {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	next := s.cfg
	next.Networks = append([]NetworkConfig(nil), s.cfg.Networks...)
	next.Networks[index].Members = append([]MemberConfig(nil), s.cfg.Networks[index].Members...)
	found := false
	for i := range next.Networks[index].Members {
		key, err := identity.ParsePublicKey(next.Networks[index].Members[i].PublicKey)
		if err == nil && hex.EncodeToString(key) == pubHex {
			next.Networks[index].Members[i].FixedIP = fixedIP
			found = true
			break
		}
	}
	if !found {
		return errorMessage(ErrorUnauthorized, "member is not a static member")
	}
	if s.configPath == "" {
		return errors.New("control config path is required to set a static member fixed IP")
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if err := writeControlConfig(s.configPath, next); err != nil {
		return err
	}
	oldParsed := rt.parsed.members[pubHex]
	oldCfg := s.cfg
	s.cfg = next
	rt.parsed.members[pubHex] = MemberConfig{Name: oldParsed.Name, PublicKey: pubHex, FixedIP: fixedIP}
	if err := s.persistLocked(); err != nil {
		s.cfg = oldCfg
		rt.parsed.members[pubHex] = oldParsed
		return err
	}
	return nil
}

// RemoveMember revokes an effective member and releases its lease/services/
// routes. The revocation is persisted and survives control restarts.
func (s *Server) RemoveMember(network, publicKey string) error {
	if s == nil {
		return errors.New("control server is nil")
	}
	key, err := identity.ParsePublicKey(strings.TrimSpace(publicKey))
	if err != nil {
		return fmt.Errorf("public_key: %w", err)
	}
	pubHex := hex.EncodeToString(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.networks[network]
	if !ok {
		return errorMessage(ErrorNetworkNotFound, "network is not configured")
	}
	if _, effective := rt.parsed.members[pubHex]; !effective {
		return errorMessage(ErrorUnauthorized, "node is not a member of this network")
	}
	rt.revoked[pubHex] = struct{}{}
	delete(rt.dynamicMembers, pubHex)
	rt.removeEffectiveMember(pubHex)
	delete(rt.leases, pubHex)
	// Release the IP even if a lease entry is missing.
	for ip, owner := range rt.byIP {
		if owner == pubHex {
			delete(rt.byIP, ip)
		}
	}
	delete(rt.services, pubHex)
	delete(rt.gateways, pubHex)
	if err := s.persistLocked(); err != nil {
		rt.revoked[pubHex] = struct{}{}
		return err
	}
	return nil
}

func findStaticMember(cfg NetworkConfig, pubHex string) (MemberConfig, bool) {
	for _, member := range cfg.Members {
		key, err := identity.ParsePublicKey(member.PublicKey)
		if err == nil && hex.EncodeToString(key) == pubHex {
			return member, true
		}
	}
	return MemberConfig{}, false
}

func (n *networkRuntime) memberNameTaken(name, exceptKey string) bool {
	for key, member := range n.parsed.members {
		if key != exceptKey && member.Name == name {
			return true
		}
	}
	return false
}

func (n *networkRuntime) uniqueMemberName(base, pubHex string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "member-" + pubHex[:6]
	}
	candidates := []string{base, base + "-" + pubHex[:6], base + "-" + pubHex[:8]}
	for i := 0; i < 100; i++ {
		name := candidates[0]
		if i < len(candidates) {
			name = candidates[i]
		} else {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		if err := config.ValidateName("member name", name); err != nil {
			return "", err
		}
		if !n.memberNameTaken(name, pubHex) {
			return name, nil
		}
	}
	return "", errorMessage(ErrorInvalidMessage, "unable to allocate a unique member name")
}

func (n *networkRuntime) addEffectiveMember(pubHex string, member MemberConfig) {
	if _, exists := n.parsed.members[pubHex]; !exists {
		n.parsed.members[pubHex] = member
		n.parsed.order = append(n.parsed.order, pubHex)
		return
	}
	n.parsed.members[pubHex] = member
}

func (n *networkRuntime) removeEffectiveMember(pubHex string) {
	if _, exists := n.parsed.members[pubHex]; !exists {
		return
	}
	delete(n.parsed.members, pubHex)
	for i, key := range n.parsed.order {
		if key == pubHex {
			n.parsed.order = append(n.parsed.order[:i], n.parsed.order[i+1:]...)
			break
		}
	}
}

// applyStateMembership applies persisted dynamic members and revocations to
// the parsed networks before runtimes/leases are built.
func applyStateMembership(parsed map[string]*parsedNetwork, state *stateFile) error {
	if state == nil {
		return nil
	}
	for id, sn := range state.Networks {
		pn, ok := parsed[id]
		if !ok {
			continue
		}
		for _, rawKey := range sn.Revoked {
			key, err := identity.ParsePublicKey(rawKey)
			if err != nil {
				return fmt.Errorf("state network %s revoked: %w", id, err)
			}
			pubHex := hex.EncodeToString(key)
			delete(pn.members, pubHex)
			for i, existing := range pn.order {
				if existing == pubHex {
					pn.order = append(pn.order[:i], pn.order[i+1:]...)
					break
				}
			}
		}
		for rawKey, member := range sn.Members {
			key, err := identity.ParsePublicKey(rawKey)
			if err != nil {
				return fmt.Errorf("state network %s dynamic member: %w", id, err)
			}
			pubHex := hex.EncodeToString(key)
			if _, revoked := revokedKey(sn.Revoked, pubHex); revoked {
				continue
			}
			if _, static := pn.members[pubHex]; static {
				continue
			}
			if err := config.ValidateName("member name", member.Name); err != nil {
				return fmt.Errorf("state network %s dynamic member name: %w", id, err)
			}
			pn.members[pubHex] = MemberConfig{Name: member.Name, PublicKey: pubHex, FixedIP: member.FixedIP}
			pn.order = append(pn.order, pubHex)
		}
	}
	return nil
}

func revokedKey(revoked []string, pubHex string) (string, bool) {
	for _, raw := range revoked {
		key, err := identity.ParsePublicKey(raw)
		if err == nil && hex.EncodeToString(key) == pubHex {
			return pubHex, true
		}
	}
	return "", false
}

func applyRuntimeMembership(rt *networkRuntime, sn stateNetwork) error {
	if rt == nil {
		return nil
	}
	for _, rawKey := range sn.Revoked {
		key, err := identity.ParsePublicKey(rawKey)
		if err != nil {
			return err
		}
		rt.revoked[hex.EncodeToString(key)] = struct{}{}
	}
	for rawKey, member := range sn.Members {
		key, err := identity.ParsePublicKey(rawKey)
		if err != nil {
			return err
		}
		pubHex := hex.EncodeToString(key)
		if _, revoked := rt.revoked[pubHex]; revoked {
			continue
		}
		rt.dynamicMembers[pubHex] = MemberConfig{Name: member.Name, PublicKey: pubHex, FixedIP: member.FixedIP}
	}
	for id, inv := range sn.Invites {
		rt.invites[id] = &inviteRuntime{
			id:        inv.ID,
			hash:      inv.Hash,
			name:      inv.Name,
			expiresAt: time.Unix(inv.ExpiresAt, 0),
			maxUses:   inv.MaxUses,
			uses:      inv.Uses,
			revoked:   inv.Revoked,
			createdAt: time.Unix(inv.CreatedAt, 0),
		}
		for _, use := range inv.UsedBy {
			rt.invites[id].usedBy = append(rt.invites[id].usedBy, InviteUse{PublicKey: use.PublicKey, UsedAt: time.Unix(use.UsedAt, 0)})
		}
	}
	return nil
}

// stateInvitesFromRuntime projects persisted invite metadata without tokens.
func stateInvitesFromRuntime(rt *networkRuntime) map[string]stateInvite {
	out := make(map[string]stateInvite, len(rt.invites))
	for id, inv := range rt.invites {
		sn := stateInvite{
			ID:        inv.id,
			Hash:      inv.hash,
			Name:      inv.name,
			ExpiresAt: inv.expiresAt.Unix(),
			MaxUses:   inv.maxUses,
			Uses:      inv.uses,
			Revoked:   inv.revoked,
			CreatedAt: inv.createdAt.Unix(),
		}
		for _, use := range inv.usedBy {
			sn.UsedBy = append(sn.UsedBy, stateInviteUse{PublicKey: use.PublicKey, UsedAt: use.UsedAt.Unix()})
		}
		out[id] = sn
	}
	return out
}

// InviteNetworkByCode validates an active numeric invite code and returns its
// network. It never exposes or consumes the invite.
func (s *Server) InviteNetworkByCode(code string) (string, error) {
	code = strings.TrimSpace(code)
	if len(code) != 10 {
		return "", errorMessage(ErrorInviteInvalid, "invite code is invalid")
	}
	hash := inviteTokenHash(code)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, rt := range s.networks {
		for _, inv := range rt.invites {
			if len(inv.hash) == len(hash) && subtle.ConstantTimeCompare([]byte(inv.hash), []byte(hash)) == 1 {
				if inv.revoked || !inv.expiresAt.After(now) || inv.uses >= inv.maxUses {
					return "", errorMessage(ErrorInviteInvalid, "invite code is not available")
				}
				return id, nil
			}
		}
	}
	return "", errorMessage(ErrorInviteInvalid, "invite code is not valid")
}
