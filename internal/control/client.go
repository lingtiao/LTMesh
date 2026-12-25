package control

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

const defaultRequestTimeout = 15 * time.Second

// Client is one authenticated QUIC connection to a control service.
type Client struct {
	conn     *quic.Conn
	identity *identity.Identity

	ownedTransport *quic.Transport
	ownedUDP       *net.UDPConn

	reqMu     sync.Mutex
	closeOnce sync.Once
	closeErr  error
}

// DialAddress creates a dedicated UDP socket/QUIC transport and connects to a
// control service at serverAddr (host:port).
func DialAddress(ctx context.Context, serverAddr string, id *identity.Identity, serverKey ed25519.PublicKey) (*Client, error) {
	addr, err := net.ResolveUDPAddr("udp", serverAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve control address %q: %w", serverAddr, err)
	}
	network := "udp4"
	local := &net.UDPAddr{IP: net.IPv4zero, Port: 0}
	if addr.IP != nil && addr.IP.To4() == nil {
		network = "udp6"
		local = &net.UDPAddr{IP: net.IPv6unspecified, Port: 0}
	}
	udp, err := net.ListenUDP(network, local)
	if err != nil {
		return nil, fmt.Errorf("listen control client UDP: %w", err)
	}
	transport := &quic.Transport{Conn: udp}
	client, err := Dial(ctx, transport, addr, id, serverKey)
	if err != nil {
		_ = transport.Close()
		_ = udp.Close()
		return nil, err
	}
	client.ownedTransport = transport
	client.ownedUDP = udp
	return client, nil
}

// Dial connects to a control service, pinning its Ed25519 public key and
// presenting the local identity's self-signed Ed25519 certificate.
func Dial(ctx context.Context, transport *quic.Transport, serverAddr *net.UDPAddr, id *identity.Identity, serverKey ed25519.PublicKey) (*Client, error) {
	if transport == nil {
		return nil, errors.New("QUIC transport is required")
	}
	if serverAddr == nil {
		return nil, errors.New("control server address is required")
	}
	if id == nil || len(id.Public) != ed25519.PublicKeySize {
		return nil, errors.New("valid identity is required")
	}
	if len(serverKey) != ed25519.PublicKeySize {
		return nil, errors.New("pinned control server public key is required")
	}
	tlsConf, err := id.TLSConfigWithALPN(false, serverKey, ALPN)
	if err != nil {
		return nil, err
	}
	conn, err := transport.Dial(ctx, serverAddr, tlsConf, clientQUICConfig())
	if err != nil {
		return nil, fmt.Errorf("dial control %s: %w", serverAddr, err)
	}
	return &Client{conn: conn, identity: id}, nil
}

// Close closes the control connection. It is idempotent.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		var errs []error
		if c.conn != nil {
			if err := c.conn.CloseWithError(0, "closed"); err != nil {
				errs = append(errs, err)
			}
		}
		if c.ownedTransport != nil {
			if err := c.ownedTransport.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if c.ownedUDP != nil {
			if err := c.ownedUDP.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		c.closeErr = errors.Join(errs...)
	})
	return c.closeErr
}

// RemoteAddr returns the control server's UDP address.
func (c *Client) RemoteAddr() string {
	if c == nil || c.conn == nil {
		return ""
	}
	return c.conn.RemoteAddr().String()
}

// Done reports when the control QUIC connection has closed.
func (c *Client) Done() <-chan struct{} {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Context().Done()
}

// Acquire obtains or renews this node's virtual IP and returns the current
// authorized member list. preferredVirtualIP is only a request.
func (c *Client) Acquire(ctx context.Context, network, preferredVirtualIP string) (Lease, []Member, error) {
	resp, err := c.request(ctx, Message{
		Version:            Version,
		Type:               TypeAcquire,
		Network:            network,
		PreferredVirtualIP: preferredVirtualIP,
	})
	if err != nil {
		return Lease{}, nil, err
	}
	return c.parseLeaseResponse(network, resp)
}

// Join consumes an invite for an authenticated client that is not yet a
// member, atomically adds the member, allocates its virtual IP and returns the
// lease/member set. If the client is already an authorized member, Join does
// not consume the invite and behaves like Acquire.
func (c *Client) Join(ctx context.Context, network, invite string) (Lease, []Member, error) {
	resp, err := c.request(ctx, Message{
		Version: Version,
		Type:    TypeJoin,
		Network: network,
		Invite:  invite,
	})
	if err != nil {
		return Lease{}, nil, err
	}
	return c.parseLeaseResponse(network, resp)
}

