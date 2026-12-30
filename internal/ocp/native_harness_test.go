package ocp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nando/ocp/internal/config"
)

func TestGrokAndAntigravityMCPServers(t *testing.T) {
	withHelper(t, "/bin/ocp", nil)
	local := mcpServer{Name: "a", Local: true, Command: []string{"npx", "p"}, Env: map[string]string{"K": "{env:TOK}", "F": "{file:f}", "S": "s"}}
	remote := mcpServer{Name: "r", URL: "https://x.test", Headers: map[string]string{"A": "Bearer {file:t}", "E": "{env:TOK}"}}
	plain := mcpServer{Name: "p", URL: "https://x.test", Headers: map[string]string{"S": "s"}}
	for _, tc := range []struct {
		name    string
		render  func(mcpServer, string) (map[string]any, string, error)
		server  mcpServer
		want    map[string]any
		warning string
	}{
		{"grok local", grokMCPServer, mcpServer{Name: "a", Local: true, Command: []string{"npx", "p"}, Env: map[string]string{"K": "{env:TOK}"}},
			map[string]any{"command": "npx", "args": []any{"p"}, "env": map[string]any{"K": "${TOK}"}}, ""},
		{"grok remote", grokMCPServer, remote,
			map[string]any{"url": "https://x.test", "headers": map[string]any{"E": "${TOK}"}, "headers_helper": "'/bin/ocp' secret headers 'A=Bearer {file:/src/t}'"}, ""},
		{"grok name", grokMCPServer, mcpServer{Name: "a__b", URL: "https://x.test"}, nil, "server names"},
		{"antigravity local", antigravityMCPServer, local,
			map[string]any{"command": "/bin/ocp", "args": []any{"secret", "exec", "F={file:/src/f}", "K={env:TOK}", "--", "npx", "p"}, "env": map[string]any{"S": "s"}}, ""},
		{"antigravity remote", antigravityMCPServer, plain, map[string]any{"serverUrl": "https://x.test", "headers": map[string]any{"S": "s"}}, ""},
		{"antigravity secret header", antigravityMCPServer, remote, nil, "does not write secrets down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, warning, err := tc.render(tc.server, "/src")
			if err != nil {
				t.Fatal(err)
			}
			if tc.warning != "" {
				if got != nil || !strings.Contains(warning, tc.warning) {
					t.Fatalf("got %v, warning %q", got, warning)
				}
				return
			}
			if warning != "" || !nativeEqual(got, tc.want) {
				t.Fatalf("got %v, warning %q\nwant %v", got, warning, tc.want)
			}
		})
	}
}

func harnessSetup(t *testing.T) (string, config.Setup) {
	t.Helper()
	root := t.TempDir()
	nativeFixture(t, root, "guide.md", "Be brief.\n")
	nativeFixture(t, root, "agents/reviewer.md", "---\ndescription: Reviews\n---\nReview.\n")
	nativeFixture(t, root, "skills/s/SKILL.md", "---\nname: s\ndescription: d\n---\nx\n")
	return root, config.Setup{
		Config: map[string]any{
			"model": map[string]any{"grok": "grok-4.5"},
			"mcp":   map[string]any{"servers": map[string]any{"pw": map[string]any{"type": "local", "command": []any{"npx", "pw"}}}},
		},
		Instructions: []string{"guide.md"},
		Skills:       []config.Skill{{Source: "s"}},
		Agents:       map[string]config.Agent{"reviewer": {File: "agents/reviewer.md", Config: map[string]any{"model": map[string]any{"grok": "grok-4.5", "antigravity": "pro"}}}},
	}
}

