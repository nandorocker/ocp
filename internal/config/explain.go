package config

import (
	"path"
	"reflect"
	"sort"
	"strings"
)

// Attribution says where an entry comes from and whether it replaces a value
// the shared setup defines.
type Attribution struct {
	// Machine is the machine whose overlay supplies the entry. It is empty for
	// entries every machine shares.
	Machine string
	// Override is true only when the entry replaces a different value that the
	// shared setup already defined. Declaring something new, or declaring the
	// same value again, is not an override.
	Override bool
	// Only is the entry's own limit, if it has one.
	Only Only
}

// SkillView is a resolved skill and its attribution.
type SkillView struct {
	Skill Skill
	Attribution
}

// PluginView is a resolved top-level plugin declaration and its attribution.
type PluginView struct {
	Plugin string
	Attribution
}

// NamedView is a named resolved entry (agent, instruction).
type NamedView struct {
	Name string
	Attribution
}

// ConfigView is one attributed entry of the native config: a top-level key, or
// an individual entry under mcp.servers, provider and providers. Value is the
// merged value at that path for the layer's resolution.
type ConfigView struct {
	Path  string
	Value any
	Attribution
}

// Explanation is the whole configuration, independent of the current machine:
// the shared entries, plus the entries each machine overlay adds or replaces.
type Explanation struct {
	// Setup is the shared setup, resolved without any machine overlay.
	Setup Setup
	// Machines lists every machine named by an overlay, sorted.
	Machines []string

	Skills       []SkillView
	Plugins      []PluginView
	Agents       []NamedView
	Instructions []NamedView
	Config       []ConfigView
}

// Explain annotates each skill, plugin, agent, instruction and config key with
// the layer that supplied it. It describes the configuration file and what it
// affects, so it covers every machine, not just the current one.
func (doc *Document) Explain() Explanation {
	out := Explanation{Setup: doc.Shared(), Machines: doc.machineNames()}
	t := newOriginTracker()
	t.apply(Attribution{}, compositionFromDocument(doc))
	out.fillFrom(t, out.Setup)
	for _, m := range sortedKeys(doc.Machines) {
		tm := newOriginTracker()
		tm.apply(Attribution{}, compositionFromDocument(doc))
		tm.apply(Attribution{Machine: m}, compositionFromOverlay(doc.Machines[m]))
		var view Explanation
		view.fillFrom(tm, doc.merged(m))
		out.addMachine(m, view)
	}
	return out
}

// machineNames lists every machine the document mentions.
func (doc *Document) machineNames() []string {
	names := map[string]bool{}
	for m := range doc.Machines {
		names[m] = true
	}
	for _, only := range doc.only {
		for _, m := range only.Machine {
			names[m] = true
		}
		for m := range only.ByMachine {
			names[m] = true
		}
	}
	_ = eachConfigEntry(doc.Config, func(parent map[string]any, name, _ string) error {
		only, _ := onlyFromValue(parent[name].(map[string]any)["only"])
		for _, m := range only.Machine {
			names[m] = true
		}
		for m := range only.ByMachine {
			names[m] = true
		}
		return nil
	})
	return sortedKeys(names)
}

// limited adds an entry's own limit to where it comes from.
func (a Attribution) limited(only Only) Attribution {
	a.Only = only
	return a
}

// fillFrom builds the annotated lists of p from the tracker's final state.
func (v *Explanation) fillFrom(t *originTracker, p Setup) {
	for _, s := range p.Skills {
		v.Skills = append(v.Skills, SkillView{s, t.skills[s.identity()].limited(p.only[skillKey(s)])})
	}
	seen := map[string]bool{}
	addPlugin := func(plugin string) {
		id := pluginIdentity(plugin)
		if !seen[id] {
			seen[id] = true
			v.Plugins = append(v.Plugins, PluginView{plugin, t.plugins[id].limited(p.only[pluginKey(plugin)])})
		}
	}
	for _, plugin := range p.Plugins {
		addPlugin(plugin)
	}
	for _, plugin := range ConfigPluginNames(p.Config) {
		addPlugin(plugin)
	}
	for _, name := range sortedKeys(p.Agents) {
		v.Agents = append(v.Agents, NamedView{name, t.agents[name].limited(p.only[agentKey(name)])})
	}
	for _, in := range p.Instructions {
		v.Instructions = append(v.Instructions, NamedView{in, t.instructions[in].limited(p.only[instructionKey(in)])})
	}
	for _, path := range sortedKeys(t.config) {
		c := t.config[path]
		var only Only
		if entry, ok := c.merged.(map[string]any); ok && strings.Contains(path, ".") {
			only, _ = onlyFromValue(entry["only"])
		}
		v.Config = append(v.Config, ConfigView{Path: path, Value: c.merged, Attribution: c.limited(only)})
	}
}

