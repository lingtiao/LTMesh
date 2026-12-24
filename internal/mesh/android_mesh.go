//go:build android || ios || (linux && androidtest) || (linux && iostest)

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
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
	"ltmesh/internal/p2p"
	"ltmesh/internal/relay"
	"ltmesh/internal/tun"
	"ltmesh/internal/tunnel"
)

// AndroidConfig is the platform-neutral portion of a node configuration that
// the Android VpnService must put into Builder before the Go core receives the
// TUN fd.
type AndroidConfig struct {
	Name         string
	VirtualIP    string
	PeerIPs      []string
	Routes       []string
	MTU          int
	AllowNoPeers bool
}

// PrepareAndroidTUN validates the effective node config and returns the
// Builder address/MTU/route inputs. It never opens /dev/net/tun and never runs
// the Linux ip command.
func PrepareAndroidTUN(cfg *config.Config, localKey ed25519.PublicKey) (AndroidConfig, error) {
	if cfg == nil {
		return AndroidConfig{}, errors.New("config is required")
	}
	if err := cfg.Validate(localKey); err != nil {
		return AndroidConfig{}, err
	}
	if cfg.LANInterface != "" || len(cfg.LANRoutes) > 0 {
		return AndroidConfig{}, errors.New("Android is a client only; LAN gateway fields are not supported")
	}
	localIP, err := cfg.LocalIP()
	if err != nil {
		return AndroidConfig{}, err
	}
	prepare := AndroidConfig{
		Name:         cfg.Name,
		VirtualIP:    localIP.String(),
		MTU:          cfg.MTU,
		AllowNoPeers: len(cfg.Peers) == 0,
	}
	for _, peerCfg := range cfg.Peers {
		ip, err := peerCfg.PeerIP()
		if err != nil {
			return AndroidConfig{}, fmt.Errorf("peer %q virtual IP: %w", peerCfg.Name, err)
		}
		prepare.PeerIPs = append(prepare.PeerIPs, ip.To4().String())
		for _, route := range peerCfg.LANRoutes {
			prepare.Routes = appendUniqueCIDR(prepare.Routes, route)
		}
	}
	return prepare, nil
}

func appendUniqueCIDR(list []string, value string) []string {
	value = strings.TrimSpace(value)
	for _, existing := range list {
		if existing == value {
			return list
		}
	}
	return append(list, value)
}

// RunWithTUN runs the existing mesh on a pre-established Android TUN. All
// protocol, routing and ACL code below is the same as Run; only the device
// source differs. The supplied device is owned by the caller and is closed by
// the caller after RunWithTUN returns.
func RunWithTUN(ctx context.Context, cfg *config.Config, id *identity.Identity, dev tun.Device, status func(Status)) error {
	if cfg == nil || id == nil {
		return errors.New("config and identity are required")
	}
	if dev == nil {
		return errors.New("Android TUN device is required")
	}
	node, err := newNodeWithAndroidDevice(ctx, cfg, id, dev)
	if err != nil {
		return err
	}
	return runNodeWithStatus(ctx, node, status)
}

func newNodeWithAndroidDevice(ctx context.Context, cfg *config.Config, id *identity.Identity, dev tun.Device) (*Node, error) {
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
		cfg: cfg, id: id, dev: dev, local4: local4,
		peerByKey:  make(map[string]*peerState, len(cfg.Peers)),
		tunWriteCh: make(chan []byte, tunWriteQueueSize),
		ctx:        nodeCtx, cancel: cancel, fatal: make(chan error, 1),
	}
	peerKeys := make([]ed25519.PublicKey, 0, len(cfg.Peers))
	for i := range cfg.Peers {
		peerCfg := cfg.Peers[i]
		key, err := peerCfg.PeerKey()
		if err != nil {
			cancel()
			return nil, fmt.Errorf("peer %q: %w", peerCfg.Name, err)
		}
		ip, err := peerCfg.PeerIP()
		if err != nil {
			cancel()
			return nil, fmt.Errorf("peer %q: %w", peerCfg.Name, err)
		}
		ip4, err := ipv4Array(ip)
		if err != nil {
			cancel()
			return nil, err
		}
		peer := &peerState{
			node: node, cfg: peerCfg, name: peerCfg.Name, key: key, keyHex: hex.EncodeToString(key), ip: ip4,
			relay: cfg.EffectivePeerRelay(peerCfg), forceRelay: cfg.EffectivePeerForceRelay(peerCfg),
			inboundDirect: make(chan *tunnel.Link, inboundQueueSize),
			inboundRelay:  make(chan *relay.Session, inboundQueueSize),
			probeCh:       make(chan *net.UDPAddr, peerProbeQueueSize),
			sendCh:        make(chan []byte, peerSendQueueSize),
			active:        true,
		}
		node.peers = append(node.peers, peer)
		node.peerByKey[peer.keyHex] = peer
		peerKeys = append(peerKeys, key)
	}
	node.routes = newRoutingTable(local4, node.peers)
	node.acl = newPacketACL(local4, node.peers, cfg.Services, cfg.LANRoutes...)
	// The caller already configured address, MTU and routes through
	// VpnService.Builder. Start only the existing shared socket/listener/relay
	// path here; no /dev/net/tun or ip command is involved.
	if len(node.peers) > 0 {
		sock, err := p2p.OpenSocket(p2p.SocketConfig{
			LocalAddr: cfg.UDPListen,
			Identity:  id,
			PeerKeys:  peerKeys,
		})
		if err != nil {
			cancel()
			return nil, err
		}
		node.socket = sock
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
				_ = sock.Close()
				cancel()
				return nil, fmt.Errorf("listen for direct peers: %w", err)
			}
			node.listener = listener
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
				log.Printf("rendezvous registered node=%s", id.PublicKeyHex())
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
					log.Printf("relay registered node=%s server=%s peers=%d", id.PublicKeyHex(), rc.RemoteAddr(), len(relayKeys))
				}
			}
		}
	}
	return node, nil
}

func runNodeWithStatus(ctx context.Context, node *Node, status func(Status)) error {
	var wg sync.WaitGroup
	done := make(chan struct{})
	if status != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status(node.Snapshot())
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					status(node.Snapshot())
				}
			}
		}()
	}
	runErr := node.Run(ctx)
	closeErr := node.Close()
	close(done)
	wg.Wait()
	if status != nil {
		status(node.Snapshot())
	}
	return errors.Join(runErr, closeErr)
}

// Keep bytes imported for Android builds that use proxy/render helpers; this
// also documents that no wire-format code is added by the Android bridge.
var _ = bytes.Equal
