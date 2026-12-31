# OCP Agent Instructions

## Commands

```bash
make build          # go build -o ocp ./cmd/ocp
make install        # builds + copies to ~/.local/bin/ocp
make uninstall      # removes installed binary
make clean          # removes local build artifacts
go test ./...       # all tests; no special setup
```

No CI, no linter — `go vet ./...` is sufficient before shipping changes.

## CLI output design: live preview

Whenever a task changes how OCP prints (colors, effects, layout, tables, trees, new command output, `internal/color`), **first tell the user to start the live preview in a spare terminal**, then iterate on it with them:

```bash
make preview                         # or: tools/preview/watch.sh [scenario ...]
```

It re-renders on every file save, so they never re-run a command, like a browser preview. Tune styles in `tools/preview/theme.go`, layout in `render.go`, and fixtures in `data.go`; remind the user the preview is running whenever you edit those files. Only once the look is agreed, promote it into `internal/color` and `internal/cli` (steps in `tools/preview/README.md`). The preview is its own Go module and is excluded from `go test ./...`.

## Architecture

Single Go binary (`github.com/nando/ocp`). One entry point:

```
cmd/ocp/main.go → internal/cli.Runner.Run(os.Args[1:])
```

Packages (all `internal/`):

| Package | Responsibility |
|---------|----------------|
| `cli`   | CLI command dispatch, interactive prompts, TTY UX |
| `config`| YAML parse of `ocp.yaml`, machine overlays & merge |
| `ocp`   | State management, rendering for each harness, drift detection, OpenCode activation |
| `repository` | Git sync (commit/fetch/merge/push) against upstream |
| `skills` | Lockfile (`ocp.lock`) management and Git-backed skill checkout/cache |
| `importer` | Best-effort import from OpenCode and OPM configurations |
| `color` | Semantic terminal coloring wrapper |

CLI uses stdlib `flag` — not cobra/spf13. Command surface is flat: `setup, sync, apply, status, show, history, undo, auto, panel, adopt, import, upgrade, reset, secret, version`.

## Conventions

- **Inject for testability.** `Runner` fields `In`, `Out`, `Err`, `Paths`, `Getwd` default to real implementations but are swappable. Write tests by injecting fake values and using `t.TempDir()`. See `cli_test.go:testPaths()` and `runner()` helpers.
- **Tests use `bytes.Buffer`** for stdout/stderr assertions, never real TTY I/O (except when the TTY check itself is being tested).
- **Strict YAML keys.** `config.mapping()` rejects unknown keys at any level. If adding schema fields, register them in every `mapping()` call that accepts them (see `parseDocument` and the machine, agent and skill mappings).
- **One setup, no profiles.** `Document.Resolve(machine)` merges the shared setup with one machine overlay. A new composition field needs updates in `mergeComposition` and the clone helpers, and in `explain.go`. Releases keep the setup in a folder named `default` (`setupDir`) so installations made with profiles move over in place.
- **`only:` limits.** Limits live in `composition.only`, keyed by entry identity (`internal/config/only.go`); MCP servers and providers carry theirs in the native config map. `by_machine` in it replaces both lists on the machines it names. `Resolve(machine)` applies machine limits and `Setup.For(harness)` applies harness limits and strips them. Always call `For` before rendering a harness. Use `Document.Shared()` to see every entry.
- **Native harnesses.** Where each harness keeps its files, and how deep OCP owns its settings, is in the table in `internal/ocp/native_harness.go`; the list of names is `config.Harnesses`. A new harness needs an entry in both, a model prefix in `config/harness.go`, and an MCP renderer.
- **Git isolation.** All git commands set `GIT_TERMINAL_PROMPT=0`, `GIT_CONFIG_NOSYSTEM=1`, `GIT_CONFIG_GLOBAL=/dev/null`. Never assume system/user git config exists during sync or skill checkout.
- **Atomic writes everywhere.** All state files use temp-file-then-rename (`atomicFile`, `writeLock`). Generated setups render into a temp dir, then rename to an immutable timestamped release and update a symlink atomically via temp-symlink-rename.
- **File permissions.** Private data gets `0o600` (state, lock, generated content). Directories get `0o700`.
- **Advisory lock.** `syscalls.Flock` on `~/.config/.opencode.ocp.lock` prevents concurrent OCP operations. Every command that modifies state calls `AcquireLock`.
- **Panel.** `internal/cli/panel.go` serves `internal/cli/web/` (plain HTML, CSS and JS, embedded; no build step). `web/limits.js` turns the switches into `only:` and back (checked by `testdata/limits_check.js`). It changes `ocp.yaml` only through `config.SetOnly` and `config.Remove` (`internal/config/edit.go`), which must leave every other byte alone. Keep `guard` in front of every route, and never let it read or write a file that `editable` does not list.
- **Unattended runs.** `ocp auto run` must never prompt, leave conflict markers in the source, or repeat a message. Anything it can hit belongs in `autoRun` with a test in `auto_test.go`. How a sync or apply went is recorded in `activity.json`.
- **Drift tracking.** Each rendered setup contains `.ocp-manifest.json` with SHA-256 hashes. `ocp.Render()` compares current files against the manifest before applying.
- **Source safety.** Path walking validates no symlinks escape the source tree (`sourcePathSafe`, `within`). Skill sources cannot reference outside the canonical directory.
- **XDG paths.** Default locations derive from `HOME` + `XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`XDG_STATE_HOME`. Override via env vars or by constructing custom `ocp.Paths` in tests.
- **`upgrade` only moves Git skills that follow a branch.** Skills with no `@ref` or a branch ref advance; tag and full-commit refs are pinned. It re-renders, and restores `ocp.lock` if rendering fails. Plugins are out of scope (PRD §15).
