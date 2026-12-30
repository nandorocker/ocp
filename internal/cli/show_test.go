package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nando/ocp/internal/color"
	"github.com/nando/ocp/internal/config"
	"github.com/nando/ocp/internal/ocp"
)

// showSetup writes a source tree and the local state that points at it,
// without running setup (so Git skills need no network).
func showSetup(t *testing.T, machine string, files map[string]string) (ocp.Paths, *Runner, *bytes.Buffer) {
	t.Helper()
	t.Setenv("COLUMNS", "")
	p := testPaths(t)
	source := filepath.Join(t.TempDir(), "source")
	for name, text := range files {
		write(t, filepath.Join(source, name), text)
	}
	state := `{"version":1,"source":` + jsonString(source) + `,"auto_commit":false,"machine":` + jsonString(machine) + `}`
	write(t, p.StateFile, state)
	var out bytes.Buffer
	return p, runner(p, &out), &out
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

var showFiles = map[string]string{
	"ocp.yaml": `version: 1
machines:
  windy:
    config:
      mcp:
        servers:
          mobbin: {type: remote, url: "https://example.test/mcp"}
          figma: {type: remote, url: "https://example.test/figma"}
  cosmonaut:
    config:
      mcp:
        servers:
          playwright: {type: local, command: [npx]}
          figma: {type: local, command: [figma]}
      model: vendor/mac
    skills:
      - mac-skill
      - github:owner/skills//skills/shared@v2
    plugins: [npm-plugin]
config:
  model: vendor/default
  plugins:
    - local-plugin.ts
    - ["tuple-plugin", {a: 1}]
skills:
  - github:owner/skills//skills/shared
`,
	"skills/mac-skill/SKILL.md":    "---\nname: mac-skill\n---\n",
	"skills/unused-skill/SKILL.md": "---\nname: unused-skill\n---\n",
	"plugins/local-plugin.ts":      "export default {}\n",
	"plugins/unused-plugin.ts":     "export default {}\n",
}

func asciiOnly(t *testing.T, s string) {
	t.Helper()
	for _, b := range []byte(s) {
		if b >= 0x80 || (b < 0x20 && b != '\n') {
			t.Fatalf("plain output must be ASCII without escapes, found byte %#x:\n%s", b, s)
		}
	}
}

func TestShowListsTheSharedSetupAndEveryMachine(t *testing.T) {
	_, r, out := showSetup(t, "windy", showFiles)
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	asciiOnly(t, got)
	for _, want := range []string{
		"machines  cosmonaut, windy\n",
		"model     vendor/default\n",
		"model     vendor/mac  cosmonaut *\n",
		"shared     owner/skills\n",
		"shared     owner/skills@v2  cosmonaut *\n", // replaces the shared declaration
		"mac-skill  local            cosmonaut\n",   // new there: no mark
		"local-plugin.ts  local\n",
		"tuple-plugin     npm\n",
		"npm-plugin       npm    cosmonaut\n",
		"mobbin      remote  windy\n",
		"playwright  stdio   cosmonaut\n",
		"! 2 unreferenced local files: plugins/unused-plugin.ts, skills/unused-skill\n",
		"* overrides a shared value\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("show missing %q:\n%s", want, got)
		}
	}
	// A section title is always preceded by a blank line.
	for _, title := range []string{"skills", "plugins", "mcp"} {
		if !strings.Contains(got, "\n\n"+title+"\n") {
			t.Errorf("section %q must follow a blank line:\n%s", title, got)
		}
	}
	// figma exists on both machines: one row per machine, neither marked.
	if strings.Count(got, "figma       remote  windy\n") != 1 || strings.Count(got, "figma       stdio   cosmonaut\n") != 1 {
		t.Errorf("figma should appear once per machine, unmarked:\n%s", got)
	}
	// The current machine's rows come before the other machine's.
	if strings.Index(got, "mobbin") > strings.Index(got, "playwright") {
		t.Errorf("current machine (windy) must be listed first:\n%s", got)
	}
}

func TestShowStyledOutputUsesAgreedStyles(t *testing.T) {
	color.Force()
	t.Cleanup(color.Reset)
	_, r, out := showSetup(t, "windy", showFiles)
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\x1b[1;2mskills\x1b[0m",   // section header: bold dim
		"\x1b[33mlocal",            // local: yellow
		"\x1b[31mnpm",              // npm: red
		"\x1b[32mremote",           // remote: green
		"\x1b[1;35mwindy\x1b[0m",   // current machine: bold purple
		"\x1b[35mcosmonaut\x1b[0m", // other machines: purple
		"\x1b[33m*\x1b[0m",         // override mark
		"\x1b[33m!\x1b[0m",         // warning
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("styled output missing %q:\n%q", want, out.String())
		}
	}
}

