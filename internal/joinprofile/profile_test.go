package joinprofile

import (
	"strings"
	"testing"

	"ltmesh/internal/identity"
)

func testProfile(t *testing.T) Profile {
	t.Helper()
	controlID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	relayID, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return Profile{
		V: Version, Network: "net-a",
		Control: "198.51.100.10:7780", ControlKey: controlID.PublicKeyHex(),
		Relay: "198.51.100.10:7779", RelayKey: relayID.PublicKeyHex(),
		ForceRelay: false, Invite: strings.Repeat("a", 43), Name: "phone",
	}
}

func TestProfileLinkRoundTrip(t *testing.T) {
	profile := testProfile(t)
	profile.ForceRelay = true
	link, err := profile.Link()
	if err != nil {
		t.Fatalf("Link: %v", err)
	}
	if !strings.HasPrefix(link, LinkPrefix) {
		t.Fatalf("link prefix: %s", link)
	}
	parsed, err := ParseLink(link)
	if err != nil {
		t.Fatalf("ParseLink: %v", err)
	}
	if parsed.Control != profile.Control || parsed.RelayKey != profile.RelayKey ||
		parsed.Invite != profile.Invite || parsed.Name != profile.Name || parsed.Network != "net-a" || !parsed.ForceRelay {
		t.Fatalf("round trip mismatch: %+v", parsed)
	}
	// Bare base64url paste is accepted as a convenience.
	encoded := strings.TrimPrefix(link, LinkPrefix)
	if _, err := ParseLink(encoded); err != nil {
		t.Fatalf("bare profile parse: %v", err)
	}
}

func TestProfileValidationRejectsUnsafeOrIncomplete(t *testing.T) {
	base := testProfile(t)
	cases := []struct {
		name string
		edit func(*Profile)
	}{
		{"loopback control", func(p *Profile) { p.Control = "127.0.0.1:7780" }},
		{"localhost relay", func(p *Profile) { p.Relay = "localhost:7779" }},
		{"missing transport", func(p *Profile) { p.Relay = ""; p.RelayKey = "" }},
		{"half relay", func(p *Profile) { p.RelayKey = "" }},
		{"bad version", func(p *Profile) { p.V = 2 }},
		{"missing invite", func(p *Profile) { p.Invite = "" }},
		{"bad key", func(p *Profile) { p.ControlKey = "not-a-key" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			profile := base
			tc.edit(&profile)
			if err := profile.Validate(); err == nil {
				t.Fatal("unsafe/incomplete profile accepted")
			}
		})
	}
}
