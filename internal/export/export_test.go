package export

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testutil"
)

var update = flag.Bool("update", false, "rewrite testdata/export.golden.json")

var t0 = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, root string) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), root, store.Options{Tool: "vtest", Now: func() time.Time { return t0 }})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func fill(t *testing.T, f findings.Finding) findings.Finding {
	t.Helper()
	must(t, f.Fill())
	return f
}

// fixtureStore is a project (outside git) whose working-tree snapshot
// holds one run of every layer, assay and refine findings and a
// not-judged section, as measure, assay and refine would leave it.
func fixtureStore(t *testing.T) (root string, s *store.Store, snap store.Snapshot) {
	t.Helper()
	root = t.TempDir()
	testutil.WriteFile(t, filepath.Join(root, "src/calc.py"), "def add(a, b):\n    return a + b\n")
	testutil.WriteFile(t, filepath.Join(root, "tests/test_calc.py"), "def test_add():\n    assert add(1, 2) == 3\n")
	tree, err := measure.ReadTree(root)
	must(t, err)
	s = open(t, root)
	ctx := context.Background()
	must(t, s.Update(ctx, func(tx *store.Tx) error {
		var err error
		if snap, err = tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty); err != nil {
			return err
		}
		mod, err := tx.Module(".", "python", "pytest")
		if err != nil {
			return err
		}
		fv, err := tx.FileVersion("src/calc.py", tree.Blobs["src/calc.py"], 2)
		if err != nil {
			return err
		}
		funcs := []store.Func{{FileVersion: fv, Namespace: "calc", Name: "add", Form: "defn/add", StartLine: 1, EndLine: 2,
			StartByte: 0, EndByte: 33, Complexity: 1, Digest: "d"}}
		if err := tx.Funcs(funcs); err != nil {
			return err
		}
		if _, err := tx.Units(fv, []store.Unit{{UID: "1->2", Kind: "arc", Line: 1, To: 2}, {UID: "1->-1", Kind: "arc", Line: 1, To: -1}}); err != nil {
			return err
		}
		key := func(l store.Layer) store.RunKey {
			return store.RunKey{Module: mod.ID, Layer: l, InputHash: "in", Producer: 1, Options: `{"branch":true}`}
		}
		test := store.Test{Key: "tests/test_calc.py::test_add", Locator: "tests/test_calc.py", File: "tests/test_calc.py",
			Name: "test_add", Base: "tests/test_calc.py::test_add", Status: store.TestPass, Duration: 0.25}
		finish := func(rw *store.RunWriter, err error) error {
			if err != nil {
				return err
			}
			return rw.Finish(store.RunOK, "", 1.5)
		}
		rw, err := tx.NewRun(snap.ID, key(store.Results))
		if err != nil {
			return err
		}
		if err := rw.Logs([]store.Log{{Test: "tests/test_calc.py::test_add", Kind: "error", Signature: "rate <n> missing",
			Sample: "rate 7 missing", File: "src/calc.py", Line: 2, Count: 2}}); err != nil {
			return err
		}
		if err := finish(rw, rw.Tests([]store.Test{test})); err != nil {
			return err
		}
		if rw, err = tx.NewRun(snap.ID, key(store.Coverage)); err != nil {
			return err
		}
		err = rw.Coverage([]store.FileCoverage{{FileVersion: fv, Granularity: "branch", Exec: store.BitsOf(1, 2), Hit: store.BitsOf(1, 2),
			Units: store.BitsOf(0, 1), Taken: store.BitsOf(0)}})
		if err == nil {
			err = rw.Methods([]store.Method{{FileVersion: fv, Name: "add", Line: 1, Covered: 2, Missed: 0}})
		}
		if err := finish(rw, err); err != nil {
			return err
		}
		if rw, err = tx.NewRun(snap.ID, key(store.Footprints)); err != nil {
			return err
		}
		err = rw.Tests([]store.Test{test})
		if err == nil {
			err = rw.Footprints([]store.Footprint{{Test: test.Key, FileVersion: fv, Lines: store.BitsOf(1, 2), Units: store.BitsOf(0)}})
		}
		if err == nil {
			err = rw.Targets([]store.Target{{Test: test.Key, FileVersion: fv, Line: 1, Name: "add", Func: funcs[0].ID}})
		}
		if err := finish(rw, err); err != nil {
			return err
		}
		if rw, err = tx.NewRun(snap.ID, key(store.Mutants)); err != nil {
			return err
		}
		err = rw.Mutants([]store.Mutant{
			{Func: funcs[0].ID, Site: "s2", Line: 2, StartByte: 28, EndByte: 29, Op: "arith", Original: "+", Replacement: "-",
				Outcome: store.Killed, KilledBy: []string{test.Key}},
			{Func: funcs[0].ID, Site: "s1", Line: 2, StartByte: 28, EndByte: 29, Op: "arith", Original: "+", Replacement: "*",
				Outcome: store.Survived, Narrowed: true},
			{Func: funcs[0].ID, Site: "s0", Line: 1, StartByte: 0, EndByte: 33, Op: "react", Original: "useMemo(f)", Replacement: "f()",
				Label: "useMemo→call", Outcome: store.Killed, Sentinel: store.SentinelTimeout},
		})
		if err := finish(rw, err); err != nil {
			return err
		}
		if rw, err = tx.NewRun(snap.ID, key(store.Renders)); err != nil {
			return err
		}
		if err := finish(rw, rw.Renders([]store.Render{{Path: "src/Card.tsx", Namespace: "Card", Component: "Card", Renders: 4,
			Mounts: 1, Updates: 3, TotalMs: 2.5, MaxMs: 1.25}})); err != nil {
			return err
		}
		crap := fill(t, findings.Finding{Key: findings.CrapKey("src/calc.py", "calc", "add"), File: "src/calc.py", Line: 1, Value: 1,
			Threshold: 1, Over: true, Detail: json.RawMessage(`{"ns":"calc","name":"add","cc":1,"coverage":100,"crap":1}`)})
		dup := fill(t, findings.Finding{Key: findings.PairKey(findings.Dup, "src/calc.py#calc/add", "src/calc.py#calc/sub"),
			File: "src/calc.py", Line: 1, Value: 0.9, Threshold: 0.8, Over: true,
			Detail: json.RawMessage(`{"a":{"file":"src/calc.py","start_line":1,"end_line":2},"b":{"file":"src/calc.py","start_line":4,"end_line":5}}`)})
		survivor := fill(t, findings.Finding{Key: findings.MutantKey(findings.Survivor, "src/calc.py", "calc", "defn/add", "arith", "+", "*", 0),
			File: "src/calc.py", Line: 2, Over: true})
		if err := tx.WriteFindings(snap.ID, findings.Assay, []findings.Finding{dup, crap}, nil); err != nil {
			return err
		}
		if err := tx.WriteFindings(snap.ID, findings.Refine, []findings.Finding{survivor},
			report.ToStore([]report.NotJudged{report.Missing(findings.Refine, "footprints", report.Call{}, store.Footprints)})); err != nil {
			return err
		}
		return tx.CompleteSnapshot(snap.ID)
	}))
	snap, _, err = s.SnapshotByID(ctx, snap.ID) // complete now
	must(t, err)
	return root, s, snap
}

