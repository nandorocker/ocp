package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDisabledRemovesSkillsAndPlugins(t *testing.T) {
	dir := t.TempDir()
	doc := `version: 1
skills: [stop-slop, github:org/skills//skills/karpathy-guidelines]
plugins: [decision.ts, opencode-model-router@1.2.0]
config:
  plugins: ['{env:HOME}/.config/ocp/plugins/harness-bridge.ts', '@scope/pkg@2']
disabled: [karpathy-guidelines]
machines:
  small:
    disabled: [stop-slop]
  lean:
    disabled: [decision, opencode-model-router, harness-bridge, "@scope/pkg", typo]
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Load(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	def, lean := d.Resolve(""), d.Resolve("lean")
	if len(def.Skills) != 1 || def.Skills[0].Source != "stop-slop" {
		t.Fatalf("default skills = %v", def.Skills)
	}
	if len(def.UnmatchedDisabled) != 0 {
		t.Fatalf("default unmatched = %v", def.UnmatchedDisabled)
	}
	if len(lean.Plugins) != 0 || len(lean.Config["plugins"].([]any)) != 0 {
		t.Fatalf("lean plugins = %v / %v", lean.Plugins, lean.Config["plugins"])
	}
	if !reflect.DeepEqual(lean.Disabled, []string{"karpathy-guidelines", "decision", "opencode-model-router", "harness-bridge", "@scope/pkg", "typo"}) {
		t.Fatalf("lean disabled = %v", lean.Disabled)
	}
	if !reflect.DeepEqual(lean.UnmatchedDisabled, []string{"typo"}) {
		t.Fatalf("lean unmatched = %v", lean.UnmatchedDisabled)
	}
	if small := d.Resolve("small"); len(small.Skills) != 0 || len(small.UnmatchedDisabled) != 0 {
		t.Fatalf("machine overlay: skills %v, unmatched %v", small.Skills, small.UnmatchedDisabled)
	}
	// The declaration itself is untouched, so the lock entry and validation stay.
	if len(d.Skills) != 2 {
		t.Fatalf("document skills changed: %v", d.Skills)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("version: 1\ndisabled: stop-slop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(dir, FileName)); err == nil {
		t.Fatal("accepted a disabled value that is not a list")
	}
}

func TestPluginName(t *testing.T) {
	for in, want := range map[string]string{
		"decision.ts":                         "decision",
		"plugins/harness-bridge.ts":           "harness-bridge",
		"{env:HOME}/.config/ocp/plugins/x.js": "x",
		"opencode-model-router":               "opencode-model-router",
		"opencode-model-router@1.2.0":         "opencode-model-router",
		"@scope/pkg@2":                        "@scope/pkg",
		"@scope/pkg":                          "@scope/pkg",
		"file:///abs/plugins/decision":        "decision",
		"x.cjs":                               "x",
		"{env:HOME}/a@b/plugins/x.ts":         "x",
	} {
		if got := pluginName(in); got != want {
			t.Errorf("pluginName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDisabledPairPluginsAndKeepsDisabledSkills(t *testing.T) {
	dir := t.TempDir()
	doc := "version: 1\nskills: [github:org/repo//skills/heavy]\nconfig:\n  plugin: [[opencode-foo, {x: 1}], keep]\nplugins: [tool.cjs]\ndisabled: [heavy, opencode-foo, tool]\n"
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Load(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	p := d.Resolve("")
	if len(p.Skills) != 0 || len(p.DisabledSkills) != 1 || p.DisabledSkills[0].Path != "skills/heavy" {
		t.Fatalf("skills %v, disabled skills %v", p.Skills, p.DisabledSkills)
	}
	if !reflect.DeepEqual(p.Config["plugin"], []any{"keep"}) || len(p.Plugins) != 0 || len(p.UnmatchedDisabled) != 0 {
		t.Fatalf("config.plugin %v, plugins %v, unmatched %v", p.Config["plugin"], p.Plugins, p.UnmatchedDisabled)
	}
}
