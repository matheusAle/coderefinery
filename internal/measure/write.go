package measure

// Writing one module's parsed layers in one store transaction.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/store"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// Producer versions per layer (§3.3): bump one when its collector's
// semantics change, so stored runs are not reused.
const (
	// ProducerResults 2: the run holds what its passing tests logged (schema 11, store.LogsProducer); a run of producer 1
	// captured nothing.
	ProducerResults = store.LogsProducer
	// ProducerCoverage 2: LCOV readers keep BRDA branch counts; 3: a file-scoped measure covers the whole module (Java,
	// Python); 4: Go -coverpkg at every level; 5: one set of executable lines per file version: Rust lines are
	// llvm-cov's own (LCOV DA, not every line of a region) with no stale binary's regions, Go lines the lines its
	// statements start on, Rust test code (#[cfg(test)] items, test fns, mod tests) out on the tool and the parser path
	// alike, parser rows marked Parsed.
	ProducerCoverage = 5
	// ProducerFootprints 2: setup-only lines and units (pytest fixtures); 3: a child process a test spawns is credited
	// to it (Rust, Go, Python); 4: Rust and Go lines as coverage 5 reads them.
	ProducerFootprints = 4
)

func producer(l store.Layer) int {
	switch l {
	case store.Coverage:
		return ProducerCoverage
	case store.Footprints:
		return ProducerFootprints
	}
	return ProducerResults
}

// layerWrite is one run to write.
type layerWrite struct {
	layer   store.Layer
	status  store.RunStatus
	note    string
	options string
	write   func(tx *store.Tx, rw *store.RunWriter) (note string, err error) // note: added to the run's note
}

// files resolves repo-relative paths to file versions inside a transaction:
// the blob of the measured tree, the line count of the current content.
type files struct {
	tree  *Tree
	cache map[string]fileInfo
}

type fileInfo struct {
	blob  string
	lines int
	err   error
}

func newFiles(t *Tree) *files { return &files{tree: t, cache: map[string]fileInfo{}} }

func (f *files) info(path string) fileInfo {
	if fi, ok := f.cache[path]; ok {
		return fi
	}
	content, err := os.ReadFile(filepath.Join(f.tree.Root, filepath.FromSlash(path)))
	fi := fileInfo{err: err}
	if err == nil {
		fi.blob = f.tree.Blobs[path]
		if fi.blob == "" {
			fi.blob = blobOf(content, f.tree.Git)
		}
		fi.lines = bytes.Count(content, []byte("\n"))
		if len(content) > 0 && content[len(content)-1] != '\n' {
			fi.lines++
		}
	}
	f.cache[path] = fi
	return fi
}

// version is the file version of path, ok = false when the file is gone.
func (f *files) version(tx *store.Tx, path string) (int64, bool, error) {
	fi := f.info(path)
	if fi.err != nil {
		return 0, false, nil
	}
	id, err := tx.FileVersion(path, fi.blob, fi.lines)
	return id, err == nil, err
}

// storeTests converts results to store rows, flaky marked.
func storeTests(r *testresult.Run, flaky map[string]bool) []store.Test {
	out := make([]store.Test, 0, len(r.Cases))
	for _, c := range r.Cases {
		out = append(out, store.Test{Key: c.ID, Locator: c.Locator, File: c.File, Suite: c.Suite, Name: c.Name, Base: c.Base,
			Parent: c.Parent, Status: store.TestStatus(c.Status), Duration: c.Duration, Flaky: flaky[c.ID], Failure: c.Failure})
	}
	return out
}

// bitsOf is a bitset of ints.
func bitsOf(list []int) store.Bits {
	var b store.Bits
	for _, k := range list {
		if k >= 0 {
			b.Set(k)
		}
	}
	return b
}

