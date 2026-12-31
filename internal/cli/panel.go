package cli

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nando/ocp/internal/color"
	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/ocp"
	"github.com/nando/ocp/internal/repository"
)

//go:embed web
var webFiles embed.FS

type panelOptions struct{ port int }

func configurePanel(f *flag.FlagSet, o *panelOptions) {
	f.IntVar(&o.port, "port", 7420, "port on this machine")
}

// panel serves the control panel on loopback until it is stopped.
func (r *Runner) panel(p ocp.Paths, args []string) error {
	var o panelOptions
	if err := parse("panel", args, func(f *flag.FlagSet) { configurePanel(f, &o) }); err != nil {
		return err
	}
	if _, err := sourceState(p); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", o.port))
	if err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "OCP panel: http://%s/\n", listener.Addr())
	server := &http.Server{Handler: r.panelHandler(p), ReadHeaderTimeout: 10 * time.Second}
	return server.Serve(listener)
}

type panelServer struct {
	r  *Runner
	p  ocp.Paths
	mu sync.Mutex // one change at a time
}

// panelError is a problem the person can act on, with its HTTP status.
type panelError struct {
	status int
	err    error
}

func (e panelError) Error() string { return e.err.Error() }

func (r *Runner) panelHandler(p ocp.Paths) http.Handler {
	s := &panelServer{r: r, p: p}
	assets, _ := fs.Sub(webFiles, "web")
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(assets))
	mux.HandleFunc("GET /api/state", s.handle(func(*http.Request) (any, error) { return s.state() }))
	mux.HandleFunc("GET /api/file", s.handle(func(q *http.Request) (any, error) { return s.readFile(q.URL.Query().Get("name")) }))
	mux.HandleFunc("POST /api/sync", s.change(s.sync))
	mux.HandleFunc("POST /api/refresh", s.change(s.refresh))
	mux.HandleFunc("POST /api/undo", s.change(s.undo))
	mux.HandleFunc("POST /api/limits", s.change(s.limits))
	mux.HandleFunc("POST /api/remove", s.change(s.remove))
	mux.HandleFunc("POST /api/file", s.change(s.writeFile))
	return guard(mux)
}

// guard keeps other websites out. The panel has no login: it listens on
// loopback, and whoever can reach it (this user, or their tailnet) may use it.
// A page elsewhere must not be able to drive it through the person's browser.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		host := q.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && !strings.HasSuffix(host, ".ts.net") && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "unknown host; open the panel on localhost or its tailnet name", http.StatusForbidden)
			return
		}
		if q.Method != http.MethodGet && q.Method != http.MethodHead {
			origin, err := url.Parse(q.Header.Get("Origin"))
			if err != nil || origin.Host != q.Host || q.Header.Get("X-OCP") != "panel" {
				http.Error(w, "refused: the request did not come from the panel", http.StatusForbidden)
				return
			}
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, q)
	})
}

func (s *panelServer) handle(fn func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, q *http.Request) {
		value, err := fn(q)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			status := http.StatusInternalServerError
			if known := new(panelError); errors.As(err, known) {
				status = known.status
			}
			w.WriteHeader(status)
			value = map[string]string{"error": urlLogin.ReplaceAllString(err.Error(), "://")}
		}
		_ = json.NewEncoder(w).Encode(value)
	}
}

type panelRequest struct {
	Hash    string        `json:"hash"`
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Text    string        `json:"text"`
	Changes []limitChange `json:"changes"`
}

type limitChange struct {
	ID   string      `json:"id"`
	Only config.Only `json:"only"`
}

