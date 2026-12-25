// Package export is `coderefinery export` (docs/design-cli.md §2.6): one
// snapshot of the store as one JSON document (--json), a compacted copy of
// the whole store for ad-hoc SQL (--sqlite), and a gzipped
// single-snapshot store for CI caches (--bundle, a file or an HTTP PUT).
//
// The JSON document is the shared envelope of internal/report:
//
//	{"schema": 1, "command": "export", "snapshot": {...},
//	 "sections": {"runs": [Run...], "layers": Layers},
//	 "findings": [findings.Finding...], "not_judged": [report.NotJudged...]}
//
// Every row of a layer names the run it belongs to ("run"); runs name
// their module, layer, status and whether the snapshot carried them.
package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/coderefinery-dev/coderefinery/internal/logged"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// Run is one run of the snapshot.
type Run struct {
	ID        int64           `json:"id"`
	Module    string          `json:"module"` // dir relative to the root, "." the root
	Lang      string          `json:"lang"`
	Runner    string          `json:"runner"` // pytest, go, vitest ...
	Suite     string          `json:"suite"`  // the (project, suite) the run belongs to; "test" for a run stored without one
	Kind      string          `json:"kind"`   // the suite's kind ("" inferred per file)
	Layer     store.Layer     `json:"layer"`
	Status    store.RunStatus `json:"status"`
	Note      string          `json:"note"`
	Seconds   float64         `json:"seconds"`
	Carried   bool            `json:"carried"` // linked from an earlier snapshot, not measured for this one
	InputHash string          `json:"input_hash"`
	Producer  int             `json:"producer"`
	Options   json.RawMessage `json:"options"`
	Tool      string          `json:"tool"` // coderefinery version that measured it
	Created   string          `json:"created"`
}

// Layers is every measured row of the snapshot, by layer.
type Layers struct {
	Results    []Result    `json:"results"`
	Coverage   []Coverage  `json:"coverage"`
	Methods    []Method    `json:"methods"`
	Footprints []Footprint `json:"footprints"`
	Targets    []Target    `json:"targets"`
	Mutants    []Mutant    `json:"mutants"`
	Renders    []Render    `json:"renders"`
	Logs       []Log       `json:"logs"` // what the passing tests of the results runs logged (schema 11)
}

// Log is one signature a test logged (results layer, store.Log).
type Log struct {
	Run       int64  `json:"run"`
	Test      string `json:"test"` // canonical test id; "(suite)" for output no test owns
	Kind      string `json:"kind"` // error, warning or swallowed
	Signature string `json:"signature"`
	Sample    string `json:"sample"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line,omitempty"`
	Count     int    `json:"count"`
}

// Result is one test case (results layer).
type Result struct {
	Run      int64            `json:"run"`
	Key      string           `json:"key"` // canonical test id
	Locator  string           `json:"locator"`
	File     string           `json:"file"`
	Suite    []string         `json:"suite"`
	Name     string           `json:"name"`
	Base     string           `json:"base"`
	Parent   bool             `json:"parent"`
	Status   store.TestStatus `json:"status"`
	Duration float64          `json:"duration"`
	Flaky    bool             `json:"flaky"`
	Failure  string           `json:"failure,omitempty"`
}

// Coverage is one file's coverage (coverage layer): executable and hit
// lines, and how many of the tool's units (arms, blocks, regions) ran.
type Coverage struct {
	Run         int64  `json:"run"`
	File        string `json:"file"`
	Granularity string `json:"granularity"`
	Lines       []int  `json:"lines"` // executable
	Hit         []int  `json:"hit"`
	Units       int    `json:"units"`
	Taken       int    `json:"taken"`
	Parsed      bool   `json:"parsed,omitempty"` // Lines are coderefinery's parser's: the tool never loaded the file
}

// Method is a JaCoCo / Cloverage method counter (coverage layer).
type Method struct {
	Run     int64  `json:"run"`
	File    string `json:"file"`
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Covered int    `json:"covered"`
	Missed  int    `json:"missed"`
}

