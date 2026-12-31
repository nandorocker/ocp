package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Only limits an entry to some harnesses, some machines, or both. An empty
// list does not limit. The zero value applies everywhere.
type Only struct {
	Harness []string `json:"harness,omitempty"`
	Machine []string `json:"machine,omitempty"`
	// ByMachine replaces both lists on the machines it names: the harnesses
	// that get the entry there, or just "all" or "none".
	ByMachine map[string][]string `json:"by_machine,omitempty"`
}

const (
	allHarnesses = "all"
	noHarness    = "none"
)

func (o Only) isZero() bool { return len(o.Harness)+len(o.Machine)+len(o.ByMachine) == 0 }

// on returns the limit as it stands on one machine, which leaves harnesses
// only, and whether the entry reaches that machine at all.
func (o Only) on(machine string) (Only, bool) {
	names, ok := o.ByMachine[machine]
	switch {
	case !ok:
		return Only{Harness: o.Harness}, o.onMachine(machine)
	case slices.Equal(names, []string{noHarness}):
		return Only{}, false
	case slices.Equal(names, []string{allHarnesses}):
		return Only{}, true
	}
	return Only{Harness: names}, true
}

// namesHarness reports whether the limit names any single harness.
func (o Only) namesHarness() bool {
	for _, names := range o.ByMachine {
		if names[0] != allHarnesses && names[0] != noHarness {
			return true
		}
	}
	return len(o.Harness) > 0
}

func (o Only) onHarness(name string) bool {
	return len(o.Harness) == 0 || slices.Contains(o.Harness, name)
}

func (o Only) onMachine(name string) bool {
	return len(o.Machine) == 0 || slices.Contains(o.Machine, name)
}

// Limits are kept beside the entries they belong to, keyed by the entry's
// identity. MCP servers and providers carry theirs inside the native config
// instead, so it follows the ordinary merge.
func skillKey(s Skill) string         { return "skill\x00" + s.identity() }
func pluginKey(plugin string) string  { return "plugin\x00" + pluginIdentity(plugin) }
func instructionKey(in string) string { return "instruction\x00" + in }
func agentKey(name string) string     { return "agent\x00" + name }

// mergeOnly layers child's limits over base's. A list entry that child
// declares again takes child's limit, even when that is none. Agents merge
// setting by setting, so they keep the base limit unless child sets one.
func mergeOnly(base, child composition) map[string]Only {
	out := make(map[string]Only, len(base.only)+len(child.only))
	for key, only := range base.only {
		out[key] = only
	}
	for _, s := range child.skills {
		delete(out, skillKey(s))
	}
	for _, p := range child.plugins {
		delete(out, pluginKey(p))
	}
	for _, in := range child.instructions {
		delete(out, instructionKey(in))
	}
	for key, only := range child.only {
		out[key] = only
	}
	return out
}

// For returns the setup as one harness gets it, without the entries limited to
// other harnesses.
func (s Setup) For(harness string) Setup {
	return s.filter(func(o Only) (Only, bool) { return Only{}, o.onHarness(harness) })
}

// forMachine drops the entries limited to other machines. Limits on harnesses
// stay for For to apply.
func (s Setup) forMachine(machine string) Setup {
	return s.filter(func(o Only) (Only, bool) { return o.on(machine) })
}

// filter keeps the entries that pass, each with the limit it has left.
func (s Setup) filter(pass func(Only) (Only, bool)) Setup {
	left := map[string]Only{}
	match := func(key string) bool {
		only, ok := pass(s.only[key])
		if ok && !only.isZero() {
			left[key] = only
		}
		return ok
	}
	s.Skills = keep(s.Skills, func(v Skill) bool { return match(skillKey(v)) })
	s.Plugins = keep(s.Plugins, func(v string) bool { return match(pluginKey(v)) })
	s.Instructions = keep(s.Instructions, func(v string) bool { return match(instructionKey(v)) })
	s.Agents = cloneAgents(s.Agents)
	for name := range s.Agents {
		if !match(agentKey(name)) {
			delete(s.Agents, name)
		}
	}
	s.Config = cloneMap(s.Config)
	eachConfigEntry(s.Config, func(parent map[string]any, name, _ string) error {
		entry := parent[name].(map[string]any)
		only, _ := onlyFromValue(entry["only"])
		if only, ok := pass(only); !ok {
			delete(parent, name)
		} else if only.isZero() {
			delete(entry, "only")
		} else {
			entry["only"] = onlyValue(only)
		}
		return nil
	})
	s.only = left
	return s
}

