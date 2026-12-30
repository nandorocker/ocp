package ocp

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/nando/ocp/internal/config"
)

// mcpServer is an MCP server read from OpenCode configuration, in either the
// current `mcp.servers.<name>` shape or the legacy `mcp.<name>` shape.
type mcpServer struct {
	Name    string
	Local   bool
	Command []string
	Env     map[string]string
	URL     string
	Headers map[string]string
}

// substitution matches OpenCode's {env:NAME} and {file:path} placeholders.
var substitution = regexp.MustCompile(`\{(env|file):[^}]*\}`)

func hasSubstitution(s string) bool { return substitution.MatchString(s) }

// openCodeMCPServers returns enabled servers sorted by name. Settings that are
// not servers (such as mcp.timeout) are ignored; malformed servers are errors.
func openCodeMCPServers(config map[string]any) ([]mcpServer, error) {
	raw, ok := config["mcp"]
	if !ok {
		return nil, nil
	}
	root, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("config.mcp must be an object")
	}
	// mcp.servers.<name> is the current shape; mcp.<name> with a type is the
	// legacy one. A legacy server literally named "servers" has a type.
	entries := map[string]any{}
	if servers, ok := root["servers"].(map[string]any); ok {
		if _, legacy := servers["type"]; !legacy {
			for server, spec := range servers {
				entries[server] = spec
			}
		}
	}
	for name, value := range root {
		spec, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if _, typed := spec["type"]; !typed {
			continue
		}
		if _, dup := entries[name]; dup && name != "servers" {
			return nil, fmt.Errorf("mcp server %q is defined both as mcp.%s and mcp.servers.%s; keep one", name, name, name)
		}
		entries[name] = spec
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []mcpServer
	for _, name := range names {
		spec, ok := entries[name].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("mcp server %q must be an object", name)
		}
		if enabled, ok := spec["enabled"].(bool); ok && !enabled {
			continue
		}
		s := mcpServer{Name: name}
		switch spec["type"] {
		case "local":
			s.Local = true
			cmd, err := stringList(spec["command"])
			if err != nil || len(cmd) == 0 {
				return nil, fmt.Errorf("mcp server %q: command must be a non-empty list of strings", name)
			}
			s.Command = cmd
			env := spec["environment"]
			if env == nil {
				env = spec["env"]
			}
			if s.Env, err = stringMap(env); err != nil {
				return nil, fmt.Errorf("mcp server %q environment: %w", name, err)
			}
		case "remote":
			url, ok := spec["url"].(string)
			if !ok || url == "" {
				return nil, fmt.Errorf("mcp server %q: url must be a non-empty string", name)
			}
			s.URL = url
			var err error
			if s.Headers, err = stringMap(spec["headers"]); err != nil {
				return nil, fmt.Errorf("mcp server %q headers: %w", name, err)
			}
		default:
			return nil, fmt.Errorf("mcp server %q: type must be local or remote", name)
		}
		out = append(out, s)
	}
	return out, nil
}

func stringList(v any) ([]string, error) {
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("must be a list")
	}
	out := make([]string, len(items))
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("must contain only strings")
		}
		out[i] = s
	}
	return out, nil
}

func stringMap(v any) (map[string]string, error) {
	if v == nil {
		return nil, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("must be an object of strings")
	}
	out := make(map[string]string, len(m))
	for k, value := range m {
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%s must be a string", k)
		}
		out[k] = s
	}
	return out, nil
}

// secretArgs encodes NAME=template pairs for the runtime `ocp secret` helper.
func secretArgs(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out
}

// shellQuote quotes one word for /bin/sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// exactEnv reports NAME when s is exactly {env:NAME}.
func exactEnv(s string) (string, bool) {
	name, ok := strings.CutPrefix(s, "{env:")
	if !ok {
		return "", false
	}
	name, ok = strings.CutSuffix(name, "}")
	return name, ok && name != "" && !strings.ContainsAny(name, "{}")
}

// envNames lists the variables a template reads.
func envNames(template string) []string {
	var out []string
	for _, m := range substitution.FindAllString(template, -1) {
		if name, ok := exactEnv(m); ok {
			out = append(out, name)
		}
	}
	return out
}

