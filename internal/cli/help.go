package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

type command struct {
	name, usage, summary, description string
	examples                          []string
	configure                         func(*flag.FlagSet)
}

type setupOptions struct {
	noAuto, force         bool
	repo, source, machine string
}

func configureSetup(f *flag.FlagSet, o *setupOptions) {
	f.BoolVar(&o.noAuto, "no-auto-commit", false, "disable automatic commits")
	f.BoolVar(&o.force, "force", false, "overwrite generated drift")
	f.StringVar(&o.repo, "repo", "", "repository URL for non-interactive mode")
	f.StringVar(&o.source, "source", "", "source directory for non-interactive mode")
	f.StringVar(&o.machine, "machine", "", "machine name (defaults to hostname)")
}

type forceOptions struct{ force bool }

func configureForce(f *flag.FlagSet, o *forceOptions, description string) {
	f.BoolVar(&o.force, "force", false, description)
}

type importOptions struct {
	source string
	force  bool
}

func configureImport(f *flag.FlagSet, o *importOptions, source string) {
	f.StringVar(&o.source, "source", source, "source directory")
	f.BoolVar(&o.force, "force", false, "overwrite target files")
}

func commands() []command {
	return []command{
		{"setup", "setup [options]", "Initialize OCP from a local source or repository.", "Set up OCP.", []string{"ocp setup", "ocp setup --source ./ocp-config"}, func(f *flag.FlagSet) { configureSetup(f, &setupOptions{}) }},
		{"sync", "sync [options]", "Synchronize configuration and apply it.", "Sync the configured source repository and apply the setup.", []string{"ocp sync", "ocp sync --force"}, func(f *flag.FlagSet) { configureForce(f, &forceOptions{}, "overwrite generated drift") }},
		{"apply", "apply [options]", "Refresh selected harness configurations.", "Apply the source without synchronizing it. Explicit incompatible targets fail; default incompatible targets are skipped unchanged.", []string{"ocp apply", "ocp apply --harness claude", "ocp apply --preview"}, func(f *flag.FlagSet) {
			configureHarness(f, &harnessOptions{})
			configureForce(f, &forceOptions{}, "overwrite generated OpenCode drift")
			f.Bool("recover", false, "resume an interrupted native update; requires --harness")
		}},
		{"status", "status [--json]", "Show OCP status.", "Show the configured source, this machine, and which harnesses run the setup.", []string{"ocp status", "ocp status --json"}, func(f *flag.FlagSet) {
			var asJSON bool
			configureStatus(f, &asJSON)
		}},
		{"show", "show [options]", "Show what the setup carries.", "Show the whole configuration: what every machine shares and what each machine adds or replaces.", []string{"ocp show", "ocp show --all", "ocp show --json"}, func(f *flag.FlagSet) { configureShow(f, &showOptions{}) }},
		{"history", "history [options]", "List recent changes to the setup.", "List recent changes to the source, newest first, with the id that undo takes.", []string{"ocp history", "ocp history --json"}, func(f *flag.FlagSet) { configureHistory(f, &historyOptions{}) }},
		{"undo", "undo [<change>] [--preview]", "Take back a change on every machine.", "Reverse one change, by default the newest, apply the result and send it to the other machines. Later changes stay. Repeat it to go further back; undoing an undo brings the change back.", []string{"ocp undo", "ocp undo 1a2b3c4d", "ocp undo --preview"}, func(f *flag.FlagSet) { configureUndo(f, &undoOptions{}) }},
		{"auto", "auto [on|off|run] [options]", "Sync this machine on a schedule.", "Keep this machine in step without running sync yourself. Edits are left alone until they have rested for five minutes. Problems and changes made on other machines go to the --notify command. Without an action, show the current settings.", []string{"ocp auto", "ocp auto on --every 15m", "ocp auto on --notify 'mail -s OCP me@example.com'", "ocp auto off"}, func(f *flag.FlagSet) { configureAuto(f, &autoOptions{}) }},
		{"panel", "panel [--port <port>]", "Open the control panel.", "Serve a web page that shows what each harness and machine gets, and changes it. It listens on this machine only and has no login; publish it no further than your own private network.", []string{"ocp panel", "ocp panel --port 7420"}, func(f *flag.FlagSet) { configurePanel(f, &panelOptions{}) }},
		{"version", "version", "Show the OCP version.", "Print the version embedded when OCP was built.", []string{"ocp version", "ocp --version"}, nil},
		{"adopt", "adopt [--json] [--write <dir>]", "Find setup outside OCP.", "List the instructions, skills and MCP servers your harnesses hold outside OCP, compared with each other and with the source. --write creates a new source from them.", []string{"ocp adopt", "ocp adopt --json", "ocp adopt --write ~/.config/ocp"}, func(f *flag.FlagSet) { configureAdopt(f, &adoptOptions{}) }},
		{"import", "import [options] [path]", "Import an OpenCode configuration.", "Import an OpenCode configuration into an OCP source.", []string{"ocp import ~/.config/opencode", "ocp import --source ./ocp-config"}, func(f *flag.FlagSet) { configureImport(f, &importOptions{}, "") }},
		{"upgrade", "upgrade [options] [skill <name>]", "Advance Git skills that follow a branch.", "Move Git skills that follow a branch to its latest commit, update ocp.lock and apply the setup. Skills pinned to a tag or commit are never advanced.", []string{"ocp upgrade", "ocp upgrade --preview", "ocp upgrade skill frontend-design"}, func(f *flag.FlagSet) { configureUpgrade(f, &upgradeOptions{}) }},
		{"reset", "reset [options]", "Detach OCP and restore owned configuration.", "Restore OCP-owned files and settings. Native ownership conflicts are never forced.", []string{"ocp reset", "ocp reset --harness claude"}, func(f *flag.FlagSet) {
			configureHarness(f, &harnessOptions{})
			configureForce(f, &forceOptions{}, "replace user-owned OpenCode config")
		}},
	}
}

