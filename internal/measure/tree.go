package measure

// The working tree's identity (docs/design-cli.md §3.3): the snapshot key
// (commit, tree hash) and each file's blob, the content key of the store's
// file versions and of module input hashes.

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Tree is the listed files of the root and its git identity.
type Tree struct {
	Root   string            // absolute
	Git    bool              // the root is inside a git work tree and not ignored by it
	Commit string            // HEAD sha, "" outside git or before the first commit
	Dirty  bool              // the files differ from HEAD
	Hash   string            // sha256 over sorted (path, blob)
	Blobs  map[string]string // repo-relative POSIX path -> blob
}

// ignoredDirs are never part of the tree: our own folder, VCS metadata and
// the caches and build outputs runs write, so measuring does not change the
// snapshot it measures (git also skips whatever .gitignore names).
var ignoredDirs = map[string]bool{".coderefinery": true, ".git": true, ".hg": true, ".svn": true, ".metrics": true,
	"node_modules": true, "__pycache__": true, ".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true,
	".tox": true, ".venv": true, "venv": true, "target": true, ".gradle": true, ".nyc_output": true}

func ignoredPath(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, p := range parts[:len(parts)-1] {
		if ignoredDirs[p] {
			return true
		}
	}
	base := parts[len(parts)-1]
	return base == ".coverage" || strings.HasPrefix(base, ".coverage.") || base == ".DS_Store"
}

// GitBlob is the git blob id of content (what `git hash-object` prints for
// a file without filters).
func GitBlob(content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// blobOf is a file's blob: the git blob id inside git, sha256 outside.
func blobOf(content []byte, git bool) string {
	if git {
		return GitBlob(content)
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func gitOut(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(firstLine(stderr.String(), err.Error())))
	}
	return string(out), nil
}

func firstLine(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// ReadTree lists the root: inside git, tracked and untracked-not-ignored
// files (blobs from the index, re-hashed where the work tree differs);
// outside git, a walk. A root that git ignores (a copy under an ignored
// scratch dir) is walked as outside git: git lists none of its files, so
// its key would be the empty tree's whatever it holds. Files under
// ignoredDirs are left out.
func ReadTree(root string) (*Tree, error) {
	t := &Tree{Root: root, Blobs: map[string]string{}}
	if _, err := exec.LookPath("git"); err == nil {
		if inside, err := gitOut(root, "rev-parse", "--is-inside-work-tree"); err == nil && strings.TrimSpace(inside) == "true" {
			t.Git = !ignoredByGit(root)
		}
	}
	var err error
	if t.Git {
		err = t.readGit()
	} else {
		err = t.walk()
	}
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(t.Blobs))
	for p := range t.Blobs {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		fmt.Fprintf(h, "%s\x00%s\n", p, t.Blobs[p])
	}
	t.Hash = hex.EncodeToString(h.Sum(nil))
	return t, nil
}

// ignoredByGit is whether git ignores the root directory itself
// (check-ignore exits 0 when it does, 1 when not).
func ignoredByGit(root string) bool {
	cmd := exec.Command("git", "-C", root, "check-ignore", "-q", ".")
	return cmd.Run() == nil
}

func (t *Tree) readGit() error {
	if head, err := gitOut(t.Root, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		t.Commit = strings.TrimSpace(head)
	}
	staged, err := gitOut(t.Root, "ls-files", "-s", "-z")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(staged, "\x00") {
		// <mode> <blob> <stage>\t<path>, relative to the root
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || ignoredPath(path) || fields[0] == "160000" {
			continue
		}
		t.Blobs[path] = fields[1]
	}
	prefix, err := gitOut(t.Root, "rev-parse", "--show-prefix")
	if err != nil {
		return err
	}
	prefix = strings.TrimSpace(prefix)
	status, err := gitOut(t.Root, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--", ".")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		rel, ok := strings.CutPrefix(entry[3:], prefix)
		if !ok || ignoredPath(rel) {
			continue
		}
		t.Dirty = true
		content, err := os.ReadFile(filepath.Join(t.Root, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			delete(t.Blobs, rel) // deleted in the work tree
			continue
		}
		if err != nil {
			return err
		}
		t.Blobs[rel] = GitBlob(content)
	}
	return nil
}

func (t *Tree) walk() error {
	return filepath.WalkDir(t.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != t.Root && ignoredDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(t.Root, path)
		rel = filepath.ToSlash(rel)
		if ignoredPath(rel) {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		t.Blobs[rel] = blobOf(content, false)
		return nil
	})
}

// BlobOf is the blob of a repo-relative path as measure stores its file
// version: the tree's blob, else the hash of the file's current content.
func (t *Tree) BlobOf(rel string) (string, error) {
	if blob, ok := t.Blobs[rel]; ok {
		return blob, nil
	}
	content, err := os.ReadFile(filepath.Join(t.Root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	return blobOf(content, t.Git), nil
}

// Under is the sorted paths of the tree inside dir (repo-relative, "." the root).
func (t *Tree) Under(dir string) []string {
	prefix := modulePrefix(dir)
	var out []string
	for p := range t.Blobs {
		if strings.HasPrefix(p, prefix) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// InputHash is a module's input hash (§3.3): sha256 over the module's
// language, tool and toolchain line, its files' (path, blob), the extra
// input files and the plan's extra inputs (absolute; read from disk when
// outside the tree).
func (t *Tree) InputHash(m Module, p *Plan, rootInputs []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "coderefinery-input 1\n%s\n%s\n%s\n%s\n", m.Lang, m.Rel, p.Tool, p.Toolchain)
	for _, l := range p.missingLayers() { // only when a layer is missing: other hashes are unchanged
		fmt.Fprintf(h, "missing %s: %s\n", l, p.Missing[l])
	}
	for _, path := range t.Under(m.Rel) {
		fmt.Fprintf(h, "%s\x00%s\n", path, t.Blobs[path])
	}
	extra := map[string]bool{}
	for _, in := range rootInputs {
		extra[filepath.Join(t.Root, filepath.FromSlash(in))] = true
	}
	for _, in := range p.Inputs {
		extra[in] = true
	}
	list := make([]string, 0, len(extra))
	for in := range extra {
		list = append(list, in)
	}
	sort.Strings(list)
	for _, abs := range list {
		rel, err := filepath.Rel(t.Root, abs)
		rel = filepath.ToSlash(rel)
		if blob, ok := t.Blobs[rel]; ok && err == nil {
			fmt.Fprintf(h, "+%s\x00%s\n", rel, blob)
			continue
		}
		if content, err := os.ReadFile(abs); err == nil {
			fmt.Fprintf(h, "+%s\x00%s\n", abs, blobOf(content, false))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
