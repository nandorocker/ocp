<p align="center">
  <img src="docs/logo.png" alt="OCP logo" width="200">
</p>

<h1 align="center">OCP</h1>

<p align="center">
  OCP keeps OpenCode, Claude Code, Codex, Grok, and Antigravity on one setup, on every machine, from one <code>ocp.yaml</code> source.
</p>

<p align="center">
  <a href="LICENSE"><img alt="AGPL-3.0 license" src="https://img.shields.io/badge/license-AGPL--3.0-blue.svg"></a>
</p>

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/nandorocker/ocp/main/install.sh | sh
```

The installer detects your platform, downloads the matching release archive, verifies its SHA-256 checksum, and installs the binary to `~/.local/bin/ocp`. If that directory is not on your `PATH`, add it to your shell profile.

Pin a specific version with `OCP_VERSION`, or override the destination with `OCP_INSTALL`:

```bash
curl -fsSL https://raw.githubusercontent.com/nandorocker/ocp/main/install.sh | OCP_VERSION=0.2.0 OCP_INSTALL=/usr/local/bin sh
```

Then initialize OCP:

```bash
ocp setup
```

## Developer Setup

Go 1.26 or newer is required. The simplest way to install OCP for local development:

```bash
make install
```

This builds the binary and installs it to `~/.local/bin/ocp`, creating that directory if needed. If `~/.local/bin` is not yet on your `PATH`, you will see a warning; add it to your shell profile.

To remove only the installed binary (without touching any OCP configuration or user data):

```bash
make uninstall
```

Both `PREFIX` and `BINDIR` can be overridden, e.g.:

```bash
make install BINDIR=/usr/local/bin
```

The same commands used by end users form the core developer test path:

```bash
make install
ocp setup
ocp status
ocp sync
```

## Quick Start

One `ocp.yaml` holds the whole setup. Every harness and every machine gets it:

```yaml
version: 1
harnesses: [opencode, claude, codex]

config:
  model: openai/gpt-6-sol
instructions: [AGENTS.md]
skills:
  - stop-slop
agents:
  reviewer:
    file: agents/reviewer.md
    model: openai/example-review-model
```

Files under `instructions:` are joined, in order, into the instructions of every harness (`CLAUDE.md` for Claude Code, `AGENTS.md` for the others). Agent and instruction paths are relative to the source folder. Without `harnesses:`, OCP manages OpenCode only.

### Differences between machines

During `ocp setup`, OCP asks for this machine's name (defaulting to the hostname, overridable with `--machine`). The name is stored in local state and drives machine-aware rendering:

```yaml
config:
  model: openai/gpt-6-sol
machines:
  windy:
    config:
      provider:
        ollama:
          options:
            baseURL: http://127.0.0.1:11434/v1
  cosmonaut:
    config:
      mcp:
        servers:
          playwright:
            type: local
            command: [npx, -y, "@playwright/mcp@latest"]
```

A `machines.<name>` overlay is merged on top of the shared setup on that machine only. It accepts the same keys as the root. A `harnesses:` list there replaces the shared list, for a machine that has other harnesses. On the machine named `windy`, OCP also appends `hosts/windy.md` to the instructions if that file exists; no declaration is needed.

### Limiting one entry

`only:` limits a single entry to some harnesses, some machines, or both:

```yaml
instructions:
  - guides/style.md
  - {file: guides/claude.md, only: {harness: claude}}
skills:
  - stop-slop
  - {skill: "github:anthropics/skills//skills/pdf", only: {harness: [claude, codex], machine: windy}}
plugins:
  - {plugin: notify.ts, only: {machine: windy}}
agents:
  reviewer:
    file: agents/reviewer.md
    only: {harness: claude}
config:
  mcp:
    servers:
      figma:
        type: remote
        url: http://127.0.0.1:9300/mcp
        only: {harness: codex}
