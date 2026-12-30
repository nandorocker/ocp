package main

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// collapseAt is the number of skills above which they are grouped by
// repository.
const collapseAt = 8

type R struct {
	color, ascii bool
	sb           strings.Builder
	sawOverride  bool // an override mark was printed: explain it in the footnote
	sawCollapsed bool // a skill list was grouped: mention --all in the footnote
}

func (r *R) st(key, s string) string {
	code := theme[key]
	if !r.color || code == "" {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func (r *R) glyph(unicode, ascii string) string {
	if r.ascii {
		return ascii
	}
	return unicode
}

// mark is the override symbol. It is plain ASCII, so it needs no fallback.
func (r *R) mark() string { return r.st("override", "*") }

func (r *R) line(f string, a ...any) { fmt.Fprintf(&r.sb, f+"\n", a...) }

// gap starts a new block: a blank line unless one is already there.
func (r *R) gap() {
	if s := r.sb.String(); s != "" && !strings.HasSuffix(s, "\n\n") {
		r.sb.WriteString("\n")
	}
}

func pad(s string, n int) string {
	if w := utf8.RuneCountInString(s); w < n {
		return s + strings.Repeat(" ", n-w)
	}
	return s
}

func (r *R) machine(name string) string {
	if name == currentMachine {
		return r.st("machine.current", name)
	}
	return r.st("machine", name)
}

// machineRank orders entries: shared first, then the current machine, then the
// other machines.
func machineRank(machine string) int {
	switch machine {
	case "":
		return 0
	case currentMachine:
		return 1
	}
	return 2
}

func srcKey(s string) string {
	switch s {
	case "local", "npm", "remote", "stdio":
		return "src." + s
	}
	return "src.repo"
}

// limits renders where an entry goes when it does not go everywhere.
func (r *R) limits(e Entry) string {
	var parts []string
	if e.Machine != "" {
		parts = append(parts, r.machine(e.Machine))
	}
	if e.Harness != "" {
		parts = append(parts, r.st("harness", e.Harness))
	}
	return strings.Join(parts, r.glyph(" · ", " / "))
}

type row struct {
	Entry
	count bool // the name is a number of skills
}

// collapse groups long skill lists by repository and machine.
func collapse(es []Entry) []row {
	count := map[Entry]int{}
	var order []Entry
	for _, e := range es {
		k := Entry{Source: e.Source, Machine: e.Machine, Harness: e.Harness}
		if count[k] == 0 {
			order = append(order, k)
		}
		count[k]++
	}
	sort.SliceStable(order, func(i, j int) bool { return count[order[i]] > count[order[j]] })
	rows := make([]row, len(order))
	for i, k := range order {
		n := count[k]
		k.Name = fmt.Sprintf("%d skills", n)
		if n == 1 {
			k.Name = "1 skill"
		}
		rows[i] = row{k, true}
	}
	return rows
}

func (r *R) table(kind string, es []Entry) {
	if len(es) == 0 {
		return
	}
	es = append([]Entry(nil), es...)
	sort.SliceStable(es, func(i, j int) bool { return machineRank(es[i].Machine) < machineRank(es[j].Machine) })
	r.gap()
	r.line("%s", r.st("kind", kind))
	var rows []row
	if kind == "skills" && len(es) > collapseAt {
		r.sawCollapsed = true
		rows = collapse(es)
	} else {
		for _, e := range es {
			rows = append(rows, row{e, false})
		}
	}
	w, sw := 0, 0
	for _, x := range rows {
		w = max(w, utf8.RuneCountInString(x.Name))
		sw = max(sw, utf8.RuneCountInString(x.Source))
	}
	for _, x := range rows {
		name := pad(x.Name, w)
		if x.count {
			name = r.st("count", name)
		}
		src := x.Source
		limits := r.limits(x.Entry)
		if limits != "" || x.Override {
			src = pad(src, sw) // align only when another column follows
		}
		line := "  " + name + "  " + r.st(srcKey(x.Source), src)
		if limits != "" {
			line += "  " + limits
		}
		if x.Override {
			r.sawOverride = true
			line += " " + r.mark()
		}
		r.line("%s", strings.TrimRight(line, " "))
	}
}

func (r *R) setup(s Setup) {
	if len(s.Machines) > 0 {
		ms := make([]string, len(s.Machines))
		for i, m := range s.Machines {
			ms[i] = r.machine(m)
		}
		r.line("%s  %s", r.st("label", pad("machines", 8)), strings.Join(ms, r.glyph(" · ", ", ")))
	}
	for _, m := range s.Models {
		line := r.st("label", pad("model", 8)) + "  " + m.Name
		if m.Machine != "" {
			line += "  " + r.machine(m.Machine)
		}
		if m.Override {
			r.sawOverride = true
			line += " " + r.mark()
		}
		r.line("%s", line)
	}
	if len(s.Context) > 0 {
		r.gap()
		r.line("%s  %s", r.st("kind", "context"), r.st("dim", "~1.6k tokens before the first prompt (estimate)"))
		for _, part := range s.Context {
			r.line("  %s", part)
		}
	}
	r.table("skills", s.Skills)
	r.table("plugins", s.Plugins)
	r.table("mcp", s.MCP)
	if len(s.Disabled) > 0 {
		r.gap()
		r.line("%s", r.st("kind", "disabled"))
		for _, d := range s.Disabled {
			r.line("  %s", r.st("dim", d))
		}
	}
	if len(s.Warnings) > 0 {
		r.gap()
		for _, w := range s.Warnings {
			r.line("%s %s", r.st("warn", "!"), w)
		}
	}
}

// footnote explains marks that were actually printed, once, at the bottom.
func (r *R) footnote() {
	var notes []string
	if r.sawOverride {
		notes = append(notes, "* overrides a shared value")
	}
	if r.sawCollapsed {
		notes = append(notes, "--all lists every skill")
	}
	if len(notes) > 0 {
		r.gap()
		r.line("%s", r.st("dim", strings.Join(notes, r.glyph(" · ", ", "))))
	}
}

func scenario(name string, color, ascii bool) string {
	s, ok := setups()[name]
	if !ok {
		return "unknown scenario " + name + "\n"
	}
	r := &R{color: color, ascii: ascii}
	r.setup(s)
	r.footnote()
	return r.sb.String()
}
