// Package cli implements the OCP command-line surface.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nando/ocp/internal/color"
	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/importer"
	"github.com/nando/ocp/internal/ocp"
	"github.com/nando/ocp/internal/repository"
	"github.com/nando/ocp/internal/skills"
)

// UsageError reports invalid command-line syntax with the conventional exit code 2.
type UsageError struct {
	Err     error
	Command string
}

func (e *UsageError) Error() string {
	help := "ocp --help"
	if e.Command != "" {
		help = "ocp help " + e.Command
	}
	return fmt.Sprintf("%s\nRun '%s' for usage.", e.Err, help)
}
func (e *UsageError) Unwrap() error { return e.Err }

func usageError(err error) error {
	return commandUsageError("", err)
}

func commandUsageError(command string, err error) error {
	if err == nil {
		return nil
	}
	var usage *UsageError
	if errors.As(err, &usage) {
		return err
	}
	return &UsageError{Err: err, Command: command}
}

type installResult struct {
	Source   string
	Warnings []string
}

// Runner dependencies are injectable so command behavior can be tested without a real home.
type Runner struct {
	In       io.Reader
	Out, Err io.Writer
	Version  string
	Paths    func() (ocp.Paths, error)
	Getwd    func() (string, error)
	// ExecReplace replaces the process (ocp secret exec); tests inject it.
	ExecReplace func(command, env []string) error
	// Command runs a program with standard input (systemctl, launchctl, the
	// notify command), and OS names the platform; tests inject both.
	Command func(stdin, name string, args ...string) error
	OS      string
	c       *color.Writer
	// warnings are those of the last install in this invocation; nil means
	// nothing was installed.
	warnings []string
}

func (r *Runner) defaults() {
	if r.In == nil {
		r.In = os.Stdin
	}
	if r.Out == nil {
		r.Out = os.Stdout
	}
	if r.Err == nil {
		r.Err = os.Stderr
	}
	if r.c == nil {
		r.c = color.New(r.Out, r.Err)
	}
	if r.Version == "" {
		r.Version = "dev"
	}
	if r.Paths == nil {
		r.Paths = ocp.DefaultPaths
	}
	if r.Getwd == nil {
		r.Getwd = os.Getwd
	}
}

// Run dispatches a single OCP invocation.
func (r *Runner) Run(args []string) error {
	r.defaults()
	for len(args) > 0 && args[0] == "--no-color" {
		color.Disable()
		args = args[1:]
	}
	if len(args) == 0 {
		r.help()
		return nil
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		if c := commandByName(args[0]); c != nil {
			r.commandHelp(c)
			return nil
		}
	}
	if len(args) > 0 && (args[0] == "--version" || args[0] == "version") {
		if err := parse("version", args[1:], func(*flag.FlagSet) {}); err != nil {
			return err
		}
		fmt.Fprintf(r.Out, "ocp %s\n", r.Version)
		return nil
	}
	if args[0] == "--help" || args[0] == "-h" || args[0] == "help" && len(args) == 1 {
		if len(args) != 1 {
			return usageError(errors.New("help does not accept extra arguments"))
		}
		r.help()
		return nil
	}
	if args[0] == "help" {
		if len(args) != 2 {
			return usageError(errors.New("help accepts exactly one command"))
		}
		c := commandByName(args[1])
		if c == nil {
			return unknownCommand(args[1])
		}
		r.commandHelp(c)
		return nil
	}
	if strings.HasPrefix(args[0], "-") {
		return usageError(fmt.Errorf("unknown global option %q", args[0]))
	}
	if args[0] == "secret" {
		// Hidden: called by harness configuration at run time. It must not
		// depend on OCP paths, state or configuration.
		return r.secret(args[1:])
	}
	if commandByName(args[0]) == nil {
		return unknownCommand(args[0])
	}
	p, err := r.Paths()
	if err != nil {
		return err
	}
	switch args[0] {
	case "setup":
		return r.setup(p, args[1:])
	case "apply":
		return r.apply(p, args[1:])
	case "sync":
		return r.sync(p, args[1:])
	case "status":
		return r.status(p, args[1:])
	case "show":
		return r.show(p, args[1:])
	case "history":
		return r.history(p, args[1:])
	case "undo":
		return r.undo(p, args[1:])
	case "panel":
		return r.panel(p, args[1:])
	case "auto":
		return r.auto(p, args[1:])
	case "reset":
		return r.reset(p, args[1:])
	case "import":
		return r.importConfig(p, args[1:])
	case "adopt":
		return r.adopt(p, args[1:])
	case "upgrade":
		return r.upgrade(p, args[1:])
	}
	return nil
}