```

- Each of `harness` and `machine` takes one name or a list. An entry with both must match both.
- `by_machine` says what is different on single machines, and replaces the rest of the limit there. It takes harnesses, `all` or `none`: `only: {by_machine: {laptop: [claude, codex], nas: none}}` goes everywhere, except to just two harnesses on `laptop` and not at all on `nas`. Every machine needs an OCP that knows this key, so run `ocp version` on each before you use it.
- It works on instructions, skills, plugins, agents, MCP servers and OpenCode providers. Plugins and providers take `machine`, and `by_machine` with `all` or `none`, because just OpenCode reads them.
- Inside a `machines.<name>` overlay, `only: {harness: claude}` means "on this machine, and only for Claude Code".
- To give each harness its own model, use a [model mapping](docs/multi-harness.md#models).
- `ocp show` lists every entry with its limits.

### Skills and plugins

Local skills live under `skills/` (including nested folders such as `skills/apple/`). List paths relative to that folder: `skills: [stop-slop, apple/swiftlint]`. Folder names do not enable skills automatically; only listed skills are installed. Existing `./skills/...` declarations remain supported. Git-backed skills use a Git URL (`https://`, `ssh://` or `git@host:path`, any host) or the `github:owner/repo` shorthand. Append `//<subpath>` to take one skill folder from a repository that holds many, and `@<ref>` to pin a tag, branch or commit:

```yaml
skills:
  - stop-slop                                    # local: skills/stop-slop
  - github:anthropics/skills//skills/pdf         # one folder of a repo
  - github:anthropics/skills//skills/docx@v1.2   # pinned
  - https://gitlab.com/team/skills@v2            # whole repo is the skill
  - git: git@myserver:team/skills.git            # expanded form, any URL
    path: debugging/tracing
    ref: main
```

The subpath must stay inside the repository, must not pass through symlinks, and must contain `SKILL.md`. Each skill is locked separately in `ocp.lock`, and the skill is named after its last path segment. The `@ref` suffix works on `https://` and `github:` entries; use the expanded form for a ref on `ssh://` or `git@` URLs. Once `ocp.lock` contains a `path`, every machine syncing that source needs an `ocp` build that supports subpaths; older builds reject the lock. Cached checkouts that the lock no longer references are removed automatically.

To switch a skill or plugin off without deleting it, name it in `disabled:`. It stays declared, validated and pinned in `ocp.lock`, but is not rendered:

```yaml
disabled: [karpathy-guidelines, opencode-model-router]
```

- Skills are named by their last path segment, as they render. Plugins are named by file name without extension, or by npm package name without a version.
- `disabled:` works at the root and in a `machines.<name>` overlay. The lists add up, so a machine can switch off what the root adds. To turn something back on, remove it from the list.
- A name that matches nothing is a warning, not an error, so removing a skill upstream does not break the setup.
- `ocp show` lists the root's disabled entries. A `disabled:` list inside a machine overlay is applied on that machine but not shown yet.

`agents.<name>.model` is shorthand for `agents.<name>.config.model`. A native `model` in referenced agent Markdown frontmatter is the default, but a model assigned in `ocp.yaml` overrides it.

Local plugin files live under `plugins/`. List `.ts`/`.js` filenames relative to that folder in `plugins` or `config.plugin`, for example `harness-bridge.ts`. Existing `./plugins/...` declarations remain supported. OCP validates local files and renders `file://` URLs using this machine's source path; npm package declarations pass through unchanged. Local skills and plugins outside their standard folders are rejected.

### Install it

```bash
ocp setup --source /path/to/your-config
ocp apply --preview   # what would change, including every conflict
ocp apply
```

OCP preserves an existing global OpenCode configuration during setup. `ocp reset` restores it and leaves the canonical OCP source untouched.

### Coming from profiles

Earlier versions had profiles, with `ocp use` to switch between them. They were removed: there is one setup. `ocp` stops with an explanation when a source still has them. To update it:

1. Move what you still use from the profiles into the top level of `ocp.yaml`.
2. Put what only some machines need under `machines:`. This replaces `hosts:`.
3. List a profile's `guide.md` under `instructions:`.
4. Delete the `profiles/` folder or the `profiles:` key, then run `ocp apply --preview`.

A profile's `files/` folder has no replacement. Every machine that syncs the source should run a version without profiles once you have done this.

For a Git-backed canonical source on another machine:

```bash
ocp setup --repo git@github.com:user/opencode-config.git --source ~/.config/ocp
ocp sync
opencode
```

