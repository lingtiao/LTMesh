// Package joinprofile defines the versioned one-click join profile and its
// ltmesh:// deep link. It contains only public control/relay/rendezvous data
// and an invite token; it never contains private keys.
package joinprofile

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"

	"ltmesh/internal/config"
	"ltmesh/internal/identity"
)

const (
	Version    = 1
	LinkPrefix = "ltmesh://join?profile="
	MaxLinkLen = 4096
	MaxInvite  = 256
)

// Profile is the minimal client onboarding profile.
type Profile struct {
	V          int    `json:"v"`
	Network    string `json:"network"`
	Control    string `json:"control"`
	ControlKey string `json:"control_key"`
	Rendezvous string `json:"rendezvous,omitempty"`
	ServerKey  string `json:"server_key,omitempty"`
	Relay      string `json:"relay,omitempty"`
	RelayKey   string `json:"relay_key,omitempty"`
	ForceRelay bool   `json:"force_relay,omitempty"`
	Invite     string `json:"invite"`
	Name       string `json:"name,omitempty"`
}

func validateAddress(field, value string, required bool) error {
	value = strings.TrimSpace(value)
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", field)
		}
		return nil
	}
	host, portText, err := net.SplitHostPort(value)
	if err != nil {
		return fmt.Errorf("%s must be host:port: %w", field, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("%s has invalid port", field)
	}
	if host == "" {
		return fmt.Errorf("%s host is required", field)
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return fmt.Errorf("%s must not use a loopback or unspecified address", field)
	}
	if strings.EqualFold(host, "localhost") {
		return fmt.Errorf("%s must not use localhost", field)
	}
	return nil
}

func validateKey(field, value string, required bool) error {
	value = strings.TrimSpace(value)
	if value == "" {
		if required {
			return fmt.Errorf("%s is required", field)
		}
		return nil
	}
	if _, err := identity.ParsePublicKey(value); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

// Validate strictly validates a join profile. At least one of relay or
// rendezvous is required for a connectable client profile.
func (p *Profile) Validate() error {
	if p == nil {
		return errors.New("join profile is nil")
	}
	if p.V != Version {
		return fmt.Errorf("unsupported join profile version %d", p.V)
	}
	if err := config.ValidateNetworkID(p.Network); err != nil {
		return fmt.Errorf("network: %w", err)
	}
	if err := validateAddress("control", p.Control, true); err != nil {
		return err
	}
	if err := validateKey("control_key", p.ControlKey, true); err != nil {
		return err
	}
	if err := validateAddress("rendezvous", p.Rendezvous, false); err != nil {
		return err
	}
	if err := validateKey("server_key", p.ServerKey, false); err != nil {
		return err
	}
	if err := validateAddress("relay", p.Relay, false); err != nil {
		return err
	}
	if err := validateKey("relay_key", p.RelayKey, false); err != nil {
		return err
	}
	if p.Rendezvous == "" && p.ServerKey != "" {
		return errors.New("server_key requires rendezvous")
	}
	if p.Rendezvous != "" && p.ServerKey == "" {
		return errors.New("rendezvous requires server_key")
	}
	if p.Relay == "" && p.RelayKey != "" {
		return errors.New("relay_key requires relay")
	}
	if p.Relay != "" && p.RelayKey == "" {
		return errors.New("relay requires relay_key")
	}
	if p.Rendezvous == "" && p.Relay == "" {
		return errors.New("join profile requires relay or rendezvous")
	}
	if strings.TrimSpace(p.Invite) == "" {
		return errors.New("invite is required")
	}
	if len(p.Invite) > MaxInvite {
		return fmt.Errorf("invite is too long (maximum %d bytes)", MaxInvite)
	}
	if strings.TrimSpace(p.Name) != "" {
		if err := config.ValidateName("name", p.Name); err != nil {
			return err
		}
	}
	return nil
}

// Link encodes the validated profile as a ltmesh:// deep link.
func (p *Profile) Link() (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("encode join profile: %w", err)
	}
	link := LinkPrefix + base64.RawURLEncoding.EncodeToString(data)
	if len(link) > MaxLinkLen {
		return "", fmt.Errorf("join link is %d bytes; maximum is %d", len(link), MaxLinkLen)
	}
	return link, nil
}

// ParseLink decodes and validates a ltmesh://join?profile=... link (or a bare
// base64url profile for paste/import compatibility).
func ParseLink(link string) (*Profile, error) {
	link = strings.TrimSpace(link)
	if len(link) > MaxLinkLen {
		return nil, fmt.Errorf("join link is too long (maximum %d bytes)", MaxLinkLen)
	}
	encoded := ""
	if strings.HasPrefix(link, "ltmesh://join?") {
		parsed, err := url.Parse(link)
		if err != nil {
			return nil, fmt.Errorf("parse join link: %w", err)
		}
		if parsed.Scheme != "ltmesh" || parsed.Host != "join" {
			return nil, errors.New("not a ltmesh join link")
		}
		encoded = parsed.Query().Get("profile")
	} else if strings.HasPrefix(link, "ltmesh://") {
		return nil, errors.New("unsupported ltmesh link target")
	} else {
		encoded = link
	}
	if encoded == "" {
		return nil, errors.New("join link profile is empty")
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode join profile: %w", err)
	}
	if len(data) > MaxLinkLen {
		return nil, errors.New("join profile is too large")
	}
	var profile Profile
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&profile); err != nil {
		return nil, fmt.Errorf("decode join profile: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("join profile has trailing data")
		}
		return nil, fmt.Errorf("decode join profile: %w", err)
	}
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	return &profile, nil
}