// change runs one modifying request under OCP's own lock and answers with the
// messages OCP printed.
func (s *panelServer) change(fn func(*Runner, *ocp.State, panelRequest) error) http.HandlerFunc {
	return s.handle(func(q *http.Request) (any, error) {
		var body panelRequest
		if err := json.NewDecoder(http.MaxBytesReader(nil, q.Body, 4<<20)).Decode(&body); err != nil {
			return nil, panelError{http.StatusBadRequest, err}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		release, err := lock(s.p)
		if err != nil {
			return nil, panelError{http.StatusConflict, errors.New("OCP is busy with another change; try again in a moment")}
		}
		defer release()
		state, err := sourceState(s.p)
		if err != nil {
			return nil, err
		}
		if state.Source, err = canonical(state.Source); err != nil {
			return nil, err
		}
		var out bytes.Buffer
		quiet := *s.r
		quiet.In, quiet.Out, quiet.Err, quiet.c = strings.NewReader(""), &out, &out, color.New(&out, &out)
		if err := fn(&quiet, state, body); err != nil {
			return nil, err
		}
		return map[string]string{"output": out.String()}, nil
	})
}

type panelHarness struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
}

type panelMachine struct {
	machineReport
	State   string `json:"state"`
	Current bool   `json:"current"`
	Seen    bool   `json:"seen"`
	// Uses is the harnesses the setup manages on this machine.
	Uses []string `json:"uses"`
	// Asked is when it was asked to sync, while it has not answered.
	Asked *time.Time `json:"asked,omitempty"`
}

// silentAfter is how long a machine may go unheard. A healthy one reports every
// reportEvery while it is awake, so this allows for a weekend off.
const silentAfter = 72 * time.Hour

type panelState struct {
	Machine   string              `json:"machine"`
	Source    string              `json:"source"`
	Version   string              `json:"version"`
	Git       bool                `json:"git"`
	Hash      string              `json:"hash"`
	Error     string              `json:"error,omitempty"`
	Harnesses []panelHarness      `json:"harnesses"`
	Machines  []panelMachine      `json:"machines"`
	Entries   []config.Entry      `json:"entries"`
	Files     []string            `json:"files"`
	History   []repository.Change `json:"history"`
	LastSync  *ocp.Activity       `json:"last_sync,omitempty"`
	Auto      string              `json:"auto"`
}

func (s *panelServer) state() (*panelState, error) {
	state, err := sourceState(s.p)
	if err != nil {
		return nil, err
	}
	source, err := canonical(state.Source)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(filepath.Join(source, config.FileName))
	if err != nil {
		return nil, err
	}
	auto, _ := ocp.LoadAuto(s.p)
	out := &panelState{Machine: state.Machine, Source: source, Version: s.r.Version, Git: repository.IsGit(source), Hash: textHash(text), Auto: autoLabel(auto),
		Harnesses: []panelHarness{}, Machines: []panelMachine{}, Entries: []config.Entry{}, History: []repository.Change{}}
	if last := ocp.LoadActivity(s.p); !last.Time.IsZero() {
		out.LastSync = &last
	}
	if list, err := repository.History(source, 30); err == nil && list != nil {
		out.History = list
	}
	names := map[string]bool{}
	doc, err := config.Load(filepath.Join(source, config.FileName))
	if err != nil {
		// The file can still be repaired in the panel's editor.
		out.Error = err.Error()
	} else {
		for _, h := range doc.AllHarnesses() {
			installed, _ := harnessInstalled(s.p, h)
			out.Harnesses = append(out.Harnesses, panelHarness{h, installed})
		}
		if entries, err := config.Entries(text); err != nil {
			out.Error = err.Error()
		} else if entries != nil {
			out.Entries = entries
		}
		for name := range doc.Machines {
			names[name] = true
		}
	}
	out.Files = editable(source, doc)
	reports := map[string]machineReport{}
	for _, m := range machineReports(source) {
		reports[m.Machine], names[m.Machine] = m, true
	}
	if state.Machine != "" {
		names[state.Machine] = true
	}
	head := repository.Head(source)
	for name := range names {
		m, seen := reports[name]
		m.Machine = name
		if name == state.Machine {
			// This machine is known first hand.
			seen = true
			m.Time, m.Version, m.Harnesses, m.Auto = time.Now(), s.r.Version, installedHarnesses(s.p), auto != nil
			if out.LastSync != nil {
				m.Applied, m.Error, m.Answered = out.LastSync.Applied, out.LastSync.Error, out.LastSync.Answered
			}
		}
		if m.Harnesses == nil {
			m.Harnesses = []string{}
		}
		view := panelMachine{machineReport: m, Current: name == state.Machine, Seen: seen, Uses: []string{}}
		if doc != nil {
			view.Uses = doc.EnabledHarnesses(name)
		}
		// A machine synced by hand runs nothing that could answer.
		if m.Auto {
			for _, q := range unanswered(source, name, m.Answered) {
				if view.Asked == nil || q.Time.After(*view.Asked) {
					view.Asked = &q.Time
				}
			}
		}
		switch {
		case !seen:
			view.State = "unknown"
		case m.Error != "":
			view.State = "problem"
		case m.Auto && time.Since(m.Time) > silentAfter:
			view.State = "silent"
		case head == "" || m.Applied == head:
			view.State = "current"
		default:
			view.State = "behind"
		}
		out.Machines = append(out.Machines, view)
	}
	slices.SortFunc(out.Machines, func(a, b panelMachine) int { return strings.Compare(a.Machine, b.Machine) })
	return out, nil
}