// ConfigPluginNames lists the plugin names declared in a native config map
// under "plugins" (current) and "plugin" (deprecated). An entry is a name or a
// [name, options] pair; anything else is skipped.
func ConfigPluginNames(cfg map[string]any) []string {
	var out []string
	for _, key := range []string{"plugins", "plugin"} {
		list, _ := cfg[key].([]any)
		for _, entry := range list {
			name, _ := entry.(string)
			if pair, ok := entry.([]any); ok && len(pair) > 0 {
				name, _ = pair[0].(string)
			}
			if name != "" {
				out = append(out, name)
			}
		}
	}
	return out
}

// addMachine appends the entries that machine m's overlay contributes, leaving
// out any that merely repeat an entry the base view already has.
func (v *Explanation) addMachine(m string, mv Explanation) {
	for _, s := range mv.Skills {
		if s.Machine == m && !v.hasSkill(s.Skill) {
			v.Skills = append(v.Skills, s)
		}
	}
	for _, p := range mv.Plugins {
		if p.Machine == m && !v.hasPlugin(p.Plugin) {
			v.Plugins = append(v.Plugins, p)
		}
	}
	for _, a := range mv.Agents {
		if a.Machine == m {
			v.Agents = append(v.Agents, a)
		}
	}
	for _, in := range mv.Instructions {
		if in.Machine == m && !v.hasInstruction(in.Name) {
			v.Instructions = append(v.Instructions, in)
		}
	}
	for _, c := range mv.Config {
		if c.Machine == m && !v.hasConfig(c) {
			v.Config = append(v.Config, c)
		}
	}
}

func (v *Explanation) hasSkill(s Skill) bool {
	for _, b := range v.Skills {
		if b.Machine == "" && b.Skill.declaration() == s.declaration() {
			return true
		}
	}
	return false
}

func (v *Explanation) hasPlugin(plugin string) bool {
	for _, b := range v.Plugins {
		if b.Machine == "" && b.Plugin == plugin {
			return true
		}
	}
	return false
}

func (v *Explanation) hasInstruction(name string) bool {
	for _, b := range v.Instructions {
		if b.Machine == "" && b.Name == name {
			return true
		}
	}
	return false
}

func (v *Explanation) hasConfig(c ConfigView) bool {
	for _, b := range v.Config {
		if b.Machine == "" && b.Path == c.Path && reflect.DeepEqual(b.Value, c.Value) {
			return true
		}
	}
	return false
}

type configAttr struct {
	Attribution
	merged any
}

// originTracker replays the merge order of Resolve and records which
// layer last supplied each entry, and whether it replaced a different value.
// It mirrors the merge semantics of mergeSkills, mergePlugins, mergeAgents,
// appendUnique and mergeMap.
type originTracker struct {
	skills       map[string]Attribution
	plugins      map[string]Attribution
	agents       map[string]Attribution
	instructions map[string]Attribution
	config       map[string]configAttr

	skillDecl  map[string]string
	pluginText map[string]string
	agentSeen  map[string]Agent
}

func newOriginTracker() *originTracker {
	return &originTracker{
		skills: map[string]Attribution{}, plugins: map[string]Attribution{},
		agents: map[string]Attribution{}, instructions: map[string]Attribution{},
		config:    map[string]configAttr{},
		skillDecl: map[string]string{}, pluginText: map[string]string{}, agentSeen: map[string]Agent{},
	}
}

// localPluginIdentity reports whether a plugin declaration names a file in the
// source's plugins folder, where equal identity means the same file.
func localPluginIdentity(plugin string) bool {
	return strings.HasPrefix(pluginIdentity(plugin), "plugins/")
}

