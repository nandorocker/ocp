package config

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Entry is one line of the setup as ocp.yaml declares it, for a user interface
// to list and change.
type Entry struct {
	// ID is the entry's position in the file. It holds for one version of
	// the text only.
	ID      string `json:"id"`
	Section string `json:"section"` // instructions, skills, mcp, agents, plugins
	Name    string `json:"name"`
	// Machine is the overlay that declares the entry, empty when shared.
	Machine string `json:"machine,omitempty"`
	Only    Only   `json:"only"`
}

// listKeys are the list sections and the key a limited entry holds its text in.
var listKeys = map[string]string{"instructions": "file", "skills": "skill", "plugins": "plugin"}

// Entries lists what the text declares, shared entries first.
func Entries(src []byte) ([]Entry, error) {
	if _, err := ParseText(src); err != nil {
		return nil, err
	}
	root, err := documentRoot(src)
	if err != nil {
		return nil, err
	}
	var out []Entry
	scan := func(node *yaml.Node, prefix []string, machine string) error {
		add := func(section, name string, value *yaml.Node, path ...string) error {
			var only Only
			if value != nil && value.Kind == yaml.MappingNode {
				if limit := child(value, "only"); limit != nil {
					if only, err = parseOnly(limit); err != nil {
						return err
					}
				}
			}
			id := strings.Join(append(slices.Clone(prefix), path...), "\x00")
			out = append(out, Entry{ID: id, Section: section, Name: name, Machine: machine, Only: only})
			return nil
		}
		list := func(section string) error {
			seq := child(node, section)
			if seq == nil {
				return nil
			}
			for i, item := range seq.Content {
				name := item.Value
				if item.Kind == yaml.MappingNode {
					if v := child(item, listKeys[section]); v != nil {
						name = v.Value
					} else if v := child(item, "git"); v != nil {
						name = v.Value
						if sub := child(item, "path"); sub != nil {
							name += "//" + sub.Value
						}
					}
				}
				if err := add(section, name, item, section, strconv.Itoa(i)); err != nil {
					return err
				}
			}
			return nil
		}
		for _, section := range []string{"instructions", "skills"} {
			if err := list(section); err != nil {
				return err
			}
		}
		if mcp := child(child(node, "config"), "mcp"); mcp != nil {
			servers, path := mcp, []string{"config", "mcp"}
			if inner := child(mcp, "servers"); inner != nil && child(inner, "type") == nil {
				servers, path = inner, append(path, "servers")
			}
			for i := 0; i+1 < len(servers.Content); i += 2 {
				name := servers.Content[i].Value
				if err := add("mcp", name, servers.Content[i+1], append(slices.Clone(path), name)...); err != nil {
					return err
				}
			}
		}
		if agents := child(node, "agents"); agents != nil {
			for i := 0; i+1 < len(agents.Content); i += 2 {
				name := agents.Content[i].Value
				if err := add("agents", name, agents.Content[i+1], "agents", name); err != nil {
					return err
				}
			}
		}
		return list("plugins")
	}
	if err := scan(root, nil, ""); err != nil {
		return nil, err
	}
	if machines := child(root, "machines"); machines != nil {
		for i := 0; i+1 < len(machines.Content); i += 2 {
			name := machines.Content[i].Value
			if err := scan(machines.Content[i+1], []string{"machines", name}, name); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// errByHand means the text is written in a way the editor does not handle.
var errByHand = errors.New("this entry is written in a form that has to be changed in the file itself")

// SetOnly changes one entry's limits and leaves every other byte alone. An
// empty limit removes it.
func SetOnly(src []byte, id string, only Only) ([]byte, error) {
	return edit(src, id, func(e *editor) error { return e.setOnly(only) }, func(parent any, key string, section string) any {
		value := treeGet(parent, key)
		m, isMap := value.(map[string]any)
		textKey, isList := listKeys[section]
		if !isMap {
			if only.isZero() || !isList {
				return parent
			}
			m = map[string]any{textKey: value}
		}
		delete(m, "only")
		if !only.isZero() {
			m["only"] = onlyValue(only)
		}
		if text, plain := m[textKey]; isList && plain && len(m) == 1 {
			return treeSet(parent, key, text)
		}
		return treeSet(parent, key, m)
	})
}

// Remove takes one entry out and leaves every other byte alone.
func Remove(src []byte, id string) ([]byte, error) {
	return edit(src, id, (*editor).remove, func(parent any, key string, _ string) any {
		if list, ok := parent.([]any); ok {
			i, _ := strconv.Atoi(key)
			return slices.Delete(slices.Clone(list), i, i+1)
		}
		delete(parent.(map[string]any), key)
		return parent
	})
}

// edit applies a text change and proves it: the result must parse to exactly
// the intended data, or the source is refused rather than damaged.
func edit(src []byte, id string, change func(*editor) error, want func(parent any, key, section string) any) ([]byte, error) {
	root, err := documentRoot(src)
	if err != nil {
		return nil, err
	}
	path := strings.Split(id, "\x00")
	e := &editor{src: string(src)}
	for i, step := range path {
		e.grandKey, e.parent = e.key, root
		e.key, e.node = nil, nil
		switch root.Kind {
		case yaml.SequenceNode:
			if n, err := strconv.Atoi(step); err == nil && n >= 0 && n < len(root.Content) {
				e.index, e.node = n, root.Content[n]
			}
		case yaml.MappingNode:
			for j := 0; j+1 < len(root.Content); j += 2 {
				if root.Content[j].Value == step {
					e.index, e.key, e.node = j, root.Content[j], root.Content[j+1]
				}
			}
		}
		if e.node == nil {
			return nil, errors.New("that entry is no longer in ocp.yaml")
		}
		if _, ok := listKeys[step]; ok && i == len(path)-2 {
			e.section = step
		}
		root = e.node
	}
	if err := change(e); err != nil {
		return nil, err
	}
	var expected, got any
	if err := yaml.Unmarshal(src, &expected); err != nil {
		return nil, err
	}
	expected = treeEdit(expected, path, func(parent any, key string) any { return want(parent, key, e.section) })
	if err := yaml.Unmarshal([]byte(e.src), &got); err != nil || !reflect.DeepEqual(expected, got) {
		return nil, errByHand
	}
	if _, err := ParseText([]byte(e.src)); err != nil {
		return nil, err
	}
	return []byte(e.src), nil
}

func treeGet(parent any, key string) any {
	if list, ok := parent.([]any); ok {
		i, _ := strconv.Atoi(key)
		return list[i]
	}
	return parent.(map[string]any)[key]
}

func treeSet(parent any, key string, value any) any {
	if list, ok := parent.([]any); ok {
		i, _ := strconv.Atoi(key)
		list[i] = value
	} else {
		parent.(map[string]any)[key] = value
	}
	return parent
}

func treeEdit(tree any, path []string, change func(parent any, key string) any) any {
	if len(path) == 1 {
		return change(tree, path[0])
	}
	return treeSet(tree, path[0], treeEdit(treeGet(tree, path[0]), path[1:], change))
}

func onlyValue(o Only) map[string]any {
	oneOrList := func(names []string) any {
		if len(names) == 1 {
			return names[0]
		}
		list := make([]any, len(names))
		for i, n := range names {
			list[i] = n
		}
		return list
	}
	out := map[string]any{}
	if len(o.Harness) > 0 {
		out["harness"] = oneOrList(o.Harness)
	}
	if len(o.Machine) > 0 {
		out["machine"] = oneOrList(o.Machine)
	}
	if len(o.ByMachine) > 0 {
		by := map[string]any{}
		for machine, names := range o.ByMachine {
			by[machine] = oneOrList(names)
		}
		out["by_machine"] = by
	}
	return out
}

func onlyText(o Only) string {
	node := new(yaml.Node)
	_ = node.Encode(onlyValue(o))
	var flow func(*yaml.Node)
	flow = func(n *yaml.Node) {
		if n.Kind != yaml.ScalarNode {
			n.Style = yaml.FlowStyle
		}
		for _, c := range n.Content {
			flow(c)
		}
	}
	flow(node)
	b, _ := yaml.Marshal(node)
	// The encoder folds long lines; a limit belongs on one.
	return strings.Join(strings.Fields(string(b)), " ")
}

func documentRoot(src []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, fmt.Errorf("parse ocp.yaml: %w", err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("OCP configuration must be a mapping")
	}
	return doc.Content[0], nil
}

func child(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

type editor struct {
	src               string
	section           string // list section of a list entry
	parent, node, key *yaml.Node
	grandKey          *yaml.Node // key that holds parent
	index             int
}

func flowStyle(n *yaml.Node) bool { return n.Style&yaml.FlowStyle != 0 }

func (e *editor) replace(from, to int, text string) { e.src = e.src[:from] + text + e.src[to:] }

// start is the byte offset of a node.
func (e *editor) start(n *yaml.Node) int {
	at := 0
	for line := 1; line < n.Line; line++ {
		at += strings.IndexByte(e.src[at:], '\n') + 1
	}
	for col := 1; col < n.Column; col++ {
		for _, r := range e.src[at:] {
			at += len(string(r))
			break
		}
	}
	return at
}

func (e *editor) lineStart(at int) int { return strings.LastIndexByte(e.src[:at], '\n') + 1 }
func (e *editor) lineEnd(at int) int {
	if i := strings.IndexByte(e.src[at:], '\n'); i >= 0 {
		return at + i
	}
	return len(e.src)
}

// end is the offset just past a node.
func (e *editor) end(n *yaml.Node) (int, error) {
	at := e.start(n)
	switch {
	case n.Kind == yaml.AliasNode || n.Anchor != "":
		return 0, errByHand
	case n.Kind == yaml.ScalarNode && n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		return skipQuoted(e.src, at)
	case n.Kind == yaml.ScalarNode:
		if n.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) != 0 || n.Value == "" || !strings.HasPrefix(e.src[at:], n.Value) {
			return 0, errByHand
		}
		return at + len(n.Value), nil
	case flowStyle(n):
		depth := 0
		for i := at; i < len(e.src); i++ {
			switch c := e.src[i]; {
			case c == '{' || c == '[':
				depth++
			case c == '}' || c == ']':
				if depth--; depth == 0 {
					return i + 1, nil
				}
			case (c == '"' || c == '\'') && strings.ContainsRune(" \t\n,:[{", rune(e.src[i-1])):
				end, err := skipQuoted(e.src, i)
				if err != nil {
					return 0, err
				}
				i = end - 1
			case c == '#' && strings.ContainsRune(" \t\n", rune(e.src[i-1])):
				i = e.lineEnd(i)
			}
		}
		return 0, errByHand
	}
	return e.blockEnd(at, n.Column-1), nil
}

// blockEnd is the end of the last line that belongs to a block starting at at,
// whose content is indented by at least indent.
func (e *editor) blockEnd(at, indent int) int {
	last := e.lineEnd(at)
	for next := last; next < len(e.src); {
		end := e.lineEnd(next + 1)
		line := e.src[next+1 : end]
		text := strings.TrimLeft(line, " ")
		if text != "" && len(line)-len(text) < indent {
			break
		}
		if text != "" && text[0] != '#' {
			last = end
		}
		next = end
	}
	return last
}

func skipQuoted(s string, at int) (int, error) {
	quote := s[at]
	for i := at + 1; i < len(s); i++ {
		switch {
		case quote == '"' && s[i] == '\\':
			i++
		case s[i] == quote && quote == '\'' && i+1 < len(s) && s[i+1] == quote:
			i++
		case s[i] == quote:
			return i + 1, nil
		}
	}
	return 0, errByHand
}

func (e *editor) setOnly(only Only) error {
	n := e.node
	from := e.start(n)
	textKey := listKeys[e.section]
	if n.Kind == yaml.ScalarNode {
		if textKey == "" {
			return errByHand
		}
		if only.isZero() {
			return nil
		}
		to, err := e.end(n)
		if err != nil {
			return err
		}
		raw := e.src[from:to]
		if n.Style == 0 && strings.ContainsAny(raw, ",[]{}") {
			raw = strconv.Quote(raw)
		}
		e.replace(from, to, "{"+textKey+": "+raw+", only: "+onlyText(only)+"}")
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return errByHand
	}
	at := -1
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == "only" {
			at = i
		}
	}
	if at < 0 {
		if only.isZero() {
			return nil
		}
		return e.addOnly(only)
	}
	key, value := n.Content[at], n.Content[at+1]
	valueEnd, err := e.end(value)
	if err != nil {
		return err
	}
	if !only.isZero() {
		keyEnd, err := e.end(key)
		if err != nil {
			return err
		}
		e.replace(keyEnd, valueEnd, ": "+onlyText(only))
		return nil
	}
	// A list entry with nothing but its text left goes back to plain text.
	if text := child(n, textKey); textKey != "" && text != nil && len(n.Content) == 4 {
		textEnd, err := e.end(text)
		if err != nil {
			return err
		}
		to, err := e.end(n)
		if err != nil {
			return err
		}
		e.replace(from, to, e.src[e.start(text):textEnd])
		return nil
	}
	return e.cutPair(n, at, valueEnd)
}

// cutPair removes one key and value from a mapping that keeps others.
func (e *editor) cutPair(n *yaml.Node, at, valueEnd int) error {
	start := e.start(n.Content[at])
	if at+2 < len(n.Content) {
		e.replace(start, e.start(n.Content[at+2]), "")
		return nil
	}
	if at == 0 {
		return errByHand
	}
	if flowStyle(n) {
		before, err := e.end(n.Content[at-1])
		if err != nil {
			return err
		}
		e.replace(before, valueEnd, "")
		return nil
	}
	e.replace(e.lineStart(start)-1, valueEnd, "")
	return nil
}

func (e *editor) addOnly(only Only) error {
	n := e.node
	text := "only: " + onlyText(only)
	if flowStyle(n) {
		end, err := e.end(n)
		if err != nil {
			return err
		}
		at := end - 1
		if len(n.Content) > 0 {
			if at, err = e.end(n.Content[len(n.Content)-1]); err != nil {
				return err
			}
			text = ", " + text
		}
		e.replace(at, at, text)
		return nil
	}
	indent := strings.Repeat(" ", n.Column-1)
	// Below the last one-line setting, where people write it themselves.
	for i := len(n.Content) - 1; i > 0; i -= 2 {
		value := n.Content[i]
		if value.Kind != yaml.ScalarNode && !flowStyle(value) {
			continue
		}
		end, err := e.end(value)
		if err != nil || strings.Contains(e.src[e.start(n.Content[i-1]):end], "\n") {
			continue
		}
		at := e.lineEnd(end)
		e.replace(at, at, "\n"+indent+text)
		return nil
	}
	at := e.start(n)
	e.replace(at, at, text+"\n"+indent)
	return nil
}

func (e *editor) remove() error {
	p := e.parent
	inList := p.Kind == yaml.SequenceNode
	first := e.node
	if !inList {
		first = e.key
	}
	from := e.start(first)
	step := 1
	if !inList {
		step = 2
	}
	alone := len(p.Content) == step
	if flowStyle(p) {
		to, err := e.end(e.node)
		if err != nil {
			return err
		}
		switch {
		case alone:
		case e.index+step < len(p.Content):
			to = e.start(p.Content[e.index+step])
		default:
			if from, err = e.end(p.Content[e.index-1]); err != nil {
				return err
			}
		}
		e.replace(from, to, "")
		return nil
	}
	line := e.lineStart(from)
	indent := p.Column - 1
	if lead := strings.TrimSpace(e.src[line:from]); inList && lead != "-" || !inList && lead != "" {
		return errByHand
	}
	to := min(e.blockEnd(from, indent+1)+1, len(e.src))
	if !alone {
		e.replace(line, to, "")
		return nil
	}
	if e.grandKey == nil {
		return errByHand
	}
	keyEnd, err := e.end(e.grandKey)
	if err != nil {
		return err
	}
	e.replace(line, to, "")
	empty := " {}"
	if inList {
		empty = " []"
	}
	e.replace(keyEnd+1, keyEnd+1, empty)
	return nil
}

// Describe names an entry's limits for a change message.
func (o Only) Describe() string {
	var parts []string
	if len(o.Harness) > 0 {
		parts = append(parts, "for "+strings.Join(o.Harness, ", "))
	}
	if len(o.Machine) > 0 {
		parts = append(parts, "on "+strings.Join(o.Machine, ", "))
	}
	out := "everywhere"
	if len(parts) > 0 {
		out = "only " + strings.Join(parts, " ")
	}
	machines := sortedKeys(o.ByMachine)
	if len(machines) > 3 {
		return fmt.Sprintf("%s, different on %d machines", out, len(machines))
	}
	for i, m := range machines {
		if i == 0 {
			out += ", except "
		} else {
			out += " and "
		}
		out += m + ": " + strings.Join(o.ByMachine[m], ", ")
	}
	return out
}
