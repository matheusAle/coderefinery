// Package change is the change set of docs/design-cli.md §4.4 step 2:
// what changed between the base commit and the working tree, read from git
// (`git diff -M -U0` plus the untracked files), as per-file hunks,
// head-side changed lines, a base→head line map and the rename map. The
// gates (internal/gate) read it to tell changed code apart; impact
// selection (internal/impact) to pick the tests a change can affect and to
// carry the others' footprints onto the head.
package change

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

// Hunk is one `@@ -a,b +c,d @@` hunk with -U0: Old lines [OldStart,
// OldStart+OldLines) were replaced by New lines [NewStart, NewStart+NewLines).
// A pure insertion has OldLines 0 and OldStart the line before it; a pure
// deletion has NewLines 0 and NewStart the line before it.
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
}

// File is one changed file. Path is the head-side path ("" when deleted),
// OldPath the base-side one ("" when added); they differ for a rename.
type File struct {
	Path    string
	OldPath string
	Hunks   []Hunk
	Whole   bool // added or untracked: every head line is changed
}

// Touches reports whether the head-side range [lo, hi] holds a changed
// line, or a deletion happened inside it.
func (f *File) Touches(lo, hi int) bool {
	if f.Whole {
		return true
	}
	for _, h := range f.Hunks {
		if h.NewLines == 0 {
			if h.NewStart >= lo && h.NewStart < hi { // lines removed between NewStart and NewStart+1
				return true
			}
			continue
		}
		if h.NewStart <= hi && h.NewStart+h.NewLines-1 >= lo {
			return true
		}
	}
	return false
}

// MapLine maps a base-side line onto the head: ok is false when the line
// was deleted or modified (it has no unchanged counterpart). It is the
// line map of §4.4 step 2: impact selection carries unselected tests'
// footprints onto the head through it.
func (f *File) MapLine(old int) (int, bool) {
	if f.Whole {
		return 0, false
	}
	shift := 0
	for _, h := range f.Hunks {
		switch {
		case h.OldLines > 0 && old >= h.OldStart && old < h.OldStart+h.OldLines:
			return 0, false // deleted or modified
		case h.OldLines > 0 && old >= h.OldStart+h.OldLines, h.OldLines == 0 && old > h.OldStart:
			shift += h.NewLines - h.OldLines // the hunk lies before old
		}
	}
	return old + shift, true
}

// MapSpan maps a base-side line onto the head lines it stands for: the line
// itself when it is unchanged, the new lines of its hunk when it was
// modified. ok is false when it was deleted outright (nothing stands for
// it) or the whole file is new.
func (f *File) MapSpan(old int) (lo, hi int, ok bool) {
	if n, mapped := f.MapLine(old); mapped {
		return n, n, true
	}
	for _, h := range f.Hunks {
		if h.OldLines > 0 && h.NewLines > 0 && old >= h.OldStart && old < h.OldStart+h.OldLines {
			return h.NewStart, h.NewStart + h.NewLines - 1, true
		}
	}
	return 0, 0, false
}

// Changes is the change set between a base commit and the working tree.
type Changes struct {
	Base    string           // the base commit
	Files   map[string]*File // by head path (renamed, modified, added, untracked)
	Deleted map[string]bool  // base paths deleted in the head
	Renames map[string]string
}

// Changed is the head file of path (nil when unchanged).
func (c *Changes) Changed(path string) *File { return c.Files[path] }

// Git runs git in root and returns stdout; the error carries git's first
// stderr line.
func Git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root, "-c", "core.quotePath=false"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return string(out), nil
}