// editable lists the text files the setup is made of. The panel opens nothing
// else. doc is nil when ocp.yaml does not parse.
func editable(source string, doc *config.Document) []string {
	files := []string{config.FileName}
	if doc == nil {
		return files
	}
	add := func(name string) {
		if name = filepath.ToSlash(filepath.Clean(name)); !filepath.IsLocal(name) || slices.Contains(files, name) {
			return
		}
		if info, err := os.Lstat(filepath.Join(source, name)); err == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	setup := doc.Shared()
	for _, in := range setup.Instructions {
		add(in)
	}
	for _, m := range doc.Machines {
		for _, in := range m.Instructions {
			add(in)
		}
		for _, a := range m.Agents {
			add(a.File)
		}
		for _, skill := range m.Skills {
			if !skill.IsGit() {
				add(localSkill(skill.Source))
			}
		}
	}
	for _, a := range setup.Agents {
		add(a.File)
	}
	for _, skill := range setup.Skills {
		if !skill.IsGit() {
			add(localSkill(skill.Source))
		}
	}
	slices.Sort(files[1:])
	return files
}

func localSkill(name string) string {
	if !strings.HasPrefix(name, "skills/") {
		name = "skills/" + name
	}
	return name + "/SKILL.md"
}

func textHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// filePath resolves a listed file and refuses one reached through a symlink.
func filePath(source, name string) (string, error) {
	doc, _ := config.Load(filepath.Join(source, config.FileName))
	if !slices.Contains(editable(source, doc), name) {
		return "", panelError{http.StatusNotFound, fmt.Errorf("%s is not a file of this setup", name)}
	}
	path := filepath.Join(source, filepath.FromSlash(name))
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return "", panelError{http.StatusForbidden, fmt.Errorf("%s is a link; edit the file it points to", name)}
	}
	return path, nil
}

func (s *panelServer) readFile(name string) (any, error) {
	state, err := sourceState(s.p)
	if err != nil {
		return nil, err
	}
	source, err := canonical(state.Source)
	if err != nil {
		return nil, err
	}
	path, err := filePath(source, name)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return map[string]string{"name": name, "text": string(b), "hash": textHash(b)}, nil
}

// sync syncs this machine, asks one other machine to, or does both for all of
// them when no name is given.
func (s *panelServer) sync(r *Runner, state *ocp.State, q panelRequest) error {
	here := q.Name != "" && q.Name == state.Machine
	if !here && repository.HasUpstream(state.Source) {
		if q.Name != "" {
			if err := config.ValidMachineName(q.Name); err != nil {
				return panelError{http.StatusBadRequest, err}
			}
		}
		if err := repository.RequestSync(state.Source, q.Name); err != nil {
			return fmt.Errorf("the other machines could not be asked: %w", err)
		}
		if q.Name != "" {
			return nil
		}
	}
	return r.publish(s.p, state)
}

// refresh gets the other machines' news without changing anything.
func (s *panelServer) refresh(_ *Runner, state *ocp.State, _ panelRequest) error {
	if !repository.HasUpstream(state.Source) {
		return nil
	}
	return repository.FetchReports(state.Source)
}

// publish applies the source here and, when it has an upstream, everywhere.
func (r *Runner) publish(p ocp.Paths, state *ocp.State) error {
	if repository.HasUpstream(state.Source) {
		_, err := r.syncLocked(p, state, syncOptions{})
		return err
	}
	return r.applyLocked(p, state, harnessOptions{})
}