func docBytes(t *testing.T, s *store.Store, snap store.Snapshot) []byte {
	t.Helper()
	doc, err := Document(context.Background(), s, snap)
	must(t, err)
	var buf bytes.Buffer
	must(t, doc.Write(&buf))
	return buf.Bytes()
}

// TestDocumentGolden pins the whole export document of a store holding
// every layer. Regenerate with go test ./internal/export -update after a
// deliberate shape change, and keep harness/cmd/oracle's store adapter
// (which reads this same file in its tests) in sync.
func TestDocumentGolden(t *testing.T) {
	_, s, snap := fixtureStore(t)
	got := docBytes(t, s, snap)
	// The tree hash depends on the temp dir's file contents only; mask it
	// with the snapshot's own value so the golden is stable.
	got = bytes.ReplaceAll(got, []byte(snap.Tree), []byte("<tree>"))
	golden := filepath.Join("testdata", "export.golden.json")
	if *update {
		must(t, os.WriteFile(golden, got, 0o666))
	}
	want, err := os.ReadFile(golden)
	must(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("export document differs from %s (go test -update to accept):\n%s", golden, got)
	}
}

// TestDocumentValues checks the rows that matter by value: the oracle's
// mutant fields, the crap detail, the not-judged layers parsed back.
func TestDocumentValues(t *testing.T) {
	_, s, snap := fixtureStore(t)
	var doc struct {
		Command  string
		Snapshot report.Snapshot
		Sections struct {
			Runs   []Run
			Layers Layers
		}
		Findings  []findings.Finding
		NotJudged []report.NotJudged `json:"not_judged"`
	}
	must(t, json.Unmarshal(docBytes(t, s, snap), &doc))
	if doc.Command != "export" || doc.Snapshot.ID != snap.ID || !doc.Snapshot.Complete {
		t.Fatalf("envelope: %+v", doc)
	}
	var layers []string
	for _, r := range doc.Sections.Runs {
		layers = append(layers, string(r.Layer))
	}
	if got := strings.Join(layers, ","); got != "coverage,footprints,mutants,renders,results" {
		t.Fatalf("runs by layer: %s", got)
	}
	m := doc.Sections.Layers.Mutants
	if len(m) != 3 || m[0].Label != "useMemo→call" || m[0].Sentinel != "<timeout>" ||
		m[1].Replacement != "*" || m[1].Outcome != store.Survived || !m[1].Narrowed || len(m[1].KilledBy) != 0 ||
		m[2].Replacement != "-" || m[2].File != "src/calc.py" || m[2].NS != "calc" || m[2].Form != "defn/add" ||
		m[2].StartByte != 28 || m[2].EndByte != 29 || m[2].KilledBy[0] != "tests/test_calc.py::test_add" {
		t.Fatalf("mutants (file, start, end, replacement order): %+v", m)
	}
	l := doc.Sections.Layers
	if l.Coverage[0].File != "src/calc.py" || l.Coverage[0].Units != 2 || l.Coverage[0].Taken != 1 || len(l.Coverage[0].Hit) != 2 ||
		l.Methods[0].File != "src/calc.py" || l.Targets[0].File != "src/calc.py" || !l.Targets[0].Resolved ||
		l.Footprints[0].Test != "tests/test_calc.py::test_add" || l.Results[0].Status != store.TestPass || l.Renders[0].Renders != 4 {
		t.Fatalf("layers: %+v", l)
	}
	if want := []Log{{Run: doc.Sections.Runs[4].ID, Test: "tests/test_calc.py::test_add", Kind: "error", Signature: "rate <n> missing",
		Sample: "rate 7 missing", File: "src/calc.py", Line: 2, Count: 2}}; !reflect.DeepEqual(l.Logs, want) {
		t.Fatalf("logs of the results run:\n got %+v\nwant %+v", l.Logs, want)
	}
	if len(doc.Findings) != 3 || doc.Findings[0].Kind != findings.Crap || doc.Findings[1].Kind != findings.Dup ||
		doc.Findings[2].Kind != findings.Survivor {
		t.Fatalf("findings worst first: %+v", doc.Findings)
	}
	if len(doc.NotJudged) != 1 || doc.NotJudged[0].Section != "footprints" || doc.NotJudged[0].Missing[0] != store.Footprints {
		t.Fatalf("not judged: %+v", doc.NotJudged)
	}
}

