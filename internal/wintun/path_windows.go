//go:build windows

package wintun

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// DefaultDLLName is the file name of the user-supplied Wintun library.
const DefaultDLLName = "wintun.dll"

// ResolveDLLPath resolves the Wintun DLL path. An explicit path must point to
// an existing file. Otherwise the directory of the running executable is
// searched first, followed by the Windows system directory.
func ResolveDLLPath(explicit string) (string, error) {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	systemDir, _ := windows.GetSystemDirectory()
	return resolveDLLPath(explicit, exeDir, systemDir)
}

// resolveDLLPath implements ResolveDLLPath with explicit search directories so
// it can be tested without loading a real DLL.
func resolveDLLPath(explicit, exeDir, systemDir string) (string, error) {
	if explicit != "" {
		info, err := os.Stat(explicit)
		if err != nil {
			return "", fmt.Errorf("wintun.dll path %q is not accessible: %w (use --wintun-dll or place %s next to ltmeshd.exe)", explicit, err, DefaultDLLName)
		}
		if info.IsDir() {
			return "", fmt.Errorf("wintun.dll path %q is a directory, expected the DLL file", explicit)
		}
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("resolve wintun.dll path %q: %w", explicit, err)
		}
		return abs, nil
	}

	var searched []string
	for _, dir := range []string{exeDir, systemDir} {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, DefaultDLLName)
		searched = append(searched, candidate)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			abs, err := filepath.Abs(candidate)
			if err != nil {
				return "", fmt.Errorf("resolve wintun.dll path %q: %w", candidate, err)
			}
			return abs, nil
		}
	}
	return "", fmt.Errorf("wintun.dll not found (searched %s); place the official wintun.dll next to ltmeshd.exe, install it in %%SystemRoot%%\\System32, or pass --wintun-dll", strings.Join(searched, ", "))
}
