package ocp

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPlanNativeInstallListsEveryConflict(t *testing.T) {
	home := t.TempDir()
	p := Paths{Home: home, StateFile: filepath.Join(home, "state", "state.json")}
	put := func(rel, content string) {
		t.Helper()
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(".codex/config.toml", "[mcp_servers.one]\ncommand = \"mine\"\n\n[mcp_servers.two]\ncommand = \"mine\"\n")
	put(".agents/skills/multi/SKILL.md", "mine")
	put(".agents/skills/multi/docs/extra.md", "mine")
	put("elsewhere/a.md", "mine")
	if err := os.Symlink(filepath.Join(home, "elsewhere"), filepath.Join(home, ".agents/skills/linked")); err != nil {
		t.Fatal(err)
	}
	put(".codex/AGENTS.md", "<!-- BEGIN OCP MANAGED -->\n")
	server := map[string]any{"command": "ocp"}
	_, err := PlanNativeInstall(p, "codex", "default", NativeProfile{
		Guide:    []byte("Rules\n"),
		Settings: map[string]any{"mcp_servers": map[string]any{"one": server, "two": server}},
		Files: map[string][]byte{
			"skills/multi/SKILL.md":      []byte("ocp"),
			"skills/multi/docs/extra.md": []byte("ocp"),
			"skills/linked/SKILL.md":     []byte("ocp"),
			"skills/linked/a.md":         []byte("ocp"),
		},
	})
	found := new(ConflictError)
	if !errors.As(err, &found) {
		t.Fatalf("err = %v", err)
	}
	skillsDir := filepath.Join(home, ".agents", "skills")
	want := []string{
		`codex mcp_servers "one" already exists and is not owned by OCP; remove it or make it identical`,
		`codex mcp_servers "two" already exists and is not owned by OCP; remove it or make it identical`,
		"refusing symlink destination: " + filepath.Join(skillsDir, "linked"),
		"skill " + filepath.Join(skillsDir, "multi") + " already exists and is not owned by OCP; remove it or make it identical",
		filepath.Join(home, ".codex", "AGENTS.md") + " contains an unowned OCP instruction block",
	}
	if !reflect.DeepEqual(found.Conflicts, want) {
		t.Fatalf("conflicts = %q", found.Conflicts)
	}
}
