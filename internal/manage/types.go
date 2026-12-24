// Package manage implements ltmesh's loopback-only management API, embedded
// web UI, configuration lifecycle, and service/log helpers.
package manage

import (
	"encoding/json"
	"time"

	"ltmesh/internal/config"
)

// CoreStatus is the runtime snapshot reported by the managed core.
type CoreStatus struct {
	Mode             string           `json:"mode"`
	Name             string           `json:"name"`
	PublicKey        string           `json:"public_key"`
	VirtualIP        string           `json:"virtual_ip,omitempty"`
	ControlConnected bool             `json:"control_connected"`
	Lease            *LeaseStatus     `json:"lease,omitempty"`
	Peers            []PeerStatus     `json:"peers,omitempty"`
	Services         []ServiceStatus  `json:"services,omitempty"`
	LANRoutes        []LANRouteStatus `json:"lan_routes,omitempty"`
	UnknownDrops     uint64           `json:"unknown_drops"`
}

// LeaseStatus describes the current control-plane lease.
type LeaseStatus struct {
	Network          string         `json:"network"`
	VirtualIP        string         `json:"virtual_ip"`
	TTLSeconds       int64          `json:"ttl_seconds"`
	RemainingSeconds int64          `json:"remaining_seconds"`
	ExpiresAt        time.Time      `json:"expires_at"`
	Members          []MemberStatus `json:"members,omitempty"`
}

// MemberStatus is one control-plane member.
type MemberStatus struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	VirtualIP string `json:"virtual_ip"`
}

// PeerStatus is one configured overlay peer and its traffic state.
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

// ServiceStatus is one locally published service.
type ServiceStatus struct {
	Name         string   `json:"name"`
	Protocol     string   `json:"protocol"`
	Port         int      `json:"port"`
	AllowedPeers []string `json:"allowed_peers,omitempty"`
}

// LANRouteStatus is one locally published LAN subnet.
type LANRouteStatus struct {
	Name         string   `json:"name"`
	CIDR         string   `json:"cidr"`
	AllowedPeers []string `json:"allowed_peers,omitempty"`
	Masquerade   bool     `json:"masquerade"`
}

// IdentityView exposes only the identity path and public key.
type IdentityView struct {
	Path      string `json:"path"`
	PublicKey string `json:"public_key"`
}

// NodeView is the node summary displayed by the status page.
type NodeView struct {
	Name         string `json:"name"`
	PublicKey    string `json:"public_key"`
	VirtualIP    string `json:"virtual_ip,omitempty"`
	Mode         string `json:"mode,omitempty"`
	ConfigPath   string `json:"config_path"`
	ConfigExists bool   `json:"config_exists"`
	ConfigError  string `json:"config_error,omitempty"`
}

// CoreView describes the managed core process/gohort state.
type CoreView struct {
	Running      bool      `json:"running"`
	StartedAt    time.Time `json:"started_at,omitempty"`
	LastAction   string    `json:"last_action,omitempty"`
	LastActionAt time.Time `json:"last_action_at,omitempty"`
	LastError    string    `json:"last_error,omitempty"`
}

// ControlView describes control-plane connectivity and lease state.
type ControlView struct {
	Enabled   bool         `json:"enabled"`
	Connected bool         `json:"connected"`
	Network   string       `json:"network,omitempty"`
	Lease     *LeaseStatus `json:"lease,omitempty"`
}

// Status is the complete read-only management status document.
type Status struct {
	Version      string           `json:"version"`
	Identity     IdentityView     `json:"identity"`
	Node         NodeView         `json:"node"`
	Core         CoreView         `json:"core"`
	Control      ControlView      `json:"control"`
	Peers        []PeerStatus     `json:"peers"`
	Services     []ServiceStatus  `json:"services"`
	LANRoutes    []LANRouteStatus `json:"lan_routes"`
	UnknownDrops uint64           `json:"unknown_drops"`
}

// ConfigView is the safe view of the node configuration file. The file
// contains no private keys; identity material is never read or returned here.
type ConfigView struct {
	Path            string          `json:"path"`
	Exists          bool            `json:"exists"`
	Valid           bool            `json:"valid"`
	Error           string          `json:"error,omitempty"`
	Config          json.RawMessage `json:"config,omitempty"`
	BackupPath      string          `json:"backup_path,omitempty"`
	BackupExists    bool            `json:"backup_exists"`
	RestartRequired bool            `json:"restart_required,omitempty"`
}

// Settings are management-only settings stored outside the node config so the
// strict node config schema remains unchanged.
type Settings struct {
	WintunDLL string `json:"wintun_dll,omitempty"`
}

// SettingsView is returned by GET /api/settings.
type SettingsView struct {
	WintunDLL       string `json:"wintun_dll"`
	RestartRequired bool   `json:"restart_required,omitempty"`
}

// ActionResponse is returned by core lifecycle endpoints.
type ActionResponse struct {
	OK     bool   `json:"ok"`
	Action string `json:"action"`
	Error  string `json:"error,omitempty"`
}

// LogEntry is one redacted log line.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

// LogView is returned by GET /api/logs.
type LogView struct {
	Entries []LogEntry `json:"entries"`
	Limit   int        `json:"limit"`
	Level   string     `json:"level,omitempty"`
}

// configFromStatus builds a status-only config summary.
func configPeerStatuses(cfg *config.Config) []PeerStatus {
	if cfg == nil {
		return []PeerStatus{}
	}
	peer := make([]PeerStatus, 0, len(cfg.Peers))
	for _, p := range cfg.Peers {
		peer = append(peer, PeerStatus{
			Name:         p.Name,
			PublicKey:    p.PublicKey,
			VirtualIP:    p.VirtualIP,
			LANRoutes:    append([]string(nil), p.LANRoutes...),
			RelayAllowed: cfg.EffectivePeerRelay(p),
			ForceRelay:   cfg.EffectivePeerForceRelay(p),
		})
	}
	return peer
}

func configServiceStatuses(cfg *config.Config) []ServiceStatus {
	if cfg == nil {
		return []ServiceStatus{}
	}
	out := make([]ServiceStatus, 0, len(cfg.Services))
	for _, s := range cfg.Services {
		out = append(out, ServiceStatus{
			Name: s.Name, Protocol: s.Protocol, Port: s.Port,
			AllowedPeers: append([]string(nil), s.AllowedPeers...),
		})
	}
	return out
}

func configLANRouteStatuses(cfg *config.Config) []LANRouteStatus {
	if cfg == nil {
		return []LANRouteStatus{}
	}
	out := make([]LANRouteStatus, 0, len(cfg.LANRoutes))
	for _, r := range cfg.LANRoutes {
		out = append(out, LANRouteStatus{
			Name: r.Name, CIDR: r.CIDR,
			AllowedPeers: append([]string(nil), r.AllowedPeers...),
			Masquerade:   r.Masquerade,
		})
	}
	return out
}
