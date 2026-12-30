package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nando/ocp/internal/ocp"
)

func testPaths(t *testing.T) ocp.Paths {
	t.Helper()
	root := t.TempDir()
	return ocp.Paths{OpenCode: filepath.Join(root, "config", "opencode"), Data: filepath.Join(root, "data", "ocp"), Releases: filepath.Join(root, "data", "ocp", "releases"), Current: filepath.Join(root, "data", "ocp", "current"), StateFile: filepath.Join(root, "state", "ocp", "state.json"), LockFile: filepath.Join(root, "config", ".opencode.ocp.lock")}
}
func runner(p ocp.Paths, out *bytes.Buffer) *Runner {
	return &Runner{In: strings.NewReader(""), Out: out, Err: out, Paths: func() (ocp.Paths, error) { return p, nil }}
}
func write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSetupApplyStatusAndReset(t *testing.T) {
	p := testPaths(t)
	source := filepath.Join(t.TempDir(), "source")
	write(t, filepath.Join(source, "ocp.yaml"), "version: 1\nconfig:\n  model: old\n")
	var out bytes.Buffer
	r := runner(p, &out)
	if err := r.Run([]string{"setup", "--source", source}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Setup complete") {
		t.Fatalf("setup output: %s", out.String())
	}
	write(t, filepath.Join(source, "ocp.yaml"), "version: 1\nconfig:\n  model: new\n")
	if err := r.Run([]string{"apply"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(p.OpenCode, "opencode.json")); err != nil || !strings.Contains(string(b), `"new"`) {
		t.Fatalf("OpenCode config = %q, %v", b, err)
	}
	out.Reset()
	if err := r.Run([]string{"status"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Auto-commit: true") || !strings.Contains(out.String(), "opencode: installed") {
		t.Fatalf("status: %s", out.String())
	}
	if err := r.Run([]string{"reset"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("reset deleted source: %v", err)
	}
}

func TestRemovedProfileCommandsAndSourcesExplainThemselves(t *testing.T) {
	p := testPaths(t)
	source := filepath.Join(t.TempDir(), "source")
	write(t, filepath.Join(source, "ocp.yaml"), "version: 1\nprofiles:\n  default: {}\n")
	var out bytes.Buffer
	r := runner(p, &out)
	for _, command := range []string{"use", "run", "list"} {
		if err := r.Run([]string{command, "deep"}); err == nil || !strings.Contains(err.Error(), "removed together with profiles") {
			t.Errorf("%s: %v", command, err)
		}
	}
	if err := r.Run([]string{"setup", "--source", source}); err == nil || !strings.Contains(err.Error(), "no longer has profiles") {
		t.Errorf("setup: %v", err)
	}
	if _, err := os.Lstat(p.OpenCode); !os.IsNotExist(err) {
		t.Errorf("a refused source must change nothing: %v", err)
	}
}

func TestApplyRefusesDriftWithoutForce(t *testing.T) {
	p := testPaths(t)
	source := filepath.Join(t.TempDir(), "source")
	write(t, filepath.Join(source, "ocp.yaml"), "version: 1\n")
	var out bytes.Buffer
	r := runner(p, &out)
	if err := r.Run([]string{"setup", "--source", source}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(p.Current, "default", "opencode.json"), "{}\nchanged\n")
	err := r.Run([]string{"apply"})
	if err == nil || !strings.Contains(err.Error(), "rerun with --force") {
		t.Fatalf("drift error = %v", err)
	}
	if err := r.Run([]string{"apply", "--force"}); err != nil {
		t.Fatal(err)
	}
}

func TestImportBasic(t *testing.T) {
	p := testPaths(t)
	input := filepath.Join(t.TempDir(), "open")
	write(t, filepath.Join(input, "opencode.json"), `{"model":"x","unknown":{"a":1}}`)
	write(t, filepath.Join(input, "AGENTS.md"), "rules\n")
	write(t, filepath.Join(input, "agents", "worker.md"), "agent\n")
	write(t, filepath.Join(input, "skills", "demo", "SKILL.md"), "skill\n")
	source := filepath.Join(t.TempDir(), "source")
	var out bytes.Buffer
	r := runner(p, &out)
	if err := r.Run([]string{"import", "--source", source, input}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(source, "ocp.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "unknown:") {
		t.Fatalf("import did not preserve config: %s", b)
	}
}

func TestSelectSingle(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "select by number",
			input: "1\n",
			want:  "alpha",
		},
		{
			name:  "select second profile",
			input: "2\n",
			want:  "beta",
		},
		{
			name:  "skip with blank line",
			input: "\n",
			want:  "",
		},
		{
			name:  "invalid then valid",
			input: "5\n1\n",
			want:  "alpha",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			profiles := []string{"alpha", "beta", "gamma"}
			in := strings.NewReader(tt.input)
			var out, err bytes.Buffer
			r := &Runner{In: in, Out: &out, Err: &err}
			result, e := r.selectSingle(profiles, "Test menu:")
			if e != nil {
				t.Fatalf("unexpected error: %v", e)
			}
			if result != tt.want {
				t.Fatalf("got %q, want %q", result, tt.want)
			}
		})
	}
}
