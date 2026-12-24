package main

import (
	"context"
	"sync"
	"time"

	"ltmesh/internal/config"
	"ltmesh/internal/control"
	"ltmesh/internal/identity"
	"ltmesh/internal/manage"
	"ltmesh/internal/mesh"
)

// coreStatusHub merges control-plane lease state with the shared mesh
// snapshot for the management API. It owns copies of all reported data.
type coreStatusHub struct {
	mu      sync.Mutex
	cfg     *config.Config
	id      *identity.Identity
	lease   *control.Lease
	members []control.Member
	mesh    mesh.Status
	report  func(manage.CoreStatus)
}

func newCoreStatusHub(cfg *config.Config, id *identity.Identity, report func(manage.CoreStatus)) *coreStatusHub {
	return &coreStatusHub{cfg: cfg, id: id, report: report}
}

func (h *coreStatusHub) setLease(lease *control.Lease, members []control.Member) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if lease != nil {
		copied := *lease
		h.lease = &copied
	}
	h.members = append([]control.Member(nil), members...)
	h.mu.Unlock()
	h.emit()
}

func (h *coreStatusHub) setMesh(status mesh.Status) {
	if h == nil {
		return
	}
	h.mu.Lock()
	h.mesh = status
	h.mu.Unlock()
	h.emit()
}

func (h *coreStatusHub) emit() {
	if h == nil || h.report == nil {
		return
	}
	h.mu.Lock()
	status := h.buildLocked()
	h.mu.Unlock()
	h.report(status)
}

func (h *coreStatusHub) buildLocked() manage.CoreStatus {
	status := manage.CoreStatus{
		Name:      h.cfg.Name,
		PublicKey: h.id.PublicKeyHex(),
		VirtualIP: h.cfg.VirtualIP,
		Mode:      "static",
	}
	if h.cfg.ControlEnabled() {
		status.Mode = "control"
	}
	if h.lease != nil {
		status.VirtualIP = h.lease.VirtualIP
		status.ControlConnected = true
		lease := manage.LeaseStatus{
			Network:    h.lease.Network,
			VirtualIP:  h.lease.VirtualIP,
			TTLSeconds: int64(h.lease.TTL / time.Second),
			ExpiresAt:  h.lease.ExpiresAt,
		}
		for _, member := range h.members {
			lease.Members = append(lease.Members, manage.MemberStatus{
				Name: member.Name, PublicKey: member.PublicKey, VirtualIP: member.VirtualIP,
			})
		}
		status.Lease = &lease
	}
	meshPeers := make(map[string]mesh.PeerStatus, len(h.mesh.Peers))
	for _, peer := range h.mesh.Peers {
		meshPeers[peer.PublicKey] = peer
	}
	status.Peers = make([]manage.PeerStatus, 0, len(h.cfg.Peers))
	for _, peer := range h.cfg.Peers {
		entry := manage.PeerStatus{
			Name: peer.Name, PublicKey: peer.PublicKey, VirtualIP: peer.VirtualIP,
			LANRoutes:    append([]string(nil), peer.LANRoutes...),
			RelayAllowed: h.cfg.EffectivePeerRelay(peer),
			ForceRelay:   h.cfg.EffectivePeerForceRelay(peer),
		}
		if snapshot, ok := meshPeers[peer.PublicKey]; ok {
			entry.Connected = snapshot.Connected
			entry.Path = snapshot.Path
			entry.TxPackets = snapshot.TxPackets
			entry.TxBytes = snapshot.TxBytes
			entry.TxDrops = snapshot.TxDrops
			entry.RxPackets = snapshot.RxPackets
			entry.RxBytes = snapshot.RxBytes
			entry.RxDrops = snapshot.RxDrops
		}
		status.Peers = append(status.Peers, entry)
	}
	status.Services = make([]manage.ServiceStatus, 0, len(h.cfg.Services))
	for _, service := range h.cfg.Services {
		status.Services = append(status.Services, manage.ServiceStatus{
			Name: service.Name, Protocol: service.Protocol, Port: service.Port,
			AllowedPeers: append([]string(nil), service.AllowedPeers...),
		})
	}
	status.LANRoutes = make([]manage.LANRouteStatus, 0, len(h.cfg.LANRoutes))
	for _, route := range h.cfg.LANRoutes {
		status.LANRoutes = append(status.LANRoutes, manage.LANRouteStatus{
			Name: route.Name, CIDR: route.CIDR,
			AllowedPeers: append([]string(nil), route.AllowedPeers...),
			Masquerade:   route.Masquerade,
		})
	}
	status.UnknownDrops = h.mesh.UnknownDrops
	return status
}

// runCoreWithStatus starts the existing core paths unchanged while forwarding
// snapshots to the management reporter. It is the only bridge from the
// management server to mesh/control and does not duplicate protocol logic.
func runCoreWithStatus(ctx context.Context, cfg *config.Config, id *identity.Identity, wintunDLL string, report func(manage.CoreStatus)) error {
	if cfg.ControlEnabled() {
		return runControlMode(ctx, cfg, id, wintunDLL, report)
	}
	hub := newCoreStatusHub(cfg, id, report)
	hub.emit()
	return mesh.RunWithStatus(ctx, cfg, id, wintunDLL, hub.setMesh)
}
