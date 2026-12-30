package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/ocp"
	"github.com/nando/ocp/internal/repository"
	"github.com/nando/ocp/internal/skills"
)

type harnessOptions struct {
	targets                 harnessFlags
	force, preview, recover bool
}

type harnessFlags []string

func (h *harnessFlags) String() string { return strings.Join(*h, ",") }
func (h *harnessFlags) Set(value string) error {
	if !slices.Contains(config.Harnesses, value) {
		return fmt.Errorf("unknown harness %q; known: %s", value, strings.Join(config.Harnesses, ", "))
	}
	for _, old := range *h {
		if old == value {
			return fmt.Errorf("duplicate harness %q", value)
		}
	}
	*h = append(*h, value)
	return nil
}

func configureHarness(f *flag.FlagSet, o *harnessOptions) {
	f.Var(&o.targets, "harness", "target harness: "+strings.Join(config.Harnesses, ", ")+" (repeatable)")
	f.BoolVar(&o.preview, "preview", false, "preview compatibility and native file changes without writing")
}

func parseHarness(name string, args []string) (harnessOptions, error) {
	var o harnessOptions
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	configureHarness(f, &o)
	f.BoolVar(&o.force, "force", false, "overwrite generated OpenCode drift (never native ownership conflicts)")
	if name == "apply" {
		f.BoolVar(&o.recover, "recover", false, "resume an interrupted native update; requires --harness")
	}
	if err := f.Parse(args); err != nil {
		return o, commandUsageError(name, err)
	}
	if f.NArg() != 0 {
		return o, commandUsageError(name, errors.New("unexpected arguments"))
	}
	return o, nil
}

func sourceDocument(s *ocp.State) (*config.Document, error) {
	return config.Load(filepath.Join(s.Source, config.FileName))
}

func multiHarness(d *config.Document, o harnessOptions) bool {
	return d.Harnesses != nil || len(o.targets) > 0 || o.preview || o.recover
}

