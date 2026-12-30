package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestEnabledHarnesses(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"", []string{"opencode"}},
		{"harnesses: [codex, claude, opencode]\n", []string{"codex", "claude", "opencode"}},
	} {
		doc := loadText(t, "version: 1\n"+tc.text)
		if got := doc.EnabledHarnesses(""); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("EnabledHarnesses() = %v, want %v", got, tc.want)
		}
		got := doc.EnabledHarnesses("")
		got[0] = "changed"
		if !reflect.DeepEqual(doc.EnabledHarnesses(""), tc.want) {
			t.Fatal("accessor exposed mutable harness list")
		}
	}
}

func TestMachineHarnesses(t *testing.T) {
	doc := loadText(t, "version: 1\nharnesses: [opencode, claude]\nmachines:\n  windy:\n    harnesses: [claude, antigravity]\n  mac:\n    skills: [a]\n")
	for machine, want := range map[string][]string{"windy": {"claude", "antigravity"}, "mac": {"opencode", "claude"}, "other": {"opencode", "claude"}} {
		if got := doc.EnabledHarnesses(machine); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", machine, got, want)
		}
	}
	if got := doc.AllHarnesses(); !reflect.DeepEqual(got, []string{"opencode", "claude", "antigravity"}) {
		t.Errorf("AllHarnesses() = %v", got)
	}
	assertHarnessLoadError(t, "version: 1\nmachines:\n  windy:\n    harnesses: [claude]\n")
	assertHarnessLoadError(t, "version: 1\nharnesses: [claude]\nmachines:\n  windy:\n    harnesses: [nope]\n")
}

func TestInvalidHarnesses(t *testing.T) {
	for _, value := range []string{"[]", "null", "opencode", "[opencode, opencode]", "[unknown]", "['']", "[1]"} {
		t.Run(value, func(t *testing.T) {
			assertHarnessLoadError(t, "version: 1\nharnesses: "+value+"\n")
		})
	}
}

func assertHarnessLoadError(t *testing.T, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatalf("accepted invalid config:\n%s", text)
	}
}

func TestModelValidationAllScopes(t *testing.T) {
	for _, model := range []string{"{}", "null", "''", "' '", "3", "[]", "{other: x}", "{codex: ''}", "{claude: 3}", "{codex: {model: x}}", "{codex: a, codex: b}"} {
		for _, declaration := range []string{
			"config:\n  model: MODEL\n",
			"config:\n  agent:\n    worker:\n      model: MODEL\n",
			"agents:\n  worker:\n    model: MODEL\n",
			"agents:\n  worker:\n    config:\n      model: MODEL\n",
		} {
			declaration = strings.ReplaceAll(declaration, "MODEL", model)
			for _, text := range []string{
				declaration,
				"machines:\n  laptop:\n" + indentHarnessYAML(declaration, 4),
			} {
				assertHarnessLoadError(t, "version: 1\n"+text)
			}
		}
	}
}

func indentHarnessYAML(text string, spaces int) string {
	prefix := strings.Repeat(" ", spaces)
	return prefix + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n"+prefix) + "\n"
}

func TestAgentModelMappings(t *testing.T) {
	doc := loadText(t, `version: 1
config:
  agent:
    native:
      model: {codex: gpt-native}
agents:
  worker:
    model: {codex: gpt-worker, claude: sonnet}
    config:
      model: {claude: sonnet, codex: gpt-worker}
`)
	want := map[string]any{"codex": "gpt-worker", "claude": "sonnet"}
	if !reflect.DeepEqual(doc.Agents["worker"].Config["model"], want) {
		t.Fatalf("shorthand not normalized: %#v", doc.Agents)
	}
	for _, configured := range []string{"openai/gpt-worker", "{codex: gpt-other}", "{codex: gpt-worker, claude: sonnet}"} {
		assertHarnessLoadError(t, "version: 1\nagents:\n  worker:\n    model: {codex: gpt-worker}\n    config:\n      model: "+configured+"\n")
	}
}

func TestMachineModelReplacement(t *testing.T) {
	for _, tc := range []struct {
		base, child string
		want        any
	}{
		{"{opencode: vendor/base, codex: gpt-base}", "{codex: gpt-child}", map[string]any{"opencode": "vendor/base", "codex": "gpt-child"}},
		{"openai/gpt-base", "{codex: gpt-child}", map[string]any{"codex": "gpt-child"}},
		{"{codex: gpt-base}", "openai/gpt-child", "openai/gpt-child"},
	} {
		doc := loadText(t, "version: 1\nconfig:\n  model: "+tc.base+"\nagents:\n  worker:\n    model: "+tc.base+"\nmachines:\n  m:\n    config:\n      model: "+tc.child+"\n    agents:\n      worker:\n        model: "+tc.child+"\n")
		child := doc.Resolve("m")
		if !reflect.DeepEqual(child.Config["model"], tc.want) || !reflect.DeepEqual(child.Agents["worker"].Config["model"], tc.want) {
			t.Fatalf("unexpected merged model: %#v", child)
		}
	}
}

