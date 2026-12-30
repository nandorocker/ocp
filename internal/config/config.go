// Package config loads and resolves OCP configuration documents.
package config

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

const FileName = "ocp.yaml"

// Document is the parsed OCP configuration.
type Document struct {
	Version      int                       `yaml:"version"`
	Harnesses    []string                  `yaml:"harnesses,omitempty"`
	Machines     map[string]MachineOverlay `yaml:"machines,omitempty"`
	Config       map[string]any            `yaml:"config,omitempty"`
	Instructions []string                  `yaml:"instructions,omitempty"`
	Skills       []Skill                   `yaml:"skills,omitempty"`
	Plugins      []string                  `yaml:"plugins,omitempty"`
	Agents       map[string]Agent          `yaml:"agents,omitempty"`
	Claude       map[string]any            `yaml:"claude,omitempty"`
	Codex        map[string]any            `yaml:"codex,omitempty"`
	Disabled     []string                  `yaml:"disabled,omitempty"`
	only         map[string]Only
}

// MachineOverlay holds per-machine overrides applied on top of the shared
// setup. Keys are machine names; values never nest further.
type MachineOverlay struct {
	// Harnesses replaces the shared list on this machine.
	Harnesses    []string         `yaml:"harnesses,omitempty"`
	Config       map[string]any   `yaml:"config,omitempty"`
	Instructions []string         `yaml:"instructions,omitempty"`
	Skills       []Skill          `yaml:"skills,omitempty"`
	Plugins      []string         `yaml:"plugins,omitempty"`
	Agents       map[string]Agent `yaml:"agents,omitempty"`
	Claude       map[string]any   `yaml:"claude,omitempty"`
	Codex        map[string]any   `yaml:"codex,omitempty"`
	Disabled     []string         `yaml:"disabled,omitempty"`
	only         map[string]Only
}

// Skill identifies a local or Git-backed skill source. Ref is optional. Path
// optionally selects a subdirectory of a Git repository; it is always a clean,
// relative, slash-separated path and is empty for local skills.
type Skill struct {
	Source string
	Ref    string
	Path   string
}

func (s Skill) MarshalYAML() (any, error) {
	if s.Ref == "" && s.Path == "" {
		return s.Source, nil
	}
	return struct {
		Git  string `yaml:"git"`
		Path string `yaml:"path,omitempty"`
		Ref  string `yaml:"ref,omitempty"`
	}{Git: s.Source, Path: s.Path, Ref: s.Ref}, nil
}

// IsGit reports whether the skill is fetched from a Git repository.
func (s Skill) IsGit() bool { return isGitURL(s.Source) }

func isGitURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "git@") || strings.HasPrefix(s, "ssh://")
}

// Agent is an agent source file and its native OpenCode configuration.
type Agent struct {
	File   string
	Config map[string]any
}

// Setup is the configuration of one machine, fully resolved and ready for
// rendering.
type Setup struct {
	Config       map[string]any
	Instructions []string
	Skills       []Skill
	Plugins      []string
	Agents       map[string]Agent
	Machines     map[string]MachineOverlay
	// Claude and Codex are native settings blocks for those harnesses,
	// merged like Config.
	Claude map[string]any
	Codex  map[string]any
	// Disabled names skills and plugins that are declared but switched off.
	// They are already removed from Skills, Plugins and config plugin lists.
	Disabled []string
	// UnmatchedDisabled lists Disabled names that matched nothing, which
	// renders as a warning rather than an error.
	UnmatchedDisabled []string
	// DisabledSkills are the skills Disabled removed. They are not rendered
	// but stay locked, validated and upgradeable.
	DisabledSkills []Skill
	// only holds the entries' limits until For has applied them.
	only map[string]Only
}

// Load parses and validates an OCP document from path.
func Load(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := ParseText(data)
	if err != nil {
		return nil, err
	}
	if err := rejectProfileFiles(filepath.Join(filepath.Dir(path), "profiles")); err != nil {
		return nil, err
	}
	return doc, nil
}