// refreshHarnesses resolves and preflights all selected targets before native
// writes. Explicit target incompatibility aborts the entire invocation.
func (r *Runner) refreshHarnesses(p ocp.Paths, s *ocp.State, d *config.Document, o harnessOptions, bootstrap bool) error {
	targets := d.EnabledHarnesses(s.Machine)
	explicit := len(o.targets) > 0
	if explicit {
		targets = append([]string(nil), o.targets...)
	}
	if err := nativeEnvironment(targets); err != nil {
		return err
	}
	if o.recover {
		return r.recoverHarnesses(p, o)
	}
	setup := d.Resolve(s.Machine)
	type selection struct {
		harness  string
		rendered ocp.NativeSetup
		plan     ocp.NativeInstallPlan
		openCode *ocp.OpenCodeInstallPlan
		skip     bool
	}
	var selected []selection
	var skipped []string
	for _, h := range targets {
		var err error
		if h == "opencode" {
			err = ocp.ValidateOpenCode(s.Source, setup.For(h))
		} else {
			// Check compatibility before Git skill materialization.
			withoutSkills := setup.For(h)
			withoutSkills.Skills = nil
			_, err = ocp.PrepareNative(s.Source, withoutSkills, h, s.Machine, nil)
		}
		if err != nil {
			reason := fmt.Sprintf("%s: skipped — %v; unchanged", h, err)
			if explicit {
				return errors.New(reason)
			}
			skipped = append(skipped, reason)
			continue
		}
		selected = append(selected, selection{harness: h})
	}
	for _, message := range skipped {
		fmt.Fprintln(r.Out, message)
	}
	if len(selected) == 0 {
		return errors.New("no compatible harnesses to update")
	}
	// Never mutate canonical lock state in preview mode. Git checkouts are
	// populated only after compatibility preflight.
	gitSkills := append(append([]config.Skill(nil), setup.Skills...), setup.DisabledSkills...)
	provider, _, err := skills.Prepare(s.Source, p.Data, gitSkills, bootstrap && !o.preview)
	if err != nil {
		return err
	}
	if o.preview {
		provider, err = skills.Cached(s.Source, p.Data, gitSkills)
		if err != nil {
			return err
		}
	}
	var conflicts []string
	for i := range selected {
		item := &selected[i]
		if item.harness == "opencode" {
			item.openCode, err = ocp.PrepareOpenCodeInstall(p, s.Source, setup.For(item.harness), provider, *s, o.force)
			if d := new(ocp.DriftError); errors.As(err, &d) {
				conflicts = append(conflicts, "opencode: "+d.Error()+"; move the edits into the source, then rerun with --force")
				continue
			}
			if err != nil {
				return err
			}
			defer item.openCode.Close()
			continue
		}
		item.rendered, err = ocp.PrepareNative(s.Source, setup.For(item.harness), item.harness, s.Machine, provider)
		if err != nil {
			if explicit {
				return fmt.Errorf("%s: %w", item.harness, err)
			}
			fmt.Fprintf(r.Out, "%s: skipped — %v; unchanged\n", item.harness, err)
			item.skip = true
			continue
		}
		item.plan, err = ocp.PlanNativeInstall(p, item.harness, item.rendered)
		if found := conflictLines(item.harness, err); found != nil {
			conflicts = append(conflicts, found...)
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", item.harness, err)
		}
	}
	if len(conflicts) > 0 {
		return conflictsError(conflicts)
	}
	available := 0
	for _, item := range selected {
		if !item.skip {
			available++
		}
	}
	if available == 0 {
		return errors.New("no compatible harnesses to update")
	}
	if bootstrap && !o.preview {
		// Register the source before the first native publication so an
		// interrupted first-time setup can use the ordinary recovery command.
		if existing, err := ocp.LoadState(p); err != nil {
			return err
		} else if existing == nil {
			if err := ocp.SaveState(p, *s); err != nil {
				return err
			}
		}
	}
	if !o.preview {
		r.warnings = append([]string{}, skipped...)
	}
	for _, item := range selected {
		if item.skip {
			continue
		}
		if o.preview {
			outcome := "would be updated"
			if item.openCode != nil && item.openCode.Unchanged ||
				item.openCode == nil && len(item.plan.Changes)+len(item.plan.MCPChanges()) == 0 {
				outcome = "no changes"
			}
			fmt.Fprintf(r.Out, "%s: %s\n", item.harness, outcome)
			for _, change := range item.plan.Changes {
				fmt.Fprintf(r.Out, "  %s\n", change.Key)
			}
			for _, op := range item.plan.MCPChanges() {
				fmt.Fprintf(r.Out, "  mcp %s\n", op)
			}
			for _, warning := range append(item.rendered.Warnings, item.plan.Warnings...) {
				r.c.Warning(warning)
			}
			continue
		}
		if item.harness == "opencode" {
			err = ocp.ApplyOpenCodeInstall(item.openCode)
		} else {
			err = ocp.ApplyNativePlan(p, item.plan)
		}
		if err != nil {
			return fmt.Errorf("%s update failed (earlier targets may already be updated): %w", item.harness, err)
		}
		fmt.Fprintf(r.Out, "%s: applied\n", item.harness)
		for _, warning := range append(item.rendered.Warnings, item.plan.Warnings...) {
			r.warnings = append(r.warnings, warning)
			r.c.Warning(warning)
		}
	}
	if !o.preview {
		skills.PruneCache(s.Source, p.Data)
	}
	return nil
}

// conflictLines returns the conflicts in err, one line each, naming the
// harness, or nil when err is something else.
func conflictLines(harness string, err error) []string {
	found := new(ocp.ConflictError)
	if !errors.As(err, &found) {
		return nil
	}
	lines := make([]string, len(found.Conflicts))
	for i, c := range found.Conflicts {
		lines[i] = harness + ": " + c
	}
	return lines
}

// conflictsError reports every conflict of every harness at once. Planning
// writes nothing, so they can all be fixed before the next attempt.
func conflictsError(conflicts []string) error {
	noun := "conflicts"
	if len(conflicts) == 1 {
		noun = "conflict"
	}
	return fmt.Errorf("%d %s to resolve first; no harness was changed:\n  %s", len(conflicts), noun, strings.Join(conflicts, "\n  "))
}

