package config

import (
	"strings"
	"testing"
)

const editSource = `# my setup
version: 1
harnesses: [opencode, claude, codex]
instructions: [a.md, "b c.md"]   # two
skills:
  - stop-slop
  # about pdf
  - github:anthropics/skills//skills/pdf  # keep me
  - git: https://github.com/x/y
    path: z

  - {skill: flow, only: {harness: claude}}
  - skill: block
    only:
      harness: [claude, codex]
      machine: windy
  # - off
agents: {reviewer: {file: r.md}, other: {file: o.md, only: {harness: claude}}}
config:
  mcp:
    servers:
      pw:
        type: local
        command: [npx, "a, b"]
        environment:
          K: 'it''s'
      web: {type: remote, url: "http://x/#y"}

machines:
  windy:
    skills:
      - solo
    config:
      model: m
`

func entryID(t *testing.T, src, machine, name string) string {
	t.Helper()
	entries, err := Entries([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Machine == machine && e.Name == name {
			return e.ID
		}
	}
	t.Fatalf("no entry %q in %+v", name, entries)
	return ""
}

func TestSetOnlyChangesNothingElse(t *testing.T) {
	claude := Only{Harness: []string{"claude"}}
	both := Only{Harness: []string{"claude", "codex"}, Machine: []string{"windy"}}
	for _, tc := range []struct {
		machine, name string
		only          Only
		old, new      string
	}{
		{"", "a.md", claude, "[a.md, ", "[{file: a.md, only: {harness: claude}}, "},
		{"", "b c.md", claude, `"b c.md"]`, `{file: "b c.md", only: {harness: claude}}]`},
		{"", "stop-slop", both, "- stop-slop\n", "- {skill: stop-slop, only: {harness: [claude, codex], machine: windy}}\n"},
		{"", "github:anthropics/skills//skills/pdf", claude, "- github:anthropics/skills//skills/pdf  # keep me", "- {skill: github:anthropics/skills//skills/pdf, only: {harness: claude}}  # keep me"},
		{"", "https://github.com/x/y//z", claude, "    path: z\n", "    path: z\n    only: {harness: claude}\n"},
		{"", "flow", Only{}, "{skill: flow, only: {harness: claude}}", "flow"},
		{"", "flow", both, "only: {harness: claude}}\n  - skill", "only: {harness: [claude, codex], machine: windy}}\n  - skill"},
		{"", "block", claude, "only:\n      harness: [claude, codex]\n      machine: windy\n", "only: {harness: claude}\n"},
		{"", "block", Only{}, "skill: block\n    only:\n      harness: [claude, codex]\n      machine: windy\n", "block\n"},
		{"", "reviewer", claude, "{file: r.md}", "{file: r.md, only: {harness: claude}}"},
		{"", "other", Only{}, "{file: o.md, only: {harness: claude}}", "{file: o.md}"},
		{"", "pw", claude, "        command: [npx, \"a, b\"]\n", "        command: [npx, \"a, b\"]\n        only: {harness: claude}\n"},
		{"", "web", claude, `"http://x/#y"}`, `"http://x/#y", only: {harness: claude}}`},
		{"windy", "solo", claude, "- solo", "- {skill: solo, only: {harness: claude}}"},
	} {
		t.Run(tc.name+" "+tc.only.Describe(), func(t *testing.T) {
			id := entryID(t, editSource, tc.machine, tc.name)
			got, err := SetOnly([]byte(editSource), id, tc.only)
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Replace(editSource, tc.old, tc.new, 1); string(got) != want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, want)
			}
			// Taking the limit off again restores an entry that had none.
			if !strings.Contains(tc.old, "only") {
				back, err := SetOnly(got, id, Only{})
				if err != nil || string(back) != editSource {
					t.Fatalf("not restored: %v\n%s", err, back)
				}
			}
		})
	}
	if _, err := SetOnly([]byte(editSource), entryID(t, editSource, "windy", "solo"), both); err == nil {
		t.Fatal("accepted a machine limit inside a machine overlay")
	}
}

func TestRemoveChangesNothingElse(t *testing.T) {
	for _, tc := range []struct{ machine, name, old, new string }{
		{"", "a.md", "[a.md, ", "["},
		{"", "b c.md", `, "b c.md"]`, "]"},
		{"", "stop-slop", "  - stop-slop\n", ""},
		{"", "https://github.com/x/y//z", "  - git: https://github.com/x/y\n    path: z\n", ""},
		{"", "block", "  - skill: block\n    only:\n      harness: [claude, codex]\n      machine: windy\n", ""},
		{"", "reviewer", "reviewer: {file: r.md}, ", ""},
		{"", "pw", "      pw:\n        type: local\n        command: [npx, \"a, b\"]\n        environment:\n          K: 'it''s'\n", ""},
		{"", "web", "      web: {type: remote, url: \"http://x/#y\"}\n", ""},
		{"windy", "solo", "    skills:\n      - solo\n", "    skills: []\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Remove([]byte(editSource), entryID(t, editSource, tc.machine, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.Replace(editSource, tc.old, tc.new, 1); string(got) != want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestEditRefusesWhatItCannotDoSafely(t *testing.T) {
	src := "version: 1\nagents:\n  a: &x {file: r.md}\n  b: *x\n"
	entries, err := Entries([]byte(src))
	if err != nil {
		t.Skip("aliases are rejected by the parser:", err)
	}
	for _, e := range entries {
		if out, err := SetOnly([]byte(src), e.ID, Only{Harness: []string{"claude"}}); err == nil {
			t.Fatalf("%s edited to:\n%s", e.Name, out)
		}
	}
}