// AcquireOrJoin prefers Acquire for already-authorized principals and only
// falls back to Join with an invite when the control service explicitly
// reports an unauthorized member. This keeps reconnects independent of invite
// expiry/use/revocation while still allowing one-click initial onboarding.
func AcquireOrJoin(ctx context.Context, c *Client, network, preferredVirtualIP, invite string) (Lease, []Member, error) {
	lease, members, err := c.Acquire(ctx, network, preferredVirtualIP)
	if err == nil {
		return lease, members, nil
	}
	if invite == "" || !IsUnauthorized(err) {
		return Lease{}, nil, err
	}
	return c.Join(ctx, network, invite)
}

// Renew extends the current lease and refreshes the authorized member list.
func (c *Client) Renew(ctx context.Context, network string) (Lease, []Member, error) {
	resp, err := c.request(ctx, Message{
		Version: Version,
		Type:    TypeRenew,
		Network: network,
	})
	if err != nil {
		return Lease{}, nil, err
	}
	return c.parseLeaseResponse(network, resp)
}

// Sync lists current authorized members with active virtual IP leases.
func (c *Client) Sync(ctx context.Context, network string) ([]Member, error) {
	resp, err := c.request(ctx, Message{
		Version: Version,
		Type:    TypeSync,
		Network: network,
	})
	if err != nil {
		return nil, err
	}
	if resp.Network != network {
		return nil, errors.New("control sync response has the wrong network")
	}
	if resp.PublicKey != c.identity.PublicKeyHex() {
		return nil, errors.New("control sync response has the wrong node public key")
	}
	members, _, err := normalizeMembers(resp.Members, c.identity.Public, false)
	if err != nil {
		return nil, err
	}
	return members, nil
}

// PublishServices atomically replaces this authenticated node's complete
// service list. An empty list removes all previously registered services.
func (c *Client) PublishServices(ctx context.Context, network string, services []Service) error {
	requested := make([]Service, len(services))
	for i, svc := range services {
		requested[i] = svc
		requested[i].OwnerPublicKey = ""
		requested[i].AllowedPeers = append([]string(nil), svc.AllowedPeers...)
	}
	resp, err := c.request(ctx, Message{
		Version:  Version,
		Type:     TypePublishServices,
		Network:  network,
		Services: requested,
	})
	if err != nil {
		return err
	}
	if resp.Network != network {
		return errors.New("control service publish response has the wrong network")
	}
	if resp.PublicKey != c.identity.PublicKeyHex() {
		return errors.New("control service publish response has the wrong node public key")
	}
	return nil
}

// SyncServices lists services that this node may see: services it owns and
// services whose allowed_peers contains this node. Discovery responses do not
// include allowed_peers and never grant data-plane access by themselves.
func (c *Client) SyncServices(ctx context.Context, network string) ([]Service, error) {
	resp, err := c.request(ctx, Message{
		Version: Version,
		Type:    TypeSyncServices,
		Network: network,
	})
	if err != nil {
		return nil, err
	}
	if resp.Network != network {
		return nil, errors.New("control service sync response has the wrong network")
	}
	if resp.PublicKey != c.identity.PublicKeyHex() {
		return nil, errors.New("control service sync response has the wrong node public key")
	}
	if len(resp.Services) > MaxNetworkServices {
		return nil, fmt.Errorf("control service list has %d entries; maximum is %d", len(resp.Services), MaxNetworkServices)
	}
	normalized := make([]Service, 0, len(resp.Services))
	seenNames := make(map[string]string, len(resp.Services))
	seenEndpoints := make(map[string]string, len(resp.Services))
	for i, svc := range resp.Services {
		field := fmt.Sprintf("services[%d]", i)
		owner, err := identity.ParsePublicKey(strings.TrimSpace(svc.OwnerPublicKey))
		if err != nil {
			return nil, fmt.Errorf("%s.owner_public_key: %w", field, err)
		}
		if len(svc.AllowedPeers) != 0 {
			return nil, fmt.Errorf("%s unexpectedly contains allowed_peers", field)
		}
		name := strings.TrimSpace(svc.Name)
		if err := config.ValidateName(field+".name", name); err != nil {
			return nil, err
		}
		protocol := strings.ToLower(strings.TrimSpace(svc.Protocol))
		if protocol != "tcp" && protocol != "udp" {
			return nil, fmt.Errorf("%s.protocol must be tcp or udp", field)
		}
		if svc.Port < 1 || svc.Port > 65535 {
			return nil, fmt.Errorf("%s.port must be 1..65535", field)
		}
		ownerHex := hex.EncodeToString(owner)
		nameKey := ownerHex + "\x00" + name
		if previous, exists := seenNames[nameKey]; exists {
			return nil, fmt.Errorf("%s.name duplicates %s", field, previous)
		}
		seenNames[nameKey] = field
		endpointKey := ownerHex + "\x00" + protocol + "/" + fmt.Sprintf("%d", svc.Port)
		if previous, exists := seenEndpoints[endpointKey]; exists {
			return nil, fmt.Errorf("%s duplicates service endpoint of %s", field, previous)
		}
		seenEndpoints[endpointKey] = field
		normalized = append(normalized, Service{
			OwnerPublicKey: ownerHex,
			Name:           name,
			Protocol:       protocol,
			Port:           svc.Port,
		})
	}
	return normalized, nil
}