func (r *Runner) recoverHarnesses(p ocp.Paths, o harnessOptions) error {
	if len(o.targets) == 0 || o.preview {
		return errors.New("--recover requires explicit --harness targets and cannot be combined with --preview")
	}
	if err := nativeEnvironment(o.targets); err != nil {
		return err
	}
	for _, h := range o.targets {
		if h == "opencode" {
			return errors.New("--recover does not apply to opencode")
		}
	}
	for _, h := range o.targets {
		if err := ocp.RecoverNative(p, h); err != nil {
			return err
		}
		fmt.Fprintf(r.Out, "%s: recovery complete\n", h)
	}
	return nil
}

func (r *Runner) nativeSelections(p ocp.Paths) error {
	for _, h := range ocp.NativeHarnesses() {
		installed, err := ocp.NativeInstalled(p, h)
		if err != nil {
			return err
		}
		if installed {
			fmt.Fprintf(r.Out, "%s: installed\n", h)
		}
	}
	return nil
}

func (r *Runner) resetHarnesses(p ocp.Paths, targets []string, preview bool) error {
	var plans []ocp.NativeInstallPlan
	var conflicts []string
	for _, h := range targets {
		if h == "opencode" {
			continue
		}
		installed, err := ocp.NativeInstalled(p, h)
		if err != nil {
			return err
		}
		if !installed {
			continue
		}
		plan, err := ocp.PlanNativeReset(p, h)
		if found := conflictLines(h, err); found != nil {
			conflicts = append(conflicts, found...)
			continue
		}
		if err != nil {
			return err
		}
		plans = append(plans, plan)
	}
	if len(conflicts) > 0 {
		return conflictsError(conflicts)
	}
	for _, plan := range plans {
		if preview {
			fmt.Fprintf(r.Out, "%s: would detach\n", plan.Harness)
			continue
		}
		if err := ocp.ApplyNativePlan(p, plan); err != nil {
			return err
		}
		fmt.Fprintf(r.Out, "%s: detached\n", plan.Harness)
		for _, warning := range plan.Warnings {
			r.c.Warning(warning)
		}
	}
	return nil
}

func (r *Runner) harnessStatus(p ocp.Paths, s *ocp.State, doc *config.Document) error {
	fmt.Fprintf(r.Out, "Source: %s\nAuto-commit: %t\n", s.Source, s.AutoCommit)
	if s.Machine != "" {
		fmt.Fprintf(r.Out, "Machine: %s\n", s.Machine)
	}
	enabled := map[string]bool{}
	for _, h := range doc.EnabledHarnesses(s.Machine) {
		enabled[h] = true
	}
	for _, h := range config.Harnesses {
		installed, err := harnessInstalled(p, h)
		if err != nil {
			return err
		}
		if !enabled[h] && !installed {
			continue
		}
		state := "not installed"
		if installed {
			state = "installed"
			if !enabled[h] {
				state += " (disabled; retained)"
			}
		}
		fmt.Fprintf(r.Out, "%s: %s\n", h, state)
	}
	r.syncStatus(p, s)
	return nil
}

// syncStatus says how syncing goes here and where the other machines stand.
func (r *Runner) syncStatus(p ocp.Paths, s *ocp.State) {
	if last := lastSync(ocp.LoadActivity(p)); last != "" {
		fmt.Fprintln(r.Out, "Last sync: "+last)
	}
	auto, _ := ocp.LoadAuto(p)
	fmt.Fprintln(r.Out, "Automatic sync: "+autoLabel(auto))
	head := repository.Head(s.Source)
	for _, m := range machineReports(s.Source) {
		if m.Machine != s.Machine {
			fmt.Fprintf(r.Out, "%s: %s (seen %s)\n", m.Machine, m.state(head), ago(m.Time))
		}
	}
}

// harnessInstalled reports whether a harness runs OCP's setup.
func harnessInstalled(p ocp.Paths, h string) (bool, error) {
	if h == "opencode" {
		return ocp.OpenCodeInstalled(p), nil
	}
	return ocp.NativeInstalled(p, h)
}

// The native harness APIs intentionally do not redirect these homes. Respect
// an explicit user override by refusing to install into an unused default path.
func nativeEnvironment(targets []string) error {
	for _, h := range targets {
		if key := ocp.CustomHome(h); key != "" {
			return fmt.Errorf("%s is set; custom native homes are not supported yet (no files changed)", key)
		}
	}
	return nil
}