// absoluteFiles rewrites relative {file:path} placeholders against the OCP
// source, because a harness runs the helper from the project directory.
// `~/` stays for the helper to expand.
func absoluteFiles(template, source string) string {
	return substitution.ReplaceAllStringFunc(template, func(m string) string {
		path, ok := strings.CutPrefix(strings.TrimSuffix(m, "}"), "{file:")
		if !ok || strings.HasPrefix(path, "~/") || filepath.IsAbs(path) {
			return m
		}
		return "{file:" + filepath.Join(source, path) + "}"
	})
}

// codexMCPServer renders one server for Codex. Environment references use
// Codex's own forwarding (env_vars, env_http_headers, bearer_token_env_var),
// so no secret is written. Values read from files go through the runtime
// `ocp secret exec` wrapper. A server Codex cannot express returns a warning
// and no table.
func codexMCPServer(s mcpServer, source string) (map[string]any, string, error) {
	out := map[string]any{}
	if s.Local {
		for _, word := range s.Command {
			if hasSubstitution(word) {
				return nil, fmt.Sprintf("MCP server %q skipped: {env:} and {file:} in its command are not supported", s.Name), nil
			}
		}
		literal := map[string]any{}
		secret := map[string]string{}
		var forward []string
		for _, k := range sortedKeys(s.Env) {
			v := s.Env[k]
			if hasSubstitution(v) && strings.ContainsAny(v, "\n\x00") {
				return nil, "", fmt.Errorf("mcp server %q environment %s: a template read at run time must not contain newlines", s.Name, k)
			}
			switch name, exact := exactEnv(v); {
			case !hasSubstitution(v):
				literal[k] = v
			case exact && name == k:
				forward = append(forward, name)
			default:
				secret[k] = absoluteFiles(v, source)
				forward = append(forward, envNames(v)...)
			}
		}
		command, args := s.Command[0], s.Command[1:]
		if len(secret) > 0 {
			helper, err := ocpExecutable()
			if err != nil {
				return nil, fmt.Sprintf("MCP server %q skipped: %v", s.Name, err), nil
			}
			wrapped := append([]string{"secret", "exec"}, secretArgs(secret)...)
			wrapped = append(append(wrapped, "--"), s.Command...)
			command, args = helper, wrapped
		}
		out["command"] = command
		if len(args) > 0 {
			list := make([]any, len(args))
			for i, a := range args {
				list[i] = a
			}
			out["args"] = list
		}
		if len(literal) > 0 {
			out["env"] = literal
		}
		if len(forward) > 0 {
			slices.Sort(forward)
			forward = slices.Compact(forward)
			list := make([]any, len(forward))
			for i, n := range forward {
				list[i] = n
			}
			out["env_vars"] = list
		}
		return out, "", nil
	}
	if hasSubstitution(s.URL) {
		return nil, fmt.Sprintf("MCP server %q skipped: {env:} and {file:} in its url are not supported", s.Name), nil
	}
	out["url"] = s.URL
	static := map[string]any{}
	fromEnv := map[string]any{}
	secret := map[string]string{}
	for _, h := range sortedKeys(s.Headers) {
		v := s.Headers[h]
		if !hasSubstitution(v) {
			static[h] = v
			continue
		}
		if name, ok := exactEnv(v); ok {
			fromEnv[h] = name
			continue
		}
		if rest, ok := strings.CutPrefix(v, "Bearer "); ok && strings.EqualFold(h, "Authorization") {
			if name, ok := exactEnv(rest); ok {
				out["bearer_token_env_var"] = name
				continue
			}
		}
		secret[h] = absoluteFiles(v, source)
	}
	if len(secret) > 0 {
		helper, warning, err := secretHeaders(s.Name, secret)
		if helper == "" {
			return nil, warning, err
		}
		out["http_headers_helper"] = helper
	}
	if len(static) > 0 {
		out["http_headers"] = static
	}
	if len(fromEnv) > 0 {
		out["env_http_headers"] = fromEnv
	}
	return out, "", nil
}

// ocpExecutable is the absolute path harness helpers use to call back into
// OCP. It refuses a temporary build, which would vanish after `go run`.
var ocpExecutable = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if onPath, err := exec.LookPath("ocp"); err == nil {
		if a, e1 := os.Stat(onPath); e1 == nil {
			if b, e2 := os.Stat(exe); e2 == nil && os.SameFile(a, b) {
				if abs, err := filepath.Abs(onPath); err == nil {
					return abs, nil
				}
			}
		}
	}
	if strings.Contains(exe, string(filepath.Separator)+"go-build") || strings.HasPrefix(exe, os.TempDir()+string(filepath.Separator)) {
		return "", fmt.Errorf("ocp is running from a temporary build (%s); install it so harnesses can call it", exe)
	}
	return exe, nil
}