func parse(name string, args []string, configure func(*flag.FlagSet)) error {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	configure(f)
	if err := f.Parse(args); err != nil {
		return commandUsageError(name, err)
	}
	if f.NArg() != 0 {
		return commandUsageError(name, fmt.Errorf("%s: unexpected arguments: %s", name, strings.Join(f.Args(), " ")))
	}
	return nil
}
func lock(p ocp.Paths) (func() error, error) { return ocp.AcquireLock(p) }
func canonical(path string) (string, error) {
	a, e := filepath.Abs(path)
	if e != nil {
		return "", e
	}
	return filepath.EvalSymlinks(a)
}
func sourceState(p ocp.Paths) (*ocp.State, error) {
	s, e := ocp.LoadState(p)
	if e != nil {
		return nil, e
	}
	if s == nil {
		return nil, errors.New("OCP is not set up; run 'ocp setup'")
	}
	return s, nil
}

// checkGitAvailable runs git --version with a short timeout and reports the result.
func (r *Runner) checkGitAvailable() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--version")
	out, err := cmd.Output()
	if err != nil {
		r.c.CheckErr("git not found or failed to run: " + err.Error())
		return ""
	}
	return strings.TrimSpace(string(out))
}

// checkRepoAccess runs git ls-remote with a timeout to verify reachability and authentication.
func (r *Runner) checkRepoAccess(repoURL string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--exit-code", repoURL)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			r.c.CheckWarn("repository access timed out")
			return errors.New("repository access timed out")
		}
		r.c.CheckErr("cannot reach repository: " + repoURL)
		return fmt.Errorf("cannot reach repository %q: %w", repoURL, err)
	}
	r.c.Check("repository reachable")
	return nil
}

func (r *Runner) setup(p ocp.Paths, args []string) error {
	autoFlag := flag.NewFlagSet("setup", flag.ContinueOnError)
	autoFlag.SetOutput(io.Discard)
	var options setupOptions
	configureSetup(autoFlag, &options)
	if err := autoFlag.Parse(args); err != nil {
		return commandUsageError("setup", err)
	}
	if autoFlag.NArg() != 0 {
		return commandUsageError("setup", fmt.Errorf("setup: unexpected arguments: %s", strings.Join(autoFlag.Args(), " ")))
	}
	release, err := lock(p)
	if err != nil {
		return err
	}
	defer release()
	state, err := ocp.LoadState(p)
	if err != nil {
		return err
	}
	if state != nil {
		return errors.New("OCP is already set up; use apply, sync, or reset first")
	}
	hasFlags := options.repo != "" || !r.tty() || options.source != ""
	if hasFlags {
		source := options.source
		if source == "" && options.repo != "" {
			var err error
			source, err = filepath.Abs(options.repo)
			if err != nil {
				return err
			}
		}
		machine, err := resolveMachineName(options.machine, "")
		if err != nil {
			return err
		}
		return r.setupNonInteractive(p, source, options.repo, options.noAuto, options.force, machine)
	}
	source := p.OCPSrc
	sourceExplicit := true
	repoVar, repoExplicit := "", false
	autoCommit := true
	r.clearSection(r.Out)
	fmt.Fprintln(r.Out)
	fmt.Fprintln(r.Out, "Welcome to OCP — one configuration for your coding agents.")
	fmt.Fprintln(r.Out)
	r.checkGitAvailable()
	hasOPM := importer.HasOPMProfiles()
	r.clearSection(r.Out)
	method, e := r.promptMenuDynamic(r.Out, "How would you like to begin?", hasOPM)
	if e != nil {
		return e
	}
	machine, e := r.promptMachineName(options.machine)
	if e != nil {
		return e
	}
	switch method {
	case 0:
		e = r.setupNew(p, &source, &sourceExplicit, &repoVar, &repoExplicit, &autoCommit, &options.force, machine)
	case 1:
		e = r.setupImportOpenCode(p, &source, &sourceExplicit, &autoCommit, &options.force, machine)
	case 2:
		if hasOPM {
			e = r.setupImportOPM(p, &source, &autoCommit, &options.force, machine)
		} else {
			e = r.setupExistingRepo(p, &source, &sourceExplicit, &repoVar, &repoExplicit, &autoCommit, &options.force, machine)
		}
	case 3:
		if !hasOPM {
			return fmt.Errorf("invalid selection")
		}
		e = r.setupExistingRepo(p, &source, &sourceExplicit, &repoVar, &repoExplicit, &autoCommit, &options.force, machine)
	default:
		return fmt.Errorf("invalid selection")
	}
	if e != nil {
		return e
	}
	r.clearSection(r.Out)
	e = r.setupRun(p, source, sourceExplicit, repoVar, repoExplicit, autoCommit, options.force, machine)
	if e != nil {
		return e
	}
	resolvedSource, err := canonical(source)
	if err != nil {
		resolvedSource = source
	}
	r.c.Success("Setup complete — your OCP config is at " + resolvedSource)
	return nil
}

