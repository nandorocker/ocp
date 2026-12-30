package ocp

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nando/ocp/internal/config"
)

// openCodeSetup selects model maps without changing the resolved source.
func openCodeSetup(source string, p config.Setup) (config.Setup, error) {
	p.Config = cloneMap(p.Config)
	selectModel := func(values map[string]any, label string) error {
		if value, ok := values["model"]; ok {
			if models, mapped := value.(map[string]any); mapped && models["opencode"] == nil && !strings.HasPrefix(label, "agents.") {
				// A model meant for other harnesses leaves OpenCode's own alone.
				if err := config.ValidateModel(value); err != nil {
					return fmt.Errorf("%s.model: %w", label, err)
				}
				delete(values, "model")
				return nil
			}
			model, err := config.ResolveModel(value, "opencode")
			if err != nil {
				return fmt.Errorf("%s.model: %w", label, err)
			}
			values["model"] = model
		}
		return nil
	}
	if err := selectModel(p.Config, "config"); err != nil {
		return p, err
	}
	if native, ok := p.Config["agent"].(map[string]any); ok {
		for _, name := range sortedKeys(native) {
			if a, ok := native[name].(map[string]any); ok {
				assignment := p.Agents[name]
				if _, assigned := assignment.Config["model"]; assigned {
					delete(a, "model")
				} else if assignment.File != "" {
					data, err := readSource(source, assignment.File, false)
					if err != nil {
						return p, err
					}
					front, _, err := nativeFrontmatter(data)
					if err != nil {
						return p, err
					}
					if _, declared := front["model"]; declared {
						delete(a, "model")
					}
				}
				if err := selectModel(a, "config.agent."+name); err != nil {
					return p, err
				}
			}
		}
	}
	agents := make(map[string]config.Agent, len(p.Agents))
	for _, name := range sortedKeys(p.Agents) {
		a := p.Agents[name]
		a.Config = cloneMap(a.Config)
		if err := selectModel(a.Config, "agents."+name); err != nil {
			return p, err
		}
		agents[name] = a
	}
	p.Agents = agents
	return p, nil
}

// ValidateOpenCode also checks effective source-frontmatter assignments.
func ValidateOpenCode(source string, p config.Setup) error {
	selected, err := openCodeSetup(source, p)
	if err != nil {
		return err
	}
	for _, name := range sortedKeys(selected.Agents) {
		a := selected.Agents[name]
		if a.File == "" {
			continue
		}
		data, err := readSource(source, a.File, false)
		if err != nil {
			return err
		}
		front, _, err := nativeFrontmatter(data)
		if err != nil {
			return err
		}
		if value, ok := front["model"]; ok {
			if err := config.ValidateModel(value); err != nil {
				return fmt.Errorf("agent %s model: %w", name, err)
			}
		}
		if modelFromConfig(a.Config) != "" {
			continue
		}
		if value, ok := front["model"]; ok {
			if _, err := config.ResolveModel(value, "opencode"); err != nil {
				return fmt.Errorf("agent %s model: %w", name, err)
			}
		}
	}
	return nil
}

// OpenCodeInstallPlan stages a complete release without activating it.
type OpenCodeInstallPlan struct {
	paths Paths
	state State
	temp  string
	// Unchanged means the installed release already holds the same content.
	Unchanged bool
}

func (plan *OpenCodeInstallPlan) Close() { _ = os.RemoveAll(plan.temp) }

// PrepareOpenCodeInstall uses the existing renderer, validating assets and drift
// before any selected harness is activated.
func PrepareOpenCodeInstall(p Paths, source string, setup config.Setup, provider SkillProvider, state State, force bool) (*OpenCodeInstallPlan, error) {
	if err := ValidateOpenCode(source, setup); err != nil {
		return nil, err
	}
	if !force {
		var paths []string
		var err error
		if target := managedTarget(p, p.OpenCode); target != "" {
			if resolved, e := filepath.EvalSymlinks(target); e == nil {
				paths, err = driftRoot(filepath.Dir(resolved))
			} else {
				return nil, e
			}
		}
		if err != nil {
			return nil, err
		} else if len(paths) > 0 {
			return nil, &DriftError{Paths: paths}
		}
	}
	tmp, err := os.MkdirTemp("", "ocp-preflight-")
	if err != nil {
		return nil, err
	}
	if _, err := renderSetup(filepath.Join(tmp, setupDir), source, setup, provider, state.Machine); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	// Without force the installed files match their manifest, checked above.
	rendered, err := os.ReadFile(filepath.Join(tmp, setupDir, manifestName))
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	installed, err := os.ReadFile(filepath.Join(p.OpenCode, manifestName))
	unchanged := err == nil && !force && managedTarget(p, p.OpenCode) != "" && bytes.Equal(rendered, installed)
	return &OpenCodeInstallPlan{paths: p, state: state, temp: tmp, Unchanged: unchanged}, nil
}

// ApplyOpenCodeInstall pins activation to the immutable release, so updates of
// other targets cannot change a skipped OpenCode configuration indirectly.
func ApplyOpenCodeInstall(plan *OpenCodeInstallPlan) error {
	p := plan.paths
	if err := os.MkdirAll(p.Releases, 0o700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(p.Releases, ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := copyTree(stage, plan.temp); err != nil {
		return err
	}
	if err := keepOwnFiles(p, filepath.Join(stage, setupDir)); err != nil {
		return err
	}
	release := filepath.Join(p.Releases, fmt.Sprintf("%d", time.Now().UnixNano()))
	if err := os.Rename(stage, release); err != nil {
		return err
	}
	if err := replaceSymlink(p.Current, release); err != nil {
		return err
	}
	if err := TakeOver(p, plan.state); err != nil {
		return err
	}
	return replaceSymlink(p.OpenCode, filepath.Join(release, setupDir))
}

// pinnedDir returns the directory inside a release that target names, or "".
func pinnedDir(p Paths, target string) string {
	rel, err := filepath.Rel(p.Releases, target)
	if err != nil || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 || parts[0] == "." || parts[0] == ".." || parts[1] == "" {
		return ""
	}
	return parts[1]
}