// ParseText checks and reads a whole ocp.yaml text.
func ParseText(data []byte) (*Document, error) {
	node, err := documentRoot(data)
	if err != nil {
		return nil, err
	}
	doc, err := parseDocument(node)
	if err != nil {
		return nil, err
	}
	if doc.Version != 1 {
		return nil, errors.New("version must equal 1")
	}
	return doc, nil
}

// howToMoveProfiles tells the owner of an older source how to update it.
const howToMoveProfiles = "OCP no longer has profiles: ocp.yaml is the one setup every harness gets. " +
	"Move what you still use into the top level of ocp.yaml, put differences between machines under machines:, " +
	"then delete the profiles"

// rejectProfileFiles fails when a source still holds profile declarations,
// which would otherwise be ignored without a word.
func rejectProfileFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read profiles directory: %w", err)
	}
	var found []string
	for _, e := range entries {
		name := e.Name()
		if ext := filepath.Ext(name); ext == ".yaml" || ext == ".yml" {
			found = append(found, name)
		} else if _, err := os.Lstat(filepath.Join(dir, name, "profile.yaml")); err == nil {
			found = append(found, name)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("%s holds profiles (%s). %s", dir, strings.Join(found, ", "), howToMoveProfiles)
}

// Resolve returns the setup for a machine: the shared setup with that
// machine's overlay on top. An empty machine gets the shared setup alone.
// Entries limited to other machines are left out; Setup.For then narrows it to
// one harness.
func (doc *Document) Resolve(machine string) Setup {
	return doc.merged(machine).forMachine(machine)
}

// Shared returns the shared setup with every entry in it, including those
// limited to some machines or harnesses. It describes the source and is not
// meant for rendering.
func (doc *Document) Shared() Setup { return doc.merged("") }

func (doc *Document) merged(machine string) Setup {
	merged := compositionFromDocument(doc)
	if overlay, ok := doc.Machines[machine]; ok && machine != "" {
		merged = mergeComposition(merged, compositionFromOverlay(overlay))
	}
	setup := resolved(merged)
	setup.Machines = cloneMachines(doc.Machines)
	applyDisabled(&setup)
	return setup
}

type composition struct {
	config       map[string]any
	instructions []string
	skills       []Skill
	plugins      []string
	agents       map[string]Agent
	claude       map[string]any
	codex        map[string]any
	disabled     []string
	only         map[string]Only
}

func compositionFromDocument(d *Document) composition {
	return composition{d.Config, d.Instructions, d.Skills, d.Plugins, d.Agents, d.Claude, d.Codex, d.Disabled, d.only}
}
func compositionFromOverlay(o MachineOverlay) composition {
	return composition{o.Config, o.Instructions, o.Skills, o.Plugins, o.Agents, o.Claude, o.Codex, o.Disabled, o.only}
}
func resolved(c composition) Setup {
	return Setup{
		Config:       cloneMap(c.config),
		Instructions: append([]string(nil), c.instructions...),
		Skills:       append([]Skill(nil), c.skills...),
		Plugins:      append([]string(nil), c.plugins...),
		Agents:       cloneAgents(c.agents),
		Claude:       cloneMap(c.claude),
		Codex:        cloneMap(c.codex),
		Disabled:     append([]string(nil), c.disabled...),
		only:         c.only,
	}
}

func mergeComposition(base, child composition) composition {
	return composition{
		config:       mergeMap(base.config, child.config),
		instructions: appendUnique(base.instructions, child.instructions),
		skills:       mergeSkills(base.skills, child.skills),
		plugins:      mergePlugins(base.plugins, child.plugins),
		agents:       mergeAgents(base.agents, child.agents),
		claude:       mergeMap(base.claude, child.claude),
		codex:        mergeMap(base.codex, child.codex),
		disabled:     appendUnique(base.disabled, child.disabled),
		only:         mergeOnly(base, child),
	}
}

func cloneMachineOverlay(o MachineOverlay) MachineOverlay {
	return MachineOverlay{
		Harnesses:    append([]string(nil), o.Harnesses...),
		Config:       cloneMap(o.Config),
		Instructions: append([]string(nil), o.Instructions...),
		Skills:       append([]Skill(nil), o.Skills...),
		Plugins:      append([]string(nil), o.Plugins...),
		Agents:       cloneAgents(o.Agents),
		Claude:       cloneMap(o.Claude),
		Codex:        cloneMap(o.Codex),
		Disabled:     append([]string(nil), o.Disabled...),
		only:         o.only,
	}
}

func cloneMachines(in map[string]MachineOverlay) map[string]MachineOverlay {
	if in == nil {
		return nil
	}
	out := make(map[string]MachineOverlay, len(in))
	for name, overlay := range in {
		out[name] = cloneMachineOverlay(overlay)
	}
	return out
}

func mergePlugins(base, child []string) []string {
	out := append([]string(nil), base...)
	byIdentity := make(map[string]int, len(out))
	for index, plugin := range out {
		byIdentity[pluginIdentity(plugin)] = index
	}
	for _, plugin := range child {
		identity := pluginIdentity(plugin)
		if index, exists := byIdentity[identity]; exists {
			out[index] = plugin
			continue
		}
		byIdentity[identity] = len(out)
		out = append(out, plugin)
	}
	return out
}

func pluginIdentity(plugin string) string {
	if strings.HasPrefix(plugin, "./plugins/") {
		return strings.TrimPrefix(plugin, "./")
	}
	if strings.HasPrefix(plugin, "plugins/") {
		return plugin
	}
	if strings.HasSuffix(plugin, ".ts") || strings.HasSuffix(plugin, ".js") || strings.HasSuffix(plugin, ".mjs") || strings.HasSuffix(plugin, ".cjs") || strings.HasSuffix(plugin, ".mts") || strings.HasSuffix(plugin, ".cts") {
		return "plugins/" + plugin
	}
	if strings.HasPrefix(plugin, "@") {
		if slash := strings.IndexByte(plugin, '/'); slash >= 0 {
			if version := strings.LastIndexByte(plugin, '@'); version > slash {
				return plugin[:version]
			}
		}
		return plugin
	}
	if version := strings.LastIndexByte(plugin, '@'); version > 0 {
		return plugin[:version]
	}
	return plugin
}

func appendUnique(base, child []string) []string {
	out := append([]string(nil), base...)
	seen := make(map[string]bool, len(out))
	for _, value := range out {
		seen[value] = true
	}
	for _, value := range child {
		if !seen[value] {
			out, seen[value] = append(out, value), true
		}
	}
	return out
}

func mergeSkills(base, child []Skill) []Skill {
	out := append([]Skill(nil), base...)
	byDeclaration, bySource := make(map[string]int), make(map[string]int)
	for i, skill := range out {
		byDeclaration[skill.declaration()] = i
		bySource[skill.identity()] = i
	}
	for _, skill := range child {
		if _, ok := byDeclaration[skill.declaration()]; ok {
			continue
		}
		if i, ok := bySource[skill.identity()]; ok {
			delete(byDeclaration, out[i].declaration())
			out[i] = skill
			byDeclaration[skill.declaration()] = i
			continue
		}
		byDeclaration[skill.declaration()] = len(out)
		bySource[skill.identity()] = len(out)
		out = append(out, skill)
	}
	return out
}

func (s Skill) declaration() string { return s.identity() + "\x00" + s.Ref }

// identity names the skill independent of its ref, so a later declaration of
// the same skill at another ref replaces the earlier one. Skills from the same
// repository but different subpaths are distinct.
func (s Skill) identity() string {
	id := skillSourceIdentity(s.Source)
	if s.Path != "" {
		id += "//" + s.Path
	}
	return id
}

func skillSourceIdentity(source string) string {
	if strings.HasPrefix(source, "./skills/") {
		return strings.TrimPrefix(source, "./")
	}
	if strings.HasPrefix(source, "skills/") || strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "ssh://") || strings.HasPrefix(source, "git@") || filepath.IsAbs(source) {
		return source
	}
	return "skills/" + source
}