`ocp sync` uses the current branch's configured upstream, safely merges non-conflicting divergence, pushes local canonical changes when automatic commits are enabled, resolves locked Git skills, and applies the result to each harness.

### Keep machines in step

```bash
ocp auto on --every 15m --notify '<command>'   # on each machine
ocp auto                                       # is it on, and how did the last run go
ocp auto off
```

`ocp auto on` schedules the sync with a systemd user timer on Linux or a launch agent on macOS. It is set per machine; syncing a source never switches it on elsewhere.

- **Unfinished edits:** a run is skipped while the source was edited in the last five minutes.
- **Messages:** `--notify` takes any shell command that reads a message from standard input. It is told about changes that arrived from another machine, about a new problem (once), and when the problem is over. A machine that is merely offline is reported after four failed runs.
- **Conflicts:** when two machines changed the same lines, the merge is taken back and reported. Run `ocp sync` to resolve it by hand.
- **Other machines:** `ocp status` shows whether each one is up to date, and when it was last seen. Each machine publishes that under `refs/ocp/machines/` in the source's own repository, so it adds no commits.

### Control panel

```bash
ocp panel            # http://127.0.0.1:7420/
```

A web page that shows every instruction, skill, MCP server and agent as a row and every harness as a column. With "All machines" in view, a switch changes every machine, and a half-filled one is on for some of them. The menu at the end of a row chooses the machine that row shows, and its switches then change only that machine. Choosing a machine changes nothing by itself. The menu in the header does the same for every row. You can also remove entries, edit the setup's files, and undo changes. The top counts the machines that are up to date, have an update pending, failed, or went silent (nothing heard for three days). Click that line to open the full list, which you can filter by status and search; choose a machine there to see its setup. "Sync all" syncs the machine the panel runs on and asks the others to: the request travels with the source's repository, and each machine with automatic sync answers it at its next run with a full sync. The page shows who has yet to answer. With one machine in view you can sync or ask just that one. Applying commits the change to your source and sends it to the other machines; `ocp.yaml` keeps its comments and layout.

The panel listens on this machine only and has no login. To reach it from your other devices, put it behind a private network such as Tailscale Serve. Whoever can open it can change what your agents run, so do not publish it.

### Take a change back

```bash
ocp history          # recent changes, with their ids
ocp undo             # reverse the newest one, here and on every synced machine
ocp undo 1a2b3c4d    # reverse one in particular; later changes stay
```

`ocp undo` needs a source kept in Git. It adds a commit rather than rewriting history, so an undo can be undone. If later changes touch the same lines, or the result would not be a valid setup, it refuses and changes nothing.

## Bring an existing setup

Most people already have instructions, skills and MCP servers spread across their harnesses. `ocp adopt` lists them, marking each one as already in the source, new, or different between harnesses. It also flags an instruction file that is an older copy of one in your source. It only reads.

```bash
ocp adopt                         # what each harness holds outside OCP
ocp adopt --json                  # the same, for an agent with the OCP skill
ocp adopt --write ~/.config/ocp   # no source yet: create one from it
```

`--write` copies skills, uses the first instruction file as `AGENTS.md`, and converts MCP servers to OpenCode's format.

- **Secrets:** values that look like secrets become `{env:NAME}` references, and the command lists each variable to set. This covers environment values, headers, URL credentials and query parameters, and command flags such as `--token`. Files such as `.env`, `*.pem` and `*.key` are left out of copied skills.
- **Check before committing:** review the copied skills and `AGENTS.md`, which are copied as they are, before you commit the source.
- **Conflicts:** `--write` dry-runs the install and lists hand-made entries that would conflict with `ocp setup`, such as an MCP server whose secret is now read from the environment. Remove those first.
- **Hand-copied files:** when OCP installs into a harness, a hand-copied file identical to the source's is adopted rather than refused. If OCP later changes or drops it, the original file and its permissions are put back.

## Let your agent manage OCP

Agents edit configuration now more often than people do. OCP ships a skill that teaches your agents to make changes in the OCP source rather than in one harness's files. With it, "add the Playwright MCP, Mac only" lands in the right overlay and reaches every harness. Add it like any Git skill:

