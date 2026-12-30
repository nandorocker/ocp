package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/ocp"
	"github.com/nando/ocp/internal/repository"
)

type historyOptions struct {
	json  bool
	limit int
}

func configureHistory(f *flag.FlagSet, o *historyOptions) {
	f.BoolVar(&o.json, "json", false, "print machine-readable JSON")
	f.IntVar(&o.limit, "limit", 15, "number of changes to list")
}

func (r *Runner) history(p ocp.Paths, args []string) error {
	var o historyOptions
	if err := parse("history", args, func(f *flag.FlagSet) { configureHistory(f, &o) }); err != nil {
		return err
	}
	if o.limit < 1 {
		return commandUsageError("history", errors.New("history: --limit must be at least 1"))
	}
	s, err := sourceState(p)
	if err != nil {
		return err
	}
	changes, err := repository.History(s.Source, o.limit)
	if err != nil {
		return fmt.Errorf("read history: %w", err)
	}
	if o.json {
		if changes == nil {
			changes = []repository.Change{}
		}
		enc := json.NewEncoder(r.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(changes)
	}
	for _, c := range changes {
		note := ""
		if c.Undone {
			note = "  (undone)"
		}
		fmt.Fprintf(r.Out, "%s  %-12s  %s%s\n", c.ID[:8], ago(c.Time), c.Subject, note)
	}
	return nil
}

type undoOptions struct{ preview bool }

func configureUndo(f *flag.FlagSet, o *undoOptions) {
	f.BoolVar(&o.preview, "preview", false, "show which change would be undone without doing it")
}

// undo reverses one change of the source, applies the result here and sends it
// to the other machines like any other change.
func (r *Runner) undo(p ocp.Paths, args []string) error {
	id := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, args = args[0], args[1:]
	}
	var o undoOptions
	f := flag.NewFlagSet("undo", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	configureUndo(f, &o)
	if err := f.Parse(args); err != nil {
		return commandUsageError("undo", err)
	}
	if f.NArg() == 1 && id == "" {
		id = f.Arg(0)
	} else if f.NArg() > 0 {
		return commandUsageError("undo", errors.New("undo takes at most one change"))
	}
	release, err := lock(p)
	if err != nil {
		return err
	}
	defer release()
	s, err := sourceState(p)
	if err != nil {
		return err
	}
	return r.undoLocked(p, s, id, o.preview)
}

func (r *Runner) undoLocked(p ocp.Paths, s *ocp.State, id string, preview bool) error {
	source, err := canonical(s.Source)
	if err != nil {
		return err
	}
	c, err := findChange(source, id)
	if err != nil {
		return err
	}
	if preview {
		fmt.Fprintf(r.Out, "Would undo %s (%s): %s\n", c.ID[:8], ago(c.Time), c.Subject)
		for _, file := range c.Files {
			fmt.Fprintf(r.Out, "  %s\n", file)
		}
		return nil
	}
	err = repository.Undo(source, c, func() error {
		_, err := config.Load(filepath.Join(source, config.FileName))
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(r.Out, "Undid %s: %s\n", c.ID[:8], c.Subject)
	if repository.HasUpstream(source) {
		_, err = r.syncLocked(p, s, syncOptions{})
	} else {
		err = r.applyLocked(p, s, harnessOptions{})
	}
	if err != nil {
		return fmt.Errorf("the source is changed back, but it could not be applied: %w", err)
	}
	return nil
}

// findChange resolves a change by the start of its id. Without one it is the
// newest change still in effect, so repeated undos walk back.
func findChange(source, id string) (repository.Change, error) {
	changes, err := repository.History(source, 500)
	if err != nil {
		return repository.Change{}, fmt.Errorf("undo needs a source kept in Git: %w", err)
	}
	var found []repository.Change
	for i, c := range changes {
		if id == "" && c.Undoes == "" && !c.Undone && i < len(changes)-1 {
			return c, nil
		}
		if len(id) >= 4 && strings.HasPrefix(c.ID, id) {
			found = append(found, c)
		}
	}
	switch {
	case id == "":
		return repository.Change{}, errors.New("there is no change left to undo")
	case len(found) == 1 && found[0].Undone:
		return repository.Change{}, fmt.Errorf("%q is already undone", found[0].Subject)
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return repository.Change{}, fmt.Errorf("%q matches more than one change; use more of the id", id)
	}
	return repository.Change{}, fmt.Errorf("no recent change %q; ocp history lists them", id)
}