// mergeHarnessBlock adds the setup's claude: or codex: block to the
// rendered settings. A key OCP already derived from config: is a collision.
func mergeHarnessBlock(settings map[string]any, harness string, p config.Setup) error {
	var block map[string]any
	switch harness {
	case "claude":
		block = p.Claude
	case "codex":
		block = p.Codex
	}
	for _, key := range sortedKeys(block) {
		value := cloneMap(map[string]any{key: block[key]})[key]
		if _, exists := settings[key]; exists {
			return fmt.Errorf("%s.%s conflicts with the value OCP derives from config.%s; set it in one place", harness, key, key)
		}
		if key == "apiKeyHelper" {
			text := value.(string)
			if strings.Contains(text, "{ocp}") {
				helper, err := ocpExecutable()
				if err != nil {
					return fmt.Errorf("claude.apiKeyHelper: %w", err)
				}
				text = strings.ReplaceAll(text, "{ocp}", shellQuote(helper))
			}
			value = text
		}
		settings[key] = value
	}
	return nil
}

// claudeTemplate turns OpenCode {env:NAME} placeholders into the ${NAME}
// expansion Claude Code performs for MCP servers. It reports whether the
// value also reads a file, which Claude cannot do itself.
func claudeTemplate(v string) (string, bool) {
	readsFile := false
	out := substitution.ReplaceAllStringFunc(v, func(m string) string {
		if name, ok := exactEnv(m); ok {
			return "${" + name + "}"
		}
		readsFile = true
		return m
	})
	return out, readsFile
}

// claudeMCPServer renders one server in the form Claude Code stores. Values
// read from environment variables use Claude's ${NAME} expansion; values
// read from files go through `ocp secret exec` (environment) or a
// headersHelper running `ocp secret headers` (headers). No secret is written.
func claudeMCPServer(s mcpServer, source string) (map[string]any, string, error) {
	if !claudeServerName.MatchString(s.Name) {
		return nil, fmt.Sprintf("MCP server %q skipped: Claude Code server names use letters, digits, - and _ and must not start with -", s.Name), nil
	}
	if s.Local {
		command := make([]any, 0, len(s.Command))
		for _, word := range s.Command {
			text, readsFile := claudeTemplate(word)
			if readsFile {
				return nil, fmt.Sprintf("MCP server %q skipped: {file:} in its command is not supported", s.Name), nil
			}
			command = append(command, text)
		}
		env := map[string]any{}
		secret := map[string]string{}
		for _, k := range sortedKeys(s.Env) {
			v := s.Env[k]
			text, readsFile := claudeTemplate(v)
			if !readsFile {
				env[k] = text
				continue
			}
			if strings.ContainsAny(v, "\n\x00") {
				return nil, "", fmt.Errorf("mcp server %q environment %s: a template read at run time must not contain newlines", s.Name, k)
			}
			secret[k] = absoluteFiles(v, source)
		}
		if len(secret) > 0 {
			helper, err := ocpExecutable()
			if err != nil {
				return nil, fmt.Sprintf("MCP server %q skipped: %v", s.Name, err), nil
			}
			wrapped := []any{helper, "secret", "exec"}
			for _, pair := range secretArgs(secret) {
				wrapped = append(wrapped, pair)
			}
			// Claude expands ${NAME} in these words before the helper runs.
			command = append(append(wrapped, "--"), command...)
		}
		out := map[string]any{"type": "stdio", "command": command[0], "args": command[1:]}
		if len(env) > 0 {
			out["env"] = env
		}
		return out, "", nil
	}
	url, readsFile := claudeTemplate(s.URL)
	if readsFile {
		return nil, fmt.Sprintf("MCP server %q skipped: {file:} in its url is not supported", s.Name), nil
	}
	out := map[string]any{"type": "http", "url": url}
	headers := map[string]any{}
	secret := map[string]string{}
	for _, h := range sortedKeys(s.Headers) {
		text, readsFile := claudeTemplate(s.Headers[h])
		if !readsFile {
			headers[h] = text
			continue
		}
		if strings.ContainsAny(s.Headers[h], "\n\x00") {
			return nil, "", fmt.Errorf("mcp server %q header %s: a template read at run time must not contain newlines", s.Name, h)
		}
		secret[h] = absoluteFiles(s.Headers[h], source)
	}
	if len(headers) > 0 {
		out["headers"] = headers
	}
	if len(secret) > 0 {
		helper, warning, err := secretHeaders(s.Name, secret)
		if helper == "" {
			return nil, warning, err
		}
		out["headersHelper"] = helper
	}
	return out, "", nil
}