func keep[T any](in []T, ok func(T) bool) []T {
	out := in[:0:0]
	for _, v := range in {
		if ok(v) {
			out = append(out, v)
		}
	}
	return out
}

// eachConfigEntry visits the native config entries that accept `only:` and
// declare one: MCP servers in both shapes, and OpenCode providers. fn may delete
// the entry.
func eachConfigEntry(cfg map[string]any, fn func(parent map[string]any, name, path string) error) error {
	visit := func(parent map[string]any, path string) error {
		for _, name := range sortedKeys(parent) {
			if servers, ok := parent[name].(map[string]any); ok && path == "mcp" && name == "servers" && servers["type"] == nil {
				continue // the list of servers, not a server
			}
			if entry, ok := parent[name].(map[string]any); ok && entry["only"] != nil {
				if err := fn(parent, name, path+"."+name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if mcp, ok := cfg["mcp"].(map[string]any); ok {
		if servers, ok := mcp["servers"].(map[string]any); ok && servers["type"] == nil {
			if err := visit(servers, "mcp.servers"); err != nil {
				return err
			}
		}
		if err := visit(mcp, "mcp"); err != nil {
			return err
		}
	}
	for _, key := range []string{"provider", "providers"} {
		if providers, ok := cfg[key].(map[string]any); ok {
			if err := visit(providers, key); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateConfigOnly checks every `only:` inside a native config map.
func validateConfigOnly(cfg map[string]any, label string) error {
	return eachConfigEntry(cfg, func(parent map[string]any, name, path string) error {
		only, err := onlyFromValue(parent[name].(map[string]any)["only"])
		if err == nil && only.namesHarness() && !strings.HasPrefix(path, "mcp") {
			err = errOpenCodeOnly
		}
		if err != nil {
			return fmt.Errorf("%s.%s: %w", label, path, err)
		}
		return nil
	})
}

var errOpenCodeOnly = errors.New("only: harness has no use here, because only OpenCode reads this; use only: {machine: ...}")

const onlyForm = "only must be a mapping such as {harness: claude}, {machine: laptop} or both, with one name or a list, and by_machine: {laptop: codex} for a machine that differs"

func parseOnly(node *yaml.Node) (Only, error) {
	value, err := nativeValue(node)
	if err != nil {
		return Only{}, fmt.Errorf("only: %w", err)
	}
	return onlyFromValue(value)
}

func onlyFromValue(value any) (Only, error) {
	if value == nil {
		return Only{}, nil
	}
	m, ok := value.(map[string]any)
	if !ok || len(m) == 0 {
		return Only{}, errors.New(onlyForm)
	}
	var out Only
	for _, key := range sortedKeys(m) {
		if key == "by_machine" {
			var err error
			if out.ByMachine, err = byMachine(m[key]); err != nil {
				return Only{}, err
			}
			continue
		}
		names, err := oneOrMore(m[key])
		if err != nil {
			return Only{}, err
		}
		switch key {
		case "harness":
			for _, name := range names {
				if !knownHarness(name) {
					return Only{}, fmt.Errorf("only: unknown harness %q; known: %s", name, strings.Join(Harnesses, ", "))
				}
			}
			out.Harness = names
		case "machine":
			for _, name := range names {
				if err := validName("machine", name); err != nil {
					return Only{}, fmt.Errorf("only: %w", err)
				}
			}
			out.Machine = names
		default:
			return Only{}, fmt.Errorf("only: unknown key %q; %s", key, onlyForm)
		}
	}
	return out, nil
}

func byMachine(value any) (map[string][]string, error) {
	m, ok := value.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, errors.New("only: by_machine must map a machine to its harnesses, all or none, such as {laptop: [claude, codex]}")
	}
	out := make(map[string][]string, len(m))
	for _, machine := range sortedKeys(m) {
		if err := validName("machine", machine); err != nil {
			return nil, fmt.Errorf("only: by_machine: %w", err)
		}
		names, err := oneOrMore(m[machine])
		if err != nil {
			return nil, fmt.Errorf("only: by_machine: %s needs its harnesses, all or none", machine)
		}
		for _, name := range names {
			if !knownHarness(name) && (len(names) > 1 || name != allHarnesses && name != noHarness) {
				return nil, fmt.Errorf("only: by_machine: %s: unknown harness %q; use all, none, or some of: %s", machine, name, strings.Join(Harnesses, ", "))
			}
		}
		out[machine] = names
	}
	return out, nil
}

func oneOrMore(value any) ([]string, error) {
	list, ok := value.([]any)
	if !ok {
		list = []any{value}
	}
	if len(list) == 0 {
		return nil, errors.New(onlyForm)
	}
	out := make([]string, len(list))
	for i, item := range list {
		name, ok := item.(string)
		if !ok {
			return nil, errors.New(onlyForm)
		}
		out[i] = name
	}
	return out, nil
}

// limitedList parses a list whose entries are strings, or mappings of key to
// that string plus `only:`.
func limitedList(node *yaml.Node, label, key string, identity func(string) string, only map[string]Only) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s must be a list", label)
	}
	out := make([]string, len(node.Content))
	seen := map[string]bool{}
	for i, item := range node.Content {
		var limit Only
		if item.Kind == yaml.MappingNode {
			values, err := mapping(item, label+" entry", key, "only")
			if err != nil {
				return nil, err
			}
			if item = values[key]; item == nil {
				return nil, fmt.Errorf("%s entry needs %s: next to only:", label, key)
			}
			if limit, err = requiredOnly(values["only"]); err != nil {
				return nil, fmt.Errorf("%s: %w", label, err)
			}
			if key == "plugin" && limit.namesHarness() {
				return nil, fmt.Errorf("%s: %w", label, errOpenCodeOnly)
			}
		}
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return nil, fmt.Errorf("%s entries must be strings, or mappings with %s: and only:", label, key)
		}
		out[i] = item.Value
		if err := addOnly(only, seen, identity(item.Value), limit); err != nil {
			return nil, fmt.Errorf("%s entry %q %w", label, item.Value, err)
		}
	}
	return out, nil
}

func requiredOnly(node *yaml.Node) (Only, error) {
	if node == nil {
		return Only{}, errors.New("entry is missing only:")
	}
	return parseOnly(node)
}

// addOnly records a limit. The same entry twice in one list is fine as long as
// neither is limited: with a limit it would be unclear which one counts.
func addOnly(only map[string]Only, seen map[string]bool, key string, limit Only) error {
	_, limited := only[key]
	if seen[key] && (limited || !limit.isZero()) {
		return errors.New("is listed more than once with only:; list it once and name every harness or machine there")
	}
	seen[key] = true
	if !limit.isZero() {
		only[key] = limit
	}
	return nil
}

// rejectMachineLimit fails when a machine overlay limits an entry to machines,
// which the overlay itself already does.
func rejectMachineLimit(o MachineOverlay, label string) error {
	err := fmt.Errorf("%s already limits its entries to that machine; only: takes just harness: there", label)
	for _, only := range o.only {
		if len(only.Machine)+len(only.ByMachine) > 0 {
			return err
		}
	}
	return eachConfigEntry(o.Config, func(parent map[string]any, name, _ string) error {
		if only, _ := onlyFromValue(parent[name].(map[string]any)["only"]); len(only.Machine)+len(only.ByMachine) > 0 {
			return err
		}
		return nil
	})
}
