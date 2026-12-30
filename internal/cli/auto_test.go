package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nando/ocp/internal/ocp"
)

// machine is one computer sharing a source through a bare repository.
type machine struct {
	t      *testing.T
	p      ocp.Paths
	source string
	out    bytes.Buffer
	sent   []string // messages to the notify command
	ran    []string // systemctl and launchctl calls
	deaf   bool     // the notify command fails
	r      *Runner
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newMachine(t *testing.T, bare, name string) *machine {
	t.Helper()
	m := &machine{t: t, p: testPaths(t), source: filepath.Join(t.TempDir(), name)}
	m.p.Home = t.TempDir()
	m.p.ConfigHome = filepath.Join(m.p.Home, ".config")
	gitRun(t, ".", "clone", "-q", bare, m.source)
	gitRun(t, m.source, "config", "user.name", "Test")
	gitRun(t, m.source, "config", "user.email", "test@example.com")
	if _, err := os.Stat(filepath.Join(m.source, "ocp.yaml")); err != nil {
		write(t, filepath.Join(m.source, "ocp.yaml"), "version: 1\nharnesses: [codex]\n")
		gitRun(t, m.source, "add", "-A")
		gitRun(t, m.source, "commit", "-qm", "start")
		gitRun(t, m.source, "push", "-q", "-u", "origin", "HEAD")
	}
	m.r = runner(m.p, &m.out)
	m.r.OS = "linux"
	m.r.Command = func(stdin, command string, args ...string) error {
		if command == "sh" {
			if m.deaf {
				return errors.New("no route")
			}
			m.sent = append(m.sent, stdin)
			return nil
		}
		m.ran = append(m.ran, command+" "+strings.Join(args, " "))
		return nil
	}
	m.run("setup", "--source", m.source, "--machine", name)
	return m
}

func (m *machine) run(args ...string) string {
	m.t.Helper()
	m.out.Reset()
	if err := m.r.Run(args); err != nil {
		m.t.Fatalf("ocp %v: %v\n%s", args, err, m.out.String())
	}
	return m.out.String()
}

func (m *machine) fail(args ...string) string {
	m.t.Helper()
	m.out.Reset()
	err := m.r.Run(args)
	if err == nil {
		m.t.Fatalf("ocp %v succeeded:\n%s", args, m.out.String())
	}
	return err.Error()
}

// edit writes a source file that has already rested long enough.
func (m *machine) edit(name, text string) {
	m.t.Helper()
	path := filepath.Join(m.source, name)
	write(m.t, path, text)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) model() string {
	b, _ := os.ReadFile(filepath.Join(m.p.Home, ".codex", "config.toml"))
	return strings.TrimSpace(string(b))
}

func twoMachines(t *testing.T) (a, b *machine) {
	t.Helper()
	t.Setenv("CODEX_HOME", "")
	bare := filepath.Join(t.TempDir(), "remote.git")
	gitRun(t, ".", "init", "-q", "--bare", bare)
	return newMachine(t, bare, "windy"), newMachine(t, bare, "laptop")
}

func withModel(name string) string {
	return "version: 1\nharnesses: [codex]\nconfig: {model: {codex: " + name + "}}\n"
}

func TestAutoRunCarriesChangesAndTellsOnlyTheReceiver(t *testing.T) {
	a, b := twoMachines(t)
	installFakeOCP(t)
	a.run("auto", "on", "--notify", "send")
	b.run("auto", "on", "--notify", "send")
	if len(a.sent) != 1 || !strings.Contains(a.sent[0], "windy will report here") {
		t.Fatalf("test message = %q", a.sent)
	}
	a.sent, b.sent = nil, nil

	// An edit still in progress is left alone.
	write(t, filepath.Join(a.source, "ocp.yaml"), withModel("one"))
	if out := a.run("auto", "run"); !strings.Contains(out, "edited in the last few minutes") {
		t.Fatalf("busy run: %s", out)
	}
	a.edit("ocp.yaml", withModel("one"))
	a.run("auto", "run")
	b.run("auto", "run")
	if a.model() != `model = "one"` || b.model() != `model = "one"` {
		t.Fatalf("models: %q, %q", a.model(), b.model())
	}
	if len(a.sent) != 0 || len(b.sent) != 1 || !strings.Contains(b.sent[0], "applied 1 change on laptop:\n- sync from windy: ocp.yaml") {
		t.Fatalf("messages: %q, %q", a.sent, b.sent)
	}
	b.run("auto", "run")
	if len(b.sent) != 1 {
		t.Fatalf("a quiet run sent %q", b.sent[1:])
	}
	a.run("auto", "run")
	if out := a.run("status"); !strings.Contains(out, "laptop: up to date") || !strings.Contains(out, "Automatic sync: every 15m") {
		t.Fatalf("status: %s", out)
	}
	if out := a.run("status", "--json"); !strings.Contains(out, `"machine": "laptop"`) || !strings.Contains(out, `"last_sync"`) {
		t.Fatalf("status json: %s", out)
	}
	// Reports never touch the branch.
	if n := gitRun(t, a.source, "rev-list", "--count", "@{upstream}"); n != "2" {
		t.Fatalf("branch has %s commits", n)
	}
}

func TestAutoRunReportsAProblemOnceAndItsEnd(t *testing.T) {
	a, _ := twoMachines(t)
	installFakeOCP(t)
	a.run("auto", "on", "--notify", "send")
	a.sent = nil
	a.edit("ocp.yaml", "version: 1\nharnesses: [codex]\nwrong: 1\n")
	a.deaf = true
	a.fail("auto", "run")
	a.deaf = false
	a.fail("auto", "run") // The undelivered message is sent now.
	a.fail("auto", "run")
	if len(a.sent) != 1 || !strings.Contains(a.sent[0], "could not sync on windy") {
		t.Fatalf("messages = %q", a.sent)
	}
	a.edit("ocp.yaml", withModel("fixed"))
	a.run("auto", "run")
	if len(a.sent) != 2 || !strings.Contains(a.sent[1], "syncs again") || a.model() != `model = "fixed"` {
		t.Fatalf("messages = %q, model %q", a.sent, a.model())
	}
	// Being offline is normal for a while.
	gitRun(t, a.source, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	for i := 1; i < tolerated; i++ {
		a.run("auto", "run")
	}
	if len(a.sent) != 2 {
		t.Fatalf("offline reported too early: %q", a.sent[2:])
	}
	a.fail("auto", "run")
	if len(a.sent) != 3 {
		t.Fatalf("offline never reported: %q", a.sent)
	}
}

func TestAutoRunTakesBackAConflictingMerge(t *testing.T) {
	a, b := twoMachines(t)
	a.edit("ocp.yaml", withModel("one"))
	a.run("sync")
	b.edit("ocp.yaml", withModel("two"))
	b.fail("auto", "run")
	if text, _ := os.ReadFile(filepath.Join(b.source, "ocp.yaml")); string(text) != withModel("two") {
		t.Fatalf("source left as:\n%s", text)
	}
	if out := gitRun(t, b.source, "status", "--porcelain"); out != "" {
		t.Fatalf("left dirty: %s", out)
	}
}

func TestUndoReachesEveryMachine(t *testing.T) {
	a, b := twoMachines(t)
	for _, model := range []string{"one", "second", "three"} {
		a.edit("ocp.yaml", withModel(model))
		a.run("sync")
	}
	if out := a.run("undo", "--preview"); !strings.Contains(out, "Would undo") || a.model() != `model = "three"` {
		t.Fatalf("preview: %s", out)
	}
	a.run("undo")
	a.run("undo") // Walks back rather than bringing "three" back.
	if a.model() != `model = "one"` {
		t.Fatalf("after two undos: %q\n%s", a.model(), gitRun(t, a.source, "log", "-p", "--format=== %h %s | %b"))
	}
	b.run("sync")
	if b.model() != `model = "one"` {
		t.Fatalf("other machine: %q", b.model())
	}
	history := strings.Split(a.run("history"), "\n")
	if !strings.Contains(history[0], "undo: sync from windy") || !strings.Contains(history[2], "(undone)") {
		t.Fatalf("history:\n%s", strings.Join(history, "\n"))
	}
	// Undoing the newest undo brings "two" back.
	a.run("undo", strings.Fields(history[0])[0])
	if a.model() != `model = "second"` {
		t.Fatalf("after redo: %q", a.model())
	}

	write(t, filepath.Join(a.source, "note.md"), "draft")
	if msg := a.fail("undo"); !strings.Contains(msg, "uncommitted changes") {
		t.Fatalf("dirty undo: %s", msg)
	}
	os.Remove(filepath.Join(a.source, "note.md"))
	first := gitRun(t, a.source, "rev-list", "--reverse", "HEAD")
	second := strings.Split(first, "\n")[1]
	if msg := a.fail("undo", second[:10]); !strings.Contains(msg, "cannot be undone on its own") {
		t.Fatalf("overlapping undo: %s", msg)
	}
	if out := gitRun(t, a.source, "status", "--porcelain"); out != "" {
		t.Fatalf("failed undo left: %s", out)
	}
	if msg := a.fail("undo", "abc"); !strings.Contains(msg, "no recent change") {
		t.Fatalf("unknown change: %s", msg)
	}
}

func TestAutoOnAndOffSchedule(t *testing.T) {
	a, _ := twoMachines(t)
	installFakeOCP(t)
	a.run("auto", "on", "--every", "30m", "--notify", "send")
	timer, err := os.ReadFile(filepath.Join(a.p.ConfigHome, "systemd/user/ocp-sync.timer"))
	if err != nil || !strings.Contains(string(timer), "OnUnitActiveSec=1800s") {
		t.Fatalf("timer = %s, %v", timer, err)
	}
	service, _ := os.ReadFile(filepath.Join(a.p.ConfigHome, "systemd/user/ocp-sync.service"))
	if !strings.Contains(string(service), `/ocp" auto run`) || !strings.Contains(string(service), `Environment="PATH=`) {
		t.Fatalf("service = %s", service)
	}
	a.run("auto", "on", "--every", "1h")
	if out := a.run("auto"); !strings.Contains(out, "every 1h") || !strings.Contains(out, "Messages: send") {
		t.Fatalf("the notify command was forgotten: %s", out)
	}
	a.run("auto", "off")
	if _, err := os.Stat(filepath.Join(a.p.ConfigHome, "systemd/user/ocp-sync.timer")); !os.IsNotExist(err) {
		t.Fatalf("timer left behind: %v", err)
	}
	if out := a.run("auto"); !strings.Contains(out, "Automatic sync: off") {
		t.Fatal(out)
	}
	a.deaf = true
	if msg := a.fail("auto", "on", "--notify", "send"); !strings.Contains(msg, "nothing was changed") {
		t.Fatal(msg)
	}
	a.r.OS = "darwin"
	a.run("auto", "on")
	plist, err := os.ReadFile(agentFile(a.p))
	if err != nil || !strings.Contains(string(plist), "<integer>900</integer>") || !strings.Contains(a.ran[len(a.ran)-1], "launchctl bootstrap gui/") {
		t.Fatalf("plist = %s, %v, ran %q", plist, err, a.ran)
	}
}

// installFakeOCP makes the test binary look installed, since the schedule
// refuses to point at a temporary build.
func installFakeOCP(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(dir, "ocp")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
