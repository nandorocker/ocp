package ocp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TakeOver preserves an existing OpenCode configuration and installs the managed link.
// state.Source must be the canonical, absolute OCP source location.
func TakeOver(p Paths, state State) error {
	if err := currentExists(p); err != nil {
		return err
	}
	if state.Version == 0 {
		state.Version = 1
	}
	if state.Source == "" || !filepath.IsAbs(state.Source) {
		return errors.New("takeover state requires an absolute source")
	}
	if info, err := os.Lstat(p.OpenCode); err == nil {
		if managedTarget(p, p.OpenCode) != "" { // A resumed setup or a normal update.
			if err := Activate(p); err != nil {
				return err
			}
			return SaveState(p, state)
		}
		_ = info
		preserved := sibling(p.OpenCode, "preserved")
		if err := os.Rename(p.OpenCode, preserved); err != nil {
			return fmt.Errorf("preserve existing OpenCode configuration: %w", err)
		}
		state.PreservedOriginal = preserved
		// Persist this before creating the link so a retry can safely finish setup.
		if err := SaveState(p, state); err != nil {
			if rollbackErr := os.Rename(preserved, p.OpenCode); rollbackErr != nil {
				return fmt.Errorf("save takeover state: %v; restore original configuration: %w", err, rollbackErr)
			}
			return fmt.Errorf("save takeover state: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if state.PreservedOriginal != "" { // State was committed before a failed link creation.
		if _, err := os.Lstat(state.PreservedOriginal); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := replaceSymlink(p.OpenCode, currentDir(p)); err != nil {
		return err
	}
	return SaveState(p, state)
}

// Activate atomically points an existing OCP-managed OpenCode link at the
// current release. A link to a profile of an older OCP moves over the same way.
func Activate(p Paths) error {
	if err := currentExists(p); err != nil {
		return err
	}
	if !OpenCodeInstalled(p) {
		return errors.New("OpenCode configuration is not managed by OCP")
	}
	return replaceSymlink(p.OpenCode, currentDir(p))
}

// OpenCodeInstalled reports whether OpenCode runs the setup OCP rendered.
func OpenCodeInstalled(p Paths) bool { return managedTarget(p, p.OpenCode) != "" }

// Reset detaches OCP and restores the preserved original. It returns the remaining
// canonical source location for caller reporting.
func Reset(p Paths, force bool) (string, error) {
	state, err := LoadState(p)
	if err != nil {
		return "", err
	}
	if state == nil {
		return "", errors.New("OCP is not set up")
	}
	if managedTarget(p, p.OpenCode) == "" {
		if _, err := os.Lstat(p.OpenCode); err == nil {
			if state.PreservedOriginal == "" {
				if err := os.Remove(p.StateFile); err != nil && !errors.Is(err, os.ErrNotExist) {
					return "", err
				}
				return state.Source, nil
			}
			if !force {
				return "", errors.New("refusing to replace user-owned OpenCode configuration")
			}
			if err := os.Rename(p.OpenCode, sibling(p.OpenCode, "replacement")); err != nil {
				return "", err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	} else if err := os.Remove(p.OpenCode); err != nil {
		return "", err
	}
	if state.PreservedOriginal != "" {
		if _, err := os.Lstat(state.PreservedOriginal); err == nil {
			if _, err := os.Lstat(p.OpenCode); err == nil {
				return "", errors.New("OpenCode path unexpectedly exists")
			}
			if err := os.Rename(state.PreservedOriginal, p.OpenCode); err != nil {
				return "", err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if err := os.Remove(p.StateFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return state.Source, nil
}

// setupDir is the directory of a release that holds the rendered setup. The
// name dates from when a release held one directory per profile; keeping it
// lets older installations update in place.
const setupDir = "default"

func currentDir(p Paths) string { return filepath.Join(p.Current, setupDir) }

func currentExists(p Paths) error {
	info, err := os.Stat(currentDir(p))
	if err != nil {
		return fmt.Errorf("rendered setup: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("rendered setup %s is not a directory", currentDir(p))
	}
	return nil
}
func managedTarget(p Paths, link string) string {
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	target, err := os.Readlink(link)
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Clean(filepath.Join(filepath.Dir(link), target))
	}
	if pinnedDir(p, target) != "" {
		return target
	}
	rel, err := filepath.Rel(p.Current, target)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
		return ""
	}
	return target
}
func sibling(path, kind string) string {
	return fmt.Sprintf("%s.ocp-%s-%d", path, kind, time.Now().UnixNano())
}