func commandByName(name string) *command {
	for _, c := range commands() {
		if c.name == name {
			return &c
		}
	}
	return nil
}

func (r *Runner) help() {
	fmt.Fprint(r.Out, `OCP manages one setup for OpenCode, Claude Code, Codex, Grok, and Antigravity.

Usage: ocp [global options] <command> [arguments]

Getting Started:
  ocp setup    Initialize your OCP configuration.

Commands:
`)
	for _, c := range commands() {
		fmt.Fprintf(r.Out, "  %-8s %s\n", c.name, c.summary)
	}
	fmt.Fprint(r.Out, `
Global Options:
  --help       Show help.
  --version    Show the version.
  --no-color   Disable color output.

Examples:
  ocp setup
  ocp sync

Documentation: https://github.com/nandorocker/ocp
`)
}

func (r *Runner) commandHelp(c *command) {
	fmt.Fprintf(r.Out, "Usage: ocp %s\n\n%s\n\n%s\n", c.usage, c.summary, c.description)
	if c.configure != nil {
		f := flag.NewFlagSet(c.name, flag.ContinueOnError)
		f.SetOutput(io.Discard)
		c.configure(f)
		fmt.Fprintln(r.Out, "\nOptions:")
		f.VisitAll(func(fl *flag.Flag) {
			name := "--" + fl.Name
			if _, ok := fl.Value.(interface{ IsBoolFlag() bool }); !ok {
				name += " value"
			}
			fmt.Fprintf(r.Out, "  %-24s %s\n", name, fl.Usage)
		})
	}
	if len(c.examples) != 0 {
		fmt.Fprintln(r.Out, "\nExamples:")
		fmt.Fprintln(r.Out, "  "+strings.Join(c.examples, "\n  "))
	}
}

func unknownCommand(name string) error {
	switch name {
	case "use", "run", "list":
		return usageError(fmt.Errorf("%q was removed together with profiles: every harness gets the setup in ocp.yaml. `ocp apply` installs it and `ocp show` lists it", name))
	}
	message := fmt.Sprintf("unknown command %q", name)
	if suggestion := commandSuggestion(name); suggestion != "" {
		message += fmt.Sprintf(". Did you mean %q?", suggestion)
	}
	return usageError(errors.New(message))
}

func commandSuggestion(name string) string {
	best, bestDistance, tied := "", 3, false
	for _, command := range commands() {
		distance := editDistance(name, command.name)
		if distance < bestDistance {
			best, bestDistance, tied = command.name, distance, false
		} else if distance == bestDistance {
			tied = true
		}
	}
	if tied || bestDistance > 2 {
		return ""
	}
	return best
}

func editDistance(a, b string) int {
	aRunes, bRunes := []rune(a), []rune(b)
	previous := make([]int, len(bRunes)+1)
	for index := range previous {
		previous[index] = index
	}
	for i, ar := range aRunes {
		current := make([]int, len(previous))
		current[0] = i + 1
		for j, br := range bRunes {
			cost := 0
			if ar != br {
				cost = 1
			}
			current[j+1] = min(current[j]+1, previous[j+1]+1, previous[j]+cost)
		}
		previous = current
	}
	return previous[len(bRunes)]
}
