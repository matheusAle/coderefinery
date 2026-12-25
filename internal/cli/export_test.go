package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

func TestExportCommand(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "a.py"), "X = 1\n")
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := Main(args, Env{Version: "v1", Getwd: func() (string, error) { return root, nil }}, &out, &errb)
		return code, out.String(), errb.String()
	}
	code, _, stderr := run("export", "--json")
	if code != report.ExitError || !strings.Contains(stderr, "no store at ") || !strings.HasSuffix(stderr, "run coderefinery measure --project DIR --suite NAME -- <command>\n") {
		t.Fatalf("no store: %d %q", code, stderr)
	}
	if _, err := os.Stat(store.DBPath(root)); !os.IsNotExist(err) {
		t.Fatal("export must not create a store")
	}

	tree, err := measure.ReadTree(root)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(context.Background(), root, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var snapID int64
	if err := s.Update(context.Background(), func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		snapID = snap.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	for args, want := range map[string]string{
		"export":                              "export takes exactly one of --json, --sqlite FILE, --bundle FILE|URL",
		"export --json --sqlite x.db":         "export takes exactly one of",
		"export --sqlite x.db extra":          `unexpected arguments ["extra"]`,
		"export --json a b":                   `unexpected arguments ["a" "b"]`,
		"export --json --snapshot 0":          `--snapshot needs a snapshot id, got "0"`,
		"export --json --snapshot 42":         "no snapshot 42 in the store",
		"export --bundle out.gz --snapshot x": `--snapshot needs a snapshot id, got "x"`,
	} {
		code, stdout, stderr := run(strings.Fields(args)...)
		if code != report.ExitError || stdout != "" || !strings.Contains(stderr, want) {
			t.Errorf("%s: %d %q, want exit 1 and %q", args, code, stderr, want)
		}
	}

	code, stdout, stderr := run("--json", "export")
	var doc struct {
		Schema   int
		Command  string
		Snapshot struct{ ID int64 }
		Sections map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil || code != report.ExitOK {
		t.Fatalf("export --json: %d %v %q", code, err, stderr)
	}
	if doc.Schema != 1 || doc.Command != "export" || doc.Snapshot.ID != snapID || string(doc.Sections["runs"]) != "[]" {
		t.Fatalf("doc: %+v", doc)
	}

	dir := t.TempDir() // outputs outside the root: a file in it changes the working tree's snapshot
	out := filepath.Join(dir, "snap.json")
	if code, stdout, stderr := run("export", "--json", out, "--snapshot", "1"); code != report.ExitOK || stdout != "" {
		t.Fatalf("export --json FILE: %d %q %q", code, stdout, stderr)
	}
	if _, again, _ := run("export", "--json", "-"); testutil.ReadFile(t, out) != again {
		t.Fatalf("file and stdout differ:\n%s", again)
	}
	db := filepath.Join(dir, "copy.db")
	if code, _, stderr := run("export", "--sqlite", db); code != report.ExitOK {
		t.Fatalf("export --sqlite: %d %q", code, stderr)
	}
	gz := filepath.Join(dir, "bundle.db.gz")
	if code, _, stderr := run("export", "--bundle", gz); code != report.ExitOK {
		t.Fatalf("export --bundle: %d %q", code, stderr)
	}
	for _, f := range []string{db, gz} {
		if info, err := os.Stat(f); err != nil || info.Size() == 0 {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if raw := testutil.ReadFile(t, gz); !strings.HasPrefix(raw, "\x1f\x8b") {
		t.Fatal("the bundle is not gzip")
	}
}
