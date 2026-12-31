package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/ocp"
	"github.com/nando/ocp/internal/repository"
)

const (
	// quietTime is how long an edit must rest before an automatic sync commits
	// it, so a half-finished change is not sent to the other machines.
	quietTime = 5 * time.Minute
	// tolerated is how many automatic runs may fail to reach the remote before
	// it is reported. Laptops are often offline.
	tolerated = 4
	// reportEvery refreshes an unchanged machine report, so "last seen" stays
	// meaningful without a push on every run.
	reportEvery = 6 * time.Hour
)

type autoOptions struct {
	every  time.Duration
	notify string
}

func configureAuto(f *flag.FlagSet, o *autoOptions) {
	f.DurationVar(&o.every, "every", 15*time.Minute, "how often to sync (auto on)")
	f.StringVar(&o.notify, "notify", "", "shell command that receives messages on standard input (auto on)")
}

// auto switches this machine's scheduled sync on or off. `auto run` is what the
// schedule calls.
func (r *Runner) auto(p ocp.Paths, args []string) error {
	action := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	var o autoOptions
	set := map[string]bool{}
	f := flag.NewFlagSet("auto", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	configureAuto(f, &o)
	if err := f.Parse(args); err != nil {
		return commandUsageError("auto", err)
	}
	f.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
	if f.NArg() > 0 || len(set) > 0 && action != "on" {
		return commandUsageError("auto", errors.New("auto: options belong after 'auto on'"))
	}
	switch action {
	case "":
		return r.autoStatus(p)
	case "run":
		return r.autoRun(p)
	case "off":
		if err := r.unschedule(p); err != nil {
			return err
		}
		if err := ocp.SaveAuto(p, nil); err != nil {
			return err
		}
		r.c.Success("Automatic sync is off")
		return nil
	case "on":
	default:
		return commandUsageError("auto", fmt.Errorf("auto: unknown action %q; use on, off or run", action))
	}
	s, err := sourceState(p)
	if err != nil {
		return err
	}
	if !repository.HasUpstream(s.Source) {
		return errors.New("automatic sync needs a source that is a Git repository with an upstream branch")
	}
	if o.every < time.Minute {
		return commandUsageError("auto", errors.New("auto: --every must be at least 1m"))
	}
	old, err := ocp.LoadAuto(p)
	if err != nil {
		return err
	}
	if old != nil && !set["notify"] {
		o.notify = old.Notify
	}
	next := ocp.Auto{Every: o.every.String(), Notify: o.notify}
	if set["notify"] && o.notify != "" {
		if err := r.notify(next, fmt.Sprintf("OCP on %s will report here.", machineLabel(s))); err != nil {
			return fmt.Errorf("the notify command failed, so nothing was changed: %w", err)
		}
	}
	if err := r.schedule(p, o.every); err != nil {
		return err
	}
	if err := ocp.SaveAuto(p, &next); err != nil {
		return err
	}
	r.c.Success("Automatic sync is on, every " + shortDuration(o.every))
	if o.notify == "" {
		r.c.Muted("No messages are sent. Add --notify '<command>' to be told about changes and problems.")
	}
	return nil
}

func (r *Runner) autoStatus(p ocp.Paths) error {
	auto, err := ocp.LoadAuto(p)
	if err != nil {
		return err
	}
	fmt.Fprintln(r.Out, "Automatic sync: "+autoLabel(auto))
	if auto != nil && auto.Notify != "" {
		fmt.Fprintln(r.Out, "Messages: "+auto.Notify)
	}
	if last := lastSync(ocp.LoadActivity(p)); last != "" {
		fmt.Fprintln(r.Out, "Last sync: "+last)
	}
	return nil
}

func autoLabel(a *ocp.Auto) string {
	if a == nil {
		return "off"
	}
	if d, err := time.ParseDuration(a.Every); err == nil {
		return "every " + shortDuration(d)
	}
	return "on"
}

func lastSync(a ocp.Activity) string {
	if a.Time.IsZero() {
		return ""
	}
	if a.Error != "" {
		return ago(a.Time) + ", failed: " + a.Error
	}
	return ago(a.Time) + ", fine"
}

// autoRun is one scheduled sync. It says something only when changes from
// elsewhere arrived, when something new is wrong, or when it is right again.
func (r *Runner) autoRun(p ocp.Paths) error {
	auto, err := ocp.LoadAuto(p)
	if err != nil {
		return err
	}
	if auto == nil {
		auto = &ocp.Auto{}
	}
	release, err := lock(p)
	if err != nil {
		// Someone is running ocp right now; the next run will do.
		r.c.Muted("skipped: " + err.Error())
		return nil
	}
	defer release()
	s, err := sourceState(p)
	if err != nil {
		return err
	}
	if busy, err := repository.EditedWithin(s.Source, quietTime); err != nil {
		return err
	} else if busy {
		r.c.Muted("skipped: the source was edited in the last few minutes")
		return nil
	}
	received, err := r.syncLocked(p, s, syncOptions{auto: true})
	a := ocp.LoadActivity(p)
	problem := a.Error
	var fetch *repository.FetchError
	offline := errors.As(err, &fetch)
	message := ""
	switch {
	case err != nil && offline && a.Failures < tolerated:
		r.c.Muted("could not reach the remote; trying again later")
		err = nil
	case err != nil && a.Told != problem:
		message = fmt.Sprintf("OCP could not sync on %s:\n%s", machineLabel(s), problem)
		a.Told = problem
	case err == nil:
		if a.Told != "" {
			message = fmt.Sprintf("OCP syncs again on %s.", machineLabel(s))
			a.Told = ""
		}
		if len(received) > 0 {
			if message != "" {
				message += "\n\n"
			}
			message += receivedMessage(machineLabel(s), received)
		}
	}
	if message != "" && auto.Notify != "" {
		if sendErr := r.notify(*auto, message); sendErr != nil {
			// Not marked as told, so a problem is tried again next time.
			return errors.Join(err, fmt.Errorf("notify: %w", sendErr))
		}
	}
	if saveErr := ocp.SaveActivity(p, a); saveErr != nil {
		return errors.Join(err, saveErr)
	}
	return err
}

func receivedMessage(machine string, changes []repository.Change) string {
	noun := "changes"
	if len(changes) == 1 {
		noun = "change"
	}
	lines := []string{fmt.Sprintf("OCP applied %d %s on %s:", len(changes), noun, machine)}
	for i, c := range changes {
		if i == 5 {
			lines = append(lines, fmt.Sprintf("and %d more", len(changes)-i))
			break
		}
		lines = append(lines, "- "+c.Subject)
	}
	return strings.Join(append(lines, "To take the last one back: ocp undo"), "\n")
}

func (r *Runner) notify(a ocp.Auto, message string) error {
	return r.command(message+"\n", "sh", "-c", a.Notify)
}

// command runs a program, or the test's stand-in for it.
func (r *Runner) command(stdin, name string, args ...string) error {
	if r.Command != nil {
		return r.Command(stdin, name, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

const launchLabel = "com.github.nandorocker.ocp.sync"

func unitDir(p ocp.Paths) string { return filepath.Join(p.ConfigHome, "systemd", "user") }
func agentFile(p ocp.Paths) string {
	return filepath.Join(p.Home, "Library", "LaunchAgents", launchLabel+".plist")
}

func (r *Runner) goos() string {
	if r.OS != "" {
		return r.OS
	}
	return runtime.GOOS
}

// scheduleEnv is what the scheduled run needs from this shell: git, claude and
// the other programs OCP calls are found through PATH.
func scheduleEnv() [][2]string {
	var env [][2]string
	for _, k := range []string{"PATH", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, [2]string{k, v})
		}
	}
	return env
}

func (r *Runner) schedule(p ocp.Paths, every time.Duration) error {
	exe, err := ocp.Executable()
	if err != nil {
		return err
	}
	switch r.goos() {
	case "linux":
		quote := func(s string) string {
			return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
		}
		var service strings.Builder
		service.WriteString("[Unit]\nDescription=Sync the OCP agent setup\n\n[Service]\nType=oneshot\nTimeoutStartSec=10min\n")
		for _, kv := range scheduleEnv() {
			// $ is literal in Environment=.
			fmt.Fprintf(&service, "Environment=%s\n", strings.ReplaceAll(quote(kv[0]+"="+kv[1]), "$$", "$"))
		}
		fmt.Fprintf(&service, "ExecStart=%s auto run\n", quote(exe))
		timer := fmt.Sprintf("[Unit]\nDescription=Sync the OCP agent setup on a schedule\n\n[Timer]\nOnStartupSec=2min\nOnUnitActiveSec=%ds\n\n[Install]\nWantedBy=timers.target\n", int(every.Seconds()))
		if err := ocp.WriteFile(filepath.Join(unitDir(p), "ocp-sync.service"), []byte(service.String()), 0o600); err != nil {
			return err
		}
		if err := ocp.WriteFile(filepath.Join(unitDir(p), "ocp-sync.timer"), []byte(timer), 0o600); err != nil {
			return err
		}
		if err := r.command("", "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		if err := r.command("", "systemctl", "--user", "enable", "ocp-sync.timer"); err != nil {
			return err
		}
		return r.command("", "systemctl", "--user", "restart", "ocp-sync.timer")
	case "darwin":
		var env strings.Builder
		for _, kv := range scheduleEnv() {
			fmt.Fprintf(&env, "    <key>%s</key><string>%s</string>\n", kv[0], xmlEscape(kv[1]))
		}
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>auto</string><string>run</string></array>
  <key>EnvironmentVariables</key><dict>
%s  </dict>
  <key>StartInterval</key><integer>%d</integer>
  <key>RunAtLoad</key><true/>
</dict>
</plist>
`, launchLabel, xmlEscape(exe), env.String(), int(every.Seconds()))
		if err := ocp.WriteFile(agentFile(p), []byte(plist), 0o600); err != nil {
			return err
		}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		// Not loaded yet is fine.
		_ = r.command("", "launchctl", "bootout", domain+"/"+launchLabel)
		return r.command("", "launchctl", "bootstrap", domain, agentFile(p))
	}
	return fmt.Errorf("automatic sync cannot be scheduled on %s; run 'ocp auto run' from your own scheduler", r.goos())
}

func (r *Runner) unschedule(p ocp.Paths) error {
	var files []string
	switch r.goos() {
	case "linux":
		files = []string{filepath.Join(unitDir(p), "ocp-sync.timer"), filepath.Join(unitDir(p), "ocp-sync.service")}
		if _, err := os.Stat(files[0]); err == nil {
			if err := r.command("", "systemctl", "--user", "disable", "--now", "ocp-sync.timer"); err != nil {
				return err
			}
		}
	case "darwin":
		files = []string{agentFile(p)}
		_ = r.command("", "launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchLabel))
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// ---- what each machine tells the others ------------------------------------

// machineReport is one machine's state as the others see it.
type machineReport struct {
	Machine   string    `json:"machine"`
	Time      time.Time `json:"time"`
	Version   string    `json:"version"`
	OS        string    `json:"os"`
	Applied   string    `json:"applied,omitempty"`
	Error     string    `json:"error,omitempty"`
	Harnesses []string  `json:"harnesses"`
	Auto      bool      `json:"auto"`
	// Answered is the sync requests this machine has taken care of.
	Answered []string `json:"answered,omitempty"`
}

// unanswered returns the requests to a machine that it has not taken care of.
func unanswered(source, machine string, answered []string) []repository.Request {
	return slices.DeleteFunc(repository.Requests(source, machine), func(q repository.Request) bool { return slices.Contains(answered, q.ID) })
}

// answer notes that a sync which reached the remote took care of what was
// asked. A failed apply is an answer too: the report says what went wrong.
func (r *Runner) answer(p ocp.Paths, s *ocp.State) {
	a := ocp.LoadActivity(p)
	if len(unanswered(s.Source, s.Machine, a.Answered)) == 0 {
		return
	}
	a.Answered = nil
	for _, q := range repository.Requests(s.Source, s.Machine) {
		a.Answered = append(a.Answered, q.ID)
	}
	if err := ocp.SaveActivity(p, a); err != nil {
		r.c.Muted("The result could not be recorded: " + err.Error())
	}
}

// shareReport publishes this machine's state with the source. It only informs,
// so a failure is mentioned and nothing more.
func (r *Runner) shareReport(p ocp.Paths, s *ocp.State) {
	if s.Machine == "" || config.ValidMachineName(s.Machine) != nil || !repository.HasUpstream(s.Source) {
		return
	}
	a := ocp.LoadActivity(p)
	auto, _ := ocp.LoadAuto(p)
	next := machineReport{Machine: s.Machine, Time: time.Now().UTC().Truncate(time.Second), Version: r.Version, OS: runtime.GOOS, Applied: a.Applied, Error: a.Error, Harnesses: installedHarnesses(p), Auto: auto != nil, Answered: a.Answered}
	var old machineReport
	if json.Unmarshal(repository.Reports(s.Source)[s.Machine], &old) == nil && next.Time.Sub(old.Time) < reportEvery {
		same := next
		same.Time = old.Time
		x, _ := json.Marshal(same)
		y, _ := json.Marshal(old)
		if bytes.Equal(x, y) {
			return
		}
	}
	b, err := json.MarshalIndent(next, "", "  ")
	if err == nil {
		err = repository.PublishReport(s.Source, s.Machine, b)
	}
	if err != nil {
		r.c.Muted("This machine's status could not be shared with the others")
	}
}

func installedHarnesses(p ocp.Paths) []string {
	out := []string{}
	for _, h := range config.Harnesses {
		if installed, err := harnessInstalled(p, h); err == nil && installed {
			out = append(out, h)
		}
	}
	return out
}

// machineReports lists what every machine last published, by name.
func machineReports(source string) []machineReport {
	var out []machineReport
	for name, b := range repository.Reports(source) {
		var m machineReport
		if json.Unmarshal(b, &m) == nil {
			m.Machine = name
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b machineReport) int { return strings.Compare(a.Machine, b.Machine) })
	return out
}

// upToDate says where a machine stands relative to this copy of the source.
func (m machineReport) state(head string) string {
	switch {
	case m.Error != "":
		return "problem: " + m.Error
	case m.Applied == "":
		return "nothing applied yet"
	case m.Applied == head:
		return "up to date"
	}
	return "on an older or different version of the setup"
}

// ---- recording -------------------------------------------------------------

var urlLogin = regexp.MustCompile(`://[^/@\s]+@`)

// record notes how a sync or apply went. applied is true only when every
// enabled harness received the source.
func (r *Runner) record(p ocp.Paths, source string, err error, applied bool) {
	a := ocp.LoadActivity(p)
	a.Time = time.Now().UTC().Truncate(time.Second)
	a.Error = ""
	if err != nil {
		a.Error = urlLogin.ReplaceAllString(err.Error(), "://")
		a.Failures++
	} else {
		a.Failures = 0
		if applied {
			a.Applied, a.AppliedAt, a.Version = repository.Head(source), a.Time, r.Version
			if r.warnings != nil {
				a.Warnings = r.warnings
			}
		}
	}
	if saveErr := ocp.SaveActivity(p, a); saveErr != nil {
		r.c.Muted("The result could not be recorded: " + saveErr.Error())
	}
}

func machineLabel(s *ocp.State) string {
	if s.Machine != "" {
		return s.Machine
	}
	return "this machine"
}

func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}