// Footprint is the lines (and unit ordinals) one test executed in one file;
// SetupLines and SetupUnits are the part only its fixtures ran (schema 2).
type Footprint struct {
	Run        int64  `json:"run"`
	Test       string `json:"test"`
	File       string `json:"file"`
	Lines      []int  `json:"lines"`
	Units      []int  `json:"units"`
	SetupLines []int  `json:"setup_lines"`
	SetupUnits []int  `json:"setup_units"`
}

// Target is a function a test calls directly (line 0: the whole file).
type Target struct {
	Run      int64  `json:"run"`
	Test     string `json:"test"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Name     string `json:"name"`
	Resolved bool   `json:"resolved"` // matched to a stored function
}

// Mutant is one mutation site and its outcome (mutants layer), with the
// function it is in. This is what the value oracle compares with
// upstream mutator (harness/cmd/oracle, store adapter).
type Mutant struct {
	Run         int64         `json:"run"`
	File        string        `json:"file"`
	NS          string        `json:"ns"`
	Form        string        `json:"form"`
	Line        int           `json:"line"`
	StartByte   int           `json:"start_byte"`
	EndByte     int           `json:"end_byte"`
	Op          string        `json:"op"`
	Original    string        `json:"original"`
	Replacement string        `json:"replacement"`
	Label       string        `json:"label"` // React operators' description; "" for upstream's operators
	Outcome     store.Outcome `json:"outcome"`
	Sentinel    string        `json:"sentinel"` // "", "<timeout>", "<memory>", "<build>"
	KilledBy    []string      `json:"killed_by"`
	Narrowed    bool          `json:"narrowed"`
	Carried     bool          `json:"carried"` // outcome carried from an earlier run (§3.5)
}

// Render is one component's render profile (renders layer).
type Render struct {
	Run       int64   `json:"run"`
	File      string  `json:"file"`
	NS        string  `json:"ns"`
	Component string  `json:"component"`
	Renders   int     `json:"renders"`
	Mounts    int     `json:"mounts"`
	Updates   int     `json:"updates"`
	TotalMs   float64 `json:"total_ms"`
	MaxMs     float64 `json:"max_ms"`
}

// ErrNoSnapshot is returned by Resolve when the store has no snapshot of
// the working tree (or no snapshot of the given id).
var ErrNoSnapshot = errors.New("no snapshot")

// Resolve picks the snapshot to export: id when > 0, else the working
// tree's (the snapshot measure, assay and refine write for the files as
// they are now).
func Resolve(ctx context.Context, s *store.Store, root string, id int64) (store.Snapshot, error) {
	if id > 0 {
		snap, ok, err := s.SnapshotByID(ctx, id)
		if err == nil && !ok {
			err = fmt.Errorf("%w %d in the store", ErrNoSnapshot, id)
		}
		return snap, err
	}
	tree, err := measure.ReadTree(root)
	if err != nil {
		return store.Snapshot{}, err
	}
	snap, ok, err := s.FindSnapshot(ctx, tree.Commit, tree.Hash)
	if err == nil && !ok {
		err = fmt.Errorf("%w of the working tree (tree %s): run coderefinery measure --project DIR --suite NAME -- <command>, or pass --snapshot ID", ErrNoSnapshot,
			report.ShortHash(tree.Hash))
	}
	return snap, err
}

// Document is the JSON document of one snapshot.
func Document(ctx context.Context, s *store.Store, snap store.Snapshot) (*report.Doc, error) {
	runs, err := s.Runs(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	doc := report.NewDoc("export", report.SnapshotOf(snap))
	outRuns := make([]Run, 0, len(runs))
	layers := Layers{Results: []Result{}, Coverage: []Coverage{}, Methods: []Method{}, Footprints: []Footprint{},
		Targets: []Target{}, Mutants: []Mutant{}, Renders: []Render{}, Logs: []Log{}}
	ids, err := s.SnapshotTestIDs(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		outRuns = append(outRuns, runOf(r))
		before := counts(layers)
		if err := addLayer(ctx, s, r, &layers); err != nil {
			return nil, fmt.Errorf("run %d (%s %s %s): %w", r.ID, r.Module.Lang, r.Module.Dir, r.Key.Layer, err)
		}
		readIDs(&layers, before, func(key string) string { return ids.ID(r, key) })
	}
	doc.Sections["runs"] = outRuns
	doc.Sections["layers"] = layers
	if doc.Findings, err = s.Findings(ctx, snap.ID); err != nil {
		return nil, err
	}
	nj, err := s.NotJudged(ctx, snap.ID)
	if err != nil {
		return nil, err
	}
	doc.NotJudged = report.FromStoreAll(nj)
	return doc, nil
}

func runOf(r store.Run) Run {
	opts := json.RawMessage(r.Key.Options)
	if !json.Valid(opts) {
		opts, _ = json.Marshal(r.Key.Options)
	}
	created := ""
	if !r.Created.IsZero() {
		created = r.Created.UTC().Format("2006-01-02T15:04:05Z")
	}
	return Run{ID: r.ID, Module: r.Module.Dir, Lang: r.Module.Lang, Runner: r.Module.Tool, Suite: r.Suite.Name, Kind: r.Suite.Kind,
		Layer: r.Key.Layer, Status: r.Status,
		Note: r.Note, Seconds: r.Seconds, Carried: r.Carried, InputHash: r.Key.InputHash, Producer: r.Key.Producer,
		Options: opts, Tool: r.Tool, Created: created}
}

// rowCounts are the lengths of the layers that name tests.
type rowCounts struct{ results, footprints, targets, mutants, logs int }

func counts(l Layers) rowCounts {
	return rowCounts{len(l.Results), len(l.Footprints), len(l.Targets), len(l.Mutants), len(l.Logs)}
}

// readIDs gives the rows a run added (after from) their test ids as the
// snapshot reads them (store.TestIDs: " @<suite>" on a key two suites of
// one project share).
func readIDs(l *Layers, from rowCounts, id func(string) string) {
	for i := from.results; i < len(l.Results); i++ {
		l.Results[i].Key = id(l.Results[i].Key)
	}
	for i := from.footprints; i < len(l.Footprints); i++ {
		l.Footprints[i].Test = id(l.Footprints[i].Test)
	}
	for i := from.targets; i < len(l.Targets); i++ {
		l.Targets[i].Test = id(l.Targets[i].Test)
	}
	for i := from.logs; i < len(l.Logs); i++ {
		if l.Logs[i].Test != logged.SuiteTest {
			l.Logs[i].Test = id(l.Logs[i].Test)
		}
	}
	for i := from.mutants; i < len(l.Mutants); i++ {
		for k, t := range l.Mutants[i].KilledBy {
			l.Mutants[i].KilledBy[k] = id(t)
		}
	}
}

// addLayer appends run r's rows to the layer it measured.
func addLayer(ctx context.Context, s *store.Store, r store.Run, l *Layers) error {
	switch r.Key.Layer {
	case store.Results:
		return addResults(ctx, s, r.ID, l)
	case store.Coverage:
		return addCoverage(ctx, s, r.ID, l)
	case store.Footprints:
		return addFootprints(ctx, s, r.ID, l)
	case store.Mutants:
		return addMutants(ctx, s, r.ID, l)
	case store.Renders:
		return addRenders(ctx, s, r.ID, l)
	}
	return nil
}

func addResults(ctx context.Context, s *store.Store, run int64, l *Layers) error {
	tests, err := s.Tests(ctx, run)
	if err != nil {
		return err
	}
	for _, t := range tests {
		l.Results = append(l.Results, Result{Run: run, Key: t.Key, Locator: t.Locator, File: t.File, Suite: list(t.Suite),
			Name: t.Name, Base: t.Base, Parent: t.Parent, Status: t.Status, Duration: t.Duration, Flaky: t.Flaky, Failure: t.Failure})
	}
	logs, err := s.Logs(ctx, run)
	for _, g := range logs {
		l.Logs = append(l.Logs, Log{Run: run, Test: g.Test, Kind: g.Kind, Signature: g.Signature, Sample: g.Sample, File: g.File,
			Line: g.Line, Count: g.Count})
	}
	return err
}

func addCoverage(ctx context.Context, s *store.Store, run int64, l *Layers) error {
	files, err := s.Coverage(ctx, run)
	if err != nil {
		return err
	}
	for _, f := range files {
		l.Coverage = append(l.Coverage, Coverage{Run: run, File: f.Path, Granularity: f.Granularity, Lines: list(f.Exec.Ints()),
			Hit: list(f.Hit.Ints()), Units: f.Units.Count(), Taken: f.Taken.Count(), Parsed: f.Parsed})
	}
	methods, err := s.Methods(ctx, run)
	if err != nil {
		return err
	}
	paths, err := s.FilePaths(ctx, fileVersions(methods, func(m store.Method) int64 { return m.FileVersion }))
	if err != nil {
		return err
	}
	for _, m := range methods {
		l.Methods = append(l.Methods, Method{Run: run, File: paths[m.FileVersion], Name: m.Name, Line: m.Line,
			Covered: m.Covered, Missed: m.Missed})
	}
	return nil
}

func addFootprints(ctx context.Context, s *store.Store, run int64, l *Layers) error {
	fps, err := s.Footprints(ctx, run)
	if err != nil {
		return err
	}
	for _, f := range fps {
		l.Footprints = append(l.Footprints, Footprint{Run: run, Test: f.Test, File: f.Path, Lines: list(f.Lines.Ints()),
			Units: list(f.Units.Ints()), SetupLines: list(f.SetupLines.Ints()), SetupUnits: list(f.SetupUnits.Ints())})
	}
	targets, err := s.Targets(ctx, run)
	if err != nil {
		return err
	}
	paths, err := s.FilePaths(ctx, fileVersions(targets, func(t store.Target) int64 { return t.FileVersion }))
	if err != nil {
		return err
	}
	for _, t := range targets {
		l.Targets = append(l.Targets, Target{Run: run, Test: t.Test, File: paths[t.FileVersion], Line: t.Line, Name: t.Name,
			Resolved: t.Func != 0})
	}
	return nil
}

// addMutants appends the run's mutants with their function's file, ns and
// form, in file, start byte, site order.
func addMutants(ctx context.Context, s *store.Store, run int64, l *Layers) error {
	ms, err := s.Mutants(ctx, run)
	if err != nil {
		return err
	}
	funcs, err := s.MutantFuncs(ctx, run)
	if err != nil {
		return err
	}
	rows := make([]Mutant, 0, len(ms))
	for _, m := range ms {
		f, ok := funcs[m.Func]
		if !ok {
			return fmt.Errorf("mutant %d: no function %d", m.ID, m.Func)
		}
		rows = append(rows, Mutant{Run: run, File: f.Path, NS: f.Namespace, Form: f.Form, Line: m.Line, StartByte: m.StartByte,
			EndByte: m.EndByte, Op: m.Op, Original: m.Original, Replacement: m.Replacement, Label: m.Label, Outcome: m.Outcome,
			Sentinel: m.Sentinel, KilledBy: list(m.KilledBy), Narrowed: m.Narrowed, Carried: m.CarriedFrom != 0})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.StartByte != b.StartByte {
			return a.StartByte < b.StartByte
		}
		if a.EndByte != b.EndByte {
			return a.EndByte < b.EndByte
		}
		return a.Replacement < b.Replacement
	})
	l.Mutants = append(l.Mutants, rows...)
	return nil
}

func addRenders(ctx context.Context, s *store.Store, run int64, l *Layers) error {
	rs, err := s.Renders(ctx, run)
	for _, r := range rs {
		l.Renders = append(l.Renders, Render{Run: run, File: r.Path, NS: r.Namespace, Component: r.Component, Renders: r.Renders,
			Mounts: r.Mounts, Updates: r.Updates, TotalMs: r.TotalMs, MaxMs: r.MaxMs})
	}
	return err
}

func fileVersions[T any](rows []T, fv func(T) int64) []int64 {
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, fv(r))
	}
	return out
}

// list is v, or an empty list for nil, so JSON prints [] and never null.
func list[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