func TestShowCollapsesLongSkillListsUnlessAll(t *testing.T) {
	var skills strings.Builder
	skills.WriteString("version: 1\nskills:\n")
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		skills.WriteString("  - github:owner/big//skills/" + n + "\n")
	}
	skills.WriteString("  - github:other/one//skills/solo\n")
	_, r, out := showSetup(t, "", map[string]string{"ocp.yaml": skills.String()})
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "10 skills  owner/big\n") || !strings.Contains(got, "1 skill    other/one\n") {
		t.Errorf("long list not collapsed by repository:\n%s", got)
	}
	if !strings.Contains(got, "--all lists every skill") {
		t.Errorf("collapsed output needs the --all footnote:\n%s", got)
	}
	out.Reset()
	if err := r.Run([]string{"show", "--all"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "  j     owner/big\n") || !strings.Contains(out.String(), "solo") {
		t.Errorf("--all should list every skill:\n%s", out.String())
	}
	if strings.Contains(out.String(), "--all lists") {
		t.Errorf("no footnote when nothing is grouped:\n%s", out.String())
	}
}

func TestShowJSONShape(t *testing.T) {
	_, r, out := showSetup(t, "windy", showFiles)
	if err := r.Run([]string{"show", "--json"}); err != nil {
		t.Fatal(err)
	}
	var doc showDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if doc.Current != "windy" || len(doc.Models) != 2 {
		t.Fatalf("unexpected document: %+v", doc)
	}
	if len(doc.Machines) != 2 || doc.Machines[0] != "cosmonaut" {
		t.Errorf("machines = %v", doc.Machines)
	}
	if got := doc.Skills[0]; got.Name != "shared" || got.Kind != "git" || got.Source != "owner/skills" || got.Machine != "" {
		t.Errorf("shared skill = %+v", got)
	}
	var sawOverride, sawMachine bool
	for _, s := range doc.Skills {
		sawOverride = sawOverride || (s.Name == "shared" && s.Override && s.Ref == "v2" && s.Machine == "cosmonaut")
	}
	for _, m := range doc.MCP {
		sawMachine = sawMachine || (m.Machine == "cosmonaut" && m.Name == "playwright")
	}
	if !sawOverride || !sawMachine {
		t.Errorf("JSON lacks override or machine entry: %+v", doc)
	}
	if strings.Contains(out.String(), "example.test") {
		t.Errorf("MCP settings must not be printed:\n%s", out.String())
	}
}

func TestShowErrors(t *testing.T) {
	_, r, out := showSetup(t, "windy", showFiles)
	if err := r.Run([]string{"show", "apple"}); err == nil || !strings.Contains(err.Error(), "unexpected arguments") {
		t.Fatalf("show takes no profile: %v", err)
	}
	if err := r.Run([]string{"show", "--machine", "x"}); err == nil {
		t.Fatal("--machine no longer exists: show describes the whole configuration")
	}
	out.Reset()
	p := testPaths(t)
	if err := runner(p, out).Run([]string{"show"}); err == nil || !strings.Contains(err.Error(), "ocp setup") {
		t.Fatalf("not-set-up error = %v", err)
	}
}

func TestShowDoesNotTakeTheLockOrWrite(t *testing.T) {
	p, r, _ := showSetup(t, "windy", showFiles)
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.LockFile); err == nil {
		t.Error("show must not create the advisory lock file")
	}
	if _, err := os.Stat(p.Releases); err == nil {
		t.Error("show must not render releases")
	}
}

func TestShowCleanConfigHasNoWarnings(t *testing.T) {
	_, r, out := showSetup(t, "", map[string]string{
		"ocp.yaml":             "version: 1\nskills: [kept]\n",
		"skills/kept/SKILL.md": "x",
	})
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "!") || strings.Contains(out.String(), "unreferenced") {
		t.Errorf("a clean config prints no warnings:\n%s", out.String())
	}
}