// ServicesEqual reports whether two discovery lists contain the same
// owner/name/protocol/port metadata.
func ServicesEqual(a, b []Service) bool {
	if len(a) != len(b) {
		return false
	}
	as := append([]Service(nil), a...)
	bs := append([]Service(nil), b...)
	less := func(list []Service) func(i, j int) bool {
		return func(i, j int) bool {
			if list[i].OwnerPublicKey != list[j].OwnerPublicKey {
				return list[i].OwnerPublicKey < list[j].OwnerPublicKey
			}
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			if list[i].Protocol != list[j].Protocol {
				return list[i].Protocol < list[j].Protocol
			}
			return list[i].Port < list[j].Port
		}
	}
	sort.Slice(as, less(as))
	sort.Slice(bs, less(bs))
	for i := range as {
		if as[i].OwnerPublicKey != bs[i].OwnerPublicKey ||
			as[i].Name != bs[i].Name ||
			as[i].Protocol != bs[i].Protocol ||
			as[i].Port != bs[i].Port {
			return false
		}
	}
	return true
}

// PublishRoutes atomically replaces this authenticated gateway's LAN route
// list and LAN interface metadata. An empty list removes all old routes.
func (c *Client) PublishRoutes(ctx context.Context, network, lanInterface string, routes []Route) error {
	requested := make([]Route, len(routes))
	for i, route := range routes {
		requested[i] = route
		requested[i].OwnerPublicKey = ""
		requested[i].AllowedPeers = append([]string(nil), route.AllowedPeers...)
	}
	resp, err := c.request(ctx, Message{
		Version:      Version,
		Type:         TypePublishRoutes,
		Network:      network,
		LANInterface: lanInterface,
		Routes:       requested,
	})
	if err != nil {
		return err
	}
	if resp.Network != network {
		return errors.New("control route publish response has the wrong network")
	}
	if resp.PublicKey != c.identity.PublicKeyHex() {
		return errors.New("control route publish response has the wrong node public key")
	}
	return nil
}

