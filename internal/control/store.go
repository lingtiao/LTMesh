package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

const stateVersion = 1

type stateFile struct {
	Version  int                     `json:"version"`
	Networks map[string]stateNetwork `json:"networks"`
}

type stateNetwork struct {
	Leases   map[string]stateLease     `json:"leases"`
	Services map[string][]stateService `json:"services,omitempty"`
	Gateways map[string]stateGateway   `json:"gateways,omitempty"`
	Members  map[string]stateMember    `json:"members,omitempty"`
	Revoked  []string                  `json:"revoked,omitempty"`
	Invites  map[string]stateInvite    `json:"invites,omitempty"`
}

type stateMember struct {
	Name    string `json:"name"`
	FixedIP string `json:"fixed_ip,omitempty"`
}

type stateInviteUse struct {
	PublicKey string `json:"public_key"`
	UsedAt    int64  `json:"used_at"`
}

type stateInvite struct {
	ID        string           `json:"id"`
	Hash      string           `json:"hash"`
	Name      string           `json:"name,omitempty"`
	ExpiresAt int64            `json:"expires_at"`
	MaxUses   int              `json:"max_uses"`
	Uses      int              `json:"uses"`
	Revoked   bool             `json:"revoked,omitempty"`
	UsedBy    []stateInviteUse `json:"used_by,omitempty"`
	CreatedAt int64            `json:"created_at"`
}

type stateLease struct {
	Name      string `json:"name"`
	VirtualIP string `json:"virtual_ip"`
	ExpiresAt int64  `json:"expires_at"`
}

type stateService struct {
	Name         string   `json:"name"`
	Protocol     string   `json:"protocol"`
	Port         int      `json:"port"`
	AllowedPeers []string `json:"allowed_peers,omitempty"`
}

type stateGateway struct {
	LANInterface string       `json:"lan_interface"`
	Routes       []stateRoute `json:"routes"`
}

type stateRoute struct {
	Name         string   `json:"name"`
	CIDR         string   `json:"cidr"`
	AllowedPeers []string `json:"allowed_peers,omitempty"`
	Masquerade   bool     `json:"masquerade,omitempty"`
}

func newStateFile() *stateFile {
	return &stateFile{Version: stateVersion, Networks: make(map[string]stateNetwork)}
}

func loadState(path string) (*stateFile, error) {
	if path == "" {
		return nil, errors.New("control state path is required")
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newStateFile(), nil
		}
		return nil, fmt.Errorf("open control state %q: %w", path, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxStateBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read control state %q: %w", path, err)
	}
	if len(data) > maxStateBytes {
		return nil, fmt.Errorf("control state %q exceeds %d bytes", path, maxStateBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var state stateFile
	if err := decoder.Decode(&state); err != nil {
		return nil, fmt.Errorf("decode control state %q: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("decode control state %q: trailing JSON value", path)
		}
		return nil, fmt.Errorf("decode control state %q: %w", path, err)
	}
	if state.Version != stateVersion {
		return nil, fmt.Errorf("unsupported control state version %d", state.Version)
	}
	if state.Networks == nil {
		state.Networks = make(map[string]stateNetwork)
	}
	for id, network := range state.Networks {
		if network.Leases == nil {
			network.Leases = make(map[string]stateLease)
		}
		if network.Services == nil {
			network.Services = make(map[string][]stateService)
		}
		if network.Gateways == nil {
			network.Gateways = make(map[string]stateGateway)
		}
		if network.Members == nil {
			network.Members = make(map[string]stateMember)
		}
		if network.Invites == nil {
			network.Invites = make(map[string]stateInvite)
		}
		state.Networks[id] = network
	}
	return &state, nil
}

// saveState atomically replaces path with a 0600 state file containing no
// private keys or session keys.
func saveState(path string, state *stateFile) error {
	if path == "" {
		return errors.New("control state path is required")
	}
	if state == nil {
		state = newStateFile()
	}
	state.Version = stateVersion
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode control state: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create control state directory: %w", err)
	}
	temp, err := os.CreateTemp(dir, ".ltmesh-control-state-*")
	if err != nil {
		return fmt.Errorf("create temporary control state: %w", err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if err := temp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("set control state permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write control state: %w", err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync control state: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("close control state: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return fmt.Errorf("replace control state: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	return nil
}

func (s *stateFile) sortedNetworkIDs() []string {
	ids := make([]string, 0, len(s.Networks))
	for id := range s.Networks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
