package ocp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Activity is how the last sync or apply on this machine went.
type Activity struct {
	Time  time.Time `json:"time"`
	Error string    `json:"error,omitempty"`
	// Applied is the source commit the harnesses last received, and Version
	// the OCP build that installed it.
	Applied   string    `json:"applied,omitempty"`
	AppliedAt time.Time `json:"applied_at"`
	Version   string    `json:"version,omitempty"`
	// Warnings is what the harnesses could not take when it was applied.
	Warnings []string `json:"warnings,omitempty"`
	// Answered is the sync requests the last sync took care of.
	Answered []string `json:"answered,omitempty"`
	// Failures counts failed automatic runs in a row. Told is the problem
	// the user was last told about, so it is reported once.
	Failures int    `json:"failures,omitempty"`
	Told     string `json:"told,omitempty"`
}

// Auto is this machine's automatic sync. It is machine-local on purpose:
// syncing a source must not switch it on elsewhere.
type Auto struct {
	Every string `json:"every"`
	// Notify is a shell command that receives a message on standard input.
	Notify string `json:"notify,omitempty"`
}

func activityFile(p Paths) string { return filepath.Join(filepath.Dir(p.StateFile), "activity.json") }
func autoFile(p Paths) string     { return filepath.Join(filepath.Dir(p.StateFile), "auto.json") }

// LoadActivity returns the last activity; a missing or damaged record is empty,
// because it only informs.
func LoadActivity(p Paths) Activity {
	var a Activity
	if b, err := os.ReadFile(activityFile(p)); err == nil {
		if json.Unmarshal(b, &a) != nil {
			return Activity{}
		}
	}
	return a
}

func SaveActivity(p Paths, a Activity) error { return saveJSON(activityFile(p), a) }

// LoadAuto returns nil when automatic sync is off.
func LoadAuto(p Paths) (*Auto, error) {
	b, err := os.ReadFile(autoFile(p))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a Auto
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// SaveAuto stores the settings, or removes them when a is nil.
func SaveAuto(p Paths, a *Auto) error {
	if a == nil {
		if err := os.Remove(autoFile(p)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return saveJSON(autoFile(p), a)
}

func saveJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return atomicFile(path, append(b, '\n'), 0o600)
}

// WriteFile replaces a file atomically, creating its directory.
func WriteFile(path string, data []byte, mode os.FileMode) error { return atomicFile(path, data, mode) }

// Executable is the installed ocp binary, for programs that call it back.
func Executable() (string, error) { return ocpExecutable() }