func mergeAgents(base, child map[string]Agent) map[string]Agent {
	out := cloneAgents(base)
	if out == nil {
		out = make(map[string]Agent, len(child))
	}
	for name, agent := range child {
		if inherited, ok := out[name]; ok {
			if agent.File != "" {
				inherited.File = agent.File
			}
			inherited.Config = mergeMap(inherited.Config, agent.Config)
			out[name] = inherited
		} else {
			out[name] = Agent{agent.File, cloneMap(agent.Config)}
		}
	}
	return out
}

func cloneAgents(in map[string]Agent) map[string]Agent {
	if in == nil {
		return nil
	}
	out := make(map[string]Agent, len(in))
	for name, agent := range in {
		out[name] = Agent{agent.File, cloneMap(agent.Config)}
	}
	return out
}

func mergeMap(base, child map[string]any) map[string]any {
	if base == nil && child == nil {
		return nil
	}
	out := cloneMap(base)
	if out == nil {
		out = make(map[string]any)
	}
	for key, childValue := range child {
		if baseValue, ok := out[key].(map[string]any); ok {
			if childMap, ok := childValue.(map[string]any); ok {
				out[key] = mergeMap(baseValue, childMap)
				continue
			}
		}
		out[key] = cloneValue(childValue)
	}
	return out
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for key, value := range in {
		out[key] = cloneValue(value)
	}
	return out
}
func cloneValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return cloneMap(value)
	case []any:
		out := make([]any, len(value))
		for i := range value {
			out[i] = cloneValue(value[i])
		}
		return out
	default:
		return value
	}
}

