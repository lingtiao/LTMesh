//go:build android || (linux && androidtest)

package androidbridge

import (
	"encoding/json"
	"strings"
	"testing"

	"ltmesh/internal/joinprofile"
)

func TestParseJoinLink(t *testing.T) {
	profile := joinprofile.Profile{
		V: 1, Network: "lab", Invite: "fixture",
		Control: "192.0.2.10:7780", ControlKey: strings.Repeat("a", 64),
		Relay: "192.0.2.10:7779", RelayKey: strings.Repeat("b", 64),
	}
	link, err := profile.Link()
	if err != nil {
		t.Fatal(err)
	}
	data, err := ParseJoinLink(link)
	var got joinprofile.Profile
	if err != nil || json.Unmarshal([]byte(data), &got) != nil || got != profile {
		t.Fatal("join profile did not round trip")
	}
	for _, bad := range []string{"ltmesh://join?profile=fixture%", link + strings.Repeat("a", joinprofile.MaxLinkLen)} {
		if result, err := ParseJoinLink(bad); result != "" || err == nil || err.Error() != "invalid join link" {
			t.Fatal("invalid link must not return data or echo input")
		}
	}
}
