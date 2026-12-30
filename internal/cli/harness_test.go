package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nando/ocp/internal/ocp"
	"github.com/pelletier/go-toml/v2"
)

const harnessConfig = `version: 1
harnesses: [opencode, claude, codex]
config:
  model:
    opencode: openai/gpt-5
    claude: sonnet
    codex: gpt-5
instructions: [guide.md]
skills: [check]
agents:
  review:
    file: agents/review.md
`

func harnessFixture(t *testing.T, setup bool) (ocp.Paths, string, *Runner, *bytes.Buffer) {
	t.Helper()
	p := testPaths(t)
	p.Home = t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	source := t.TempDir()
	write(t, filepath.Join(source, "ocp.yaml"), harnessConfig)
	write(t, filepath.Join(source, "guide.md"), "Shared harness instructions.\n")
	write(t, filepath.Join(source, "skills/check/SKILL.md"), "---\nname: check\ndescription: Check changes\n---\nCheck carefully.\n")
	write(t, filepath.Join(source, "agents/review.md"), "---\ndescription: Review changes\n---\nReview carefully.\n")
	out := new(bytes.Buffer)
	r := runner(p, out)
	if setup {
		harnessRun(t, r, "setup", "--source", source)
	} else if err := ocp.SaveState(p, ocp.State{Source: source}); err != nil {
		t.Fatal(err)
	}
	return p, source, r, out
}

func harnessRun(t *testing.T, r *Runner, args ...string) {
	t.Helper()
	if err := r.Run(args); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
}

func TestHarnessSetupHonorsExistingLock(t *testing.T) {
	p := testPaths(t)
	source := t.TempDir()
	write(t, filepath.Join(source, "ocp.yaml"), "version: 1\n")
	release, err := ocp.AcquireLock(p)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var out bytes.Buffer
	if err := runner(p, &out).Run([]string{"setup", "--source", source}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("error=%v", err)
	}
	if state, err := ocp.LoadState(p); err != nil || state != nil {
		t.Fatalf("setup changed state: %v %v", state, err)
	}
}

func TestHarnessSetupDoesNotRequireOpenCode(t *testing.T) {
	p, source, r, _ := harnessFixture(t, false)
	write(t, filepath.Join(source, "ocp.yaml"), strings.Replace(harnessConfig, "[opencode, claude, codex]", "[claude, codex]", 1))
	r.defaults()
	if err := r.setupRun(p, source, true, "", false, false, false, ""); err != nil {
		t.Fatal(err)
	}
	harnessState(t, p, "claude", "codex")
}