func (r *Runner) setupNew(p ocp.Paths, source *string, sourceExplicit *bool, repo *string, repoExplicit *bool, autoCommit *bool, force *bool, machine string) error {
	mode, e := r.promptMenu(r.Out, "Repository type?", []string{
		"Local only (no Git)",
		"Back it with a Git repository",
	})
	if e != nil {
		return e
	}
	*source = p.OCPSrc
	*sourceExplicit = true
	if mode == 1 {
		rp, e := r.promptText(r.Out, "Git URL or SSH path (leave blank for local init)?")
		if e != nil {
			return e
		}
		if rp != "" {
			*repo = rp
			*repoExplicit = true
		} else {
			*autoCommit = true
		}
	}
	*force = true
	return r.setupRun(p, *source, *sourceExplicit, *repo, *repoExplicit, *autoCommit, *force, machine)
}

func (r *Runner) setupImportOpenCode(p ocp.Paths, source *string, sourceExplicit *bool, autoCommit *bool, force *bool, machine string) error {
	def := filepath.Join(os.Getenv("HOME"), ".config", "opencode")
	importPath, e := r.promptTextWithDefault(r.Out, "Input OpenCode configuration directory", def)
	if e != nil {
		return e
	}
	if importPath == "" {
		fmt.Fprintln(r.Out, "Skipping import.")
		*source = p.OCPSrc
		*sourceExplicit = true
		return r.setupRun(p, *source, *sourceExplicit, "", false, *autoCommit, true, machine)
	}
	*source = p.OCPSrc
	*sourceExplicit = true
	if e := importer.Import(importPath, *source, true); e != nil {
		return fmt.Errorf("import: %w", e)
	}
	fmt.Fprintln(r.Out, "Imported OpenCode configuration.")
	return r.setupRun(p, *source, *sourceExplicit, "", false, *autoCommit, true, machine)
}

func (r *Runner) setupExistingRepo(p ocp.Paths, source *string, sourceExplicit *bool, repo *string, repoExplicit *bool, autoCommit *bool, force *bool, machine string) error {
	url, e := r.promptText(r.Out, "Git repository URL or path:")
	if e != nil {
		return e
	}
	if url == "" {
		return errors.New("a repository URL or path is required")
	}
	*repo = url
	*repoExplicit = true
	checkPath := filepath.Clean(filepath.Join(os.Getenv("HOME"), ".config", "ocp"))
	if info, err := os.Stat(checkPath); err == nil && !info.IsDir() {
		return fmt.Errorf("cannot clone into %s: file exists with that name", checkPath)
	} else if err == nil {
		entries, err := os.ReadDir(checkPath)
		if err == nil && len(entries) > 0 {
			containsOCP := false
			for _, e := range entries {
				if e.Name() == "ocp.yaml" || e.Name() == "ocp.lock" || e.Name() == ".git" {
					containsOCP = true
					break
				}
			}
			if containsOCP {
				return fmt.Errorf("%s already contains OCP configuration; please remove or relocate it first", checkPath)
			}
		}
	}
	*source = p.OCPSrc
	*sourceExplicit = true
	return r.setupRun(p, *source, *sourceExplicit, *repo, *repoExplicit, true, *force, machine)
}