func parseDocument(node *yaml.Node) (*Document, error) {
	values, err := mapping(node, "configuration", "version", "harnesses", "machines", "config", "claude", "codex", "instructions", "skills", "plugins", "agents", "disabled", "profiles", "hosts")
	if err != nil {
		return nil, err
	}
	if values["profiles"] != nil {
		return nil, errors.New("ocp.yaml has a profiles: key. " + howToMoveProfiles)
	}
	if values["hosts"] != nil {
		return nil, errors.New("hosts: was removed together with profiles; put what only some machines need under machines:")
	}
	doc := &Document{only: map[string]Only{}}
	if doc.Harnesses, err = harnesses(values["harnesses"]); err != nil {
		return nil, err
	}
	if value := values["version"]; value != nil {
		if err := value.Decode(&doc.Version); err != nil {
			return nil, fmt.Errorf("version must be an integer")
		}
	}
	if doc.Machines, err = parseMachines(values["machines"], "configuration"); err != nil {
		return nil, err
	}
	for name, overlay := range doc.Machines {
		if overlay.Harnesses != nil && doc.Harnesses == nil {
			return nil, fmt.Errorf("machine %q has harnesses:, which also needs a top-level harnesses: list for the other machines", name)
		}
	}
	if doc.Config, err = nativeMap(values["config"], "config"); err != nil {
		return nil, err
	}
	if doc.Claude, doc.Codex, err = harnessBlocks(values, ""); err != nil {
		return nil, err
	}
	if doc.Disabled, err = stringsList(values["disabled"], "disabled"); err != nil {
		return nil, err
	}
	if doc.Instructions, err = limitedList(values["instructions"], "instructions", "file", instructionKey, doc.only); err != nil {
		return nil, err
	}
	if doc.Skills, err = skills(values["skills"], doc.only); err != nil {
		return nil, err
	}
	if doc.Plugins, err = limitedList(values["plugins"], "plugins", "plugin", pluginKey, doc.only); err != nil {
		return nil, err
	}
	if doc.Agents, err = agents(values["agents"], doc.only); err != nil {
		return nil, err
	}
	return doc, nil
}

