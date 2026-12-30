# Multi-harness support

OCP installs native configuration for OpenCode, Claude Code, Codex, Grok and Antigravity. Launch each application normally. There is no launcher.

## Destinations

An existing source without `harnesses` continues to manage OpenCode only. To enable more destinations, add this root setting in `ocp.yaml`:

```yaml
version: 1
harnesses: [opencode, claude, codex, grok, antigravity]
```

The list must be non-empty and contain unique known names. A machine with other harnesses gets its own list under `machines.<name>.harnesses`, which replaces this one there. Repeat `--harness` on `apply` to override the list for that invocation, including a destination not normally enabled:

```sh
ocp apply --harness claude --harness codex
```

## One modular source

`ocp.yaml` holds the setup, next to instruction files, reusable `agents/` and local `skills/`. The overlay for this machine is merged in before OCP renders each harness.

```yaml
config:
  model: openai/your-model
agents:
  reviewer:
    file: agents/reviewer.md
    model: openai/your-review-model
skills: [code-review]
```

The same agent instruction body and portable skills are reused. Native agents require a non-empty description, normally supplied in the source Markdown frontmatter:

```markdown
---
description: Review changes for correctness and regressions.
mode: subagent
---
Read the changed code and report actionable findings.
```

## Models

Scalar assignments retain their OpenCode meaning, including custom provider IDs. For other harnesses, OCP translates known provider prefixes only: `openai/<id>` to Codex's `<id>`, `anthropic/<id>` to Claude's `<id>`, and `xai/<id>` to Grok's `<id>`. A model from another provider is left out with a warning, and that harness keeps the model it already has; there is no model substitution. The rest of the setup still applies. Recognizable native scalar names are accepted for their own harness.

For exceptions, replace a scalar with a mapping:

```yaml
config:
  model:
    opencode: openrouter/your-model
    claude: opus
    codex: your-model
agents:
  reviewer:
    model:
      opencode: openai/your-review-model
      claude: sonnet
      codex: your-review-model
```

Mappings also work in `agents.<name>.config.model`, native `config.agent.<name>.model`, and agent-file frontmatter. A mapping without an entry for a harness leaves that harness's own model alone, so `model: {opencode: ...}` sets a model for OpenCode only. A machine overlay merges mappings per harness; scalar/map changes replace the previous value. An agent assignment overrides its source-frontmatter model rather than filling missing entries from that source.

Antigravity keeps the main model chosen in the app: OCP has no file to set it in. Its agents accept only `inherit`, `flash` and `pro`, so give them one through a mapping: `model: {antigravity: pro}`.

Model compatibility covers representation, not account access, model availability, or equivalent capabilities. Native user/project/managed configuration precedence still applies.

## Limiting entries to a harness

