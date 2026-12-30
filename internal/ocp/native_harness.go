package ocp

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/nando/ocp/internal/config"
)

// nativeHarness is where a harness other than OpenCode keeps its user-level
// configuration. Paths are relative to the home directory.
type nativeHarness struct {
	root   string // holds agents/, and skills/ unless skills is set
	config string
	guide  string // global instructions
	skills string // parent of skills/ when it is not root
	json   bool   // config is JSON rather than TOML
	// agentExt is the file type of subagent definitions.
	agentExt string
	// depth says how deep OCP owns a setting: 2 means each entry of a table
	// separately, so entries the user added by hand survive. Settings not
	// listed are owned whole.
	depth map[string]int
	// homeEnv is the variable that moves the harness's home, if any.
	homeEnv string
}

var nativeHarnesses = map[string]nativeHarness{
	"claude": {
		root: ".claude", config: ".claude/settings.json", guide: ".claude/CLAUDE.md", json: true, agentExt: ".md",
		depth: map[string]int{"agents": 2, "env": 2}, homeEnv: "CLAUDE_CONFIG_DIR",
	},
	"codex": {
		root: ".codex", config: ".codex/config.toml", guide: ".codex/AGENTS.md", skills: ".agents", agentExt: ".toml",
		depth: map[string]int{"agents": 2, "mcp_servers": 2, "model_providers": 2}, homeEnv: "CODEX_HOME",
	},
	"grok": {
		root: ".grok", config: ".grok/config.toml", guide: ".grok/AGENTS.md", agentExt: ".md",
		depth: map[string]int{"mcp_servers": 2, "models": 2, "compat": 3}, homeEnv: "GROK_HOME",
	},
	// The Antigravity app, CLI and IDE share ~/.gemini/config. Of the global
	// instruction files, only the ones directly in ~/.gemini reach all three.
	"antigravity": {
		root: ".gemini/config", config: ".gemini/config/mcp_config.json", guide: ".gemini/AGENTS.md", json: true, agentExt: ".md",
		depth: map[string]int{"mcpServers": 2},
	},
}

// namedSettings are tables whose entries a person names, such as MCP servers.
// An entry written by hand is never replaced. Entries of other tables are
// plain settings: overwritten, then restored on reset.
var namedSettings = map[string]bool{"agents": true, "mcp_servers": true, "mcpServers": true, "model_providers": true}

// NativeHarnesses lists the harnesses other than OpenCode, in a fixed order.
func NativeHarnesses() []string {
	var out []string
	for _, h := range config.Harnesses {
		if _, ok := nativeHarnesses[h]; ok {
			out = append(out, h)
		}
	}
	return out
}

// CustomHome returns the variable that moves a harness's home when it is set.
// OCP installs into the default home only.
func CustomHome(harness string) string {
	if key := nativeHarnesses[harness].homeEnv; key != "" && os.Getenv(key) != "" {
		return key
	}
	return ""
}

func nativeFor(harness string) (nativeHarness, error) {
	h, ok := nativeHarnesses[harness]
	if !ok {
		return h, fmt.Errorf("unknown native harness %q", harness)
	}
	return h, nil
}

func (h nativeHarness) skillsRoot() string {
	if h.skills != "" {
		return h.skills
	}
	return h.root
}

func homePath(p Paths, rel string) string { return filepath.Join(p.Home, filepath.FromSlash(rel)) }
