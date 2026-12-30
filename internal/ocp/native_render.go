package ocp

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nando/ocp/internal/config"
	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

// NativeSetup is a validated installation plan; preparing it does not write files.
// Files are relative to the native configuration directory. Skills point to
// canonical source directories which the installer must snapshot with copyTree.
type NativeSetup struct {
	Settings map[string]any
	Files    map[string][]byte
	Skills   map[string]string
	Guide    []byte
	Warnings []string
	// MCP holds Claude Code MCP servers by name, in the JSON form
	// `claude mcp add-json` stores. Codex servers are part of Settings.
	MCP map[string]any
}

// unsupportedError marks valid source content a harness cannot represent. The
// item is left out with a warning; it never stops the rest of the setup.
type unsupportedError struct{ reason string }

func (e unsupportedError) Error() string { return e.reason }

func unsupported(format string, args ...any) error {
	return unsupportedError{fmt.Sprintf(format, args...)}
}

// nativeModelFor returns the harness's model, or "" to leave its own choice
// alone. A mapping without an entry for the harness is a deliberate omission;
// a model from another provider gets a warning.
func nativeModelFor(value any, harness string) (model, warning string, err error) {
	if err := config.ValidateModel(value); err != nil {
		return "", "", err
	}
	if models, ok := value.(map[string]any); ok {
		if _, exists := models[harness]; !exists {
			return "", "", nil
		}
	}
	model, err = config.ResolveModel(value, harness)
	if err != nil {
		return "", err.Error(), nil
	}
	return model, "", nil
}