Every entry reaches every enabled harness that can represent it. `only: {harness: claude}` on an instruction file, skill, agent or MCP server limits it to the harnesses named. A limited entry causes no "skipped" warning in the others. See [Limiting one entry](../README.md#limiting-one-entry).

## Applying

- `ocp apply` installs the setup into every enabled harness, or only those named with `--harness`.
- A harness that cannot take the setup at all stops the command before anything is written when you named it with `--harness`. Otherwise it is skipped with a message, and its files stay as they were. If every harness is skipped, the command fails.
- Something a harness cannot represent, such as another provider's model or a skill with unsupported frontmatter, is left out with a warning. It never stops the rest of the setup. Invalid or unsafe source content still does.
- `ocp status` shows which harnesses the setup is installed in. `ocp sync` applies to the configured harnesses.
- A harness that an older OCP installed a profile into moves over to the setup on the next apply.

## What carries over

Supported shared content includes instruction files, host instructions, portable skills, MCP servers, and agent bodies/descriptions/models. The agent adapter accepts `name`, `description`, `model`, `prompt` for config-only agents, and `mode: subagent` or `all`. An agent with any other option is skipped whole with a warning, not installed in a weaker form. The same goes for a skill whose `SKILL.md` frontmatter Codex does not support, such as `disable-model-invocation`. Antigravity skips a skill with that setting too, because it would ignore it.

From `config:`, the native adapters translate `model`, Codex's `model_reasoning_effort` and `mcp`. Settings that only shape OpenCode itself are omitted with a warning: `provider`, `providers`, `plugin`, `plugins`, `$schema`, `compaction`, `theme`, `autoupdate`, `share`, `keybinds`, `tui`, `formatter`, `lsp`, `small_model`, `username`, `layout`, `snapshot` and `watcher`. Anything else, such as `permission`, `tools`, `hooks` or `experimental`, is omitted with a warning too: each harness keeps its own permissions and hooks, so set those in the harness itself.

## MCP servers

OCP reads MCP servers from `config.mcp`, in either OpenCode shape (`mcp.servers.<name>` or the older `mcp.<name>`), after the machine overlay is merged. Disabled servers are left out.

- **Codex:** each server becomes an `[mcp_servers.<name>]` table in `~/.codex/config.toml`.
- **Grok:** each server becomes an `[mcp_servers.<name>]` table in `~/.grok/config.toml`.
- **Antigravity:** each server becomes an entry of `mcpServers` in `~/.gemini/config/mcp_config.json`, which the app, the CLI and the IDE share.
- **Claude Code:** each server is added with `claude mcp add-json -s user` and removed with `claude mcp remove -s user`. OCP never writes `~/.claude.json` itself, because Claude keeps account state there and rewrites it constantly; it only reads the file to confirm each change. The `claude` command must be on PATH, otherwise the setup is unavailable for Claude Code. Each add or remove is journaled, and an interrupted apply resumes with `ocp apply --recover --harness claude`.

Secrets are never written into native files:

| OpenCode value | Claude Code and Grok | Codex | Antigravity |
|---|---|---|---|
| `{env:NAME}` in an environment value | `${NAME}` (the harness expands it) | `env_vars = ["NAME"]` when the name matches; otherwise through `ocp secret exec` | through `ocp secret exec` |
| `{file:path}` in an environment value | the server runs through `ocp secret exec`, which reads the file when the server starts | same | same |
| `{env:NAME}` in a header | `${NAME}` | `env_http_headers`, or `bearer_token_env_var` for `Authorization: Bearer {env:NAME}` | server skipped with a warning |
| `{file:path}` in a header | a header command runs `ocp secret headers` on connecting (`headersHelper`, `headers_helper`) | same (`http_headers_helper`) | server skipped with a warning |
| `{env:NAME}` in a url | `${NAME}` | server skipped with a warning | server skipped with a warning |
| `{file:path}` in the command or url | server skipped with a warning | same | same |

Antigravity documents no way to read a header when it connects, and OCP does not write secrets down, so such a server needs its own sign-in or `only: {harness: [...]}` naming the others.

`ocp secret exec` is called by its absolute path, so keep `ocp` installed where it is; reinstalling it elsewhere means running `ocp apply` again. Relative `{file:}` paths are made absolute against the OCP source; `~/` is expanded when the secret is read.

An MCP entry you wrote yourself is never replaced. If it is identical to what OCP would write, OCP adopts it and leaves it in place on reset; otherwise `apply` stops and names it.

## Providers and other native settings

Model providers work differently in each harness: Claude Code talks to an Anthropic-compatible endpoint, Codex to an OpenAI Responses endpoint, OpenCode to almost anything. So OCP does not translate `config.provider`. Each harness gets its own block, in its own format, at the root or in a `machines.<name>` overlay. Blocks merge like `config:`, later layers winning.

```yaml
config:
  model:
    opencode: zai/glm-5.1
    claude: glm-5.1
    codex: gpt-5.5
claude:
  env:
    ANTHROPIC_BASE_URL: https://api.z.ai/api/anthropic
  apiKeyHelper: "{ocp} secret print '{file:~/.config/zai/key}'"
codex:
  model_provider: myproxy
  model_providers:
    myproxy:
      name: My Responses proxy
      base_url: http://127.0.0.1:4000/v1
      env_key: MYPROXY_KEY
```

- **`claude:`** accepts `env`, `apiKeyHelper` and `model`; they go to `~/.claude/settings.json`. `env` variables are owned one by one, so variables you set yourself stay.
- **`codex:`** accepts `model`, `model_provider`, `model_providers` and `model_reasoning_effort`; they go to `~/.codex/config.toml`. Codex only speaks the Responses API (`wire_api = "responses"`), which many GLM, Kimi and DeepSeek endpoints do not offer; put a proxy that does in front of them. The built-in `openai`, `ollama` and `lmstudio` providers cannot be redefined.
- **Secrets:** `{env:}` and `{file:}` are rejected inside these blocks, because the value would be written as is. For Claude Code use `apiKeyHelper` with `{ocp} secret print '<template>'`; `{ocp}` becomes the quoted path of the `ocp` binary. For Codex use `env_key`.
- **Collisions:** a key set both in a block and through `config:` (for example `model`) is an error. Set it in one place.
- `null` is not accepted anywhere in a block.

Every machine that syncs a source using `claude:` or `codex:` blocks needs an `ocp` build that understands them; older builds reject the unknown keys. Upgrade OCP on all machines first.

Skills need standard `name` and `description` frontmatter for native installation. Codex rejects unsupported skill extensions rather than ignoring invocation controls or execution semantics. Skill prose can still refer to harness-specific tools; OCP does not rewrite it.

Claude, Grok and Antigravity agents are emitted as Markdown under `~/.claude/agents/`, `~/.grok/agents/` and `~/.gemini/config/agents/`; Codex agents are standalone TOML under `~/.codex/agents/`, following the current native format. This implementation does not provide a legacy Codex role-registration format. Use current CLI releases supporting standalone agents.

## Files and safety

Claude output uses `~/.claude/settings.json`, a bounded block in `~/.claude/CLAUDE.md`, agent files, and selected entries under `~/.claude/skills/`.

Codex output uses `~/.codex/config.toml`, a bounded block in `~/.codex/AGENTS.md`, standalone agent files, and selected entries under `~/.agents/skills/`. A non-empty global `AGENTS.override.md` is rejected when it would hide OCP instructions.

Grok output uses `~/.grok/config.toml`, a bounded block in `~/.grok/AGENTS.md`, `~/.grok/agents/` and `~/.grok/skills/`. Grok also reads Claude Code's instructions and MCP servers by itself. They already come from the OCP source, so OCP sets `agents = false` and `mcps = false` under `[compat.claude]` to stop them loading twice.

Antigravity output uses `~/.gemini/config/mcp_config.json`, a bounded block in `~/.gemini/AGENTS.md`, `~/.gemini/config/agents/` and `~/.gemini/config/skills/`.

**Shared skill folders.** Grok reads `~/.claude/skills` and `~/.agents/skills`, and Antigravity reads `~/.agents/skills`, besides their own. A skill limited to Claude Code or Codex with `only:` is therefore still visible there. The harness's own copy wins when a name appears twice.

OCP preserves unrelated settings and guide text. TOML edits (Codex, Grok) preserve unrelated comments and formatting; JSON (Claude Code, Antigravity) may be reformatted. Existing values of owned settings are recorded for reset. Unmanaged generated-file collisions, edited owned content, and destination symlinks are refused; `ocp apply --preview` lists every such conflict in every harness at once. Credentials, runtime state, history, and entire native home directories are not taken over. Custom `CLAUDE_CONFIG_DIR`, `CODEX_HOME` and `GROK_HOME` environments are currently refused rather than installing into the wrong location.

Each native target has separate ownership records, stored as version 4. An older OCP refuses them rather than forgetting what it owns. OpenCode activation in multi-harness mode is pinned to an immutable release, so updates of another target cannot change a skipped OpenCode setup.

```sh
ocp apply --preview
ocp reset --harness claude --preview
ocp reset --harness claude
```

Preview performs no native configuration/state publication. Git-backed skills must already be locked and cached; run `ocp apply` first if needed.

Native updates are individually atomic file replacements, not one transaction across applications. OCP preflights selected targets and journals each update. On an interrupted update, resume explicitly:

```sh
ocp apply --recover --harness claude
```

Recovery refuses files changed since the interrupted operation. Earlier targets may already have been updated if a later filesystem operation fails. `--force` applies to legacy OpenCode drift behavior only; it does not override native ownership conflicts. `ocp reset` detaches all installed destinations; a scoped reset preserves the other destinations and the canonical source.
