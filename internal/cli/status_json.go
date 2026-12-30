package cli

import (
	"encoding/json"
	"flag"
	"path/filepath"

	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/ocp"
)

func configureStatus(f *flag.FlagSet, asJSON *bool) {
	f.BoolVar(asJSON, "json", false, "print status as JSON for scripts and agents")
}

type statusDoc struct {
	Source     string `json:"source"`
	ConfigFile string `json:"config_file"`
	AutoCommit bool   `json:"auto_commit"`
	Machine    string `json:"machine,omitempty"`
	// Harnesses are the enabled ones; Installed those that run OCP's setup.
	Harnesses []string `json:"harnesses"`
	Installed []string `json:"installed"`
	Error     string   `json:"error,omitempty"`
	// LastSync is how the last sync or apply here went; Auto is this
	// machine's schedule, absent when off.
	LastSync *ocp.Activity `json:"last_sync,omitempty"`
	Auto     *ocp.Auto     `json:"auto,omitempty"`
	// Machines is what every machine last reported, this one included.
	Machines []machineReport `json:"machines,omitempty"`
}

// statusJSON reports where the source lives and what each harness runs, so
// an agent can find the file to edit. A source that does not parse is
// reported, not fatal: fixing it is often the reason to ask.
func (r *Runner) statusJSON(p ocp.Paths, s *ocp.State) error {
	source := s.Source
	if c, err := canonical(s.Source); err == nil {
		source = c
	}
	out := statusDoc{Source: source, ConfigFile: filepath.Join(source, config.FileName), AutoCommit: s.AutoCommit, Machine: s.Machine, Harnesses: []string{"opencode"}, Installed: installedHarnesses(p)}
	if last := ocp.LoadActivity(p); !last.Time.IsZero() {
		out.LastSync = &last
	}
	out.Auto, _ = ocp.LoadAuto(p)
	out.Machines = machineReports(source)
	if doc, err := sourceDocument(s); err != nil {
		out.Error = err.Error()
	} else {
		out.Harnesses = doc.EnabledHarnesses(s.Machine)
	}
	enc := json.NewEncoder(r.Out)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