// SyncRoutes lists gateway LAN routes that this node may use: routes it owns
// and routes whose allowed_peers contains this node. Discovery routes omit
// allowed_peers and LAN interface metadata.
func (c *Client) SyncRoutes(ctx context.Context, network string) ([]Route, error) {
	resp, err := c.request(ctx, Message{
		Version: Version,
		Type:    TypeSyncRoutes,
		Network: network,
	})
	if err != nil {
		return nil, err
	}
	if resp.Network != network {
		return nil, errors.New("control route sync response has the wrong network")
	}
	if resp.PublicKey != c.identity.PublicKeyHex() {
		return nil, errors.New("control route sync response has the wrong node public key")
	}
	if len(resp.Routes) > MaxNetworkRoutes {
		return nil, fmt.Errorf("control route list has %d entries; maximum is %d", len(resp.Routes), MaxNetworkRoutes)
	}
	normalized := make([]Route, 0, len(resp.Routes))
	seenNames := make(map[string]string, len(resp.Routes))
	type seenRouteNet struct {
		owner   string
		network *net.IPNet
	}
	networks := make([]seenRouteNet, 0, len(resp.Routes))
	for i, route := range resp.Routes {
		field := fmt.Sprintf("routes[%d]", i)
		owner, err := identity.ParsePublicKey(strings.TrimSpace(route.OwnerPublicKey))
		if err != nil {
			return nil, fmt.Errorf("%s.owner_public_key: %w", field, err)
		}
		if len(route.AllowedPeers) != 0 {
			return nil, fmt.Errorf("%s unexpectedly contains allowed_peers", field)
		}
		name := strings.TrimSpace(route.Name)
		if err := config.ValidateName(field+".name", name); err != nil {
			return nil, err
		}
		routeNet, err := config.ParseLANCIDR(field+".cidr", route.CIDR)
		if err != nil {
			return nil, err
		}
		ownerHex := hex.EncodeToString(owner)
		nameKey := ownerHex + "\x00" + name
		if previous, exists := seenNames[nameKey]; exists {
			return nil, fmt.Errorf("%s.name duplicates %s", field, previous)
		}
		seenNames[nameKey] = field
		for _, existing := range networks {
			if !config.CIDRsOverlap(routeNet, existing.network) {
				continue
			}
			if existing.owner == ownerHex {
				if existing.network.String() == routeNet.String() {
					return nil, fmt.Errorf("%s.cidr duplicates another route for the same owner", field)
				}
				// Nested routes for the same gateway are resolved by longest-prefix routing.
				continue
			}
			return nil, fmt.Errorf("%s.cidr overlaps another gateway's route", field)
		}
		networks = append(networks, seenRouteNet{owner: ownerHex, network: routeNet})
		normalized = append(normalized, Route{
			OwnerPublicKey: ownerHex,
			Name:           name,
			CIDR:           routeNet.String(),
			Masquerade:     route.Masquerade,
		})
	}
	return normalized, nil
}

// ApplyRoutes merges authorized gateway routes into the effective static
// config used by the mesh. Routes owned by the local node are not installed as
// client routes; routes whose owner is not a synchronized peer are ignored.
func ApplyRoutes(cfg *config.Config, localKey ed25519.PublicKey, routes []Route) (*config.Config, error) {
	if cfg == nil || len(localKey) != ed25519.PublicKeySize {
		return nil, errors.New("config and local public key are required")
	}
	effective := *cfg
	effective.Invite = ""
	effective.Peers = append([]config.Peer(nil), cfg.Peers...)
	for i := range effective.Peers {
		effective.Peers[i].LANRoutes = nil
	}
	localHex := hex.EncodeToString(localKey)
	peerIndex := make(map[string]int, len(effective.Peers))
	for i := range effective.Peers {
		peerIndex[effective.Peers[i].PublicKey] = i
	}
	for _, route := range routes {
		if len(route.AllowedPeers) != 0 {
			return nil, errors.New("route discovery contains allowed_peers")
		}
		owner, err := identity.ParsePublicKey(strings.TrimSpace(route.OwnerPublicKey))
		if err != nil {
			return nil, fmt.Errorf("route owner_public_key: %w", err)
		}
		if err := config.ValidateName("route name", strings.TrimSpace(route.Name)); err != nil {
			return nil, err
		}
		routeNet, err := config.ParseLANCIDR("route cidr", route.CIDR)
		if err != nil {
			return nil, err
		}
		ownerHex := hex.EncodeToString(owner)
		if ownerHex == localHex {
			continue
		}
		index, ok := peerIndex[ownerHex]
		if !ok {
			continue
		}
		effective.Peers[index].LANRoutes = append(effective.Peers[index].LANRoutes, routeNet.String())
	}
	if err := effective.Validate(localKey); err != nil {
		return nil, fmt.Errorf("validate control-synced LAN routes: %w", err)
	}
	return &effective, nil
}

// RoutesEqual reports whether two route discovery lists contain the same
// owner/name/cidr/masquerade metadata.
func RoutesEqual(a, b []Route) bool {
	if len(a) != len(b) {
		return false
	}
	as := append([]Route(nil), a...)
	bs := append([]Route(nil), b...)
	less := func(list []Route) func(i, j int) bool {
		return func(i, j int) bool {
			if list[i].OwnerPublicKey != list[j].OwnerPublicKey {
				return list[i].OwnerPublicKey < list[j].OwnerPublicKey
			}
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].CIDR < list[j].CIDR
		}
	}
	sort.Slice(as, less(as))
	sort.Slice(bs, less(bs))
	for i := range as {
		if as[i].OwnerPublicKey != bs[i].OwnerPublicKey ||
			as[i].Name != bs[i].Name ||
			as[i].CIDR != bs[i].CIDR ||
			as[i].Masquerade != bs[i].Masquerade {
			return false
		}
	}
	return true
}