func TestResolvePicksTheWorkingTreeOrAnID(t *testing.T) {
	root, s, snap := fixtureStore(t)
	ctx := context.Background()
	got, err := Resolve(ctx, s, root, 0)
	if err != nil || got.ID != snap.ID {
		t.Fatalf("working tree: %+v %v", got, err)
	}
	got, err = Resolve(ctx, s, root, snap.ID)
	if err != nil || got.Tree != snap.Tree {
		t.Fatalf("by id: %+v %v", got, err)
	}
	if _, err := Resolve(ctx, s, root, 99); !errors.Is(err, ErrNoSnapshot) || !strings.Contains(err.Error(), "99") {
		t.Fatalf("absent id: %v", err)
	}
	testutil.WriteFile(t, filepath.Join(root, "src/calc.py"), "changed\n")
	if _, err := Resolve(ctx, s, root, 0); !errors.Is(err, ErrNoSnapshot) || !strings.Contains(err.Error(), "run coderefinery measure") {
		t.Fatalf("edited tree: %v", err)
	}
}

func TestSQLiteCopyOpensAndMatches(t *testing.T) {
	_, s, snap := fixtureStore(t)
	want := docBytes(t, s, snap)
	copyRoot := t.TempDir()
	must(t, os.MkdirAll(store.Dir(copyRoot), 0o777))
	testutil.WriteFile(t, store.DBPath(copyRoot), "an older copy, replaced")
	must(t, SQLite(context.Background(), s, store.DBPath(copyRoot)))
	c := open(t, copyRoot)
	if got := docBytes(t, c, snap); !bytes.Equal(got, want) {
		t.Fatalf("the copy exports differently:\n%s", got)
	}
	left, err := filepath.Glob(filepath.Join(store.Dir(copyRoot), ".*.tmp"))
	must(t, err)
	if len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

// unbundle gunzips a bundle into a new project's store and opens it.
func unbundle(t *testing.T, gz []byte) *store.Store {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	must(t, err)
	db, err := io.ReadAll(zr)
	must(t, err)
	root := t.TempDir()
	testutil.WriteFile(t, store.DBPath(root), string(db))
	return open(t, root)
}

func TestBundleToAFileHoldsOnlyTheSnapshot(t *testing.T) {
	root, s, snap := fixtureStore(t)
	ctx := context.Background()
	must(t, s.Update(ctx, func(tx *store.Tx) error { _, err := tx.Snapshot("", "another-tree", false); return err }))
	want := docBytes(t, s, snap)
	path := filepath.Join(t.TempDir(), "base.db.gz")
	must(t, Bundle(ctx, s, snap.ID, path, nil))
	gz, err := os.ReadFile(path)
	must(t, err)
	b := unbundle(t, gz)
	snaps, err := b.Snapshots(ctx)
	must(t, err)
	if len(snaps) != 1 || snaps[0].ID != snap.ID {
		t.Fatalf("bundle snapshots: %+v", snaps)
	}
	if got := docBytes(t, b, snap); !bytes.Equal(got, want) {
		t.Fatalf("the bundle exports differently:\n%s", got)
	}
	left, err := os.ReadDir(filepath.Join(store.Dir(root), store.WorkDirName))
	must(t, err)
	if len(left) != 0 {
		t.Fatalf("work files left: %v", left)
	}
}

func TestBundlePutsToAURL(t *testing.T) {
	_, s, snap := fixtureStore(t)
	ctx := context.Background()
	var got []byte
	var ctype, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "deny") {
			http.Error(w, "signature mismatch", http.StatusForbidden)
			return
		}
		method, ctype = r.Method, r.Header.Get("Content-Type")
		got, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()
	must(t, Bundle(ctx, s, snap.ID, srv.URL+"/stores/abc.db.gz", srv.Client()))
	if method != http.MethodPut || ctype != "application/gzip" {
		t.Fatalf("request: %s %s", method, ctype)
	}
	if b := unbundle(t, got); !bytes.Equal(docBytes(t, b, snap), docBytes(t, s, snap)) {
		t.Fatal("the uploaded bundle exports differently")
	}
	err := Bundle(ctx, s, snap.ID, srv.URL+"/x?sig=secret&deny=1", srv.Client())
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "signature mismatch") ||
		strings.Contains(err.Error(), "secret") {
		t.Fatalf("refused PUT: %v", err)
	}
	if !IsURL("https://x/y") || IsURL("out/base.db.gz") {
		t.Fatal("IsURL")
	}
}