// PrepareNative translates only settings whose native meaning is known.
// What the harness cannot represent is left out whole, with a warning. Invalid
// or unsafe source content is an error.
func PrepareNative(source string, p config.Setup, harness, machine string, provider SkillProvider) (NativeSetup, error) {
	out := NativeSetup{Settings: map[string]any{}, Files: map[string][]byte{}, Skills: map[string]string{}}
	if _, err := nativeFor(harness); err != nil {
		return NativeSetup{}, err
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return NativeSetup{}, err
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return NativeSetup{}, err
	}
	if machine != "" {
		if err := config.ValidMachineName(machine); err != nil {
			return NativeSetup{}, err
		}
	}
	for _, key := range nativeKeys(p.Config) {
		value := p.Config[key]
		switch key {
		case "model":
			if harness == "antigravity" {
				if models, ok := value.(map[string]any); ok && models[harness] != nil {
					out.Warnings = append(out.Warnings, "antigravity: omitted config.model; choose its main model in Antigravity. OCP sets the models of its agents only")
				}
				continue
			}
			model, warning, err := nativeModelFor(value, harness)
			if err != nil {
				return NativeSetup{}, fmt.Errorf("config.model: %w", err)
			}
			if warning != "" {
				out.Warnings = append(out.Warnings, fmt.Sprintf("%s: kept its own model: %s", harness, warning))
			}
			switch {
			case model == "":
			case harness == "grok":
				out.Settings["models"] = map[string]any{"default": model}
			default:
				out.Settings[key] = model
			}
		case "agent": // Translated below, including config-only agents.
		case "mcp": // Translated below.
		case "plugin", "plugins", "$schema", "provider", "providers", "compaction", "theme", "autoupdate", "share", "keybinds", "tui", "formatter", "lsp", "small_model", "username", "layout", "snapshot", "watcher":
			// These only shape OpenCode itself. Providers for other harnesses
			// go in that harness's own block (claude: or codex:).
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: omitted OpenCode-only config.%s", harness, key))
		case "model_reasoning_effort":
			if harness != "codex" {
				out.Warnings = append(out.Warnings, fmt.Sprintf("%s: omitted Codex-only config.%s", harness, key))
				continue
			}
			effort, ok := value.(string)
			if !ok {
				return NativeSetup{}, fmt.Errorf("config.model_reasoning_effort must be a supported effort string")
			}
			switch effort {
			case "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
			default:
				return NativeSetup{}, fmt.Errorf("config.model_reasoning_effort must be a supported effort string")
			}
			out.Settings[key] = effort
		default:
			// Permissions, tools and hooks land here: the harness keeps its own.
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: omitted config.%s, which OCP cannot translate", harness, key))
		}
	}
	if len(p.Plugins) > 0 {
		out.Warnings = append(out.Warnings, harness+": omitted OpenCode plugins")
	}
	out.Warnings = append(out.Warnings, disabledWarnings(p)...)
	servers, err := openCodeMCPServers(p.Config)
	if err != nil {
		return NativeSetup{}, err
	}
	for _, server := range servers {
		if harness == "claude" {
			native, warning, err := claudeMCPServer(server, source)
			if err != nil {
				return NativeSetup{}, err
			}
			if warning != "" {
				out.Warnings = append(out.Warnings, "claude: "+warning)
				continue
			}
			if out.MCP == nil {
				out.MCP = map[string]any{}
			}
			out.MCP[server.Name] = native
			continue
		}
		render, table := codexMCPServer, "mcp_servers"
		switch harness {
		case "grok":
			render = grokMCPServer
		case "antigravity":
			render, table = antigravityMCPServer, "mcpServers"
		}
		native, warning, err := render(server, source)
		if err != nil {
			return NativeSetup{}, err
		}
		if warning != "" {
			out.Warnings = append(out.Warnings, harness+": "+warning)
			continue
		}
		mcp, _ := out.Settings[table].(map[string]any)
		if mcp == nil {
			mcp = map[string]any{}
			out.Settings[table] = mcp
		}
		mcp[server.Name] = native
	}
	if harness == "grok" {
		// Grok also reads Claude Code's own instructions and MCP servers. Both
		// already come from this setup, so they would load twice, and entries
		// meant for Claude alone would reach Grok.
		out.Settings["compat"] = map[string]any{"claude": map[string]any{"agents": false, "mcps": false}}
	}
	if err := mergeHarnessBlock(out.Settings, harness, p); err != nil {
		return NativeSetup{}, err
	}
	if len(out.MCP) > 0 {
		if _, err := claudeCommand(); err != nil {
			return NativeSetup{}, fmt.Errorf("installing MCP servers into Claude Code needs the claude command: %w", err)
		}
	}
	baseAgents := map[string]any{}
	if value, exists := p.Config["agent"]; exists {
		var ok bool
		baseAgents, ok = value.(map[string]any)
		if !ok {
			return NativeSetup{}, errors.New("config.agent must be an object")
		}
	}
	names := map[string]any{}
	for name := range baseAgents {
		names[name] = nil
	}
	for name := range p.Agents {
		names[name] = nil
	}
	for _, name := range nativeKeys(names) {
		if err := config.ValidMachineName(name); err != nil {
			return NativeSetup{}, fmt.Errorf("agent: %w", err)
		}
		base := map[string]any{}
		if value, exists := baseAgents[name]; exists {
			var ok bool
			base, ok = value.(map[string]any)
			if !ok {
				return NativeSetup{}, fmt.Errorf("config.agent.%s must be an object", name)
			}
		}
		path, data, warning, err := nativeAgent(source, harness, name, base, p.Agents[name])
		var skip unsupportedError
		if errors.As(err, &skip) {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: skipped agent %q: %s", harness, name, skip.reason))
			continue
		}
		if err != nil {
			return NativeSetup{}, fmt.Errorf("agent %q: %w", name, err)
		}
		if warning != "" {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: agent %q uses the default model: %s", harness, name, warning))
		}
		out.Files[path] = data
	}
	instructions := append([]string(nil), p.Instructions...)
	if machine != "" {
		instructions = append(instructions, filepath.Join("hosts", machine+".md"))
	}
	for _, name := range instructions {
		data, err := readSource(source, name, false)
		if err != nil {
			if machine != "" && name == filepath.Join("hosts", machine+".md") && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return NativeSetup{}, fmt.Errorf("instruction %q: %w", name, err)
		}
		out.Guide = append(out.Guide, data...)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			out.Guide = append(out.Guide, '\n')
		}
	}
	for _, skill := range p.Skills {
		var path string
		if isGit(skill.Source) {
			if provider == nil {
				return NativeSetup{}, fmt.Errorf("Git skill %q requires a SkillProvider", skill.Source)
			}
			path, err = provider.SkillDir(skill)
		} else {
			path, err = localSourcePath(source, "skills", skill.Source)
		}
		if err != nil {
			return NativeSetup{}, fmt.Errorf("skill %q: %w", skill.Source, err)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return NativeSetup{}, err
		}
		// Match copyTree's rejection of symlinks/special files without copying.
		var skip unsupportedError
		if err := nativeSkillSafe(path, harness); errors.As(err, &skip) {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: skipped skill %q: %s", harness, filepath.Base(path), skip.reason))
			continue
		} else if err != nil {
			return NativeSetup{}, fmt.Errorf("skill %q: %w", skill.Source, err)
		}
		base := filepath.Base(path)
		if base == "." || base == string(filepath.Separator) || out.Skills[base] != "" {
			return NativeSetup{}, fmt.Errorf("skill destination collision: %q", base)
		}
		out.Skills[base] = path
	}
	return out, nil
}