func (s *panelServer) undo(r *Runner, state *ocp.State, q panelRequest) error {
	if q.ID == "" {
		return panelError{http.StatusBadRequest, errors.New("choose a change to undo")}
	}
	return r.undoLocked(s.p, state, q.ID, false)
}

func (s *panelServer) limits(r *Runner, state *ocp.State, q panelRequest) error {
	return s.editSetup(r, state, q.Hash, func(text []byte, entries map[string]config.Entry) ([]byte, string, error) {
		var notes []string
		for _, c := range q.Changes {
			entry, ok := entries[c.ID]
			if !ok {
				return nil, "", errors.New("that entry is no longer in ocp.yaml")
			}
			var err error
			if text, err = config.SetOnly(text, c.ID, c.Only); err != nil {
				return nil, "", fmt.Errorf("%s: %w", entry.Name, err)
			}
			notes = append(notes, shortName(entry.Name)+" "+c.Only.Describe())
		}
		message := strings.Join(notes, "; ")
		if len(notes) > 2 {
			message = fmt.Sprintf("%s; and %d more", notes[0], len(notes)-1)
		}
		return text, message, nil
	})
}

func (s *panelServer) remove(r *Runner, state *ocp.State, q panelRequest) error {
	return s.editSetup(r, state, q.Hash, func(text []byte, entries map[string]config.Entry) ([]byte, string, error) {
		entry, ok := entries[q.ID]
		if !ok {
			return nil, "", errors.New("that entry is no longer in ocp.yaml")
		}
		text, err := config.Remove(text, q.ID)
		return text, "remove " + shortName(entry.Name), err
	})
}

func shortName(name string) string {
	name = strings.TrimSuffix(name, "/")
	return name[strings.LastIndex(name, "/")+1:]
}

func (s *panelServer) editSetup(r *Runner, state *ocp.State, hash string, change func([]byte, map[string]config.Entry) ([]byte, string, error)) error {
	text, err := os.ReadFile(filepath.Join(state.Source, config.FileName))
	if err != nil {
		return err
	}
	if textHash(text) != hash {
		return errStale
	}
	list, err := config.Entries(text)
	if err != nil {
		return err
	}
	entries := map[string]config.Entry{}
	for _, e := range list {
		entries[e.ID] = e
	}
	next, message, err := change(text, entries)
	if err != nil {
		return panelError{http.StatusUnprocessableEntity, err}
	}
	return s.save(r, state, config.FileName, text, next, message)
}

var errStale = panelError{http.StatusConflict, errors.New("the file changed since you opened it; reload to see the current version")}

func (s *panelServer) writeFile(r *Runner, state *ocp.State, q panelRequest) error {
	path, err := filePath(state.Source, q.Name)
	if err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if textHash(old) != q.Hash {
		return errStale
	}
	return s.save(r, state, q.Name, old, []byte(q.Text), "edit "+q.Name)
}

// save writes one source file, commits it by itself and applies it. A text that
// makes the setup invalid is taken back at once.
func (s *panelServer) save(r *Runner, state *ocp.State, name string, old, next []byte, message string) error {
	if bytes.Equal(old, next) {
		return nil
	}
	path := filepath.Join(state.Source, filepath.FromSlash(name))
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := ocp.WriteFile(path, next, info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := config.Load(filepath.Join(state.Source, config.FileName)); err != nil {
		if backErr := ocp.WriteFile(path, old, info.Mode().Perm()); backErr != nil {
			return errors.Join(err, backErr)
		}
		return panelError{http.StatusUnprocessableEntity, fmt.Errorf("not saved, because the setup would be invalid: %w", err)}
	}
	if state.AutoCommit && repository.IsGit(state.Source) {
		if err := repository.CommitFile(state.Source, name, message); err != nil {
			return fmt.Errorf("saved, but not committed: %w", err)
		}
	}
	if err := r.publish(s.p, state); err != nil {
		return fmt.Errorf("saved, but not applied: %w", err)
	}
	return nil
}
