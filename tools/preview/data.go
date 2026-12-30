package main

// currentMachine is the machine `ocp show` runs on. Machine overlays are shown
// for every machine in the config; the current one is emphasised.
const currentMachine = "windy"

var machineNames = []string{"cosmonaut", "windy"}

// Entry is one resolved item. Machine is the machine whose overlay supplies it
// (empty when shared); Override marks an entry that replaces a shared value.
type Entry struct {
	Name, Source, Machine string // Source: "owner/repo", "local", "npm", "remote", "stdio"
	Override              bool
	Harness               string // harnesses the entry is limited to, empty when all
}

// Setup is what `ocp show` draws.
type Setup struct {
	Machines             []string
	Models               []Entry
	Context              []string // already formatted, see context()
	Skills, Plugins, MCP []Entry
	Disabled             []string
	Warnings             []string
}

var sharedSkills = []Entry{
	{"frontend-design", "anthropics/skills", "", false, ""},
	{"stop-slop", "hardikpandya/stop-slop", "", false, ""},
	{"grilling", "mattpocock/skills", "", false, "claude"},
	{"plex-subtitles", "local", "windy", false, ""},
	{"mobile-testing", "local", "cosmonaut", false, ""},
}

var mcp = []Entry{
	{"figma-console", "remote", "windy", false, "claude, codex"},
	{"mobbin", "remote", "", false, ""},
	{"chrome-devtools", "stdio", "cosmonaut", false, ""},
	{"figma-console", "stdio", "cosmonaut", false, ""},
	{"playwright", "stdio", "", false, ""},
	{"playwright", "remote", "cosmonaut", true, ""},
}

// manySkills is long enough to be grouped by repository.
func manySkills() []Entry {
	out := append([]Entry(nil), sharedSkills...)
	for i := 0; i < 84; i++ {
		out = append(out, Entry{"skill", "dpearson2699/swift-ios-skills", "cosmonaut", false, ""})
	}
	return out
}

func setups() map[string]Setup {
	full := Setup{
		Machines: machineNames,
		Models: []Entry{
			{"openai/gpt-6-sol", "", "", false, ""},
			{"anthropic/claude-opus", "", "cosmonaut", true, ""},
		},
		Context: []string{
			"instructions       1.2k",
			"skills         4   410",
		},
		Skills:   sharedSkills,
		Plugins:  []Entry{{"decision", "local", "", false, ""}, {"opencode-notify", "npm", "", false, ""}},
		MCP:      mcp,
		Disabled: []string{"grill-me"},
	}
	many := full
	many.Skills = manySkills()
	noticed := Setup{
		Models:   full.Models[:1],
		Skills:   sharedSkills[:3],
		Warnings: []string{"2 unreferenced local files: plugins/harness-bridge.ts, skills/apple/staging-exposure"},
	}
	return map[string]Setup{"setup": full, "many": many, "notices": noticed}
}