// nativeAgent renders one subagent in the harness's own format.
func nativeAgent(source, harness, name string, base map[string]any, a config.Agent) (path string, data []byte, warning string, err error) {
	fail := func(err error) (string, []byte, string, error) { return "", nil, "", err }
	var body []byte
	front := map[string]any{}
	if a.File != "" {
		data, err := readSource(source, a.File, false)
		if err != nil {
			return fail(err)
		}
		front, body, err = nativeFrontmatter(data)
		if err != nil {
			return fail(err)
		}
		if _, exists := front["prompt"]; exists {
			return fail(unsupported("frontmatter option prompt; put instructions in the Markdown body"))
		}
	}
	// Validate every layer's options even if another layer overrides them.
	for _, layer := range []map[string]any{base, front, a.Config} {
		if err := nativeAgentOptions(layer); err != nil {
			return fail(err)
		}
	}
	values := mergeMap(mergeMap(base, front), a.Config)
	// Frontmatter and assignment models are defaults/overrides, not another
	// inheritance layer. A missing target in an assignment map cannot fall
	// back to the source model implicitly.
	for _, layer := range []map[string]any{base, front, a.Config} {
		if model, exists := layer["model"]; exists {
			values["model"] = model
		}
	}
	if prompt, exists := values["prompt"]; exists {
		if a.File != "" {
			return fail(unsupported("prompt override with a source file"))
		}
		text := prompt.(string)
		if strings.Contains(text, "{file:") {
			return fail(unsupported("prompt file references"))
		}
		body = []byte(text)
	}
	description, _ := values["description"].(string)
	if strings.TrimSpace(description) == "" {
		return fail(unsupported("%s requires a non-empty description", harness))
	}
	native := map[string]any{"name": name, "description": description}
	if value, exists := values["model"]; exists {
		var model string
		model, warning, err = nativeModelFor(value, harness)
		if err != nil {
			return fail(fmt.Errorf("model: %w", err))
		}
		if model != "" {
			native["model"] = model
		}
	}
	ext := nativeHarnesses[harness].agentExt
	if ext == ".md" {
		data, err = yaml.Marshal(native)
		data = append(append(append([]byte("---\n"), data...), []byte("---\n")...), body...)
		return "agents/" + name + ext, data, warning, err
	}
	native["developer_instructions"] = string(body)
	data, err = toml.Marshal(native)
	return "agents/" + name + ext, data, warning, err
}

func nativeKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func nativeAgentOptions(values map[string]any) error {
	for _, key := range nativeKeys(values) {
		switch key {
		case "model": // Resolve only the effective model after precedence.
			if err := config.ValidateModel(values[key]); err != nil {
				return err
			}
		case "name", "description", "prompt":
			if _, ok := values[key].(string); !ok {
				return fmt.Errorf("%s must be a string", key)
			}
		case "mode":
			if values[key] != "subagent" && values[key] != "all" {
				return unsupported("mode must be subagent or all for native subagents")
			}
		default:
			return unsupported("option %q has no equivalent for native subagents", key)
		}
	}
	return nil
}

func nativeFrontmatter(data []byte) (map[string]any, []byte, error) {
	lines := bytes.Split(data, []byte("\n"))
	values := map[string]any{}
	if string(bytes.TrimSuffix(lines[0], []byte("\r"))) != "---" {
		return values, data, nil
	}
	for i := 1; i < len(lines); i++ {
		if string(bytes.TrimSuffix(lines[i], []byte("\r"))) == "---" {
			header := bytes.Join(lines[1:i], []byte("\n"))
			if len(bytes.TrimSpace(header)) == 0 {
				return values, bytes.Join(lines[i+1:], []byte("\n")), nil
			}
			if err := yaml.Unmarshal(header, &values); err != nil {
				return nil, nil, fmt.Errorf("invalid YAML frontmatter: %w", err)
			}
			if values == nil {
				return nil, nil, errors.New("frontmatter must be a mapping")
			}
			return values, bytes.Join(lines[i+1:], []byte("\n")), nil
		}
	}
	return nil, nil, errors.New("unterminated YAML frontmatter")
}

func nativeSkillSafe(path, harness string) error {
	if err := sourcePathSafe(string(filepath.Separator), path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("skill must be a directory")
	}
	if err := filepath.WalkDir(path, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 || (!entry.IsDir() && !entry.Type().IsRegular()) {
			return fmt.Errorf("unsupported skill file (symlinks are not allowed): %s", name)
		}
		if entry.IsDir() && name == filepath.Join(path, ".git") {
			return filepath.SkipDir
		}
		return nil
	}); err != nil {
		return err
	}
	data, err := readSource(path, "SKILL.md", false)
	if err != nil {
		return err
	}
	values, _, err := nativeFrontmatter(data)
	if err != nil {
		return err
	}
	for _, key := range []string{"name", "description"} {
		value, ok := values[key].(string)
		if !ok || strings.TrimSpace(value) == "" {
			return fmt.Errorf("SKILL.md requires a non-empty %s", key)
		}
	}
	if harness == "antigravity" && values["disable-model-invocation"] == true {
		return unsupported("SKILL.md sets disable-model-invocation, which antigravity would ignore")
	}
	if harness == "codex" {
		for _, key := range nativeKeys(values) {
			switch key {
			case "name", "description", "license", "compatibility", "metadata":
			default:
				return unsupported("SKILL.md field %q is not portable to codex", key)
			}
		}
	}
	return nil
}
