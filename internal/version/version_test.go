package version

import (
	"os"
	"strings"
	"testing"
)

func TestVersionMatchesRootFile(t *testing.T) {
	data, err := os.ReadFile("../../VERSION")
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("VERSION file is not adjacent to this test binary's working directory")
		}
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(data)); got != Version {
		t.Fatalf("VERSION file %q does not match internal/version.Version %q", got, Version)
	}
}
