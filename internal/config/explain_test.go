package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeSource(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, contents := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func explain(t *testing.T, yaml string) Explanation {
	t.Helper()
	return loadText(t, yaml).Explain()
}

// who is a compact attribution for assertions: "shared", "@windy" for a machine
// overlay, with a trailing "*" for an override.
func who(a Attribution) string {
	s := "shared"
	if a.Machine != "" {
		s = "@" + a.Machine
	}
	if a.Override {
		s += "*"
	}
	return s
}

// attributions lists every entry as "kind name" -> who, with the machine in
// the name so alternatives on two machines stay apart.
func attributions(ex Explanation) map[string]string {
	out := map[string]string{}
	put := func(kind, name string, a Attribution) {
		if a.Machine != "" {
			name += "@" + a.Machine
		}
		out[kind+" "+name] = who(a)
	}
	for _, s := range ex.Skills {
		put("skill", s.Skill.Name()+s.Skill.Ref, s.Attribution)
	}
	for _, p := range ex.Plugins {
		put("plugin", p.Plugin, p.Attribution)
	}
	for _, a := range ex.Agents {
		put("agent", a.Name, a.Attribution)
	}
	for _, in := range ex.Instructions {
		put("instruction", in.Name, in.Attribution)
	}
	for _, c := range ex.Config {
		put("config", c.Path, c.Attribution)
	}
	return out
}

// TestExplainAttributions pins the rules: an entry belongs to the first layer
// that supplies it, and an override is a different value replacing a shared
// one. New entries and exact repeats are not overrides.
func TestExplainAttributions(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       map[string]string
	}{
		{"shared entries", "skills: [github:o/r@v1, local]\nplugins: [foo]\ninstructions: [a.md]\nconfig:\n  model: x/y\n",
			map[string]string{"skill rv1": "shared", "skill local": "shared", "plugin foo": "shared", "instruction a.md": "shared", "config model": "shared"}},
		{"skill at another ref", "skills: [github:o/r@v1]\nmachines:\n  m:\n    skills: [github:o/r@v2]\n",
			map[string]string{"skill rv1": "shared", "skill rv2@m": "@m*"}},
		{"new skill", "machines:\n  m:\n    skills: [github:o/r@v2]\n",
			map[string]string{"skill rv2@m": "@m"}},
		{"repeated skill", "skills: [github:o/r@v1]\nmachines:\n  m:\n    skills: [github:o/r@v1]\n",
			map[string]string{"skill rv1": "shared"}},
		{"duplicates in one layer", "skills: [github:o/r@v1, github:o/r@v2]\n",
			map[string]string{"skill rv1": "shared", "skill rv2": "shared"}},
		{"plugin at another version", "plugins: [foo@1]\nmachines:\n  m:\n    plugins: [foo@2]\n",
			map[string]string{"plugin foo@1": "shared", "plugin foo@2@m": "@m*"}},
		{"plugin repeated in another spelling", "plugins: [x.ts]\nmachines:\n  m:\n    plugins: [./plugins/x.ts]\n",
			map[string]string{"plugin x.ts": "shared"}},
		{"plugin lists in config", "config:\n  plugins: [a]\nmachines:\n  m:\n    config:\n      plugins: [a, b]\n",
			map[string]string{"plugin a": "shared", "plugin b@m": "@m"}},
		{"model replaced", "config:\n  model: x/y\nmachines:\n  m:\n    config:\n      model: other/model\n",
			map[string]string{"config model": "shared", "config model@m": "@m*"}},
		{"model repeated", "config:\n  model: x/y\nmachines:\n  m:\n    config:\n      model: x/y\n",
			map[string]string{"config model": "shared"}},
		{"changing a server field overrides, adding one does not",
			"config:\n  mcp:\n    servers:\n      a: {type: remote, url: one}\n      b: {type: remote, url: one}\nmachines:\n  m:\n    config:\n      mcp:\n        servers:\n          a: {url: two}\n          b: {timeout: 5}\n",
			map[string]string{"config mcp.servers.a": "shared", "config mcp.servers.b": "shared", "config mcp.servers.a@m": "@m*"}},
		{"both machines define a server", "machines:\n  m:\n    config:\n      mcp: {servers: {x: {type: remote}}}\n  n:\n    config:\n      mcp: {servers: {x: {type: local}}}\n",
			map[string]string{"config mcp.servers.x@m": "@m", "config mcp.servers.x@n": "@n"}},
		{"both MCP shapes", "config:\n  mcp:\n    timeout: {startup: 5}\n    servers:\n      current: {type: remote}\n    legacy: {type: local, command: [x]}\n",
			map[string]string{"config mcp.servers.current": "shared", "config mcp.legacy": "shared", "config mcp.timeout": "shared"}},
		{"instructions", "instructions: [shared]\nmachines:\n  m:\n    instructions: [shared, own]\n",
			map[string]string{"instruction shared": "shared", "instruction own@m": "@m"}},
		{"agents compare merged values",
			"agents:\n  same: {file: ./a.md, model: x/y}\n  tweak: {file: ./b.md, model: x/y}\n  change: {file: ./c.md, model: x/y}\nmachines:\n  m:\n    agents:\n      same: {model: x/y}\n      tweak: {config: {temperature: 0.1}}\n      change: {model: other/model}\n      only: {file: ./d.md}\n",
			map[string]string{"agent same": "shared", "agent tweak": "shared", "agent change": "shared", "agent change@m": "@m*", "agent only@m": "@m"}},
		{"replacing a whole map", "config:\n  provider:\n    openai: {name: x}\nmachines:\n  m:\n    config:\n      provider: null\n",
			map[string]string{"config provider.openai": "shared", "config provider@m": "@m"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := attributions(explain(t, "version: 1\n"+tc.yaml)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}

func TestExplainListsMachinesAndTheSharedSetup(t *testing.T) {
	doc := loadText(t, "version: 1\nskills: [a, b]\ndisabled: [b]\nmachines:\n  windy:\n    skills: [c]\n  cosmonaut: {}\n")
	ex := doc.Explain()
	if want := []string{"cosmonaut", "windy"}; !reflect.DeepEqual(ex.Machines, want) {
		t.Errorf("machines = %v, want %v", ex.Machines, want)
	}
	if !reflect.DeepEqual(ex.Setup, doc.Resolve("")) {
		t.Errorf("setup = %#v differs from the machine-independent resolution", ex.Setup)
	}
	if want := map[string]string{"skill a": "shared", "skill c@windy": "@windy"}; !reflect.DeepEqual(attributions(ex), want) {
		t.Errorf("attributions = %v, want %v", attributions(ex), want)
	}
}

func TestSkillName(t *testing.T) {
	for _, tc := range []struct {
		skill Skill
		want  string
	}{
		{Skill{Source: "https://github.com/a/skills", Path: "skills/pdf"}, "pdf"},
		{Skill{Source: "https://github.com/a/stop-slop"}, "stop-slop"},
		{Skill{Source: "git@host:team/tools.git"}, "tools"},
		{Skill{Source: "apple/staging-exposure"}, "staging-exposure"},
		{Skill{Source: "git-work-summary"}, "git-work-summary"},
	} {
		if got := tc.skill.Name(); got != tc.want {
			t.Errorf("%+v Name() = %q, want %q", tc.skill, got, tc.want)
		}
	}
}

func TestSplitRefTreatsUserinfoAsPartOfTheURL(t *testing.T) {
	for in, want := range map[string][2]string{
		"https://github.com/o/r@v1":              {"https://github.com/o/r", "v1"},
		"https://github.com/o/r":                 {"https://github.com/o/r", ""},
		"https://user:tok@github.com/o/r":        {"https://user:tok@github.com/o/r", ""},
		"https://user:tok@github.com/o/r@v2":     {"https://user:tok@github.com/o/r", "v2"},
		"https://x-access-token:ghp_SECRET@host": {"https://x-access-token:ghp_SECRET@host", ""},
		"git@github.com:o/r.git":                 {"git@github.com:o/r.git", ""},
	} {
		if src, ref := splitRef(in); src != want[0] || ref != want[1] {
			t.Errorf("splitRef(%q) = %q, %q; want %q, %q", in, src, ref, want[0], want[1])
		}
	}
}