// writeCoverage stores a Coverage: per file its version, its units
// (uid -> ordinal), and the line and unit bitsets. Files that no longer
// exist are skipped (the note says how many).
func writeCoverage(tx *store.Tx, rw *store.RunWriter, fs *files, cov *Coverage) (skipped int, err error) {
	paths := make([]string, 0, len(cov.Files))
	for p := range cov.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var rows []store.FileCoverage
	fvs := map[string]int64{}
	for _, p := range paths {
		if strings.HasPrefix(p, ".coderefinery/") {
			continue
		}
		f := cov.Files[p]
		fv, ok, err := fs.version(tx, p)
		if err != nil {
			return 0, err
		}
		if !ok {
			skipped++
			continue
		}
		fvs[p] = fv
		ords, err := tx.Units(fv, storeUnits(f.Units))
		if err != nil {
			return 0, err
		}
		var units, taken store.Bits
		for _, u := range f.Units {
			units.Set(ords[u.ID])
		}
		for _, id := range f.Taken {
			if o, ok := ords[id]; ok {
				taken.Set(o)
			}
		}
		gran := f.Granularity
		if gran == "" {
			gran = cov.Granularity
		}
		rows = append(rows, store.FileCoverage{FileVersion: fv, Granularity: gran, Exec: bitsOf(f.Lines), Hit: bitsOf(f.Hit),
			Units: units, Taken: taken, Parsed: f.Parsed})
	}
	if err := rw.Coverage(rows); err != nil {
		return 0, err
	}
	var methods []store.Method
	for _, m := range cov.Methods {
		if fv, ok := fvs[m.File]; ok {
			methods = append(methods, store.Method{FileVersion: fv, Name: m.Name, Line: m.Line, Covered: m.Covered, Missed: m.Missed})
		}
	}
	return skipped, rw.Methods(methods)
}

// unitBits is the ordinals of the unit ids (ids with no ordinal are left out).
func unitBits(ords map[string]int, ids []string) store.Bits {
	var b store.Bits
	for _, u := range ids {
		if o, ok := ords[u]; ok {
			b.Set(o)
		}
	}
	return b
}

func storeUnits(us []footprint.Unit) []store.Unit {
	out := make([]store.Unit, len(us))
	for i, u := range us {
		out[i] = store.Unit{UID: u.ID, Kind: u.Kind, Line: u.Line, Column: u.Column, EndLine: u.EndLine, EndColumn: u.EndColumn,
			To: u.To, Arm: u.Arm, Of: u.Of, Type: u.Type}
	}
	return out
}

// writeFootprints stores a footprint doc: the tests (results rows, plus
// any test only the collector saw) with the peak memory the collector
// measured, each file's universe as units, each test's lines and units per
// file version, and its direct targets.
func writeFootprints(tx *store.Tx, rw *store.RunWriter, fs *files, doc *footprint.Doc, tests []store.Test) error {
	have := map[string]bool{}
	for i, t := range tests {
		have[t.Key] = true
		if ft := doc.Tests[t.Key]; ft != nil {
			tests[i].Peak = ft.Peak
		}
	}
	ids := make([]string, 0, len(doc.Tests))
	for id := range doc.Tests {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !have[id] && !strings.HasPrefix(id, ".coderefinery/") {
			tests = append(tests, store.Test{Key: id, Status: store.TestPass, Peak: doc.Tests[id].Peak})
			have[id] = true
		}
	}
	if err := rw.Tests(tests); err != nil {
		return err
	}
	paths := make([]string, 0, len(doc.Files))
	for p := range doc.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	fvs, ords := map[string]int64{}, map[string]map[string]int{}
	for _, p := range paths {
		fv, ok, err := fs.version(tx, p)
		if err != nil {
			return err
		}
		if !ok || strings.HasPrefix(p, ".coderefinery/") {
			continue
		}
		fvs[p] = fv
		if ords[p], err = tx.Units(fv, storeUnits(doc.Files[p].Units)); err != nil {
			return err
		}
	}
	var fps []store.Footprint
	var targets []store.Target
	for _, id := range ids {
		if !have[id] {
			continue
		}
		t := doc.Tests[id]
		covered := make([]string, 0, len(t.Covered))
		for p := range t.Covered {
			covered = append(covered, p)
		}
		sort.Strings(covered)
		for _, p := range covered {
			fv, ok := fvs[p]
			if !ok {
				continue
			}
			c := t.Covered[p]
			fps = append(fps, store.Footprint{Test: id, FileVersion: fv, Lines: bitsOf(c.Lines), Units: unitBits(ords[p], c.Units),
				SetupLines: bitsOf(c.SetupLines), SetupUnits: unitBits(ords[p], c.SetupUnits)})
		}
		seen := map[[2]int64]bool{}
		for _, g := range t.Targets {
			fv, ok := fvs[g.File]
			if !ok || seen[[2]int64{fv, int64(g.Line)}] {
				continue
			}
			seen[[2]int64{fv, int64(g.Line)}] = true
			targets = append(targets, store.Target{Test: id, FileVersion: fv, Line: g.Line, Name: g.Name})
		}
	}
	if err := rw.Footprints(fps); err != nil {
		return err
	}
	return rw.Targets(targets)
}