func (r *Runner) setupRun(p ocp.Paths, source string, sourceExplicit bool, repo string, repoExplicit bool, autoCommit bool, force bool, machine string) error {
	if sourceExplicit && !filepath.IsAbs(source) {
		var err error
		source, err = canonical(source)
		if err != nil {
			return fmt.Errorf("canonical source: %w", err)
		}
	} else if !sourceExplicit {
		wd, err := r.Getwd()
		if err != nil {
			return err
		}
		source = wd
	}
	if repoExplicit && repo != "" {
		if _, e := os.Stat(source); e == nil {
			entries, x := os.ReadDir(source)
			if x != nil {
				return x
			}
			if len(entries) != 0 {
				return fmt.Errorf("clone destination %s is not empty", source)
			}
		}
		clone := exec.Command("git", "clone", repo, source)
		clone.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if output, cloneErr := clone.CombinedOutput(); cloneErr != nil {
			return fmt.Errorf("clone repository %q: %w: %s", repo, cloneErr, strings.TrimSpace(string(output)))
		}
		r.c.Print("Cloned " + repo)
	}
	hasGitRepo := false
	if info, e := os.Stat(filepath.Join(source, ".git")); e == nil && info.IsDir() {
		hasGitRepo = true
	}
	if !hasGitRepo && repoExplicit && repo != "" {
		initCmd := exec.Command("git", "-C", source, "init")
		if out, err := initCmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git init %s: %w: %s", source, err, strings.TrimSpace(string(out)))
		}
		r.c.Print("Initialized Git repository at " + source)
		addRemoteCmd := exec.Command("git", "-C", source, "remote", "add", "origin", repo)
		if out, err := addRemoteCmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git remote origin %s: %w: %s", repo, err, strings.TrimSpace(string(out)))
		}
		r.c.Print("Configured remote origin: " + repo)
	}
	if e := os.MkdirAll(source, 0o700); e != nil {
		return e
	}
	file := filepath.Join(source, config.FileName)
	if _, e := os.Stat(file); errors.Is(e, os.ErrNotExist) {
		if e = os.WriteFile(file, []byte("version: 1\n"), 0o600); e != nil {
			return e
		}
	} else if e != nil {
		return e
	}
	res, e := r.install(p, source, autoCommit, true, force, true, machine)
	if e != nil {
		return e
	}
	if res != nil {
		for _, w := range res.Warnings {
			r.c.Warning(w)
		}
	}
	return nil
}

func (r *Runner) setupNonInteractive(p ocp.Paths, source string, repo string, noAuto bool, force bool, machine string) error {
	auto := !noAuto
	if !filepath.IsAbs(source) {
		source = filepath.Clean(source)
	}
	e := r.setupRun(p, source, true, repo, repo != "", auto, force, machine)
	if e != nil {
		return e
	}
	r.c.Success("Setup complete — your OCP config is at " + source)
	return nil
}

// gitSkills lists the shared Git skills. Disabled skills are not rendered but
// stay locked and upgradeable.
func gitSkills(source string) ([]config.Skill, error) {
	d, e := config.Load(filepath.Join(source, config.FileName))
	if e != nil {
		return nil, e
	}
	setup := d.Shared()
	seen := map[string]bool{}
	var out []config.Skill
	for _, s := range append(append([]config.Skill(nil), setup.Skills...), setup.DisabledSkills...) {
		if s.IsGit() {
			k := s.Source + "\x00" + s.Path + "\x00" + s.Ref
			if !seen[k] {
				seen[k] = true
				out = append(out, s)
			}
		}
	}
	return out, nil
}
func (r *Runner) install(p ocp.Paths, source string, auto, bootstrap, force, takeover bool, machine string) (*installResult, error) {
	source, e := canonical(source)
	if e != nil {
		return nil, fmt.Errorf("canonical source: %w", e)
	}
	doc, e := config.Load(filepath.Join(source, config.FileName))
	if e != nil {
		return nil, e
	}
	if doc.Harnesses != nil {
		state, e := ocp.LoadState(p)
		if e != nil {
			return nil, e
		}
		if state == nil {
			state = &ocp.State{Version: 1, Source: source, AutoCommit: auto, Machine: machine}
		}
		state.Source, state.Machine = source, machine
		if e := nativeEnvironment(doc.EnabledHarnesses(machine)); e != nil {
			return nil, e
		}
		if e := r.refreshHarnesses(p, state, doc, harnessOptions{force: force}, bootstrap); e != nil {
			return nil, e
		}
		// OpenCode takeover persists its preservation record itself.
		if saved, e := ocp.LoadState(p); e != nil {
			return nil, e
		} else if saved != nil {
			state.PreservedOriginal = saved.PreservedOriginal
		}
		if e := ocp.SaveState(p, *state); e != nil {
			return nil, e
		}
		return &installResult{Source: source}, nil
	}
	gs, e := gitSkills(source)
	if e != nil {
		return nil, e
	}
	provider, _, e := skills.Prepare(source, p.Data, gs, bootstrap)
	if e != nil {
		return nil, e
	}
	result, e := ocp.Render(ocp.RenderOptions{Paths: p, Source: source, Force: force, SkillProvider: provider, Machine: machine})
	if e != nil {
		return nil, e
	}
	skills.PruneCache(source, p.Data)
	if takeover {
		if e := ocp.TakeOver(p, ocp.State{Source: source, AutoCommit: auto, Machine: machine}); e != nil {
			return nil, e
		}
	}
	return &installResult{Source: source, Warnings: result.Warnings}, nil
}
func (r *Runner) apply(p ocp.Paths, args []string) error {
	options, e := parseHarness("apply", args)
	if e != nil {
		return e
	}
	rel, e := lock(p)
	if e != nil {
		return e
	}
	defer rel()
	if options.recover {
		return r.recoverHarnesses(p, options)
	}
	s, e := sourceState(p)
	if e != nil {
		return e
	}
	return r.applyLocked(p, s, options)
}

