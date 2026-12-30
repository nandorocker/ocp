package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func loadText(t *testing.T, text string) *Document {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestMinimalConfig(t *testing.T) {
	setup := loadText(t, "version: 1\n").Resolve("")
	if len(setup.Config) != 0 || len(setup.Skills) != 0 {
		t.Fatalf("setup = %#v, want an empty one", setup)
	}
}

func TestLoadExplainsHowToMoveProfiles(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"profiles key":       {"ocp.yaml": "version: 1\nprofiles:\n  default: {}\n"},
		"empty profiles key": {"ocp.yaml": "version: 1\nprofiles: {}\n"},
		"profile file":       {"ocp.yaml": "version: 1\n", "profiles/deep.yml": "{}\n"},
		"profile directory":  {"ocp.yaml": "version: 1\n", "profiles/deep/profile.yaml": "extends: default\n"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeSource(t, files)
			_, err := Load(filepath.Join(dir, FileName))
			if err == nil || !strings.Contains(err.Error(), "no longer has profiles") || !strings.Contains(err.Error(), "machines:") {
				t.Fatalf("Load error = %v", err)
			}
		})
	}
	dir := writeSource(t, map[string]string{"ocp.yaml": "version: 1\n", "profiles/README.md": "x", "profiles/notes/a.txt": "x"})
	if _, err := Load(filepath.Join(dir, FileName)); err != nil {
		t.Fatalf("a profiles directory without profiles is not an error: %v", err)
	}
	dir = writeSource(t, map[string]string{"ocp.yaml": "version: 1\nhosts: [windy]\n"})
	if _, err := Load(filepath.Join(dir, FileName)); err == nil || !strings.Contains(err.Error(), "under machines:") {
		t.Fatalf("hosts error = %v", err)
	}
}

func TestResolveDeepMergesTheMachineOverlay(t *testing.T) {
	doc := loadText(t, `version: 1
config:
  permission:
    bash:
      "*": ask
  model: root
instructions: [root, shared]
plugins: [one, shared]
agents:
  worker:
    file: ./worker.md
    config:
      model: root
      permission:
        edit: ask
machines:
  windy:
    config:
      model: child
      permission:
        bash:
          "git *": allow
    instructions: [own, shared]
    plugins: [shared, two]
    agents:
      worker:
        config:
          permission:
            edit: allow
`)
	child := doc.Resolve("windy")
	if got := child.Config["model"]; got != "child" {
		t.Errorf("model = %v, want child", got)
	}
	permission := child.Config["permission"].(map[string]any)
	bash := permission["bash"].(map[string]any)
	if bash["*"] != "ask" || bash["git *"] != "allow" {
		t.Errorf("bash = %#v", bash)
	}
	if got := child.Instructions; strings.Join(got, ",") != "root,shared,own" {
		t.Errorf("instructions = %#v", got)
	}
	if got := child.Plugins; strings.Join(got, ",") != "one,shared,two" {
		t.Errorf("plugins = %#v", got)
	}
	if got := child.Agents["worker"]; got.File != "./worker.md" || got.Config["permission"].(map[string]any)["edit"] != "allow" {
		t.Errorf("agent = %#v", got)
	}
}

func TestAgentModelShorthandNormalizesIntoConfig(t *testing.T) {
	doc := loadText(t, "version: 1\nagents:\n  worker:\n    model: provider/model\n")
	if got := doc.Resolve("").Agents["worker"].Config["model"]; got != "provider/model" {
		t.Fatalf("model = %v, want provider/model", got)
	}
}

func TestAgentModelShorthandRejectsConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	text := "version: 1\nagents:\n  worker:\n    model: one\n    config:\n      model: two\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "conflicts with config.model") {
		t.Fatalf("Load error = %v", err)
	}
}

func TestAgentModelShorthandRejectsNonStringConfigModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	text := "version: 1\nagents:\n  worker:\n    model: one\n    config:\n      model: [two]\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "config.model must be a non-empty string") {
		t.Fatalf("Load error = %v", err)
	}
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte("version: 1\nunknown: value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "unknown configuration key") {
		t.Fatalf("Load error = %v", err)
	}
}

