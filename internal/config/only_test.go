package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const onlySource = `version: 1
harnesses: [opencode, claude, codex]
instructions:
  - all.md
  - {file: claude.md, only: {harness: claude}}
skills:
  - everywhere
  - {skill: "github:a/b//skills/pair@v1", only: {harness: [claude, codex], machine: windy}}
  - {git: "https://example.com/mac.git", only: {machine: cosmonaut}}
plugins:
  - everywhere.ts
  - {plugin: mac.ts, only: {machine: cosmonaut}}
agents:
  reviewer:
    file: agents/reviewer.md
    only: {harness: claude}
config:
  mcp:
    servers:
      shared: {type: remote, url: "https://shared"}
      codexonly: {type: remote, url: "https://codex", only: {harness: codex}}
  providers:
    ollama: {name: Ollama, only: {machine: windy}}
machines:
  windy:
    skills:
      - {skill: here, only: {harness: claude}}
    config:
      mcp:
        servers:
          both: {type: remote, url: "https://both", only: {harness: claude}}
`

func loadTextErr(t *testing.T, text string) (*Document, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func setupNames(s Setup) map[string][]string {
	out := map[string][]string{"instructions": s.Instructions, "plugins": s.Plugins, "agents": sortedKeys(s.Agents)}
	for _, sk := range s.Skills {
		out["skills"] = append(out["skills"], sk.Name())
	}
	out["mcp"] = sortedKeys(s.Config["mcp"].(map[string]any)["servers"].(map[string]any))
	out["providers"] = sortedKeys(s.Config["providers"].(map[string]any))
	return out
}

func TestOnlyLimitsEntriesToHarnessesAndMachines(t *testing.T) {
	doc := loadText(t, onlySource)
	for _, tc := range []struct {
		machine, harness string
		want             map[string][]string
	}{
		{"windy", "claude", map[string][]string{
			"instructions": {"all.md", "claude.md"}, "skills": {"everywhere", "pair", "here"}, "plugins": {"everywhere.ts"},
			"agents": {"reviewer"}, "mcp": {"both", "shared"}, "providers": {"ollama"}}},
		{"windy", "opencode", map[string][]string{
			"instructions": {"all.md"}, "skills": {"everywhere"}, "plugins": {"everywhere.ts"},
			"agents": {}, "mcp": {"shared"}, "providers": {"ollama"}}},
		{"cosmonaut", "codex", map[string][]string{
			"instructions": {"all.md"}, "skills": {"everywhere", "mac"}, "plugins": {"everywhere.ts", "mac.ts"},
			"agents": {}, "mcp": {"codexonly", "shared"}, "providers": {}}},
	} {
		got := doc.Resolve(tc.machine).For(tc.harness)
		if names := setupNames(got); !reflect.DeepEqual(names, tc.want) {
			t.Errorf("%s on %s:\n got %v\nwant %v", tc.harness, tc.machine, names, tc.want)
		}
		for _, server := range got.Config["mcp"].(map[string]any)["servers"].(map[string]any) {
			if _, leaked := server.(map[string]any)["only"]; leaked {
				t.Errorf("%s on %s: only: reached the harness config", tc.harness, tc.machine)
			}
		}
	}
	// Narrowing one harness must not affect the next.
	setup := doc.Resolve("windy")
	setup.For("opencode")
	if got := setupNames(setup.For("claude"))["mcp"]; !reflect.DeepEqual(got, []string{"both", "shared"}) {
		t.Errorf("For changed the setup it was called on: %v", got)
	}
	if got := len(doc.Shared().Skills); got != 3 {
		t.Errorf("Shared dropped limited skills: %d", got)
	}
}

func TestOnlyFollowsTheLastDeclaration(t *testing.T) {
	doc := loadText(t, `version: 1
skills:
  - {skill: a, only: {harness: claude}}
  - b
machines:
  windy:
    skills: [a, {skill: b, only: {harness: codex}}]
`)
	names := func(machine, harness string) (out []string) {
		for _, s := range doc.Resolve(machine).For(harness).Skills {
			out = append(out, s.Name())
		}
		return
	}
	if got := names("windy", "codex"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("windy codex = %v", got)
	}
	if got := names("windy", "claude"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Errorf("windy claude = %v", got)
	}
	if got := names("", "codex"); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("shared codex = %v", got)
	}
}

func TestOnlyRejectsMistakes(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"unknown harness":    {"skills: [{skill: a, only: {harness: cloude}}]", `unknown harness "cloude"`},
		"bare name":          {"skills: [{skill: a, only: claude}]", "only must be a mapping"},
		"unknown key":        {"skills: [{skill: a, only: {machines: windy}}]", `unknown key "machines"`},
		"empty":              {"skills: [{skill: a, only: {harness: []}}]", "only must be a mapping"},
		"skill and git":      {"skills: [{skill: a, git: 'https://x/y'}]", "cannot be combined"},
		"file without only":  {"instructions: [{file: a.md}]", "missing only:"},
		"plugin harness":     {"plugins: [{plugin: a.ts, only: {harness: claude}}]", "only OpenCode reads this"},
		"provider harness":   {"config: {providers: {x: {only: {harness: claude}}}}", "only OpenCode reads this"},
		"mcp":                {"config: {mcp: {servers: {x: {only: windy}}}}", "config.mcp.servers.x: only must be"},
		"legacy mcp":         {"config: {mcp: {x: {type: local, only: windy}}}", "config.mcp.x: only must be"},
		"twice":              {"skills: [a, {skill: a, only: {harness: claude}}]", "more than once"},
		"machine in overlay": {"machines: {windy: {skills: [{skill: a, only: {machine: cosmonaut}}]}}", "already limits"},
		"mcp in overlay":     {"machines: {windy: {config: {mcp: {servers: {x: {only: {machine: windy}}}}}}}", "already limits"},
	} {
		if _, err := loadTextErr(t, "version: 1\n"+tc.text+"\n"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
	// A server may be named "only".
	loadText(t, "version: 1\nconfig: {mcp: {servers: {only: {type: remote, url: 'https://x'}}}}\n")
}

func TestExplainReportsLimits(t *testing.T) {
	ex := loadText(t, onlySource).Explain()
	if !reflect.DeepEqual(ex.Machines, []string{"cosmonaut", "windy"}) {
		t.Errorf("machines = %v", ex.Machines)
	}
	limits := map[string]Only{}
	for _, s := range ex.Skills {
		limits[s.Skill.Name()] = s.Only
	}
	for _, c := range ex.Config {
		limits[c.Path] = c.Only
	}
	want := map[string]Only{
		"everywhere": {}, "pair": {Harness: []string{"claude", "codex"}, Machine: []string{"windy"}},
		"mac": {Machine: []string{"cosmonaut"}}, "here": {Harness: []string{"claude"}},
		"mcp.servers.shared": {}, "mcp.servers.codexonly": {Harness: []string{"codex"}},
		"mcp.servers.both": {Harness: []string{"claude"}}, "providers.ollama": {Machine: []string{"windy"}},
	}
	if !reflect.DeepEqual(limits, want) {
		t.Errorf("limits:\n got %v\nwant %v", limits, want)
	}
}