func (r *Runner) applyLocked(p ocp.Paths, s *ocp.State, options harnessOptions) error {
	e := r.applySource(p, s, options)
	if !options.preview && len(options.targets) == 0 {
		r.record(p, s.Source, e, true)
	}
	return e
}

func (r *Runner) applySource(p ocp.Paths, s *ocp.State, options harnessOptions) error {
	doc, e := sourceDocument(s)
	if e != nil {
		return e
	}
	if multiHarness(doc, options) {
		return r.refreshHarnesses(p, s, doc, options, true)
	}
	res, e := r.install(p, s.Source, s.AutoCommit, true, options.force, false, s.Machine)
	if d := new(ocp.DriftError); errors.As(e, &d) && !options.force {
		return r.confirmDrift(p, s, d, "apply")
	}
	if res != nil {
		fmt.Fprintln(r.Out, "Applied to opencode")
		for _, w := range res.Warnings {
			r.c.Warning(w)
		}
	}
	return e
}
func (r *Runner) confirmDrift(p ocp.Paths, s *ocp.State, d *ocp.DriftError, command string) error {
	if !r.tty() {
		return fmt.Errorf("%s refused: generated files have drifted (%s); rerun with --force", command, strings.Join(d.Paths, ", "))
	}
	fmt.Fprintf(r.Out, "Generated files will be overwritten:\n  %s\nContinue? [y/N] ", strings.Join(d.Paths, "\n  "))
	if r.confirm() {
		res, e := r.install(p, s.Source, s.AutoCommit, true, true, false, s.Machine)
		if res != nil && e == nil {
			fmt.Fprintln(r.Out, "Applied to opencode")
			for _, w := range res.Warnings {
				r.c.Warning(w)
			}
		}
		return e
	}
	return errors.New("cancelled")
}
func (r *Runner) sync(p ocp.Paths, args []string) error {
	var options forceOptions
	if e := parse("sync", args, func(f *flag.FlagSet) { configureForce(f, &options, "overwrite generated drift") }); e != nil {
		return e
	}
	rel, e := lock(p)
	if e != nil {
		return e
	}
	defer rel()
	s, e := sourceState(p)
	if e != nil {
		return e
	}
	_, e = r.syncLocked(p, s, syncOptions{force: options.force})
	return e
}

type syncOptions struct {
	force bool
	// auto is an unattended run: it takes back a merge that conflicts, and
	// leaves the harnesses alone when they already have this commit.
	auto bool
}

// syncLocked syncs and applies the source, records how it went and tells the
// other machines. It returns the changes that came from elsewhere.
func (r *Runner) syncLocked(p ocp.Paths, s *ocp.State, o syncOptions) ([]repository.Change, error) {
	rr, e := r.syncSource(p, s, o)
	r.record(p, s.Source, e, true)
	if !rr.NoGit {
		if fetch := new(repository.FetchError); !errors.As(e, &fetch) {
			r.answer(p, s)
		}
		r.shareReport(p, s)
	}
	if e != nil || rr.From == "" {
		return nil, e
	}
	received, e := repository.Between(s.Source, rr.From, rr.To)
	if e != nil {
		return nil, nil
	}
	return received, nil
}