func TestLoadRejectsInvalidVersionAndName(t *testing.T) {
	for _, text := range []string{
		"version: 2\n",
		"version: 1\nagents:\n  ../unsafe: {}\n",
	} {
		path := filepath.Join(t.TempDir(), FileName)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("Load(%q) succeeded", text)
		}
	}
}

func TestSkillRefOverride(t *testing.T) {
	setup := loadText(t, `version: 1
skills:
  - https://github.com/example/foo@v1
machines:
  deep:
    skills:
      - git: https://github.com/example/foo
        ref: v2
`).Resolve("deep")
	skills := setup.Skills
	if len(skills) != 1 || skills[0].Source != "https://github.com/example/foo" || skills[0].Ref != "v2" {
		t.Fatalf("skills = %#v, want foo@v2", skills)
	}
}

func TestLocalSkillAndPluginShorthandsMergeWithExplicitPaths(t *testing.T) {
	setup := loadText(t, `version: 1
skills: [./skills/apple/swiftlint]
plugins: [./plugins/bridge.ts]
machines:
  deep:
    skills: [apple/swiftlint]
    plugins: [bridge.ts]
`).Resolve("deep")
	if len(setup.Skills) != 1 || len(setup.Plugins) != 1 {
		t.Fatalf("duplicate local dependencies: skills=%#v plugins=%#v", setup.Skills, setup.Plugins)
	}
}

func TestPluginVersionOverride(t *testing.T) {
	setup := loadText(t, `version: 1
plugins: [foo@1, "@scope/bar@1"]
machines:
  deep:
    plugins: [foo@2, "@scope/bar@2", extra]
`).Resolve("deep")
	got := strings.Join(setup.Plugins, ",")
	if got != "foo@2,@scope/bar@2,extra" {
		t.Fatalf("plugins = %q", got)
	}
}

func TestMachinesOverlayMergesPerMachine(t *testing.T) {
	doc := loadText(t, `version: 1
config:
  model: shared-model
  provider:
    shared:
      baseURL: http://shared/v1
skills: [stop-slop]
machines:
  windy:
    config:
      provider:
        ollama:
          baseURL: http://127.0.0.1:11434/v1
    skills: [windy-extra]
`)
	windy := doc.Resolve("windy")
	cfg := windy.Config
	if cfg["model"] != "shared-model" {
		t.Fatalf("model = %v", cfg["model"])
	}
	provider := cfg["provider"].(map[string]any)
	if _, ok := provider["shared"]; !ok {
		t.Fatalf("shared provider lost: %#v", provider)
	}
	ollama, ok := provider["ollama"].(map[string]any)
	if !ok || ollama["baseURL"] != "http://127.0.0.1:11434/v1" {
		t.Fatalf("ollama overlay missing: %#v", provider)
	}
	var skills []string
	for _, s := range windy.Skills {
		skills = append(skills, s.Source)
	}
	if strings.Join(skills, ",") != "stop-slop,windy-extra" {
		t.Fatalf("skills = %q", skills)
	}
	other := doc.Resolve("cosmonaut")
	if _, ok := other.Config["provider"].(map[string]any)["ollama"]; ok {
		t.Fatalf("windy overlay leaked to cosmonaut: %#v", other.Config)
	}
}

func TestMachinesRejectsNestedKeys(t *testing.T) {
	for _, text := range []string{
		"version: 1\nmachines:\n  windy:\n    hosts: [windy]\n",
		"version: 1\nmachines:\n  windy:\n    machines:\n      windy: {}\n",
		"version: 1\nmachines:\n  windy:\n    extends: base\n",
		"version: 1\nmachines:\n  'bad name!': {}\n",
	} {
		path := filepath.Join(t.TempDir(), FileName)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatalf("Load(%q) succeeded", text)
		}
	}
}

