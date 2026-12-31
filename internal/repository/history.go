package repository

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LockMessage is the commit OCP makes for ocp.lock. It belongs to the change
// before it, so it is not listed as a change of its own.
const LockMessage = "ocp: lock skills"

const undoTrailer = "Undoes: "

// Change is one commit of the source.
type Change struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Subject string    `json:"subject"`
	Files   []string  `json:"files,omitempty"`
	// Undoes is the change this one reversed; Undone means a later change
	// reversed this one.
	Undoes string `json:"undoes,omitempty"`
	Undone bool   `json:"undone,omitempty"`
}

// Head returns the source's current commit, or "" when it has none.
func Head(source string) string {
	out, err := git(source, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// History lists the newest changes first. Merges and lock updates are left out.
func History(source string, limit int) ([]Change, error) {
	if _, err := worktreeRoot(source); err != nil {
		return nil, err
	}
	if Head(source) == "" {
		return nil, nil
	}
	// Read past the limit so that lock updates do not shorten the list and
	// an undo just outside it is still seen.
	return changes(source, limit, fmt.Sprintf("--max-count=%d", limit*3+20))
}

// Between lists the changes in to that from does not have, newest first.
func Between(source, from, to string) ([]Change, error) {
	return changes(source, 1000, from+".."+to)
}

func changes(source string, limit int, args ...string) ([]Change, error) {
	args = append([]string{"-c", "core.quotepath=off", "log", "--no-merges", "--name-only", "--format=%x1e%H%x1f%ct%x1f%s%x1f%b%x1f"}, args...)
	out, err := git(source, args...)
	if err != nil {
		return nil, err
	}
	var list []Change
	undone := map[string]bool{}
	for _, record := range strings.Split(out, "\x1e")[1:] {
		f := strings.SplitN(record, "\x1f", 5)
		if len(f) != 5 {
			return nil, errors.New("unexpected git log output")
		}
		var seconds int64
		if _, err := fmt.Sscan(f[1], &seconds); err != nil {
			return nil, fmt.Errorf("read commit time: %w", err)
		}
		c := Change{ID: f[0], Time: time.Unix(seconds, 0), Subject: f[2], Files: strings.FieldsFunc(f[4], func(r rune) bool { return r == '\n' })}
		for _, line := range strings.Split(f[3], "\n") {
			if id, ok := strings.CutPrefix(line, undoTrailer); ok {
				c.Undoes = strings.TrimSpace(id)
			}
		}
		// Newest first: an undo that was itself undone no longer counts.
		c.Undone = undone[c.ID]
		if c.Undoes != "" && !c.Undone {
			undone[c.Undoes] = true
		}
		if c.Subject != LockMessage && len(list) < limit {
			list = append(list, c)
		}
	}
	return list, nil
}

// Undo commits the reverse of one change and leaves everything after it in
// place. valid checks the result before it is committed; when it fails, or the
// change cannot be reversed cleanly, the source is left as it was.
func Undo(source string, c Change, valid func() error) error {
	root, err := worktreeRoot(source)
	if err != nil {
		return err
	}
	if dirty, err := hasChanges(root); err != nil {
		return err
	} else if dirty {
		return errors.New("the source has uncommitted changes; run 'ocp sync' or commit them first")
	}
	// The worktree is clean, so this restores exactly the state before.
	restore := func(cause error) error {
		if _, err := git(root, "reset", "--merge", "HEAD"); err != nil {
			return fmt.Errorf("%w (and restoring the source failed: %v)", cause, err)
		}
		return cause
	}
	if _, err := git(root, "revert", "--no-commit", c.ID); err != nil {
		_, _ = git(root, "revert", "--quit")
		return restore(fmt.Errorf("later changes touch the same lines as %q, so it cannot be undone on its own; edit the source instead", c.Subject))
	}
	if _, err := git(root, "diff", "--cached", "--quiet"); err == nil {
		_, _ = git(root, "revert", "--quit")
		return errors.New("nothing to undo: that change is no longer in effect")
	}
	if err := valid(); err != nil {
		_, _ = git(root, "revert", "--quit")
		return restore(fmt.Errorf("undoing %q would leave an invalid setup: %w", c.Subject, err))
	}
	subject := "undo: " + c.Subject
	if c.Undoes != "" {
		subject = "redo: " + strings.TrimPrefix(c.Subject, "undo: ")
	}
	if _, err := git(root, "commit", "-m", subject, "-m", undoTrailer+c.ID); err != nil {
		return restore(fmt.Errorf("commit undo: %w", err))
	}
	return nil
}

// HasUpstream reports whether the source's branch follows a remote one.
func HasUpstream(source string) bool {
	_, err := git(source, "rev-parse", "--verify", "--quiet", "@{upstream}")
	return err == nil
}

// AbortMerge takes back a merge that stopped on conflicts. Unattended syncs use
// it so the source is never left with conflict markers in it.
func AbortMerge(source string) error {
	if _, err := git(source, "rev-parse", "--verify", "--quiet", "MERGE_HEAD"); err != nil {
		return nil
	}
	_, err := git(source, "merge", "--abort")
	return err
}

// EditedWithin reports whether an uncommitted file changed in the last while,
// which means someone is probably still working on it.
func EditedWithin(source string, d time.Duration) (bool, error) {
	root, err := worktreeRoot(source)
	if errors.Is(err, errNoGit) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out, err := git(root, "status", "--porcelain", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return false, err
	}
	for _, entry := range strings.Split(out, "\x00") {
		if len(entry) < 4 {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root, entry[3:])); err == nil && time.Since(info.ModTime()) < d {
			return true, nil
		}
	}
	return false, nil
}

// summary names the files staged for commit, shortened for a subject line.
func summary(root string) string {
	out, err := git(root, "-c", "core.quotepath=off", "diff", "--cached", "--name-only")
	if err != nil {
		return ""
	}
	var names []string
	seen := map[string]bool{}
	for _, file := range strings.Split(strings.TrimSpace(out), "\n") {
		if file == "ocp.lock" {
			continue
		}
		// skills/<name>/... is one skill, whatever changed in it.
		if parts := strings.Split(file, "/"); len(parts) > 2 {
			file = strings.Join(parts[:2], "/")
		}
		if file != "" && !seen[file] {
			seen[file] = true
			names = append(names, file)
		}
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:2], ", "), len(names)-2)
	}
	return strings.Join(names, ", ")
}