func (r *Runner) syncSource(p ocp.Paths, s *ocp.State, o syncOptions) (repository.Result, error) {
	message := "ocp: synchronize configuration"
	if s.Machine != "" {
		message = "sync from " + s.Machine
	}
	rr, e := repository.Sync(s.Source, s.AutoCommit, message)
	if e != nil {
		if o.auto {
			if abortErr := repository.AbortMerge(s.Source); abortErr != nil {
				e = errors.Join(e, abortErr)
			}
		}
		return rr, fmt.Errorf("sync repository: %w", e)
	}
	if !rr.NoGit {
		_ = repository.FetchReports(s.Source)
	}
	r.reportRepository(rr)
	if last := ocp.LoadActivity(p); o.auto && !rr.NoGit && last.Error == "" && last.Version == r.Version && last.Applied == repository.Head(s.Source) && len(unanswered(s.Source, s.Machine, last.Answered)) == 0 {
		return rr, nil
	}
	return rr, r.applySynced(p, s, rr, o.force)
}

func (r *Runner) applySynced(p ocp.Paths, s *ocp.State, rr repository.Result, force bool) error {
	source, e := canonical(s.Source)
	if e != nil {
		return e
	}
	gs, e := gitSkills(source)
	if e != nil {
		return e
	}
	provider, changed, e := skills.Prepare(source, p.Data, gs, s.AutoCommit || rr.NoGit)
	if e != nil {
		return e
	}
	if changed && !rr.NoGit {
		if !s.AutoCommit {
			return errors.New("Git skill lock changed but auto-commit is disabled; commit ocp.lock manually")
		}
		lockResult, e := repository.Sync(source, true, repository.LockMessage)
		if e != nil {
			return fmt.Errorf("commit skill lock: %w", e)
		}
		r.reportRepository(lockResult)
	}
	doc, e := sourceDocument(s)
	if e != nil {
		return e
	}
	if doc.Harnesses != nil {
		return r.refreshHarnesses(p, s, doc, harnessOptions{force: force}, false)
	}
	result, e := ocp.Render(ocp.RenderOptions{Paths: p, Source: source, Force: force, SkillProvider: provider, Machine: s.Machine})
	if d := new(ocp.DriftError); errors.As(e, &d) && !force {
		return r.confirmDrift(p, s, d, "sync")
	}
	if e != nil {
		return e
	}
	skills.PruneCache(source, p.Data)
	fmt.Fprintln(r.Out, "Applied to opencode")
	for _, w := range result.Warnings {
		r.c.Warning(w)
	}
	return nil
}

func (r *Runner) reportRepository(res repository.Result) {
	if res.NoGit {
		r.c.Muted("Repository: local-only (not a Git worktree)")
		return
	}
	actions := make([]string, 0, 4)
	if res.Committed {
		actions = append(actions, "committed local changes")
	}
	if res.Fetched {
		actions = append(actions, "received remote changes")
	}
	if res.Merged {
		actions = append(actions, "merged divergent history")
	}
	if res.Pushed {
		actions = append(actions, "pushed local changes")
	}
	if len(actions) == 0 {
		r.c.Muted("Repository: current")
		return
	}
	r.c.Printf("Repository: %s", strings.Join(actions, ", "))
}
func (r *Runner) status(p ocp.Paths, args []string) error {
	var asJSON bool
	if e := parse("status", args, func(f *flag.FlagSet) { configureStatus(f, &asJSON) }); e != nil {
		return e
	}
	s, e := sourceState(p)
	if e != nil {
		return e
	}
	if asJSON {
		return r.statusJSON(p, s)
	}
	if doc, e := sourceDocument(s); e != nil {
		return e
	} else if doc.Harnesses != nil {
		return r.harnessStatus(p, s, doc)
	}
	source, e := canonical(s.Source)
	if e != nil {
		return e
	}
	line := func(label, value string) {
		fmt.Fprintf(r.Out, "%s %s\n", r.c.Style(color.ANSIDim, label+":"), value)
	}
	line("Source", r.c.Style(color.ANSICyan, source))
	autoCommit := r.c.Style(color.ANSIGreen, "true")
	if !s.AutoCommit {
		autoCommit = r.c.Style(color.ANSIYellow, "false")
	}
	line("Auto-commit", autoCommit)
	if s.Machine != "" {
		line("Machine", r.c.Style(color.ANSIMagenta, s.Machine))
	}
	if ocp.OpenCodeInstalled(p) {
		line("opencode", r.c.Style(color.ANSIGreen, "installed"))
	} else {
		line("opencode", r.c.Style(color.ANSIDim, "not installed"))
	}
	if e := r.nativeSelections(p); e != nil {
		return e
	}
	r.syncStatus(p, s)
	return nil
}
func (r *Runner) reset(p ocp.Paths, args []string) error {
	options, e := parseHarness("reset", args)
	if e != nil {
		return e
	}
	rel, e := lock(p)
	if e != nil {
		return e
	}
	defer rel()
	s, e := sourceState(p)
	if e != nil {
		return e
	}
	targets := ocp.NativeHarnesses()
	if len(options.targets) > 0 {
		targets = options.targets
	}
	if e := r.resetHarnesses(p, targets, options.preview); e != nil {
		return e
	}
	resetOpenCode := len(options.targets) == 0
	for _, h := range options.targets {
		if h == "opencode" {
			resetOpenCode = true
		}
	}
	if !resetOpenCode || options.preview {
		if resetOpenCode && options.preview {
			fmt.Fprintln(r.Out, "opencode: would detach")
		}
		return nil
	}
	// Detaching OpenCode must not orphan remaining native ownership records.
	keepState := false
	for _, h := range ocp.NativeHarnesses() {
		installed, e := ocp.NativeInstalled(p, h)
		if e != nil {
			return e
		}
		keepState = keepState || installed
	}
	source, e := ocp.Reset(p, options.force)
	if e != nil && strings.Contains(e.Error(), "user-owned") && !options.force && r.tty() {
		fmt.Fprint(r.Out, "A user-owned OpenCode configuration will be replaced. Continue? [y/N] ")
		if r.confirm() {
			source, e = ocp.Reset(p, true)
		} else {
			return errors.New("cancelled")
		}
	}
	if e != nil {
		return e
	}
	if keepState {
		s.PreservedOriginal = ""
		if e := ocp.SaveState(p, *s); e != nil {
			return e
		}
	}
	r.c.Success("OCP detached.")
	r.c.Muted("Your OCP configuration remains at: " + source)
	return nil
}