func (c *Client) parseLeaseResponse(network string, resp Message) (Lease, []Member, error) {
	if resp.Network != network {
		return Lease{}, nil, errors.New("control lease response has the wrong network")
	}
	if resp.PublicKey != c.identity.PublicKeyHex() {
		return Lease{}, nil, errors.New("control lease response has the wrong node public key")
	}
	if resp.LeaseTTLSeconds <= 0 || resp.LeaseTTLSeconds > maxLeaseTTLSeconds {
		return Lease{}, nil, fmt.Errorf("control lease TTL %d seconds is invalid", resp.LeaseTTLSeconds)
	}
	if resp.LeaseExpiresAt <= 0 {
		return Lease{}, nil, errors.New("control lease expiry is missing")
	}
	ip, err := config.ParseVirtualIPv4("control virtual_ip", resp.VirtualIP)
	if err != nil {
		return Lease{}, nil, err
	}
	members, selfIP, err := normalizeMembers(resp.Members, c.identity.Public, true)
	if err != nil {
		return Lease{}, nil, err
	}
	if selfIP != ip.String() {
		return Lease{}, nil, fmt.Errorf("control member list reports local IP %s but lease is %s", selfIP, ip)
	}
	lease := Lease{
		Network:   resp.Network,
		PublicKey: resp.PublicKey,
		VirtualIP: ip.String(),
		TTL:       time.Duration(resp.LeaseTTLSeconds) * time.Second,
		ExpiresAt: time.Unix(resp.LeaseExpiresAt, 0),
	}
	return lease, members, nil
}

func (c *Client) request(ctx context.Context, req Message) (Message, error) {
	if c == nil || c.conn == nil {
		return Message{}, errors.New("control client is closed")
	}
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	reqCtx, cancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer cancel()
	stream, err := c.conn.OpenStreamSync(reqCtx)
	if err != nil {
		return Message{}, fmt.Errorf("open control stream: %w", err)
	}
	defer stream.Close()
	deadline, ok := reqCtx.Deadline()
	if !ok {
		deadline = time.Now().Add(defaultRequestTimeout)
	}
	_ = stream.SetReadDeadline(deadline)
	_ = stream.SetWriteDeadline(deadline)
	if err := WriteMessage(stream, req); err != nil {
		return Message{}, fmt.Errorf("write control request: %w", err)
	}
	resp, err := ReadMessage(stream, maxResponseBytes)
	if err != nil {
		return Message{}, fmt.Errorf("read control response: %w", err)
	}
	if resp.Version != Version {
		return Message{}, fmt.Errorf("control response version %d, want %d", resp.Version, Version)
	}
	if !resp.OK {
		code := resp.ErrorCode
		if code == "" {
			code = ErrorInternal
		}
		return Message{}, &Error{Code: code, Message: resp.Error}
	}
	if resp.Type != req.Type {
		return Message{}, fmt.Errorf("control response type %q, want %q", resp.Type, req.Type)
	}
	return resp, nil
}