func TestResolveModel(t *testing.T) {
	for _, tc := range []struct {
		value   any
		harness string
		want    string
		bad     bool
	}{
		{nil, "codex", "", false},
		{"unknown/provider-model", "opencode", "unknown/provider-model", false},
		{"openai/gpt-test", "codex", "gpt-test", false},
		{"anthropic/claude-test", "claude", "claude-test", false},
		{"gpt-test", "codex", "gpt-test", false},
		{"o3-mini", "codex", "o3-mini", false},
		{"sonnet", "claude", "sonnet", false},
		{"claude-test", "claude", "claude-test", false},
		{"anthropic/sonnet", "codex", "", true},
		{"openai/gpt-test", "claude", "", true},
		{"other/gpt-test", "codex", "", true},
		{"unknown", "codex", "", true},
		{"unknown", "claude", "", true},
		{"openai/", "codex", "", true},
		{"openai/a/b", "codex", "", true},
		{"x", "unsupported", "", true},
		{nil, "unsupported", "", true},
		{map[string]any{"codex": "native-custom"}, "codex", "native-custom", false},
		{map[string]any{"claude": "native-custom"}, "claude", "native-custom", false},
		{map[string]any{"claude": "openai/gpt-test"}, "claude", "", true},
		{map[string]any{"codex": "gpt-test"}, "claude", "", true},
		{map[string]any{"opencode": "vendor/x", "codex": 1}, "opencode", "", true},
		{"xai/grok-test", "grok", "grok-test", false},
		{"grok-test", "grok", "grok-test", false},
		{"grok-test", "codex", "", true},
		{"openai/gpt-test", "grok", "", true},
		{"pro", "antigravity", "pro", false},
		{map[string]any{"antigravity": "gemini-test"}, "antigravity", "", true},
	} {
		got, err := ResolveModel(tc.value, tc.harness)
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("ResolveModel(%#v, %q) = %q, %v; want %q, error=%v", tc.value, tc.harness, got, err, tc.want, tc.bad)
		}
	}
}

func TestMachineModelMappingMerge(t *testing.T) {
	doc := loadText(t, `version: 1
config:
  model: {opencode: vendor/base, codex: gpt-base}
  agent:
    native:
      model: {opencode: vendor/agent, codex: gpt-agent}
machines:
  laptop:
    config:
      model: {codex: gpt-machine}
      agent:
        native:
          model: {codex: gpt-machine-agent}
`)
	setup := doc.Resolve("laptop")
	if got, want := setup.Config["model"], (map[string]any{"opencode": "vendor/base", "codex": "gpt-machine"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("machine model = %#v, want %#v", got, want)
	}
	agent := setup.Config["agent"].(map[string]any)["native"].(map[string]any)
	if got, want := agent["model"], (map[string]any{"opencode": "vendor/agent", "codex": "gpt-machine-agent"}); !reflect.DeepEqual(got, want) {
		t.Fatalf("machine agent model = %#v, want %#v", got, want)
	}
}

func TestNativeModelsRejectForeignFamiliesAndVariants(t *testing.T) {
	for _, test := range []struct {
		harness string
		model   any
	}{
		{"claude", map[string]any{"claude": "gpt-5"}},
		{"codex", map[string]any{"codex": "claude-sonnet"}},
		{"codex", "openai/gpt-5#high"},
		{"claude", "anthropic/claude-sonnet#high"},
	} {
		if _, err := ResolveModel(test.model, test.harness); err == nil {
			t.Errorf("accepted %v for %s", test.model, test.harness)
		}
	}
	if model, err := ResolveModel("custom/model#high", "opencode"); err != nil || model != "custom/model#high" {
		t.Fatalf("legacy model=%q error=%v", model, err)
	}
}

func TestHarnessBlocksParseMergeAndValidate(t *testing.T) {
	dir := t.TempDir()
	doc := `version: 1
claude:
  env:
    ANTHROPIC_BASE_URL: https://api.z.ai/api/anthropic
codex:
  model_provider: zai
machines:
  cosmonaut:
    claude:
      env:
        ANTHROPIC_MODEL: glm-local
    codex:
      model_providers:
        zai: {base_url: "https://p.test/v1", env_key: ZAI_KEY}
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Load(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	mac, other := d.Resolve("cosmonaut"), d.Resolve("windy")
	env := mac.Claude["env"].(map[string]any)
	if env["ANTHROPIC_BASE_URL"] != "https://api.z.ai/api/anthropic" || env["ANTHROPIC_MODEL"] != "glm-local" {
		t.Fatalf("machine overlay not merged: %v", mac.Claude)
	}
	if mac.Codex["model_provider"] != "zai" || mac.Codex["model_providers"] == nil {
		t.Fatalf("machine codex block not merged: %v", mac.Codex)
	}
	if _, has := other.Codex["model_providers"]; has {
		t.Fatal("machine block leaked into another machine")
	}
	for name, bad := range map[string]string{
		"unknown key":      "claude: {permissions: {}}\n",
		"null":             "claude: {env: {X: null}}\n",
		"env secret":       "claude: {env: {ANTHROPIC_AUTH_TOKEN: '{file:~/.k}'}}\n",
		"builtin provider": "codex: {model_providers: {openai: {base_url: x}}}\n",
		"chat wire":        "codex: {model_providers: {z: {base_url: x, wire_api: chat}}}\n",
		"provider secret":  "codex: {model_providers: {z: {base_url: x, http_headers: {K: '{env:K}'}}}}\n",
		"empty model":      "codex: {model: ''}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte("version: 1\n"+bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(filepath.Join(dir, FileName)); err == nil {
			t.Errorf("%s: accepted %q", name, bad)
		}
	}
}