func (r *Runner) clearSection(out io.Writer) {
	fmt.Fprint(out, "\033[H\033[2J")
}

func (r *Runner) tty() bool {
	f, ok := r.In.(*os.File)
	if !ok {
		return false
	}
	i, e := f.Stat()
	return e == nil && i.Mode()&os.ModeCharDevice != 0
}
func (r *Runner) confirm() bool {
	line, _ := bufio.NewReader(r.In).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

func (r *Runner) promptMenu(out io.Writer, title string, options []string) (int, error) {
	fmt.Fprintln(out, "")
	fmt.Fprint(out, title+"\n")
	for i, opt := range options {
		fmt.Fprintf(out, "  %d) %s\n", i+1, opt)
	}
	fmt.Fprint(out, "\nSelection: ")
	line, e := bufio.NewReader(r.In).ReadString('\n')
	if e != nil {
		return 0, e
	}
	line = strings.TrimSpace(line)
	n := len(options)
	for i := 0; i < n; i++ {
		if fmt.Sprint(i+1) == line {
			return i, nil
		}
	}
	fmt.Fprintf(r.Err, "Invalid selection: %q\n", line)
	return r.promptMenu(out, title, options)
}

func (r *Runner) promptText(out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt+" ")
	line, e := bufio.NewReader(r.In).ReadString('\n')
	if e != nil {
		return "", e
	}
	return strings.TrimSpace(line), nil
}

func (r *Runner) promptTextWithDefault(out io.Writer, prompt, def string) (string, error) {
	fmt.Fprintf(out, "%s [%s] ", prompt, def)
	line, e := bufio.NewReader(r.In).ReadString('\n')
	if e != nil {
		return "", e
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def, nil
	}
	return line, nil
}

func defaultMachineName() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "local"
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if i := strings.IndexByte(name, '.'); i >= 0 {
		name = name[:i]
	}
	if name == "" {
		return "local"
	}
	return name
}

// resolveMachineName validates an explicit machine name or falls back to the
// local hostname. Empty input returns the default without prompting.
func resolveMachineName(explicit, prompted string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(explicit))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(prompted))
	}
	if name == "" {
		name = defaultMachineName()
	}
	if err := config.ValidMachineName(name); err != nil {
		return "", err
	}
	return name, nil
}

// promptMachineName resolves the machine identity for interactive setup,
// offering the hostname as an editable default.
func (r *Runner) promptMachineName(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return resolveMachineName(explicit, "")
	}
	answer, e := r.promptTextWithDefault(r.Out, "Machine name", defaultMachineName())
	if e != nil {
		return "", e
	}
	return resolveMachineName("", answer)
}