// secretHeaders is the shell command that prints headers holding secrets when a
// harness connects. It returns a warning instead when ocp cannot be called back.
func secretHeaders(server string, headers map[string]string) (command, warning string, err error) {
	for _, h := range sortedKeys(headers) {
		if strings.ContainsAny(headers[h], "\n\x00") {
			return "", "", fmt.Errorf("mcp server %q header %s: a template read at run time must not contain newlines", server, h)
		}
	}
	helper, err := ocpExecutable()
	if err != nil {
		return "", fmt.Sprintf("MCP server %q skipped: %v", server, err), nil
	}
	words := []string{shellQuote(helper), "secret", "headers"}
	for _, pair := range secretArgs(headers) {
		words = append(words, shellQuote(pair))
	}
	return strings.Join(words, " "), "", nil
}

// grokMCPServer renders one server for Grok, which expands ${NAME} and runs a
// header command exactly as Claude Code does.
func grokMCPServer(s mcpServer, source string) (map[string]any, string, error) {
	if !grokServerName.MatchString(s.Name) || strings.Contains(s.Name, "__") || strings.HasSuffix(s.Name, "_") {
		return nil, fmt.Sprintf("MCP server %q skipped: Grok server names start with a letter or _, use letters, digits, - and single _, and do not end with _", s.Name), nil
	}
	out, warning, err := claudeMCPServer(s, source)
	if out == nil {
		return nil, warning, err
	}
	delete(out, "type")
	if helper, ok := out["headersHelper"]; ok {
		delete(out, "headersHelper")
		out["headers_helper"] = helper
	}
	return out, "", nil
}

var grokServerName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// antigravityMCPServer renders one server for Antigravity. It neither expands
// variables nor runs a header command as far as its documentation says, so a
// local server reads its secrets through `ocp secret exec`, and a remote server
// that needs one is left out rather than writing the secret down.
func antigravityMCPServer(s mcpServer, source string) (map[string]any, string, error) {
	if !s.Local {
		if hasSubstitution(s.URL) {
			return nil, fmt.Sprintf("MCP server %q skipped: Antigravity cannot read a secret in its url when it connects", s.Name), nil
		}
		headers := map[string]any{}
		for _, h := range sortedKeys(s.Headers) {
			if hasSubstitution(s.Headers[h]) {
				return nil, fmt.Sprintf("MCP server %q skipped: Antigravity cannot read header %s from a file or variable when it connects, and OCP does not write secrets down", s.Name, h), nil
			}
			headers[h] = s.Headers[h]
		}
		out := map[string]any{"serverUrl": s.URL}
		if len(headers) > 0 {
			out["headers"] = headers
		}
		return out, "", nil
	}
	for _, word := range s.Command {
		if hasSubstitution(word) {
			return nil, fmt.Sprintf("MCP server %q skipped: {env:} and {file:} in its command are not supported", s.Name), nil
		}
	}
	env, secret := map[string]any{}, map[string]string{}
	for _, k := range sortedKeys(s.Env) {
		v := s.Env[k]
		if !hasSubstitution(v) {
			env[k] = v
			continue
		}
		if strings.ContainsAny(v, "\n\x00") {
			return nil, "", fmt.Errorf("mcp server %q environment %s: a template read at run time must not contain newlines", s.Name, k)
		}
		secret[k] = absoluteFiles(v, source)
	}
	command := s.Command
	if len(secret) > 0 {
		helper, err := ocpExecutable()
		if err != nil {
			return nil, fmt.Sprintf("MCP server %q skipped: %v", s.Name, err), nil
		}
		command = append(append([]string{helper, "secret", "exec"}, secretArgs(secret)...), append([]string{"--"}, s.Command...)...)
	}
	args := make([]any, 0, len(command))
	for _, word := range command[1:] {
		args = append(args, word)
	}
	out := map[string]any{"command": command[0], "args": args}
	if len(env) > 0 {
		out["env"] = env
	}
	return out, "", nil
}

var claudeServerName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// claudeCommand finds the claude CLI, which OCP uses to add and remove MCP
// servers instead of writing ~/.claude.json while Claude may be using it.
var claudeCommand = func() (string, error) { return exec.LookPath("claude") }