// parseMachines parses the per-machine overlay map. Overlays accept the same
// composition keys as the document but never nest machines.
func parseMachines(node *yaml.Node, label string) (map[string]MachineOverlay, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s machines must be a mapping", label)
	}
	out := make(map[string]MachineOverlay, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		name := node.Content[i].Value
		if err := validName("machine", name); err != nil {
			return nil, err
		}
		overlayLabel := label + " machines " + name
		values, err := mapping(node.Content[i+1], overlayLabel, "harnesses", "config", "claude", "codex", "instructions", "skills", "plugins", "agents", "disabled")
		if err != nil {
			return nil, err
		}
		overlay := MachineOverlay{only: map[string]Only{}}
		if overlay.Harnesses, err = harnesses(values["harnesses"]); err != nil {
			return nil, fmt.Errorf("%s: %w", overlayLabel, err)
		}
		if overlay.Config, err = nativeMap(values["config"], overlayLabel+" config"); err != nil {
			return nil, err
		}
		if overlay.Claude, overlay.Codex, err = harnessBlocks(values, overlayLabel+" "); err != nil {
			return nil, err
		}
		if overlay.Disabled, err = stringsList(values["disabled"], overlayLabel+" disabled"); err != nil {
			return nil, err
		}
		if overlay.Instructions, err = limitedList(values["instructions"], overlayLabel+" instructions", "file", instructionKey, overlay.only); err != nil {
			return nil, err
		}
		if overlay.Skills, err = skills(values["skills"], overlay.only); err != nil {
			return nil, err
		}
		if overlay.Plugins, err = limitedList(values["plugins"], overlayLabel+" plugins", "plugin", pluginKey, overlay.only); err != nil {
			return nil, err
		}
		if overlay.Agents, err = agents(values["agents"], overlay.only); err != nil {
			return nil, err
		}
		if err := rejectMachineLimit(overlay, overlayLabel); err != nil {
			return nil, err
		}
		out[name] = overlay
	}
	return out, nil
}

func agents(node *yaml.Node, only map[string]Only) (map[string]Agent, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("agents must be a mapping")
	}
	out := make(map[string]Agent, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		name := node.Content[i].Value
		if err := validName("agent", name); err != nil {
			return nil, err
		}
		values, err := mapping(node.Content[i+1], "agent "+name, "file", "config", "model", "only")
		if err != nil {
			return nil, err
		}
		if v := values["only"]; v != nil {
			limit, err := parseOnly(v)
			if err != nil {
				return nil, fmt.Errorf("agent %q: %w", name, err)
			}
			only[agentKey(name)] = limit
		}
		var agent Agent
		if v := values["file"]; v != nil {
			if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
				return nil, fmt.Errorf("agent %q file must be a string", name)
			}
			if err := v.Decode(&agent.File); err != nil {
				return nil, fmt.Errorf("agent %q file must be a string", name)
			}
		}
		if agent.Config, err = nativeMap(values["config"], "agent "+name+" config"); err != nil {
			return nil, err
		}
		if v := values["model"]; v != nil {
			model, err := modelValue(v, "agent "+name+" model")
			if err != nil {
				return nil, err
			}
			if configured, exists := agent.Config["model"]; exists {
				if !reflect.DeepEqual(configured, model) {
					return nil, fmt.Errorf("agent %q model conflicts with config.model", name)
				}
			}
			if agent.Config == nil {
				agent.Config = map[string]any{}
			}
			agent.Config["model"] = model
		}
		out[name] = agent
	}
	return out, nil
}