func TestGrokInstallAndReset(t *testing.T) {
	root, setup := harnessSetup(t)
	for name, original := range map[string]string{
		"unrelated tables":  "[cli]\ninstaller = \"x\" # note\n\n[[marketplace.sources]]\nname = \"m\"\n",
		"settings replaced": "[models]\n# mine\ndefault = \"grok-3\" # keep\nother = 1\n\n[compat.claude]\nagents = true\nskills = true\n\n[cli]\na = 1\n",
		"parent exists":     "[compat.cursor]\nmcps = false\n\n[models]\nother = 1\n",
		"absent":            "",
	} {
		t.Run(name, func(t *testing.T) {
			p := nativeTestPaths(t)
			path := nativeTestPath(t, p, "grok", "config")
			if original != "" {
				nativeTestWrite(t, path, []byte(original))
			}
			rendered, err := PrepareNative(root, setup, "grok", "", nil)
			if err != nil || len(rendered.Warnings) > 0 {
				t.Fatalf("%v, warnings %v", err, rendered.Warnings)
			}
			applyNative(t, p, "grok", rendered)
			got, err := nativeSettings(nativeTestRead(t, path), "grok")
			if err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]any{"models.default": "grok-4.5", "compat.claude.agents": false, "compat.claude.mcps": false, "mcp_servers.pw.command": "npx"} {
				if v, _ := keyValue(got, strings.Split(key, ".")); v != want {
					t.Errorf("%s = %v", key, v)
				}
			}
			for _, rel := range []string{".grok/AGENTS.md", ".grok/agents/reviewer.md", ".grok/skills/s/SKILL.md"} {
				nativeTestRead(t, filepath.Join(p.Home, rel))
			}
			nativeTestReset(t, p, "grok")
			if original == "" {
				nativeTestAbsent(t, path)
			} else if got := string(nativeTestRead(t, path)); got != original {
				t.Fatalf("reset left:\n%s\nwant:\n%s", got, original)
			}
		})
	}
}

func TestAntigravityInstallAndReset(t *testing.T) {
	root, setup := harnessSetup(t)
	nativeFixture(t, root, "skills/manual/SKILL.md", "---\nname: manual\ndescription: d\ndisable-model-invocation: true\n---\nx\n")
	setup.Skills = append(setup.Skills, config.Skill{Source: "manual"})
	p := nativeTestPaths(t)
	path := nativeTestPath(t, p, "antigravity", "config")
	nativeTestWrite(t, path, nil) // Antigravity creates it empty.
	rendered, err := PrepareNative(root, setup, "antigravity", "", nil)
	if err != nil || len(rendered.Warnings) != 1 || !warned(rendered, "disable-model-invocation") {
		t.Fatalf("%v, warnings %v", err, rendered.Warnings)
	}
	applyNative(t, p, "antigravity", rendered)
	got, err := nativeSettings(nativeTestRead(t, path), "antigravity")
	if err != nil || !nativeEqual(got, map[string]any{"mcpServers": map[string]any{"pw": map[string]any{"command": "npx", "args": []any{"pw"}}}}) {
		t.Fatalf("config = %v, %v", got, err)
	}
	agent := string(nativeTestRead(t, filepath.Join(p.Home, ".gemini/config/agents/reviewer.md")))
	if !strings.Contains(agent, "model: pro") {
		t.Fatalf("agent:\n%s", agent)
	}
	for _, rel := range []string{".gemini/AGENTS.md", ".gemini/config/skills/s/SKILL.md"} {
		nativeTestRead(t, filepath.Join(p.Home, rel))
	}
	nativeTestReset(t, p, "antigravity")
	if b, err := os.ReadFile(path); err != nil || len(b) != 0 {
		t.Fatalf("reset left %q, %v", b, err)
	}
	nativeTestAbsent(t, filepath.Join(p.Home, ".gemini/AGENTS.md"))
}

func TestAdoptReadsGrokAndAntigravity(t *testing.T) {
	p := nativeTestPaths(t)
	p.OpenCode = filepath.Join(p.Home, ".config", "opencode")
	w := func(rel, text string) { nativeTestWrite(t, filepath.Join(p.Home, rel), []byte(text)) }
	w(".grok/config.toml", "[mcp_servers.x]\nurl = \"https://x.test\"\nbearer_token_env_var = \"TOK\"\n\n[mcp_servers.off]\ncommand = \"x\"\nenabled = false\n")
	w(".gemini/config/mcp_config.json", `{"mcpServers":{"y":{"serverUrl":"https://y.test"},"off":{"command":"x","disabled":true}}}`)
	w(".gemini/config/skills/s/SKILL.md", "---\nname: s\ndescription: d\n---\n")
	w(".gemini/AGENTS.md", "Be brief.\n")
	inv, err := Adopt(p, AdoptSource{})
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.MCP) != 2 || len(inv.Skills) != 1 || len(inv.Instructions) != 1 || inv.Instructions[0].Harness != "antigravity" {
		t.Fatalf("inventory = %+v", inv)
	}
	headers := inv.MCP[0].Value.(map[string]any)["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer {env:TOK}" || inv.MCP[1].Found["antigravity"] != "https://y.test" {
		t.Fatalf("mcp = %+v", inv.MCP)
	}
}