// Machine reports live in their own refs, outside every branch, so they are
// shared through the source's remote without adding commits to its history.
const reportRefs = "refs/ocp/machines/"

func remoteName(source string) (string, error) {
	branch, err := git(source, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	out, err := git(source, "config", "--get", "branch."+strings.TrimSpace(branch)+".remote")
	return strings.TrimSpace(out), err
}

// PublishReport replaces this machine's report on the remote.
func PublishReport(source, machine string, report []byte) error {
	remote, err := remoteName(source)
	if err != nil {
		return err
	}
	blob, err := gitInput(source, report, "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	tree, err := gitInput(source, []byte("100644 blob "+blob+"\treport.json\n"), "mktree")
	if err != nil {
		return err
	}
	commit, err := gitInput(source, nil, "commit-tree", tree, "-m", "report from "+machine)
	if err != nil {
		return err
	}
	ref := reportRefs + machine
	if _, err := git(source, "push", "--quiet", remote, "+"+commit+":"+ref); err != nil {
		return err
	}
	_, err = git(source, "update-ref", ref, commit)
	return err
}

// A sync request asks other machines for a full sync at their next run. It is a
// ref too: one for every machine, and one for each machine asked by itself.
const (
	requestAll     = "refs/ocp/requests/all"
	requestMachine = "refs/ocp/requests/machines/"
)

func requestRef(machine string) string {
	if machine == "" {
		return requestAll
	}
	return requestMachine + machine
}

// RequestSync asks one machine, or all of them when machine is empty.
func RequestSync(source, machine string) error {
	remote, err := remoteName(source)
	if err != nil {
		return err
	}
	tree, err := gitInput(source, nil, "mktree")
	if err != nil {
		return err
	}
	// The time keeps two requests within one second apart.
	commit, err := gitInput(source, nil, "commit-tree", tree, "-m", "sync request "+time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	if _, err := git(source, "push", "--quiet", remote, "+"+commit+":"+requestRef(machine)); err != nil {
		return err
	}
	_, err = git(source, "update-ref", requestRef(machine), commit)
	return err
}

// Request is a known sync request.
type Request struct {
	ID   string
	Time time.Time
}

// Requests returns what a machine was asked, as far as this copy knows.
func Requests(source, machine string) []Request {
	refs := []string{"for-each-ref", "--format=%(objectname) %(committerdate:unix)", requestAll}
	if machine != "" {
		refs = append(refs, requestRef(machine))
	}
	out, err := git(source, refs...)
	if err != nil {
		return nil
	}
	var list []Request
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		id, at, ok := strings.Cut(line, " ")
		if seconds, err := strconv.ParseInt(at, 10, 64); ok && err == nil {
			list = append(list, Request{id, time.Unix(seconds, 0)})
		}
	}
	return list
}

// FetchReports brings in what the other machines published and asked.
func FetchReports(source string) error {
	remote, err := remoteName(source)
	if err != nil {
		return err
	}
	_, err = git(source, "fetch", "--quiet", remote, "+"+reportRefs+"*:"+reportRefs+"*", "+refs/ocp/requests/*:refs/ocp/requests/*")
	return err
}

// Reports returns the last known report of every machine, by name.
func Reports(source string) map[string][]byte {
	out, err := git(source, "for-each-ref", "--format=%(refname)", reportRefs)
	if err != nil {
		return nil
	}
	reports := map[string][]byte{}
	for _, ref := range strings.Fields(out) {
		if b, err := git(source, "cat-file", "blob", ref+":report.json"); err == nil {
			reports[strings.TrimPrefix(ref, reportRefs)] = []byte(b)
		}
	}
	return reports
}

func gitInput(dir string, input []byte, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(string(input))
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// CommitFile commits one file and nothing else, so unrelated edits in progress
// are not swept along. It does nothing when the file did not change.
func CommitFile(source, name, message string) error {
	if _, err := git(source, "add", "--", name); err != nil {
		return err
	}
	if _, err := git(source, "diff", "--cached", "--quiet", "--", name); err == nil {
		return nil
	}
	_, err := git(source, "commit", "-m", message, "--", name)
	return err
}

// IsGit reports whether the source is kept in Git.
func IsGit(source string) bool {
	_, err := worktreeRoot(source)
	return err == nil
}