func skills(node *yaml.Node, only map[string]Only) ([]Skill, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("skills must be a list")
	}
	out := make([]Skill, 0, len(node.Content))
	seen := map[string]bool{}
	add := func(skill Skill, limit Only) error {
		if err := addOnly(only, seen, skillKey(skill), limit); err != nil {
			return fmt.Errorf("skill %q %w", skill.Name(), err)
		}
		out = append(out, skill)
		return nil
	}
	for _, item := range node.Content {
		switch item.Kind {
		case yaml.ScalarNode:
			if item.Tag != "!!str" {
				return nil, fmt.Errorf("skill must be a string or mapping")
			}
			skill, err := parseSkillScalar(item.Value)
			if err != nil {
				return nil, err
			}
			if err := add(skill, Only{}); err != nil {
				return nil, err
			}
		case yaml.MappingNode:
			values, err := mapping(item, "skill", "skill", "git", "path", "ref", "only")
			if err != nil {
				return nil, err
			}
			var limit Only
			if v := values["only"]; v != nil {
				if limit, err = parseOnly(v); err != nil {
					return nil, fmt.Errorf("skill: %w", err)
				}
			}
			// skill: takes the same text as a plain entry.
			if v := values["skill"]; v != nil {
				if v.Tag != "!!str" || values["git"] != nil || values["path"] != nil || values["ref"] != nil {
					return nil, fmt.Errorf("skill: takes the same text as a plain entry and cannot be combined with git:, path: or ref:")
				}
				skill, err := parseSkillScalar(v.Value)
				if err != nil {
					return nil, err
				}
				if err := add(skill, limit); err != nil {
					return nil, err
				}
				continue
			}
			git := values["git"]
			if git == nil || git.Tag != "!!str" || git.Value == "" {
				return nil, fmt.Errorf("skill git must be a non-empty string")
			}
			source, err := expandGitHub(git.Value)
			if err != nil {
				return nil, err
			}
			if _, _, hasSub := SplitSubpath(source); hasSub {
				return nil, fmt.Errorf("skill git %q must not contain //; use the path key for a subpath", git.Value)
			}
			skill := Skill{Source: source}
			if v := values["ref"]; v != nil {
				if v.Tag != "!!str" {
					return nil, fmt.Errorf("skill ref must be a string")
				}
				skill.Ref = v.Value
			}
			if v := values["path"]; v != nil {
				if v.Tag != "!!str" {
					return nil, fmt.Errorf("skill path must be a string")
				}
				if skill.Path, err = CleanSkillPath(v.Value); err != nil {
					return nil, err
				}
			}
			if skill.Path != "" && !skill.IsGit() {
				return nil, fmt.Errorf("skill path requires a Git source")
			}
			if err := add(skill, limit); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("skill must be a string or mapping")
		}
	}
	return out, nil
}

// parseSkillScalar parses a skill list entry. A Git entry is
// `<url>[//<subpath>][@<ref>]`, where the `//` separator is the first one after
// the URL scheme. `github:owner/repo` expands to the full GitHub HTTPS URL.
// Anything else is a local skill name or path, left for render-time validation.
func parseSkillScalar(value string) (Skill, error) {
	value, err := expandGitHub(value)
	if err != nil {
		return Skill{}, err
	}
	if !isGitURL(value) {
		if value == "" {
			return Skill{}, fmt.Errorf("skill source must not be empty")
		}
		return Skill{Source: value}, nil
	}
	source, ref := splitRef(value)
	if strings.Contains(ref, "//") {
		return Skill{}, fmt.Errorf("skill %q: put the //subpath before the @ref", value)
	}
	source, sub, hasSub := SplitSubpath(source)
	if source == "" {
		return Skill{}, fmt.Errorf("skill source must not be empty")
	}
	if hasSub && strings.Contains(sub, "@") && !strings.HasPrefix(source, "http") {
		return Skill{}, fmt.Errorf("skill %q: refs on ssh and git@ URLs need the expanded form (git:, path:, ref:)", value)
	}
	skill := Skill{Source: source, Ref: ref}
	if hasSub {
		if skill.Path, err = CleanSkillPath(sub); err != nil {
			return Skill{}, err
		}
	}
	return skill, nil
}

// expandGitHub rewrites the `github:owner/repo` shorthand, keeping any
// subpath and ref suffix, to the full HTTPS URL. Other values are unchanged.
func expandGitHub(value string) (string, error) {
	rest, ok := strings.CutPrefix(value, "github:")
	if !ok {
		return value, nil
	}
	repo, _, _ := strings.Cut(rest, "//")
	if at := strings.LastIndex(repo, "@"); at >= 0 {
		repo = repo[:at]
	}
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", fmt.Errorf("skill %q: github shorthand must be github:owner/repo", value)
	}
	return "https://github.com/" + rest, nil
}

// SplitSubpath splits `<url>//<subpath>`, searching for the separator after the
// scheme so the `//` of `https://` is never mistaken for it.
func SplitSubpath(source string) (string, string, bool) {
	start := 0
	if i := strings.Index(source, "://"); i >= 0 {
		start = i + 3
	}
	j := strings.Index(source[start:], "//")
	if j < 0 {
		return source, "", false
	}
	return source[:start+j], source[start+j+2:], true
}

