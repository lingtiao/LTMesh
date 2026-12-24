package mesh

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

// PeerStatus is the management-facing snapshot of one configured peer.
type PeerStatus struct {
	Name         string   `json:"name"`
	PublicKey    string   `json:"public_key"`
	VirtualIP    string   `json:"virtual_ip"`
	LANRoutes    []string `json:"lan_routes,omitempty"`
	RelayAllowed bool     `json:"relay_allowed"`
	ForceRelay   bool     `json:"force_relay"`
	Connected    bool     `json:"connected"`
	Path         string   `json:"path,omitempty"`
	TxPackets    uint64   `json:"tx_packets"`
	TxBytes      uint64   `json:"tx_bytes"`
	TxDrops      uint64   `json:"tx_drops"`
	RxPackets    uint64   `json:"rx_packets"`
	RxBytes      uint64   `json:"rx_bytes"`
	RxDrops      uint64   `json:"rx_drops"`
}

// Status is a point-in-time, management-facing mesh snapshot. It contains no
// packet payloads, private keys, E2E keys, or relay session identifiers.
type Status struct {
	Peers        []PeerStatus `json:"peers"`
	UnknownDrops uint64       `json:"unknown_drops"`
}

// Snapshot returns the current peer connectivity and counters. It is safe to
// call concurrently with the node's packet paths.
func (n *Node) Snapshot() Status {
	if n == nil {
		return Status{}
	}
	status := Status{Peers: make([]PeerStatus, 0, len(n.peers)), UnknownDrops: n.unknownDrops.Load()}
	for _, peer := range n.peers {
		peer.mu.RLock()
		link := peer.link
		peer.mu.RUnlock()
		path := ""
		connected := link != nil
		if connected {
			remote := link.RemoteAddr()
			if strings.HasPrefix(remote, "relay:") {
				path = "relay"
			} else {
				path = "direct"
			}
		}
		status.Peers = append(status.Peers, PeerStatus{
			Name:         peer.name,
			PublicKey:    peer.keyHex,
			VirtualIP:    peer.cfg.VirtualIP,
			LANRoutes:    append([]string(nil), peer.cfg.LANRoutes...),
			RelayAllowed: peer.relay,
			ForceRelay:   peer.forceRelay,
			Connected:    connected,
			Path:         path,
			TxPackets:    peer.stats.txPackets.Load(),
			TxBytes:      peer.stats.txBytes.Load(),
			TxDrops:      peer.stats.txDrops.Load(),
			RxPackets:    peer.stats.rxPackets.Load(),
			RxBytes:      peer.stats.rxBytes.Load(),
			RxDrops:      peer.stats.rxDrops.Load(),
		})
	}
	return status
}

// RunWithStatus is Run with an optional periodic status callback. The callback
// receives an initial snapshot after node startup, updates while the node runs,
// and a final snapshot after cleanup. It must not retain or modify node state.
func RunWithStatus(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string, status func(Status)) error {
	node, err := newNode(ctx, cfg, id, wintunDLL)
	if err != nil {
		return err
	}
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
