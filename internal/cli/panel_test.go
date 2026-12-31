package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nando/ocp/internal/config"
)

type panelClient struct {
	t *testing.T
	h http.Handler
}

func (c panelClient) do(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	q := httptest.NewRequest(method, "http://127.0.0.1:7420"+path, strings.NewReader(body))
	for k, v := range headers {
		if k == "Host" {
			q.Host = v
		} else {
			q.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, q)
	return w
}

func (c panelClient) post(path string, body any, status int) string {
	c.t.Helper()
	b, _ := json.Marshal(body)
	w := c.do("POST", path, string(b), map[string]string{"Origin": "http://127.0.0.1:7420", "X-OCP": "panel"})
	if w.Code != status {
		c.t.Fatalf("%s = %d %s, want %d", path, w.Code, w.Body, status)
	}
	return w.Body.String()
}

func (c panelClient) state() panelState {
	c.t.Helper()
	w := c.do("GET", "/api/state", "", nil)
	var s panelState
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != 200 {
		c.t.Fatalf("state = %d %s", w.Code, w.Body)
	}
	return s
}

const panelSource = `version: 1
harnesses: [claude, codex]
# keep this comment
instructions: [a.md]
skills:
  - tidy
`

func panelFor(t *testing.T) (*machine, *machine, panelClient) {
	t.Helper()
	a, b := twoMachines(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	b.run("sync")
	write(t, filepath.Join(a.source, "a.md"), "Be brief.\n")
	write(t, filepath.Join(a.source, "private.txt"), "not part of the setup\n")
	write(t, filepath.Join(a.source, "skills/tidy/SKILL.md"), "---\nname: tidy\ndescription: d\n---\nx\n")
	a.edit("ocp.yaml", panelSource)
	a.run("sync")
	return a, b, panelClient{t, a.r.panelHandler(a.p)}
}

func TestPanelLimitsRemovesAndUndoes(t *testing.T) {
	a, b, c := panelFor(t)
	s := c.state()
	if len(s.Entries) != 2 || len(s.Harnesses) != 2 || s.Error != "" || strings.Join(s.Files, " ") != "ocp.yaml a.md skills/tidy/SKILL.md" {
		t.Fatalf("state = %+v", s)
	}
	if m := s.Machines; len(m) != 2 || m[0].Machine != "laptop" || m[0].State != "behind" || !m[1].Current || m[1].State != "current" {
		t.Fatalf("machines = %+v", m)
	}
	// An unrelated edit in progress must not be committed under this change.
	write(t, filepath.Join(a.source, "private.txt"), "draft\n")
	skill := s.Entries[1]
	c.post("/api/limits", map[string]any{"hash": s.Hash, "changes": []limitChange{{skill.ID, config.Only{Harness: []string{"claude"}}}}}, 200)
	text, _ := os.ReadFile(filepath.Join(a.source, "ocp.yaml"))
	if want := strings.Replace(panelSource, "- tidy", "- {skill: tidy, only: {harness: claude}}", 1); string(text) != want {
		t.Fatalf("source:\n%s", text)
	}
	claude, codex := filepath.Join(a.p.Home, ".claude/skills/tidy/SKILL.md"), filepath.Join(a.p.Home, ".agents/skills/tidy/SKILL.md")
	if _, err := os.Stat(claude); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(codex); !os.IsNotExist(err) {
		t.Fatalf("codex still has the skill: %v", err)
	}
	var change string
	for _, h := range c.state().History {
		if h.Subject == "tidy only for claude" {
			if strings.Join(h.Files, " ") != "ocp.yaml" {
				t.Fatalf("change swept along %v", h.Files)
			}
			change = h.ID
		}
	}
	if change == "" {
		t.Fatalf("history = %+v", c.state().History)
	}
	// The page still holds the old version.
	if msg := c.post("/api/remove", map[string]any{"hash": s.Hash, "id": skill.ID}, http.StatusConflict); !strings.Contains(msg, "changed since") {
		t.Fatal(msg)
	}
	c.post("/api/undo", map[string]any{"id": change}, 200)
	if _, err := os.Stat(codex); err != nil {
		t.Fatalf("undo did not reach codex: %v", err)
	}
	s = c.state()
	c.post("/api/remove", map[string]any{"hash": s.Hash, "id": s.Entries[1].ID}, 200)
	b.run("sync")
	if text, _ := os.ReadFile(filepath.Join(b.source, "ocp.yaml")); strings.Contains(string(text), "tidy") {
		t.Fatalf("other machine:\n%s", text)
	}
}

func TestPanelFilesAreCheckedAndConfined(t *testing.T) {
	a, _, c := panelFor(t)
	for _, name := range []string{"private.txt", "../x", "/etc/passwd", ".git/config"} {
		if w := c.do("GET", "/api/file?name="+name, "", nil); w.Code != http.StatusNotFound {
			t.Fatalf("%s = %d %s", name, w.Code, w.Body)
		}
	}
	read := func(name string) map[string]string {
		var f map[string]string
		_ = json.Unmarshal(c.do("GET", "/api/file?name="+name, "", nil).Body.Bytes(), &f)
		return f
	}
	f := read("ocp.yaml")
	if msg := c.post("/api/file", map[string]string{"name": "ocp.yaml", "text": "version: 1\nnope: 1\n", "hash": f["hash"]}, http.StatusUnprocessableEntity); !strings.Contains(msg, "not saved") {
		t.Fatal(msg)
	}
	if text, _ := os.ReadFile(filepath.Join(a.source, "ocp.yaml")); string(text) != panelSource {
		t.Fatalf("invalid text was kept:\n%s", text)
	}
	f = read("a.md")
	c.post("/api/file", map[string]string{"name": "a.md", "text": "Be kind.\n", "hash": f["hash"]}, 200)
	if b, _ := os.ReadFile(filepath.Join(a.p.Home, ".claude/CLAUDE.md")); !strings.Contains(string(b), "Be kind.") {
		t.Fatalf("not applied: %s", b)
	}
	// A listed file swapped for a link must not lead out of the source.
	os.Remove(filepath.Join(a.source, "a.md"))
	if err := os.Symlink(filepath.Join(a.source, "private.txt"), filepath.Join(a.source, "a.md")); err != nil {
		t.Fatal(err)
	}
	if w := c.do("GET", "/api/file?name=a.md", "", nil); w.Code == 200 {
		t.Fatalf("followed a link: %s", w.Body)
	}
	// A broken file can still be opened and repaired.
	os.Remove(filepath.Join(a.source, "a.md"))
	write(t, filepath.Join(a.source, "ocp.yaml"), "version: 1\nnope: 1\n")
	if s := c.state(); s.Error == "" || len(s.Files) != 1 {
		t.Fatalf("broken state = %+v", s)
	}
}

func TestPanelRefusesOtherSites(t *testing.T) {
	_, _, c := panelFor(t)
	good := map[string]string{"Origin": "http://127.0.0.1:7420", "X-OCP": "panel"}
	for name, headers := range map[string]map[string]string{
		"no origin":     {"X-OCP": "panel"},
		"other origin":  {"Origin": "http://evil.test", "X-OCP": "panel"},
		"no header":     {"Origin": good["Origin"]},
		"other host":    {"Host": "evil.test", "Origin": "http://evil.test", "X-OCP": "panel"},
		"lookalike":     {"Host": "ts.net.evil.test", "Origin": "http://ts.net.evil.test", "X-OCP": "panel"},
		"other port":    {"Origin": "http://127.0.0.1:9", "X-OCP": "panel"},
		"public number": {"Host": "8.8.8.8", "Origin": "http://8.8.8.8", "X-OCP": "panel"},
	} {
		if w := c.do("POST", "/api/sync", "{}", headers); w.Code != http.StatusForbidden {
			t.Errorf("%s = %d", name, w.Code)
		}
	}
	if w := c.do("GET", "/api/state", "", map[string]string{"Host": "evil.test"}); w.Code != http.StatusForbidden {
		t.Errorf("foreign host may read: %d", w.Code)
	}
	if w := c.do("GET", "/", "", map[string]string{"Host": "windy.example.ts.net:7420"}); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("tailnet page = %d", w.Code)
	}
}

func TestPanelAsksOtherMachinesToSync(t *testing.T) {
	a, b, c := panelFor(t)
	installFakeOCP(t)
	a.run("auto", "on")
	b.run("auto", "on")
	b.run("sync")
	asked := func() string {
		c.post("/api/refresh", map[string]any{}, 200)
		var names []string
		for _, m := range c.state().Machines {
			if m.Asked != nil {
				names = append(names, m.Machine)
			}
		}
		return strings.Join(names, " ")
	}
	if got := asked(); got != "" {
		t.Fatalf("waiting for %q before anything was asked", got)
	}
	c.post("/api/sync", map[string]any{}, 200)
	if got := asked(); got != "laptop" {
		t.Fatalf("after sync all, waiting for %q", got)
	}
	// The setup is up to date there, and it answers all the same.
	b.run("auto", "run")
	if got := asked(); got != "" {
		t.Fatalf("still waiting for %q", got)
	}
	c.post("/api/sync", map[string]any{"name": "laptop"}, 200)
	if got := asked(); got != "laptop" {
		t.Fatalf("after asking laptop, waiting for %q", got)
	}
	b.run("auto", "run")
	if got := asked(); got != "" {
		t.Fatalf("still waiting for %q", got)
	}
	c.post("/api/sync", map[string]any{"name": "../x"}, http.StatusBadRequest)
}
