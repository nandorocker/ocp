package ocp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nando/ocp/internal/config"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func source(t *testing.T, text string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ocp.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func render(t *testing.T, p Paths, src string, force bool) RenderResult {
	t.Helper()
	r, err := Render(RenderOptions{Paths: p, Source: src, Force: force})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRenderTakeOverAndReset(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nconfig:\n  model: test\n")
	render(t, p, src, false)
	if err := os.MkdirAll(p.OpenCode, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.OpenCode, "old"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := TakeOver(p, State{Source: abs, AutoCommit: true}); err != nil {
		t.Fatal(err)
	}
	if !OpenCodeInstalled(p) {
		t.Fatal("OpenCode does not run OCP's setup")
	}
	if _, err := os.Stat(filepath.Join(p.OpenCode, "opencode.json")); err != nil {
		t.Fatal(err)
	}
	remaining, err := Reset(p, false)
	if err != nil {
		t.Fatal(err)
	}
	if remaining != abs {
		t.Fatalf("remaining = %q, want %q", remaining, abs)
	}
	if _, err := os.Stat(filepath.Join(p.OpenCode, "old")); err != nil {
		t.Fatal(err)
	}
}

func TestRenderMaterializesNativeFiles(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nconfig:\n  plugin: [native]\ninstructions: [guide.md]\nplugins: [added, native]\nagents:\n  helper:\n    file: agents/helper.md\n    config:\n      model: small\nskills: [skills/demo]\n")
	for name, contents := range map[string]string{"guide.md": "be careful", "agents/helper.md": "agent", "skills/demo/SKILL.md": "skill"} {
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	render(t, p, src, false)
	root := filepath.Join(p.Current, "default")
	if b, err := os.ReadFile(filepath.Join(root, "AGENTS.md")); err != nil || string(b) != "be careful\n" {
		t.Fatalf("AGENTS.md = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(root, "agents", "helper.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "demo", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var native map[string]any
	if err := json.Unmarshal(b, &native); err != nil {
		t.Fatal(err)
	}
	if got := native["plugin"].([]any); len(got) != 2 || got[0] != "native" || got[1] != "added" {
		t.Fatalf("plugin = %#v", got)
	}
	if native["agent"].(map[string]any)["helper"].(map[string]any)["model"] != "small" {
		t.Fatalf("agent = %#v", native["agent"])
	}
}

func TestRenderResolvesLocalPluginsAgainstSource(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nconfig:\n  plugin: [./plugins/bridge.ts]\nplugins: [bridge.ts, package@1]\n")
	path := filepath.Join(src, "plugins", "bridge.ts")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("export default () => ({})\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	render(t, p, src, false)
	b, err := os.ReadFile(filepath.Join(p.Current, "default", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var native map[string]any
	if err := json.Unmarshal(b, &native); err != nil {
		t.Fatal(err)
	}
	plugins := native["plugin"].([]any)
	if len(plugins) != 2 || plugins[0] != "file://"+path || plugins[1] != "package@1" {
		t.Fatalf("plugin = %#v", plugins)
	}
}

func TestRenderRejectsLocalPluginOutsideStandardFolder(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nplugins: [../outside.ts]\n")
	if _, err := Render(RenderOptions{Paths: p, Source: src}); err == nil || !strings.Contains(err.Error(), "must be under plugins/") {
		t.Fatalf("escape error = %v", err)
	}
	for _, ref := range []string{"./other.ts", "file:///tmp/other.ts"} {
		if err := os.WriteFile(filepath.Join(src, "ocp.yaml"), []byte("version: 1\nplugins: ["+ref+"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Render(RenderOptions{Paths: p, Source: src}); err == nil || !strings.Contains(err.Error(), "must be under plugins/") {
			t.Fatalf("plugin %q error = %v", ref, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, "plugins"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.ts")
	if err := os.WriteFile(outside, []byte("plugin"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "plugins", "linked.ts")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "ocp.yaml"), []byte("version: 1\nplugins: [./plugins/linked.ts]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(RenderOptions{Paths: p, Source: src}); err == nil || !strings.Contains(err.Error(), "symlinks are not allowed") {
		t.Fatalf("symlink error = %v", err)
	}
}

func TestRenderResolvesNestedSkillWithinStandardFolder(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nskills: [apple/swiftlint]\n")
	path := filepath.Join(src, "skills", "apple", "swiftlint")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	render(t, p, src, false)
	if _, err := os.Stat(filepath.Join(p.Current, "default", "skills", "swiftlint", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestRenderRejectsSkillOutsideStandardFolder(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\n")
	for _, ref := range []string{"./other", "../other", "/tmp/other"} {
		if err := os.WriteFile(filepath.Join(src, "ocp.yaml"), []byte("version: 1\nskills: ["+ref+"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Render(RenderOptions{Paths: p, Source: src}); err == nil || !strings.Contains(err.Error(), "must be under skills/") {
			t.Fatalf("skill %q error = %v", ref, err)
		}
	}
}

func TestRenderMergesNativeAndComposedAgentConfig(t *testing.T) {
	p := testPaths(t)
	src := source(t, `version: 1
config:
  agent:
    helper:
      mode: subagent
      permission:
        edit: ask
agents:
  helper:
    model: provider/model
    config:
      permission:
        edit: allow
`)
	render(t, p, src, false)
	b, err := os.ReadFile(filepath.Join(p.Current, "default", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var native map[string]any
	if err := json.Unmarshal(b, &native); err != nil {
		t.Fatal(err)
	}
	helper := native["agent"].(map[string]any)["helper"].(map[string]any)
	if helper["model"] != "provider/model" || helper["mode"] != "subagent" {
		t.Fatalf("helper = %#v", helper)
	}
	if helper["permission"].(map[string]any)["edit"] != "allow" {
		t.Fatalf("helper permission = %#v", helper["permission"])
	}
}

func TestRenderAgentAssignmentModelOverridesFrontmatterInGeneratedCopy(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nagents:\n  helper:\n    file: agents/helper.md\n    model: setup/model\n    config:\n      mode: subagent\n")
	path := filepath.Join(src, "agents", "helper.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	markdown := "---\nmodel: source/model\ndescription: helper\n---\n\nHelp.\n"
	if err := os.WriteFile(path, []byte(markdown), 0o600); err != nil {
		t.Fatal(err)
	}
	render(t, p, src, false)
	root := filepath.Join(p.Current, "default")
	b, err := os.ReadFile(filepath.Join(root, "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var native map[string]any
	if err := json.Unmarshal(b, &native); err != nil {
		t.Fatal(err)
	}
	helper := native["agent"].(map[string]any)["helper"].(map[string]any)
	if _, exists := helper["model"]; exists {
		t.Fatalf("frontmatter model competed with native config: %#v", helper)
	}
	if got, err := os.ReadFile(filepath.Join(root, "agents", "helper.md")); err != nil || !strings.Contains(string(got), "model: setup/model") || !strings.Contains(string(got), "description: helper") || !strings.Contains(string(got), "Help.") {
		t.Fatalf("agent Markdown = %q, %v", got, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != markdown {
		t.Fatalf("canonical agent Markdown = %q, %v", got, err)
	}
}

func TestRenderAgentModelPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, agent, markdown, want string
	}{
		{"source over setup", "file: agents/helper.md\n", "---\nmodel: source/model\n---\nbody\n", "source/model"},
		{"assignment without source", "file: agents/helper.md\n    model: assignment/model\n", "body\n", "assignment/model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := testPaths(t)
			src := source(t, "version: 1\nconfig:\n  model: setup/model\nagents:\n  helper:\n    "+tc.agent)
			path := filepath.Join(src, "agents", "helper.md")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.markdown), 0600); err != nil {
				t.Fatal(err)
			}
			render(t, p, src, false)
			b, err := os.ReadFile(filepath.Join(p.Current, "default", "opencode.json"))
			if err != nil {
				t.Fatal(err)
			}
			var native map[string]any
			if err := json.Unmarshal(b, &native); err != nil {
				t.Fatal(err)
			}
			if tc.name == "source over setup" {
				if _, exists := native["agent"]; exists {
					t.Fatalf("source model competed with JSON: %#v", native)
				}
				return
			}
			if got := native["agent"].(map[string]any)["helper"].(map[string]any)["model"]; got != tc.want {
				t.Fatalf("model = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRenderRejectsMalformedAgentFrontmatter(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nagents:\n  helper:\n    file: agents/helper.md\n")
	path := filepath.Join(src, "agents", "helper.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nmodel: [broken\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(RenderOptions{Paths: p, Source: src}); err == nil || !strings.Contains(err.Error(), "invalid YAML frontmatter") {
		t.Fatalf("Render error = %v", err)
	}
}

func TestRenderSkillOmitsGitMetadataAndPreservesExecutableBit(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nskills: [skills/demo]\n")
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("skills/demo/SKILL.md", "skill", 0o600)
	write("skills/demo/run.sh", "#!/bin/sh\n", 0o700)
	write("skills/demo/.git/config", "metadata", 0o600)
	render(t, p, src, false)
	root := filepath.Join(p.Current, "default", "skills", "demo")
	if _, err := os.Stat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copied .git metadata: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("executable mode = %v", info.Mode().Perm())
	}
}

func TestRenderFailurePreservesCurrent(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\n")
	render(t, p, src, false)
	before, err := os.Readlink(p.Current)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "ocp.yaml"), []byte("version: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(RenderOptions{Paths: p, Source: src}); err == nil {
		t.Fatal("Render succeeded")
	}
	after, err := os.Readlink(p.Current)
	if err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("current changed from %q to %q", before, after)
	}
}

func TestDriftRefusalAndForce(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\n")
	render(t, p, src, false)
	if err := os.WriteFile(filepath.Join(p.Current, "default", "opencode.json"), []byte("{\"model\":\"changed\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Render(RenderOptions{Paths: p, Source: src})
	var drift *DriftError
	if !errors.As(err, &drift) || len(drift.Paths) != 1 {
		t.Fatalf("error = %#v", err)
	}
	render(t, p, src, true)
}

// An installation made while OCP had profiles may link OpenCode to any profile
// of an old release, through "current" or pinned to the release.
func TestRenderMovesAnOlderProfileInstallationOver(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		p := testPaths(t)
		old := filepath.Join(p.Releases, "1")
		if err := os.MkdirAll(filepath.Join(old, "apple"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(old, "apple", manifestName), []byte(`{"files":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := replaceSymlink(p.Current, old); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(p.Current, "apple")
		if pinned {
			target = filepath.Join(old, "apple")
		}
		if err := replaceSymlink(p.OpenCode, target); err != nil {
			t.Fatal(err)
		}
		if !OpenCodeInstalled(p) {
			t.Fatal("the old installation is not recognized")
		}
		render(t, p, source(t, "version: 1\nconfig:\n  model: new\n"), false)
		b, err := os.ReadFile(filepath.Join(p.OpenCode, "opencode.json"))
		if err != nil || !strings.Contains(string(b), `"new"`) {
			t.Fatalf("pinned=%t: opencode.json = %q, %v", pinned, b, err)
		}
	}
}

func TestResetLeavesExistingUserConfigWhenNoOriginalWasPreserved(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\n")
	render(t, p, src, false)
	abs, _ := filepath.Abs(src)
	if err := TakeOver(p, State{Source: abs}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p.OpenCode); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.OpenCode, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.OpenCode, "user.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Reset(p, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.OpenCode, "user.json")); err != nil {
		t.Fatalf("reset removed user config: %v", err)
	}
}

func TestAcquireLockRejectsConcurrentMutation(t *testing.T) {
	p := testPaths(t)
	release, err := AcquireLock(p)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := AcquireLock(p); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second lock error = %v", err)
	}
}

func TestTakeOverRestoresOriginalWhenStateCannotBeSaved(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\n")
	render(t, p, src, false)
	if err := os.MkdirAll(p.OpenCode, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.OpenCode, "original"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	blockingParent := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockingParent, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.StateFile = filepath.Join(blockingParent, "state.json")
	abs, _ := filepath.Abs(src)
	if err := TakeOver(p, State{Source: abs}); err == nil {
		t.Fatal("TakeOver succeeded")
	}
	if _, err := os.Stat(filepath.Join(p.OpenCode, "original")); err != nil {
		t.Fatalf("original configuration was not restored: %v", err)
	}
}

func TestSSHSkillIsGitBacked(t *testing.T) {
	if !isGit("ssh://git@example.test/team/skill.git") {
		t.Fatal("ssh Git skill was treated as a local path")
	}
}

func TestDefaultPathsSetsOCPSrcToConfigHomeOcp(t *testing.T) {
	home := t.TempDir()
	configHome := filepath.Join(home, "config")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(configHome, "ocp")
	if p.OCPSrc != want {
		t.Fatalf("OCPSrc = %q, want %q", p.OCPSrc, want)
	}
}

func TestDefaultOCPSrcConstantMatchesExpectedValue(t *testing.T) {
	want := "~/.config/ocp"
	if DefaultOCPSrc != want {
		t.Fatalf("DefaultOCPSrc = %q, want %q", DefaultOCPSrc, want)
	}
}

func TestRenderIncludesHostInstructionForMachine(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\ninstructions: [shared.md]\n")
	write := func(name, contents string) {
		t.Helper()
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("shared.md", "shared\n")
	write(filepath.Join("hosts", "windy.md"), "windy\n")
	if _, err := Render(RenderOptions{Paths: p, Source: src, Machine: "windy"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(p.Current, "default", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "shared\nwindy\n" {
		t.Fatalf("AGENTS.md = %q", b)
	}
}

func TestRenderSkipsMissingHostInstruction(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\ninstructions: [shared.md]\n")
	path := filepath.Join(src, "shared.md")
	if err := os.WriteFile(path, []byte("shared\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Render(RenderOptions{Paths: p, Source: src, Machine: "cosmonaut"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(p.Current, "default", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "shared\n" {
		t.Fatalf("AGENTS.md = %q", b)
	}
}

func TestRenderAppliesMachineOverlay(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nconfig:\n  model: shared\nmachines:\n  windy:\n    config:\n      model: windy-model\n")
	if _, err := Render(RenderOptions{Paths: p, Source: src, Machine: "windy"}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(p.Current, "default", "opencode.json"))
	if err != nil {
		t.Fatal(err)
	}
	var native map[string]any
	if err := json.Unmarshal(b, &native); err != nil {
		t.Fatal(err)
	}
	if native["model"] != "windy-model" {
		t.Fatalf("model = %#v", native["model"])
	}
}

func TestApplyKeepsFilesOpenCodeSavedItself(t *testing.T) {
	p := testPaths(t)
	src := source(t, "version: 1\nconfig:\n  model: one\n")
	render(t, p, src, false)
	state := State{Source: src}
	if err := TakeOver(p, state); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(p.OpenCode, "cli.json")
	if err := os.WriteFile(own, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(model string) {
		t.Helper()
		if b, err := os.ReadFile(own); err != nil || string(b) != "mine" {
			t.Fatalf("cli.json = %q, %v", b, err)
		}
		if b, err := os.ReadFile(filepath.Join(p.OpenCode, "opencode.json")); err != nil || !strings.Contains(string(b), model) {
			t.Fatalf("opencode.json = %s, %v", b, err)
		}
		if paths, err := drift(p); err != nil || len(paths) != 0 {
			t.Fatalf("drift = %v, %v", paths, err)
		}
	}

	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, "ocp.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("version: 1\nconfig:\n  model: two\n")
	render(t, p, src, false)
	check("two")

	write("version: 1\nconfig:\n  model: three\n")
	doc, err := config.Load(filepath.Join(src, "ocp.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PrepareOpenCodeInstall(p, src, doc.Resolve("").For("opencode"), nil, state, false)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	if err := ApplyOpenCodeInstall(plan); err != nil {
		t.Fatal(err)
	}
	check("three")
}
