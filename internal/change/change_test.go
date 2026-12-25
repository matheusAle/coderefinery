package change

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

const patch = `diff --git a/calc.go b/calc.go
index 1111111..2222222 100644
--- a/calc.go
+++ b/calc.go
@@ -2,0 +3,2 @@ package calc
+// one
+// two
@@ -10 +12 @@ func A() {
-	return 1
+	return 2
@@ -20,3 +21,0 @@ func B() {
-x
-y
-z
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
@@ -1 +0,0 @@
-package calc
diff --git "a/sp ace.go" "b/sp ace.go"
--- "a/sp ace.go"
+++ "b/sp ace.go"
@@ -1 +1 @@
-a
+b
`

func TestParseHunksAndTheLineMap(t *testing.T) {
	got, err := ParseHunks(strings.NewReader(patch))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Hunk{
		"calc.go":   {{2, 0, 3, 2}, {10, 1, 12, 1}, {20, 3, 21, 0}},
		"sp ace.go": {{1, 1, 1, 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hunks %+v, want %+v", got, want)
	}
	f := &File{Path: "calc.go", Hunks: got["calc.go"]}
	for old, wantNew := range map[int]int{1: 1, 2: 2, 3: 5, 9: 11, 11: 13, 19: 21, 23: 22, 30: 29} {
		if n, ok := f.MapLine(old); !ok || n != wantNew {
			t.Errorf("MapLine(%d) = %d, %v; want %d", old, n, ok, wantNew)
		}
	}
	for _, gone := range []int{10, 20, 21, 22} {
		if _, ok := f.MapLine(gone); ok {
			t.Errorf("MapLine(%d) maps a modified or deleted line", gone)
		}
	}
	if !f.Touches(20, 22) || f.Touches(22, 30) || !f.Touches(1, 3) || f.Touches(6, 11) {
		t.Errorf("Touches: deletion after line 21 and added lines 3-4, 12")
	}
}

func TestReadChangesRenamesModifiesAddsAndDeletes(t *testing.T) {
	dir := filepath.Join(discover.Resolve(t.TempDir()), "repo")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.InitRepo(t, dir)
	body := strings.Repeat("line\n", 20)
	testutil.WriteFile(t, filepath.Join(dir, "sub", "moved.py"), "def f():\n"+body)
	testutil.WriteFile(t, filepath.Join(dir, "sub", "edit.py"), "a\nb\nc\n")
	testutil.WriteFile(t, filepath.Join(dir, "sub", "gone.py"), "x\n")
	testutil.WriteFile(t, filepath.Join(dir, "top.py"), "outside the root\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "base")
	base := strings.TrimSpace(testutil.Git(t, dir, "rev-parse", "HEAD"))

	testutil.Git(t, dir, "mv", "sub/moved.py", "sub/renamed.py")
	testutil.WriteFile(t, filepath.Join(dir, "sub", "renamed.py"), "def f():\n"+body+"extra\n")
	testutil.Git(t, dir, "commit", "-q", "-am", "rename")
	testutil.WriteFile(t, filepath.Join(dir, "sub", "edit.py"), "a\nB\nc\n") // unstaged
	testutil.Git(t, dir, "rm", "-q", "sub/gone.py")
	testutil.WriteFile(t, filepath.Join(dir, "sub", "new.py"), "n\n") // untracked
	testutil.WriteFile(t, filepath.Join(dir, "top.py"), "changed\n")  // outside the root

	c, err := ReadChanges(filepath.Join(dir, "sub"), base)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Renames, map[string]string{"moved.py": "renamed.py"}) {
		t.Fatalf("renames %v", c.Renames)
	}
	if !reflect.DeepEqual(c.Deleted, map[string]bool{"gone.py": true}) {
		t.Fatalf("deleted %v", c.Deleted)
	}
	var paths []string
	for p := range c.Files {
		paths = append(paths, p)
	}
	if len(paths) != 3 || c.Files["renamed.py"] == nil || c.Files["edit.py"] == nil || c.Files["new.py"] == nil {
		t.Fatalf("files %v", paths)
	}
	if r := c.Files["renamed.py"]; r.OldPath != "moved.py" || !reflect.DeepEqual(r.Hunks, []Hunk{{21, 0, 22, 1}}) {
		t.Fatalf("renamed %+v", r)
	}
	if e := c.Files["edit.py"]; !reflect.DeepEqual(e.Hunks, []Hunk{{2, 1, 2, 1}}) || !e.Touches(2, 2) || e.Touches(3, 3) {
		t.Fatalf("edit %+v", e)
	}
	if n := c.Files["new.py"]; !n.Whole || !n.Touches(1, 1) {
		t.Fatalf("new %+v", n)
	}
	if mb, err := MergeBase(dir, base); err != nil || mb != base {
		t.Fatalf("merge base %q %v", mb, err)
	}
	if _, err := MergeBase(dir, "no-such-ref"); err == nil || !strings.Contains(err.Error(), "git merge-base") {
		t.Fatalf("bad ref: %v", err)
	}
}

func TestReadChangesLeavesOutToolAndDependencyDirs(t *testing.T) {
	dir := filepath.Join(discover.Resolve(t.TempDir()), "repo")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	testutil.InitRepo(t, dir)
	testutil.WriteFile(t, filepath.Join(dir, "a.py"), "a\n")
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "history", "2026-11.jsonl"), "{}\n")
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "base")
	base := strings.TrimSpace(testutil.Git(t, dir, "rev-parse", "HEAD"))
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "history", "2026-11.jsonl"), "{}\n{}\n")
	testutil.WriteFile(t, filepath.Join(dir, ".coderefinery", "coderefinery.db"), "db")
	testutil.WriteFile(t, filepath.Join(dir, "node_modules", "x", "index.js"), "x\n")
	testutil.WriteFile(t, filepath.Join(dir, "web", ".venv", "lib.py"), "x\n")
	testutil.WriteFile(t, filepath.Join(dir, "b.py"), "b\n")
	c, err := ReadChanges(dir, base)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for p := range c.Files {
		paths = append(paths, p)
	}
	if !reflect.DeepEqual(paths, []string{"b.py"}) {
		t.Fatalf("only the project's own change: %v", paths)
	}
}

func TestMapSpanStandsAModifiedLineForItsNewLines(t *testing.T) {
	f := &File{Path: "calc.go", Hunks: []Hunk{{2, 0, 3, 2}, {10, 1, 12, 3}, {20, 3, 21, 0}}}
	cases := []struct {
		old, lo, hi int
		ok          bool
	}{
		{1, 1, 1, true},    // before every hunk
		{9, 11, 11, true},  // shifted by the insertion
		{10, 12, 14, true}, // modified: its three new lines
		{20, 0, 0, false},  // deleted outright
		{25, 26, 26, true}, // shifted by insertion and deletion
	}
	for _, c := range cases {
		lo, hi, ok := f.MapSpan(c.old)
		if lo != c.lo || hi != c.hi || ok != c.ok {
			t.Errorf("MapSpan(%d) = %d-%d, %v; want %d-%d, %v", c.old, lo, hi, ok, c.lo, c.hi, c.ok)
		}
	}
	// smoke: MapSpan agrees with MapLine on unchanged lines
	if n, _ := f.MapLine(1); n != 1 {
		t.Errorf("MapLine(1) = %d", n)
	}
}