func (t *originTracker) apply(layer Attribution, c composition) {
	// existed* record whether a LOWER layer already defined the entry, so two
	// declarations inside one layer never count as overriding each other.
	existedSkill, existedPlugin := map[string]bool{}, map[string]bool{}

	for _, s := range c.skills {
		id := s.identity()
		prev, had := t.skillDecl[id]
		if _, seen := existedSkill[id]; !seen {
			existedSkill[id] = had
		}
		if had && prev == s.declaration() {
			continue // the same declaration again keeps its first origin
		}
		t.skillDecl[id] = s.declaration()
		t.skills[id] = Attribution{Machine: layer.Machine, Override: existedSkill[id]}
	}

	plugins := append(append([]string(nil), c.plugins...), ConfigPluginNames(c.config)...)
	for _, plugin := range plugins {
		id := pluginIdentity(plugin)
		prev, had := t.pluginText[id]
		if _, seen := existedPlugin[id]; !seen {
			existedPlugin[id] = had
		}
		if had && (prev == plugin || (localPluginIdentity(prev) && localPluginIdentity(plugin))) {
			continue // same plugin (a local file is identified by its path)
		}
		t.pluginText[id] = plugin
		t.plugins[id] = Attribution{Machine: layer.Machine, Override: existedPlugin[id]}
	}

	for name, agent := range c.agents {
		prev, had := t.agentSeen[name]
		merged := Agent{File: prev.File, Config: mergeMap(prev.Config, agent.Config)}
		if agent.File != "" {
			merged.File = agent.File
		}
		t.agentSeen[name] = merged
		if !had {
			t.agents[name] = Attribution{Machine: layer.Machine, Override: false}
			continue
		}
		// Only a different file or a changed existing setting replaces anything.
		if (agent.File != "" && agent.File != prev.File) || differs(prev.Config, agent.Config) {
			t.agents[name] = Attribution{Machine: layer.Machine, Override: true}
		}
	}

	for _, in := range c.instructions {
		if _, ok := t.instructions[in]; !ok {
			t.instructions[in] = Attribution{Machine: layer.Machine}
		}
	}

	for _, e := range configEntries(c.config) {
		t.dropStale(e)
		prev, existed := t.config[e.path]
		if !existed {
			t.config[e.path] = configAttr{Attribution{Machine: layer.Machine, Override: false}, e.value}
			continue
		}
		merged := mergeValue(prev.merged, e.value)
		if differs(prev.merged, e.value) {
			t.config[e.path] = configAttr{Attribution{Machine: layer.Machine, Override: true}, merged}
			continue
		}
		prev.merged = merged // nothing replaced: keep the first origin
		t.config[e.path] = prev
	}
}

// dropStale forgets tracked paths that writing e makes unreachable: entries
// beneath a path that is now a non-map value, and a non-map value at an
// ancestor of a path that is now a map.
func (t *originTracker) dropStale(e configEntry) {
	if _, isMap := e.value.(map[string]any); !isMap {
		for p := range t.config {
			if strings.HasPrefix(p, e.path+".") {
				delete(t.config, p)
			}
		}
	}
	for i := 0; i < len(e.path); i++ {
		if e.path[i] != '.' {
			continue
		}
		ancestor := e.path[:i]
		if prev, ok := t.config[ancestor]; ok {
			if _, isMap := prev.merged.(map[string]any); !isMap {
				delete(t.config, ancestor)
			}
		}
	}
}

// mergeValue merges maps the way mergeMap does and replaces everything else.
func mergeValue(base, next any) any {
	b, bok := base.(map[string]any)
	n, nok := next.(map[string]any)
	if bok && nok {
		return mergeMap(b, n)
	}
	return next
}

// differs reports whether next replaces a different existing value in prev.
// For maps, only a key present in both with a different value counts: adding
// a new key replaces nothing.
func differs(prev, next any) bool {
	n, nok := next.(map[string]any)
	p, pok := prev.(map[string]any)
	if nok && pok {
		for k, nv := range n {
			if pv, has := p[k]; has && differs(pv, nv) {
				return true
			}
		}
		return false
	}
	return !reflect.DeepEqual(prev, next)
}

type configEntry struct {
	path  string
	value any
}

// configEntries lists the config values worth attributing: top-level keys, and
// one level deeper for mcp servers, provider and providers. MCP servers live
// under mcp.servers.<name> (current) or mcp.<name> (legacy); mcp.timeout is a
// plain setting. Plugin lists are tracked per item, not as one value.
func configEntries(m map[string]any) []configEntry {
	var out []configEntry
	for _, k := range sortedKeys(m) {
		switch k {
		case "plugins", "plugin":
			continue
		case "mcp":
			sub, ok := m[k].(map[string]any)
			if !ok {
				out = append(out, configEntry{k, m[k]})
				continue
			}
			for _, name := range sortedKeys(sub) {
				switch servers, ok := sub[name].(map[string]any); {
				case name == "servers" && ok:
					for _, server := range sortedKeys(servers) {
						out = append(out, configEntry{"mcp.servers." + server, servers[server]})
					}
				default:
					out = append(out, configEntry{"mcp." + name, sub[name]})
				}
			}
		case "provider", "providers":
			sub, ok := m[k].(map[string]any)
			if !ok || len(sub) == 0 {
				out = append(out, configEntry{k, m[k]})
				continue
			}
			for _, name := range sortedKeys(sub) {
				out = append(out, configEntry{k + "." + name, sub[name]})
			}
		default:
			out = append(out, configEntry{k, m[k]})
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Name is the name a skill is rendered under: the last path segment of its
// subpath or source.
func (s Skill) Name() string {
	source := strings.TrimSuffix(s.Source, "/")
	if s.Path != "" {
		return path.Base(s.Path)
	}
	source = strings.TrimSuffix(source, ".git")
	if i := strings.LastIndexAny(source, "/:"); i >= 0 {
		return source[i+1:]
	}
	return source
}