```yaml
skills:
  - github:nandorocker/ocp//skills/ocp
```

The skill relies on `ocp status --json` to find the source and `ocp show --json` to read the effective configuration.

## Commands

### Multiple harnesses

List the harnesses to manage. Known names are `opencode`, `claude`, `codex`, `grok` and `antigravity`. Without the list, OCP manages OpenCode only:

```yaml
version: 1
harnesses: [opencode, claude, codex]

config:
  model:
    opencode: openai/your-model
    claude: opus
    codex: your-model
```

Scalar models such as `openai/your-model` still work: OCP preserves them for OpenCode, strips the known provider prefix for Codex, and leaves Claude's own model alone with a warning. Use a model mapping only where targets need different assignments.

```sh
ocp apply --preview
ocp apply --harness claude
ocp reset --harness codex
```

Launch each harness normally—no wrapper is needed. Anything a harness cannot represent is left out with a warning, and the rest still applies. Instructions, skills, agents and models carry over. MCP servers carry over too, with secrets read at run time rather than written into their config. Model providers differ per harness, so Claude Code and Codex each get their own `claude:` or `codex:` block for them. Permissions and hooks are not translated. See [multi-harness support](docs/multi-harness.md) for syntax, supported content, and safety behavior.

Run `ocp` or `ocp --help` for the command overview. Use `ocp help <command>` or `ocp <command> --help` for command options and examples.

```text
ocp setup
ocp sync
ocp apply
ocp status [--json]
ocp show [--json] [--all]
ocp version
ocp import [path]
ocp adopt [--json] [--write <dir>]
ocp upgrade [--preview] [--force] [skill <name>]
ocp reset
```

`ocp show` lists the whole setup: models, skills, plugins, MCP servers, providers, agents and instructions, for every machine and not only this one. It reads the source, so it works before `ocp apply`.

- **Machine column:** shared entries carry no mark. An entry from a machine's overlay shows that machine's name, and an entry with `only:` shows its machines and harnesses; your current machine is bold.
- **Overrides:** an entry marked `*` replaces a different shared value on that machine.
- **Sources:** Git skills show just their repository, since Git is the default. Other sources are labelled `local`, `npm`, `path`, `remote` or `stdio`. MCP servers appear by name and type only; settings, headers and secrets are never printed, and credentials embedded in Git URLs are stripped.
- **Long lists:** more than eight skills are grouped by repository unless you pass `--all`.
- **Warnings:** local skill folders and plugin files that nothing uses are listed at the end. A clean configuration prints nothing extra.
- **Context cost:** roughly how many tokens the setup loads before the first prompt on this machine: instructions (including the host file), skill names and descriptions, and agent descriptions. It notes what loads later (skill bodies) or isn't measured (MCP tool definitions, which come from running the servers). Estimates are characters ÷ 4, not a specific model's tokenizer, and Git skills that are not cached yet are listed as not measured.
- **Plain output:** piped output and `NO_COLOR` produce ASCII with no escapes. `--json` prints the same data for scripts.

`ocp --version` prints the version embedded at build time. Put `--no-color` before a command, or set `NO_COLOR`, to disable ANSI styling.

Git-backed skills are locked to a commit in `ocp.lock` the first time `ocp setup`, `ocp apply` or `ocp sync` sees them, so every machine renders the same files. `ocp upgrade` moves skills that follow a branch (no `@ref`, or a branch name) to the branch's latest commit, updates `ocp.lock` and re-renders. Skills pinned to a tag or a full commit ID never move; to move one, change its ref in the source and run `ocp apply`, which locks the new ref. `ocp upgrade skill <name>` upgrades one skill and `--preview` shows the changes without writing anything. If re-rendering fails, for example because of drift, `ocp.lock` is put back as it was. Run `ocp sync` afterwards to commit the new lock and share it.

See [multi-harness support](docs/multi-harness.md) for how each harness is configured.

## License

Copyright © 2026 Nando Rossi

Released under the [GNU Affero General Public License v3.0](LICENSE). In short: you may use, study, and modify OCP, but if you run a modified version as a network service you must publish your source.