func TestUnreferencedLocalFiles(t *testing.T) {
	source := t.TempDir()
	for name, text := range map[string]string{
		"skills/used/SKILL.md":              "x",
		"skills/apple/nested-used/SKILL.md": "x",
		"skills/apple/nested-free/SKILL.md": "x",
		"skills/abs-used/SKILL.md":          "x",
		"skills/.hidden/SKILL.md":           "x",
		"skills/real-linked/SKILL.md":       "x",
		"plugins/used.ts":                   "x",
		"plugins/dir-plugin/index.ts":       "x",
		"plugins/pkg-plugin/package.json":   "{}",
		"plugins/free.ts":                   "x",
		"plugins/package.json":              "{}",
		"plugins/tsconfig.json":             "{}",
		"plugins/node_modules/dep/index.js": "x",
		"plugins/notes/readme.md":           "x",
		"plugins/.DS_Store":                 "x",
	} {
		write(t, filepath.Join(source, name), text)
	}
	if err := os.Symlink(filepath.Join(source, "skills", "real-linked"), filepath.Join(source, "skills", "linked-free")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	t.Setenv("HOME", filepath.Dir(source))
	ex := config.Explanation{
		Skills: []config.SkillView{
			{Skill: config.Skill{Source: "used"}},
			{Skill: config.Skill{Source: "./skills/apple/nested-used"}},
			{Skill: config.Skill{Source: filepath.Join(source, "skills", "abs-used")}},
			{Skill: config.Skill{Source: "https://github.com/o/r", Path: "skills/x"}},
			{Skill: config.Skill{Source: "real-linked"}, Attribution: config.Attribution{Machine: "windy"}},
		},
		Plugins: []config.PluginView{{Plugin: "used.ts"}, {Plugin: "npm-pkg"}},
	}
	got := unreferencedLocal(source, ex)
	want := []string{"plugins/dir-plugin", "plugins/free.ts", "plugins/pkg-plugin", "skills/apple/nested-free", "skills/linked-free"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("unreferenced = %v, want %v", got, want)
	}
}

func TestRepoLabelAndPluginKinds(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/anthropics/skills":                     "anthropics/skills",
		"https://github.com/o/r.git":                               "o/r",
		"https://gitlab.com/team/skills":                           "gitlab.com/team/skills",
		"git@myserver:team/skills.git":                             "myserver/team/skills",
		"ssh://git@myserver.example/team/skills":                   "myserver.example/team/skills",
		"https://x-access-token:ghp_secret@github.com/org/private": "org/private",
		"https://user:pw@gitlab.example:8443/team/r.git":           "gitlab.example:8443/team/r",
		"user:pw@host:team/skills.git":                             "host/team/skills",
		"https://host.example/o/r?token=SECRET#frag":               "host.example/o/r",
	} {
		if got := repoLabel(in); got != want {
			t.Errorf("repoLabel(%q) = %q, want %q", in, got, want)
		}
	}
	attr := config.Attribution{}
	if got := pluginEntry("git+https://user:tok@github.com/o/plugin", attr, "/src").Name; strings.Contains(got, "tok") || strings.Contains(got, "user") {
		t.Errorf("plugin name leaks credentials: %q", got)
	}
	for plugin, want := range map[string]string{
		"opencode-model-router@0.3.0": "opencode-model-router@0.3.0",
		"@scope/pkg":                  "@scope/pkg",
		"@scope/pkg@1.2.3":            "@scope/pkg@1.2.3",
		"pkg@1":                       "pkg@1",
	} {
		if got := pluginEntry(plugin, attr, "/src").Name; got != want {
			t.Errorf("pluginEntry(%q).Name = %q, want %q: versions and scopes are not credentials", plugin, got, want)
		}
	}
	if got := clean("a\x1b[31mb\x07"); strings.ContainsAny(got, "\x1b\x07") {
		t.Errorf("clean left control characters: %q", got)
	}
	t.Setenv("HOME", "/home/u")
	for plugin, want := range map[string]string{
		"harness-bridge.ts":                   "local",
		"./plugins/x.js":                      "local",
		"opencode-model-router":               "npm",
		"@scope/pkg":                          "npm",
		"{env:HOME}/src/ocp/plugins/decision": "local",
		"{env:HOME}/elsewhere/plugin":         "path",
	} {
		if got := pluginEntry(plugin, attr, "/home/u/src/ocp").Kind; got != want {
			t.Errorf("pluginEntry(%q).Kind = %q, want %q", plugin, got, want)
		}
	}
}

func TestShowNeverPrintsCredentialsFromScalarSkillURLs(t *testing.T) {
	_, r, out := showSetup(t, "", map[string]string{
		"ocp.yaml": "version: 1\nskills:\n  - https://x-access-token:ghp_SECRET@github.com/org/private\n  - https://x-access-token:ghp_SECRET@github.com/org/pinned@v2\n",
	})
	for _, args := range [][]string{{"show"}, {"show", "--json"}} {
		out.Reset()
		if err := r.Run(args); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "ghp_SECRET") || strings.Contains(out.String(), "x-access-token") {
			t.Errorf("%v leaks credentials:\n%s", args, out.String())
		}
	}
	out.Reset()
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "private  org/private") || !strings.Contains(out.String(), "pinned   org/pinned@v2") {
		t.Errorf("names and sources should parse correctly:\n%s", out.String())
	}
}