func normalizeMembers(members []Member, localKey ed25519.PublicKey, requireSelf bool) ([]Member, string, error) {
	if len(members) > MaxMembers {
		return nil, "", fmt.Errorf("control member list has %d entries; maximum is %d", len(members), MaxMembers)
	}
	localHex := hex.EncodeToString(localKey)
	normalized := make([]Member, 0, len(members))
	seenKeys := make(map[string]string, len(members))
	seenIPs := make(map[string]string, len(members))
	seenNames := make(map[string]string, len(members))
	selfIP := ""
	for i, member := range members {
		field := fmt.Sprintf("members[%d]", i)
		key, err := identity.ParsePublicKey(strings.TrimSpace(member.PublicKey))
		if err != nil {
			return nil, "", fmt.Errorf("%s.public_key: %w", field, err)
		}
		keyHex := hex.EncodeToString(key)
		if previous, exists := seenKeys[keyHex]; exists {
			return nil, "", fmt.Errorf("%s.public_key duplicates %s", field, previous)
		}
		seenKeys[keyHex] = field

		name := strings.TrimSpace(member.Name)
		if err := config.ValidateName(field+".name", name); err != nil {
			return nil, "", err
		}
		if previous, exists := seenNames[name]; exists {
			return nil, "", fmt.Errorf("%s.name %q duplicates %s", field, name, previous)
		}
		seenNames[name] = field

		ip, err := config.ParseVirtualIPv4(field+".virtual_ip", member.VirtualIP)
		if err != nil {
			return nil, "", err
		}
		ipText := ip.String()
		if previous, exists := seenIPs[ipText]; exists {
			return nil, "", fmt.Errorf("%s.virtual_ip duplicates %s", field, previous)
		}
		seenIPs[ipText] = field
		if keyHex == localHex {
			selfIP = ipText
		}
		normalized = append(normalized, Member{PublicKey: keyHex, Name: name, VirtualIP: ipText})
	}
	if requireSelf && selfIP == "" {
		return nil, "", errors.New("control member list does not include the local node")
	}
	return normalized, selfIP, nil
}

// ApplyLease validates a control-plane lease/member list and turns a control
// configuration into the static mesh configuration used at startup.
func ApplyLease(cfg *config.Config, localKey ed25519.PublicKey, lease Lease, members []Member) (*config.Config, error) {
	if cfg == nil {
		return nil, errors.New("config is nil")
	}
	if cfg.Control == "" || cfg.ControlKey == "" || cfg.Network == "" {
		return nil, errors.New("config is not in control mode")
	}
	if len(localKey) != ed25519.PublicKeySize {
		return nil, errors.New("valid local public key is required")
	}
	localHex := hex.EncodeToString(localKey)
	if lease.Network != cfg.Network {
		return nil, fmt.Errorf("control lease network %q does not match config network %q", lease.Network, cfg.Network)
	}
	if lease.PublicKey != localHex {
		return nil, errors.New("control lease is for a different public key")
	}
	if lease.TTL <= 0 {
		return nil, errors.New("control lease TTL is invalid")
	}
	localIP, err := config.ParseVirtualIPv4("control virtual_ip", lease.VirtualIP)
	if err != nil {
		return nil, err
	}
	normalized, selfIP, err := normalizeMembers(members, localKey, true)
	if err != nil {
		return nil, err
	}
	if selfIP != localIP.String() {
		return nil, fmt.Errorf("control member list reports local IP %s but lease is %s", selfIP, localIP)
	}
	peers := make([]config.Peer, 0, len(normalized))
	for _, member := range normalized {
		if member.PublicKey == localHex {
			continue
		}
		peers = append(peers, config.Peer{
			Name:      member.Name,
			PublicKey: member.PublicKey,
			VirtualIP: member.VirtualIP,
		})
	}
	if len(peers) > config.MaxPeers {
		return nil, fmt.Errorf("control synced %d peers; maximum is %d", len(peers), config.MaxPeers)
	}
	effective := *cfg
	effective.Control = ""
	effective.ControlKey = ""
	effective.Network = ""
	effective.Invite = ""
	effective.PreferredVirtualIP = ""
	effective.VirtualIP = localIP.String()
	effective.Peers = peers
	effective.AllowEmptyPeers = true
	if err := effective.Validate(localKey); err != nil {
		return nil, fmt.Errorf("validate control-synced config: %w", err)
	}
	return &effective, nil
}

// MembersEqual reports whether two normalized member lists are equal.
func MembersEqual(a, b []Member) bool {
	if len(a) != len(b) {
		return false
	}
	as := append([]Member(nil), a...)
	bs := append([]Member(nil), b...)
	sort.Slice(as, func(i, j int) bool { return as[i].PublicKey < as[j].PublicKey })
	sort.Slice(bs, func(i, j int) bool { return bs[i].PublicKey < bs[j].PublicKey })
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

func clientQUICConfig() *quic.Config {
	return &quic.Config{
		EnableDatagrams:       false,
		MaxIdleTimeout:        30 * time.Second,
		KeepAlivePeriod:       5 * time.Second,
		HandshakeIdleTimeout:  20 * time.Second,
		MaxIncomingStreams:    32,
		MaxIncomingUniStreams: -1,
	}
}