func TestValidMachineName(t *testing.T) {
	for _, name := range []string{"windy", "cosmonaut", "mac-studio", "host_1", "a.b"} {
		if err := ValidMachineName(name); err != nil {
			t.Fatalf("ValidMachineName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", ".", "..", "bad name!", "a/b", "x@y"} {
		if err := ValidMachineName(name); err == nil {
			t.Fatalf("ValidMachineName(%q) succeeded", name)
		}
	}
}

func TestMachinesMustBeAMapping(t *testing.T) {
	for _, text := range []string{
		"version: 1\nmachines: []\n",
	} {
		path := filepath.Join(t.TempDir(), FileName)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("Load(%q) succeeded, want error", text)
		}
	}
}

func TestSkillSubpathAndGitHubShorthand(t *testing.T) {
	setup := loadText(t, `version: 1
skills:
  - github:anthropics/skills//skills/pdf
  - github:anthropics/skills//skills/docx@v1.2
  - github:org/whole@main
  - https://gitlab.com/team/skills//a/b/../c@v2
  - git@myserver:team/skills.git//debugging
  - ssh://git@host:2222/team/skills.git//x
  - git: github:org/mapped
    path: ./tools/lint
    ref: dev
  - stop-slop
`).Resolve("deep")
	want := []Skill{
		{Source: "https://github.com/anthropics/skills", Path: "skills/pdf"},
		{Source: "https://github.com/anthropics/skills", Path: "skills/docx", Ref: "v1.2"},
		{Source: "https://github.com/org/whole", Ref: "main"},
		{Source: "https://gitlab.com/team/skills", Path: "a/c", Ref: "v2"},
		{Source: "git@myserver:team/skills.git", Path: "debugging"},
		{Source: "ssh://git@host:2222/team/skills.git", Path: "x"},
		{Source: "https://github.com/org/mapped", Path: "tools/lint", Ref: "dev"},
		{Source: "stop-slop"},
	}
	got := setup.Skills
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("skills = %#v\nwant %#v", got, want)
	}
}

func TestSkillSubpathsFromOneRepoStayDistinctAndRefOverrides(t *testing.T) {
	setup := loadText(t, `version: 1
skills:
  - github:org/repo//a@v1
  - github:org/repo//b@v1
machines:
  deep:
    skills:
      - github:org/repo//a@v2
`).Resolve("deep")
	want := []Skill{
		{Source: "https://github.com/org/repo", Path: "a", Ref: "v2"},
		{Source: "https://github.com/org/repo", Path: "b", Ref: "v1"},
	}
	if got := setup.Skills; !reflect.DeepEqual(got, want) {
		t.Fatalf("skills = %#v, want %#v", got, want)
	}
}

func TestSkillInvalidSubpathsRejected(t *testing.T) {
	for _, entry := range []string{
		"github:org/repo//../escape",
		"github:org/repo//..",
		"github:org/repo//.",
		"github:org/repo//",
		"github:org/repo///abs",
		"github:org/repo//a/.git/b",
		"https://h/r@v1//sub",
		"git@h:r//sub@v1",
		"github:",
		"github:owner",
		"github:owner/repo/extra",
		"github:https://example.com/x",
		"git: github:o/r//skills/pdf",
		"\"git: github:org/repo\\n    path: /abs\"",
	} {
		text := "version: 1\nskills:\n  - " + entry + "\n"
		if strings.HasPrefix(entry, "git: ") {
			text = "version: 1\nskills:\n  - " + entry + "\n"
		}
		if strings.HasPrefix(entry, "\"") {
			text = "version: 1\nskills:\n  - git: github:org/repo\n    path: /abs\n"
		}
		file := filepath.Join(t.TempDir(), FileName)
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(file); err == nil {
			t.Errorf("%q was accepted", entry)
		}
	}
	file := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(file, []byte("version: 1\nskills:\n  - git: local-name\n    path: sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil {
		t.Error("path with a non-Git source was accepted")
	}
}
