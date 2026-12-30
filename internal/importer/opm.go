// Package importer adds support for importing from OPM profile directories.
package importer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const opmConfigDir = ".config/opm/profiles"

// DefaultOPMProfileDir returns the default OPM profiles directory.
func DefaultOPMProfileDir() string {
	home := os.Getenv("HOME")
	if home == "" {
		return ""
	}
	return filepath.Join(home, opmConfigDir)
}

// HasOPMProfiles reports whether the default OPM profiles directory exists and contains profiles.
func HasOPMProfiles() bool {
	dir := DefaultOPMProfileDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		opcJSON := filepath.Join(dir, e.Name(), "opencode.json")
		if _, err := os.Stat(opcJSON); err == nil {
			return true
		}
	}
	return false
}

// ListOPMProfiles returns a sorted list of available OPM profile names.
func ListOPMProfiles(profileDir string) ([]string, error) {
	entries, err := os.ReadDir(profileDir)
	if err != nil {
		return nil, err
	}
	var profiles []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		opcJSON := filepath.Join(profileDir, e.Name(), "opencode.json")
		if _, err := os.Stat(opcJSON); err == nil {
			profiles = append(profiles, e.Name())
		}
	}
	slices.Sort(profiles)
	return profiles, nil
}

func agentDir(root string) string {
	for _, d := range []string{"agent", "agents"} {
		if info, err := os.Stat(filepath.Join(root, d)); err == nil && info.IsDir() {
			return d
		}
	}
	return ""
}

func validImportName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml")
}