func TestShowSanitizesControlCharactersInEveryField(t *testing.T) {
	_, r, out := showSetup(t, "", map[string]string{
		"ocp.yaml": "version: 1\nconfig:\n  model: \"m\\e[31model\"\n  mcp:\n    servers:\n      \"srv\\e[2J\": {type: remote}\n  providers:\n    \"prov\\u0007\": {}\n",
	})
	for _, args := range [][]string{{"show"}, {"show", "--json"}} {
		out.Reset()
		if err := r.Run(args); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(out.String(), "\x1b\x07") {
			t.Errorf("%v printed a control character:\n%q", args, out.String())
		}
	}
}

func TestShowSupportsLegacyMCPShapeAndOverlayInstructions(t *testing.T) {
	_, r, out := showSetup(t, "windy", map[string]string{
		"ocp.yaml":             "version: 1\nconfig:\n  mcp:\n    timeout: {startup: 5}\n    legacy: {type: local, command: [x]}\nmachines:\n  windy:\n    instructions: [hosts/windy-extra.md]\n",
		"hosts/windy-extra.md": "x",
	})
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "legacy  stdio\n") || strings.Contains(got, "timeout") {
		t.Errorf("legacy mcp.<name> servers are listed, settings are not:\n%s", got)
	}
	if !strings.Contains(got, "hosts/windy-extra.md  windy") {
		t.Errorf("overlay instructions must be listed with their machine:\n%s", got)
	}
}

func TestShowContextEstimate(t *testing.T) {
	files := map[string]string{
		"ocp.yaml":            "version: 1\ninstructions: [AGENTS.md]\nskills: [big]\nconfig:\n  mcp:\n    servers:\n      pw: {type: local, command: [npx, pw]}\n",
		"AGENTS.md":           strings.Repeat("a", 4000),
		"skills/big/SKILL.md": "---\nname: big\ndescription: " + strings.Repeat("d", 400) + "\n---\n" + strings.Repeat("b", 8000),
	}
	_, r, out := showSetup(t, "windy", files)
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"context  ~1.1k tokens before the first prompt (estimate)\n",
		"  instructions   1  1k\n",
		"  skills         1  102\n",
		"  skill bodies ~2k load when used, 1 MCP server not measured\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	out.Reset()
	if err := r.Run([]string{"show", "--json"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"tokens": 1102`) || !strings.Contains(out.String(), `"mcp_servers": 1`) {
		t.Errorf("json missing context:\n%s", out.String())
	}
}

func TestShowAndStatusAreReadOnlyForUnlockedGitSkills(t *testing.T) {
	files := map[string]string{"ocp.yaml": "version: 1\nskills: [github:owner/repo//skills/x]\n"}
	p, r, out := showSetup(t, "windy", files)
	var state struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal([]byte(readFile(t, p.StateFile)), &state); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"show"}, {"show", "--json"}, {"status"}} {
		out.Reset()
		if err := r.Run(args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, err := os.Stat(filepath.Join(state.Source, "ocp.lock")); !os.IsNotExist(err) {
		t.Fatalf("show/status wrote ocp.lock: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Data, "skills")); !os.IsNotExist(err) {
		t.Fatalf("show/status touched the skill cache: %v", err)
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestShowListsLimits(t *testing.T) {
	_, r, out := showSetup(t, "windy", map[string]string{"source.txt": "", "ocp.yaml": `version: 1
skills:
  - {skill: "github:a/pair", only: {harness: [claude, codex], machine: windy}}
  - {skill: "github:a/claude", only: {harness: claude}}
  - github:a/all
`})
	if err := r.Run([]string{"show"}); err != nil {
		t.Fatal(err)
	}
	want := "skills\n  claude  a/claude  claude\n  all     a/all\n  pair    a/pair    windy / claude, codex\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	out.Reset()
	if err := r.Run([]string{"show", "--json"}); err != nil {
		t.Fatal(err)
	}
	var doc showDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if only := doc.Skills[0].Only; only == nil || only.Machine[0] != "windy" || len(only.Harness) != 2 {
		t.Errorf("JSON lacks the limit: %s", out.String())
	}
}