func (r *Runner) promptMenuDynamic(out io.Writer, title string, hasOPM bool) (int, error) {
	options := []string{
		"Create a new local setup",
		"Import from an existing OpenCode directory",
	}
	if hasOPM {
		options = append(options, "Import from an existing OPM profile")
	}
	options = append(options, "Use an existing OCP repository")
	fmt.Fprintln(out, "")
	fmt.Fprint(out, title+"\n")
	for i, opt := range options {
		fmt.Fprintln(out, r.c.Prompt(i+1, opt))
	}
	fmt.Fprint(out, "\nSelection: ")
	line, e := bufio.NewReader(r.In).ReadString('\n')
	if e != nil {
		return 0, e
	}
	line = strings.TrimSpace(line)
	n := len(options)
	for i := 0; i < n; i++ {
		if fmt.Sprint(i+1) == line {
			return i, nil
		}
	}
	fmt.Fprintf(r.Err, "Invalid selection: %q\n", line)
	return r.promptMenuDynamic(out, title, hasOPM)
}

func (r *Runner) setupImportOPM(p ocp.Paths, source *string, autoCommit *bool, force *bool, machine string) error {
	opmDir := importer.DefaultOPMProfileDir()
	profiles, err := importer.ListOPMProfiles(opmDir)
	if err != nil {
		return err
	}
	if len(profiles) == 0 {
		r.c.Muted("No OPM profiles found.")
		*source = p.OCPSrc
		return r.setupRun(p, *source, true, "", false, *autoCommit, true, machine)
	}
	selected, err := r.selectSingle(profiles, "Choose an OPM profile to import:")
	if err != nil {
		return err
	}
	*source = p.OCPSrc
	if selected == "" {
		r.c.Muted("Skipping OPM import.")
		return r.setupRun(p, *source, true, "", false, *autoCommit, true, machine)
	}
	if e := importer.Import(filepath.Join(opmDir, selected), *source, true); e != nil {
		return fmt.Errorf("import OPM profile %q: %w", selected, e)
	}
	r.c.Success("Imported OPM profile: " + selected)
	return r.setupRun(p, *source, true, "", false, *autoCommit, true, machine)
}

// selectSingle presents a numbered list where pressing a number selects and confirms.
// Pressing Enter alone submits an empty string to skip.
func (r *Runner) selectSingle(profiles []string, title string) (string, error) {
	reader := bufio.NewReader(r.In)

	for {
		r.clearSection(r.Out)

		fmt.Fprintln(r.Out, title)
		fmt.Fprintln(r.Out)
		for i, p := range profiles {
			fmt.Fprintf(r.Out, "  %d) %-25s\n", i+1, p)
		}
		fmt.Fprintln(r.Out)
		fmt.Fprint(r.Out, "Enter a number to select, or Enter alone to skip:")

		line, e := reader.ReadString('\n')
		if e != nil {
			return "", e
		}
		line = strings.TrimSpace(line)

		if line == "" {
			return "", nil
		}

		var n int
		if _, err := fmt.Sscanf(line, "%d", &n); err != nil || n < 1 || n > len(profiles) {
			fmt.Fprintf(r.Err, "Invalid selection: %q\n", line)
			continue
		}
		return profiles[n-1], nil
	}
}

func (r *Runner) importConfig(p ocp.Paths, args []string) error {
	f := flag.NewFlagSet("import", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	var options importOptions
	configureImport(f, &options, p.OCPSrc)
	if err := f.Parse(args); err != nil {
		return commandUsageError("import", err)
	}
	if f.NArg() > 1 {
		return commandUsageError("import", errors.New("import accepts at most one input path"))
	}
	input := p.OpenCode
	if f.NArg() == 1 {
		input = f.Arg(0)
	}
	rel, e := lock(p)
	if e != nil {
		return e
	}
	defer rel()
	if e := importer.Import(input, options.source, options.force); e != nil {
		if !options.force && strings.Contains(e.Error(), "refusing to overwrite") && r.tty() {
			fmt.Fprint(r.Out, "Existing source files will be overwritten. Continue? [y/N] ")
			if r.confirm() {
				if retry := importer.Import(input, options.source, true); retry == nil {
					r.c.Success("Imported OpenCode configuration into " + options.source)
					return nil
				} else {
					return retry
				}
			}
			return errors.New("cancelled")
		}
		return e
	}
	r.c.Success("Imported OpenCode configuration into " + options.source)
	return nil
}