// CleanSkillPath validates a repository subpath and returns it in canonical
// form. It must stay inside the repository.
func CleanSkillPath(p string) (string, error) {
	if p == "" || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("skill path %q must be a relative path inside the repository", p)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("skill path %q must be a relative path inside the repository", p)
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".git" {
			return "", fmt.Errorf("skill path %q must not contain .git", p)
		}
	}
	return clean, nil
}

// splitRef splits a trailing @ref from an http(s) source. The ref can only be
// in the path: an "@" in the authority is userinfo (user:token@host), which
// belongs to the URL.
func splitRef(source string) (string, string) {
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		pathStart := strings.Index(source, "://") + 3
		slash := strings.Index(source[pathStart:], "/")
		if slash < 0 {
			return source, ""
		}
		pathStart += slash
		if at := strings.LastIndex(source[pathStart:], "@"); at > 0 {
			return source[:pathStart+at], source[pathStart+at+1:]
		}
	}
	return source, ""
}

func stringsList(node *yaml.Node, label string) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s must be a list", label)
	}
	out := make([]string, len(node.Content))
	for i, item := range node.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return nil, fmt.Errorf("%s entries must be strings", label)
		}
		out[i] = item.Value
	}
	return out, nil
}

func nativeMap(node *yaml.Node, label string) (map[string]any, error) {
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s must be a mapping", label)
	}
	if err := validateNativeModels(node, label); err != nil {
		return nil, err
	}
	value, err := nativeValue(node)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	cfg := value.(map[string]any)
	if err := validateConfigOnly(cfg, label); err != nil {
		return nil, err
	}
	return cfg, nil
}

func nativeValue(node *yaml.Node) (any, error) {
	switch node.Kind {
	case yaml.MappingNode:
		out := make(map[string]any, len(node.Content)/2)
		for i := 0; i < len(node.Content); i += 2 {
			if node.Content[i].Kind != yaml.ScalarNode || node.Content[i].Tag != "!!str" {
				return nil, fmt.Errorf("object keys must be strings")
			}
			value, err := nativeValue(node.Content[i+1])
			if err != nil {
				return nil, err
			}
			out[node.Content[i].Value] = value
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, len(node.Content))
		for i, child := range node.Content {
			value, err := nativeValue(child)
			if err != nil {
				return nil, err
			}
			out[i] = value
		}
		return out, nil
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!null":
			return nil, nil
		case "!!str":
			return node.Value, nil
		case "!!bool":
			var value bool
			_ = node.Decode(&value)
			return value, nil
		case "!!int":
			var value int64
			if err := node.Decode(&value); err != nil {
				return nil, fmt.Errorf("invalid integer")
			}
			return value, nil
		case "!!float":
			var value float64
			if err := node.Decode(&value); err != nil {
				return nil, fmt.Errorf("invalid number")
			}
			return value, nil
		default:
			return nil, fmt.Errorf("value is not JSON-compatible")
		}
	default:
		return nil, fmt.Errorf("value is not JSON-compatible")
	}
}

func mapping(node *yaml.Node, label string, allowed ...string) (map[string]*yaml.Node, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s must be a mapping", label)
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = true
	}
	values := make(map[string]*yaml.Node, len(node.Content)/2)
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			return nil, fmt.Errorf("%s has a non-string key", label)
		}
		if !allowedSet[key.Value] {
			return nil, fmt.Errorf("unknown %s key %q", label, key.Value)
		}
		if _, exists := values[key.Value]; exists {
			return nil, fmt.Errorf("duplicate %s key %q", label, key.Value)
		}
		values[key.Value] = node.Content[i+1]
	}
	return values, nil
}

func validName(kind, name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("invalid %s name %q", kind, name)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return fmt.Errorf("invalid %s name %q", kind, name)
		}
	}
	return nil
}

// ValidMachineName reports whether name is usable as a machine identity.
func ValidMachineName(name string) error {
	return validName("machine", name)
}