// MergeBase is the commit a change is compared with: merge-base(HEAD, ref).
func MergeBase(root, ref string) (string, error) {
	out, err := Git(root, "merge-base", "HEAD", ref)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ReadChanges is the change set of the working tree (tracked changes,
// staged or not, and untracked files) against base, limited to root, with
// paths relative to root.
func ReadChanges(root, base string) (*Changes, error) {
	status, err := Git(root, "diff", "--relative", "-M", "--name-status", "-z", "--no-ext-diff", base, "--", ".")
	if err != nil {
		return nil, err
	}
	c := &Changes{Base: base, Files: map[string]*File{}, Deleted: map[string]bool{}, Renames: map[string]string{}}
	parts := strings.Split(status, "\x00")
	for i := 0; i < len(parts); i++ {
		code := parts[i]
		if code == "" {
			continue
		}
		switch code[0] {
		case 'R', 'C':
			if i+2 >= len(parts) {
				return nil, fmt.Errorf("git diff --name-status: truncated %q", code)
			}
			old, head := parts[i+1], parts[i+2]
			i += 2
			if code[0] == 'R' {
				c.Renames[old] = head
				c.Files[head] = &File{Path: head, OldPath: old}
			} else {
				c.Files[head] = &File{Path: head, Whole: true}
			}
		case 'D':
			i++
			c.Deleted[parts[i]] = true
		case 'A':
			i++
			c.Files[parts[i]] = &File{Path: parts[i], Whole: true}
		default: // M, T
			i++
			c.Files[parts[i]] = &File{Path: parts[i], OldPath: parts[i]}
		}
	}
	patch, err := Git(root, "diff", "--relative", "-M", "-U0", "--no-color", "--no-ext-diff", base, "--", ".")
	if err != nil {
		return nil, err
	}
	hunks, err := ParseHunks(strings.NewReader(patch))
	if err != nil {
		return nil, err
	}
	for path, hs := range hunks {
		if f := c.Files[path]; f != nil && !f.Whole {
			f.Hunks = hs
		}
	}
	untracked, err := Git(root, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return nil, err
	}
	for _, p := range strings.Split(untracked, "\x00") {
		if p != "" {
			c.Files[p] = &File{Path: p, Whole: true}
		}
	}
	c.dropOwn()
	return c, nil
}

// notCode are directories whose files are never the project's change:
// coderefinery's own (history and decisions are committed, the store is
// not) and dependency or cache dirs a project may leave untracked.
var notCode = map[string]bool{".coderefinery": true, "node_modules": true, ".venv": true, "venv": true, "__pycache__": true,
	".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true, ".tox": true, "target": true, ".gradle": true}

// own reports whether a path lies in one of notCode (or is one).
func own(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if notCode[part] {
			return true
		}
	}
	return false
}

// dropOwn removes paths under notCode from the change set.
func (c *Changes) dropOwn() {
	for p, f := range c.Files {
		if own(p) || f.OldPath != "" && own(f.OldPath) {
			delete(c.Files, p)
		}
	}
	for p := range c.Deleted {
		if own(p) {
			delete(c.Deleted, p)
		}
	}
	for old, p := range c.Renames {
		if own(old) || own(p) {
			delete(c.Renames, old)
		}
	}
}

// ParseHunks reads a unified diff (any context, normally -U0) and returns
// the hunks of each head-side path ("+++ b/<path>"; deleted files, whose
// head side is /dev/null, are left out).
func ParseHunks(r io.Reader) (map[string][]Hunk, error) {
	out := map[string][]Hunk{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	path := ""
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "diff --git "):
			path = ""
		case strings.HasPrefix(line, "+++ "):
			path = diffPath(strings.TrimPrefix(line, "+++ "), "b/")
		case strings.HasPrefix(line, "@@ ") && path != "":
			h, err := parseHunk(line)
			if err != nil {
				return nil, err
			}
			out[path] = append(out[path], h)
		}
	}
	for _, hs := range out {
		sort.Slice(hs, func(i, j int) bool { return hs[i].OldStart < hs[j].OldStart })
	}
	return out, sc.Err()
}

// diffPath strips the side prefix of a ---/+++ path ("" for /dev/null),
// unquoting git's C-style quoting.
func diffPath(p, prefix string) string {
	p = strings.TrimSuffix(p, "\t")
	if strings.HasPrefix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
	}
	if p == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(p, prefix)
}

// parseHunk reads "@@ -a[,b] +c[,d] @@ ...".
func parseHunk(line string) (Hunk, error) {
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return Hunk{}, fmt.Errorf("diff: bad hunk header %q", line)
	}
	var h Hunk
	var err error
	if h.OldStart, h.OldLines, err = rangeOf(fields[1][1:]); err != nil {
		return Hunk{}, fmt.Errorf("diff: bad hunk header %q", line)
	}
	if h.NewStart, h.NewLines, err = rangeOf(fields[2][1:]); err != nil {
		return Hunk{}, fmt.Errorf("diff: bad hunk header %q", line)
	}
	return h, nil
}

func rangeOf(s string) (start, n int, err error) {
	a, b, has := strings.Cut(s, ",")
	if start, err = strconv.Atoi(a); err != nil {
		return 0, 0, err
	}
	n = 1
	if has {
		n, err = strconv.Atoi(b)
	}
	return start, n, err
}
