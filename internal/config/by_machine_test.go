package config

import (
	"slices"
	"strings"
	"testing"
)

func TestByMachineReplacesTheLimitOnThatMachine(t *testing.T) {
	doc, err := ParseText([]byte(`version: 1
harnesses: [opencode, claude, codex]
instructions:
  - {file: a.md, only: {by_machine: {mac: [claude, opencode], old: none}}}
  - {file: b.md, only: {harness: claude, machine: mac, by_machine: {windy: all}}}
plugins:
  - {plugin: p.ts, only: {by_machine: {old: none}}}
config:
  mcp:
    servers:
      s: {type: local, command: [x], only: {by_machine: {mac: codex}}}
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		machine, harness, files string
		server                  bool
		plugins                 int
	}{
		{"mac", "claude", "a.md b.md", false, 1},
		{"mac", "codex", "", true, 1},
		{"windy", "codex", "a.md b.md", true, 1},
		{"old", "claude", "", true, 0},
		{"new", "codex", "a.md", true, 1},
	} {
		got := doc.Resolve(tc.machine).For(tc.harness)
		servers := got.Config["mcp"].(map[string]any)["servers"].(map[string]any)
		server, ok := servers["s"].(map[string]any)
		if strings.Join(got.Instructions, " ") != tc.files || ok != tc.server || len(got.Plugins) != tc.plugins {
			t.Errorf("%s/%s: %v, server %v, plugins %v", tc.machine, tc.harness, got.Instructions, servers, got.Plugins)
		}
		if server["only"] != nil {
			t.Errorf("%s/%s: the harness sees only: %v", tc.machine, tc.harness, server)
		}
	}
	if m := doc.Explain().Machines; !slices.Equal(m, []string{"mac", "old", "windy"}) {
		t.Errorf("machines = %v", m)
	}
}

func TestByMachineIsChecked(t *testing.T) {
	for src, want := range map[string]string{
		"instructions: [{file: a.md, only: {by_machine: {}}}]":                                          "by_machine must map",
		"instructions: [{file: a.md, only: {by_machine: {mac: []}}}]":                                   "needs its harnesses",
		"instructions: [{file: a.md, only: {by_machine: {mac: nope}}}]":                                 "unknown harness",
		"instructions: [{file: a.md, only: {by_machine: {mac: [claude, none]}}}]":                       "unknown harness",
		"plugins: [{plugin: p.ts, only: {by_machine: {mac: opencode}}}]":                                "only OpenCode reads this",
		"machines: {mac: {instructions: [{file: a.md, only: {by_machine: {mac: claude}}}]}}":            "already limits its entries",
		"machines: {mac: {config: {mcp: {servers: {s: {type: local, only: {by_machine: {x: all}}}}}}}}": "already limits its entries",
	} {
		if _, err := ParseText([]byte("version: 1\n" + src + "\n")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", src, err)
		}
	}
}

func TestSetOnlyWritesByMachine(t *testing.T) {
	only := Only{ByMachine: map[string][]string{"mac": {"claude", "codex"}, "windy": {"none"}}}
	got, err := SetOnly([]byte(editSource), entryID(t, editSource, "", "stop-slop"), only)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(editSource, "- stop-slop\n", "- {skill: stop-slop, only: {by_machine: {mac: [claude, codex], windy: none}}}\n", 1); string(got) != want {
		t.Fatalf("got:\n%s", got)
	}
	if d := only.Describe(); d != "everywhere, except mac: claude, codex and windy: none" {
		t.Fatal(d)
	}
}