func TestHarnessSetupFailureCanRecoverWithBrokenSource(t *testing.T) {
	p, source, r, _ := harnessFixture(t, false)
	if err := os.Remove(p.StateFile); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(source, "ocp.yaml"), "version: 1\nharnesses: [claude]\nconfig:\n  model: anthropic/claude-sonnet\n")
	root := filepath.Join(p.Home, ".claude")
	if err := os.Mkdir(root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	err := r.Run([]string{"setup", "--source", source})
	if err == nil {
		t.Skip("filesystem permissions do not prevent writes for this user")
	}
	state, err := ocp.LoadState(p)
	if err != nil || state == nil {
		t.Fatalf("bootstrap was not registered: %v %v", state, err)
	}
	pending := filepath.Join(filepath.Dir(p.StateFile), "native-claude.json.pending")
	if _, err := os.Stat(pending); err != nil {
		t.Fatalf("no recovery journal: %v", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(source, "ocp.yaml"), "invalid: [")
	harnessRun(t, r, "apply", "--recover", "--harness", "claude")
	harnessState(t, p, "claude")
}

func TestHarnessSkippedOpenCodeKeepsItsPinnedArtifacts(t *testing.T) {
	p, source, r, _ := harnessFixture(t, true)
	oldLink, err := os.Readlink(p.OpenCode)
	if err != nil {
		t.Fatal(err)
	}
	before := harnessRead(t, filepath.Join(p.OpenCode, "opencode.json"))
	text := strings.Replace(harnessConfig, "    file: agents/review.md\n", "    file: agents/review.md\n    model: {claude: sonnet, codex: gpt-5}\n", 1)
	write(t, filepath.Join(source, "ocp.yaml"), text)
	write(t, filepath.Join(source, "guide.md"), "Updated shared guide\n")
	harnessRun(t, r, "apply")
	if link, err := os.Readlink(p.OpenCode); err != nil || link != oldLink {
		t.Fatalf("OpenCode moved: %q %v", link, err)
	}
	if got := harnessRead(t, filepath.Join(p.OpenCode, "opencode.json")); !bytes.Equal(got, before) {
		t.Fatal("skipped OpenCode artifacts changed")
	}
	if !bytes.Contains(harnessRead(t, filepath.Join(p.Home, ".claude", "CLAUDE.md")), []byte("Updated shared guide")) {
		t.Fatal("compatible Claude target did not update")
	}
}

func harnessRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Include symlink destinations without following them, so ownership links and
// unrelated native files are both checked for accidental changes.
func harnessSnapshot(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if os.IsNotExist(err) && path == root {
				return nil
			}
			if err != nil {
				return err
			}
			if entry.Type()&os.ModeSymlink != 0 {
				link, err := os.Readlink(path)
				result[path] = "link:" + link
				return err
			}
			if entry.Name() == "activity.json" {
				// How the last attempt went is recorded even when it was refused.
				return nil
			}
			if entry.IsDir() {
				result[path] = "directory"
			} else {
				result[path] = string(harnessRead(t, path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func harnessUnchanged(t *testing.T, before map[string]string, roots ...string) {
	t.Helper()
	if after := harnessSnapshot(t, roots...); !reflect.DeepEqual(before, after) {
		t.Errorf("files/state changed: before=%v after=%v", before, after)
	}
}

// harnessState checks that exactly the named harnesses run OCP's setup.
func harnessState(t *testing.T, p ocp.Paths, want ...string) {
	t.Helper()
	var got []string
	for _, h := range []string{"opencode", "claude", "codex"} {
		installed, err := harnessInstalled(p, h)
		if err != nil {
			t.Fatal(err)
		}
		if installed {
			got = append(got, h)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("installed in %v, want %v", got, want)
	}
}

func TestHarnessSetupPortableFilesAndModels(t *testing.T) {
	p, source, _, _ := harnessFixture(t, true)
	harnessState(t, p, "opencode", "claude", "codex")
	for _, item := range []struct{ path, model string }{
		{filepath.Join(p.Current, "default", "opencode.json"), "openai/gpt-5"},
		{filepath.Join(p.Home, ".claude/settings.json"), "sonnet"},
		{filepath.Join(p.Home, ".codex/config.toml"), "gpt-5"},
	} {
		var settings map[string]any
		data := harnessRead(t, item.path)
		var err error
		if strings.HasSuffix(item.path, ".toml") {
			err = toml.Unmarshal(data, &settings)
		} else {
			err = json.Unmarshal(data, &settings)
		}
		if err != nil || settings["model"] != item.model {
			t.Errorf("%s: model=%v want %s, error=%v", item.path, settings["model"], item.model, err)
		}
	}
	for _, path := range []string{".claude/CLAUDE.md", ".codex/AGENTS.md"} {
		if got := string(harnessRead(t, filepath.Join(p.Home, path))); !strings.Contains(got, "Shared harness instructions.") {
			t.Errorf("%s missing shared instructions: %q", path, got)
		}
	}
	for _, home := range []string{".claude", ".agents"} {
		got := harnessRead(t, filepath.Join(p.Home, home, "skills/check/SKILL.md"))
		want := harnessRead(t, filepath.Join(source, "skills/check/SKILL.md"))
		if !bytes.Equal(got, want) {
			t.Errorf("%s skill differs from portable source", home)
		}
	}
	for _, path := range []string{".claude/agents/review.md", ".codex/agents/review.toml"} {
		got := string(harnessRead(t, filepath.Join(p.Home, path)))
		if !strings.Contains(got, "Review changes") || !strings.Contains(got, "Review carefully.") {
			t.Errorf("%s missing shared agent description/body: %s", path, got)
		}
	}
}

func TestHarnessForeignModelStillAppliesTheRest(t *testing.T) {
	p, source, r, out := harnessFixture(t, true)
	r.Err = out
	out.Reset()
	text := strings.Replace(harnessConfig, "  model:\n    opencode: openai/gpt-5\n    claude: sonnet\n    codex: gpt-5\n", "  model: openai/gpt-5\n", 1)
	write(t, filepath.Join(source, "ocp.yaml"), text)
	harnessRun(t, r, "apply", "--harness", "claude")
	if !strings.Contains(out.String(), "kept its own model") {
		t.Errorf("missing model warning: %s", out.String())
	}
	if data, err := os.ReadFile(filepath.Join(p.Home, ".claude/settings.json")); err == nil && bytes.Contains(data, []byte("model")) {
		t.Errorf("Claude settings carry a model OCP could not translate: %s", data)
	}
	if !bytes.Contains(harnessRead(t, filepath.Join(p.Home, ".claude/CLAUDE.md")), []byte("Shared harness instructions")) {
		t.Error("shared instructions were not applied")
	}
}

func TestHarnessInvalidSourceMakesNoWrites(t *testing.T) {
	p, source, r, _ := harnessFixture(t, true)
	write(t, filepath.Join(source, "agents/review.md"), "---\ndescription: Review changes\nmodel: [broken]\n---\nReview carefully.\n")
	roots := []string{p.Home, p.Data, filepath.Dir(p.StateFile)}
	before := harnessSnapshot(t, roots...)
	if err := r.Run([]string{"apply", "--harness", "claude"}); err == nil || !strings.Contains(err.Error(), "review") {
		t.Errorf("expected invalid review agent, got %v", err)
	}
	harnessUnchanged(t, before, roots...)
}

func TestHarnessPreviewNoNativeWrites(t *testing.T) {
	p, source, r, out := harnessFixture(t, false)
	roots := []string{p.Home, p.Data, filepath.Dir(p.StateFile), source}
	before := harnessSnapshot(t, roots...)
	harnessRun(t, r, "apply", "--preview")
	for _, harness := range []string{"opencode", "claude", "codex"} {
		if !strings.Contains(out.String(), harness+": would be updated") {
			t.Errorf("missing %s preview: %s", harness, out.String())
		}
	}
	harnessUnchanged(t, before, roots...)
}

func TestHarnessPreviewSaysWhenNothingChanges(t *testing.T) {
	_, source, r, out := harnessFixture(t, true)
	harnessRun(t, r, "apply")
	out.Reset()
	harnessRun(t, r, "apply", "--preview")
	for _, harness := range []string{"opencode", "claude", "codex"} {
		if !strings.Contains(out.String(), harness+": no changes") {
			t.Errorf("%s: %s", harness, out.String())
		}
	}
	write(t, filepath.Join(source, "agents/review.md"), "---\ndescription: Review changes\n---\nReview twice.\n")
	out.Reset()
	harnessRun(t, r, "apply", "--preview")
	for _, harness := range []string{"opencode", "claude", "codex"} {
		if !strings.Contains(out.String(), harness+": would be updated") {
			t.Errorf("%s: %s", harness, out.String())
		}
	}
}

func TestHarnessRepeatedScopedApplyAndReset(t *testing.T) {
	p, source, r, _ := harnessFixture(t, true)
	for i := 0; i < 2; i++ {
		harnessRun(t, r, "apply", "--harness", "claude", "--harness", "codex")
		harnessState(t, p, "opencode", "claude", "codex")
	}
	roots := []string{source, p.StateFile, filepath.Join(p.Home, ".codex"), filepath.Join(p.Home, ".agents"), filepath.Join(filepath.Dir(p.StateFile), "native-codex.json"), p.Data}
	before := harnessSnapshot(t, roots...)
	harnessRun(t, r, "reset", "--harness", "claude")
	harnessUnchanged(t, before, roots...)
	harnessState(t, p, "opencode", "codex")
	if _, err := os.Lstat(filepath.Join(p.Home, ".claude/agents/review.md")); !os.IsNotExist(err) {
		t.Errorf("reset retained managed Claude agent: %v", err)
	}
}

func TestHarnessRepeatedApplyAllTargets(t *testing.T) {
	p, _, r, _ := harnessFixture(t, true)
	for i := 0; i < 2; i++ {
		harnessRun(t, r, "apply")
		harnessState(t, p, "opencode", "claude", "codex")
	}
}

func TestHarnessListsConflictsOfEveryHarnessAndWritesNothing(t *testing.T) {
	p, source, r, _ := harnessFixture(t, false)
	files := []string{".claude/agents/review.md", ".codex/agents/review.toml"}
	for _, f := range files {
		write(t, filepath.Join(p.Home, f), "User-owned agent\n")
	}
	roots := []string{p.Home, p.Data, filepath.Dir(p.StateFile), source}
	before := harnessSnapshot(t, roots...)
	for _, args := range [][]string{{"apply", "--preview"}, {"apply"}} {
		err := r.Run(args)
		if err == nil || !strings.Contains(err.Error(), "2 conflicts to resolve first") {
			t.Fatalf("%v: %v", args, err)
		}
		for _, f := range files {
			if !strings.Contains(err.Error(), filepath.Join(p.Home, f)) {
				t.Errorf("%v does not name %s: %v", args, f, err)
			}
		}
	}
	harnessUnchanged(t, before, roots...)
}

func TestHarnessNativeCollisionPreflightAvoidsOtherTargetWrites(t *testing.T) {
	for _, collision := range []string{".claude/agents/review.md", ".codex/agents/review.toml"} {
		t.Run(collision, func(t *testing.T) {
			p, source, r, _ := harnessFixture(t, false)
			write(t, filepath.Join(p.Home, collision), "User-owned agent\n")
			roots := []string{p.Home, p.Data, filepath.Dir(p.StateFile), source}
			before := harnessSnapshot(t, roots...)
			if err := r.Run([]string{"apply"}); err == nil {
				t.Error("expected native ownership collision")
			}
			harnessUnchanged(t, before, roots...)
		})
	}
}

func TestHarnessOnlyInstallsWhereAnEntryBelongs(t *testing.T) {
	p, source, r, out := harnessFixture(t, false)
	write(t, filepath.Join(source, "ocp.yaml"), `version: 1
harnesses: [opencode, claude, codex]
instructions:
  - guide.md
  - {file: claude-only.md, only: {harness: claude}}
skills:
  - {skill: check, only: {harness: codex}}
agents:
  review: {file: agents/review.md, only: {machine: elsewhere}}
config:
  mcp:
    servers:
      tools: {type: local, command: [tools], only: {harness: [opencode, codex]}}
`)
	write(t, filepath.Join(source, "claude-only.md"), "For Claude alone.\n")
	harnessRun(t, r, "apply")
	if strings.Contains(out.String(), "Warning") {
		t.Errorf("limits must not warn: %s", out.String())
	}
	for path, want := range map[string]bool{
		filepath.Join(p.Home, ".claude/CLAUDE.md"): true,
		filepath.Join(p.Home, ".codex/AGENTS.md"):  false,
		filepath.Join(p.OpenCode, "AGENTS.md"):     false,
	} {
		if got := bytes.Contains(harnessRead(t, path), []byte("For Claude alone.")); got != want {
			t.Errorf("%s has the Claude instructions = %v, want %v", path, got, want)
		}
	}
	for path, want := range map[string]bool{
		filepath.Join(p.Home, ".agents/skills/check"):      true,
		filepath.Join(p.Home, ".claude/skills/check"):      false,
		filepath.Join(p.OpenCode, "skills/check"):          false,
		filepath.Join(p.Home, ".claude/agents/review.md"):  false,
		filepath.Join(p.Home, ".codex/agents/review.toml"): false,
	} {
		if _, err := os.Lstat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", path, err == nil, want)
		}
	}
	native := harnessRead(t, filepath.Join(p.OpenCode, "opencode.json"))
	if !bytes.Contains(native, []byte(`"tools"`)) || bytes.Contains(native, []byte(`"only"`)) {
		t.Errorf("opencode.json: %s", native)
	}
}

func TestHarnessListOfOneMachine(t *testing.T) {
	p, source, r, _ := harnessFixture(t, false)
	if err := ocp.SaveState(p, ocp.State{Source: source, Machine: "mac"}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(source, "ocp.yaml"), harnessConfig+"machines:\n  mac:\n    harnesses: [claude]\n")
	harnessRun(t, r, "apply")
	if got := installedHarnesses(p); !reflect.DeepEqual(got, []string{"claude"}) {
		t.Fatalf("installed = %v", got)
	}
}
