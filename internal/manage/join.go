package manage

import (
	"encoding/json"
	"fmt"

	"ltmesh/internal/config"
	"ltmesh/internal/joinprofile"
)

// JoinInvite parses a P5 join deep link, saves the resulting control-mode
// configuration (including its invite token) and starts/restarts the node
// core. The node's identity is unchanged.
func (m *Manager) JoinInvite(link string) (ConfigView, error) {
	profile, err := joinprofile.ParseLink(link)
	if err != nil {
		return ConfigView{Path: m.configPath}, err
	}
	name := profile.Name
	if name == "" {
		name = "node-" + m.identity.PublicKeyHex()[:6]
	}
	cfg := config.Config{
		Name:       name,
		Control:    profile.Control,
		ControlKey: profile.ControlKey,
		Network:    profile.Network,
		Invite:     profile.Invite,
		Rendezvous: profile.Rendezvous,
		ServerKey:  profile.ServerKey,
		Relay:      profile.Relay,
		RelayKey:   profile.RelayKey,
		ForceRelay: profile.Relay != "",
	}
	data, err := json.MarshalIndent(&cfg, "", "  ")
	if err != nil {
		return ConfigView{Path: m.configPath}, fmt.Errorf("encode join config: %w", err)
	}
	wasRunning := m.Status().Core.Running
	view, err := m.SaveConfig(data)
	if err != nil {
		return view, err
	}
	if wasRunning {
		if err := m.StopCore(); err != nil {
			return view, fmt.Errorf("config saved; stop core: %w", err)
		}
	}
	if err := m.StartCore(); err != nil {
		return view, fmt.Errorf("config saved; start core: %w", err)
	}
	view.RestartRequired = false
	return view, nil
}