func TestReadBundleFromAFileAndAURL(t *testing.T) {
	_, s, snap := fixtureStore(t)
	ctx := context.Background()
	gzPath := filepath.Join(t.TempDir(), "base.db.gz")
	must(t, Bundle(ctx, s, snap.ID, gzPath, nil))
	gz, err := os.ReadFile(gzPath)
	must(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/stores/abc.db.gz" {
			http.Error(w, "no such bundle", http.StatusNotFound)
			return
		}
		w.Write(gz)
	}))
	defer srv.Close()
	for _, source := range []string{gzPath, srv.URL + "/stores/abc.db.gz"} {
		root := t.TempDir()
		must(t, ReadBundle(ctx, source, store.DBPath(root), srv.Client()))
		b := open(t, root)
		if !bytes.Equal(docBytes(t, b, snap), docBytes(t, s, snap)) {
			t.Fatalf("%s: the read bundle exports differently", source)
		}
	}
	err = ReadBundle(ctx, srv.URL+"/stores/missing.db.gz?sig=secret", filepath.Join(t.TempDir(), "x.db"), srv.Client())
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "no such bundle") ||
		strings.Contains(err.Error(), "secret") {
		t.Fatalf("missing bundle: %v", err)
	}
	if err := ReadBundle(ctx, filepath.Join(t.TempDir(), "absent.gz"), filepath.Join(t.TempDir(), "x.db"), nil); err == nil {
		t.Fatal("an absent file reads")
	}
	notGzip := testutil.WriteFile(t, filepath.Join(t.TempDir(), "plain.db"), "SQLite format 3")
	if err := ReadBundle(ctx, notGzip, filepath.Join(t.TempDir(), "x.db"), nil); err == nil || !strings.Contains(err.Error(), "bundle") {
		t.Fatalf("not gzip: %v", err)
	}
}