// layerWrites turns an outcome into the runs to write.
func layerWrites(env Env, p *Plan, o outcome, fs *files, opts runOptions) []layerWrite {
	var out []layerWrite
	var tests []store.Test
	res := layerWrite{layer: store.Results, status: store.RunOK, options: opts.results, note: p.Note}
	switch {
	case o.results == nil:
		res.status, res.note = store.RunError, joinNotes(o.resultErr, exitNote(o.exit), p.Note)
	case o.results.BuildFailed:
		tests = storeTests(o.results, o.flaky)
		res.status, res.note = store.RunFailed, joinNotes("the build or collection failed", p.Note)
	default:
		tests = storeTests(o.results, o.flaky)
		if f := failing(o.results, o.flaky); len(f) > 0 {
			res.status = store.RunFailed
			res.note = joinNotes(fmt.Sprintf("%d failing: %s", len(f), strings.Join(firstN(f, 3), ", ")), p.Note)
		} else if o.exit != 0 && len(o.flaky) == 0 { // B2: the runner failed without naming a case
			res.status = store.RunFailed
			res.note = joinNotes(fmt.Sprintf("the runner exited %d with no failing test: %s", o.exit, o.tail), p.Note)
		}
	}
	var logs []store.Log
	if env.Level.Logs {
		entries, dropped := callLogs(env, p, o, fs.tree)
		logs = append(storeLogs(entries), o.carriedLogs...)
		if dropped > 0 {
			res.note = joinNotes(res.note, fmt.Sprintf("logs: %d %s past %d entries per test not stored", dropped,
				plural(dropped, "message", "messages"), logged.MaxEntries))
		}
	}
	res.write = func(_ *store.Tx, rw *store.RunWriter) (string, error) {
		if err := rw.Tests(tests); err != nil {
			return "", err
		}
		return "", rw.Logs(logs)
	}
	out = append(out, res)
	if p.Coverage != nil {
		cov := layerWrite{layer: store.Coverage, status: store.RunOK, options: opts.coverage}
		if o.coverage == nil {
			cov.status, cov.note = store.RunError, "no coverage: "+o.covErr
			cov.write = noWrite
		} else {
			cov.note = o.coverage.Note
			c := o.coverage
			cov.write = func(tx *store.Tx, rw *store.RunWriter) (string, error) {
				skipped, err := writeCoverage(tx, rw, fs, c)
				if skipped > 0 {
					return fmt.Sprintf("%d reported files no longer exist", skipped), err
				}
				return "", err
			}
		}
		out = append(out, cov)
	}
	if env.Level.PerTest && p.Footprints != nil && o.results != nil {
		fp := layerWrite{layer: store.Footprints, status: store.RunOK, options: opts.footprints}
		doc, err := p.Footprints()
		if noTests(o.results) {
			if err != nil {
				doc, err = &footprint.Doc{Format: footprint.Format, Language: env.Module.Lang, Module: env.Module.Rel,
					Files: map[string]*footprint.File{}, Tests: map[string]*footprint.Test{}}, nil
			}
			doc.Note = joinNotes(doc.Note, noTestsNote)
		}
		if err != nil {
			fp.status, fp.note = store.RunError, "no footprints: "+err.Error()
			fp.write = noWrite
		} else {
			// beside the raw reports: kept with --keep-raw, else cleared with them
			if err := footprint.Write(filepath.Join(env.Out, footprint.FileName), doc); err != nil {
				fp.note = joinNotes(fp.note, "footprints.json not written: "+err.Error())
			}
			fp.note = joinNotes(fp.note, doc.Note)
			fp.write = func(tx *store.Tx, rw *store.RunWriter) (string, error) {
				return "", writeFootprints(tx, rw, fs, doc, append([]store.Test(nil), tests...))
			}
		}
		out = append(out, fp)
	}
	for _, l := range p.missingLayers() {
		out = append(out, layerWrite{layer: l, status: store.RunError, options: opts.of(l), note: p.Missing[l], write: noWrite})
	}
	return out
}

func noWrite(*store.Tx, *store.RunWriter) (string, error) { return "", nil }

func exitNote(code int) string {
	if code == 0 {
		return ""
	}
	return fmt.Sprintf("exit %d", code)
}

func joinNotes(notes ...string) string {
	var kept []string
	for _, n := range notes {
		if n = strings.TrimSpace(n); n != "" {
			kept = append(kept, n)
		}
	}
	return strings.Join(kept, "; ")
}

func firstN(list []string, n int) []string {
	if len(list) <= n {
		return list
	}
	return append(append([]string(nil), list[:n]...), fmt.Sprintf("… %d more", len(list)-n))
}
