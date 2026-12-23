// Package footprint is per-test footprints (docs/design-footprints.md): what
// each test executes (lines and branch arms, blocks, regions or probes) and
// which functions its body calls directly, crossed with the kill matrix of
// the stored mutants. Collectors (one per language) build the doc measure
// stores; the analysis refine runs and the arm -> tests index are
// language-agnostic.
package footprint

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Format is the version of the standard footprints file.
const Format = 1

// FileName is the doc measure keeps under .coderefinery/work/raw/<slug>/ with --keep-raw.
const FileName = "footprints.json"

// Granularities: what a unit is. Only "branch" names an arm of a branch point.
const (
	GranBranch      = "branch"       // coverage.py arcs, Istanbul arms, llvm-cov --branch
	GranBlock       = "block"        // Go coverprofile blocks
	GranRegion      = "region"       // llvm-cov code regions
	GranProbe       = "probe"        // JaCoCo probes (control-flow edges)
	GranBranchCount = "branch-count" // a line and how many of its arms ran, not which
	GranLine        = "line"         // lines only, no unit (coverage.py without per-test arcs or a branch report)
)

// Target kinds: what a test's direct target names.
const (
	TargetFunction = "function" // a function or method, located by a line inside it
	TargetFile     = "file"     // every function of a source file (JS/TS heuristics, Go package files)
)

// Doc is one collector's output: one module of one language.
type Doc struct {
	Format      int              `json:"format"`
	Language    string           `json:"language"`
	Module      string           `json:"module"`      // module dir relative to the repo root, "." at the root
	Tool        string           `json:"tool"`        // what measured it, e.g. "coverage.py 7.17.1"
	Granularity string           `json:"granularity"` // default granularity of the files
	Targets     string           `json:"targets"`     // TargetFunction or TargetFile
	Files       map[string]*File `json:"files"`       // repo-relative POSIX source path -> its universe
	Tests       map[string]*Test `json:"tests"`       // canonical test id (internal/testresult) -> footprint
	Note        string           `json:"-"`           // how the collector degraded (one line for stderr), never written
}

// File is the measurable universe of one source file. Test files are never
// listed.
type File struct {
	Granularity string `json:"granularity,omitempty"` // overrides Doc.Granularity
	Lines       []int  `json:"lines"`                 // executable lines, ascending
	Units       []Unit `json:"units"`                 // every arm/block/region/probe, in line order
}

// Unit is one measurable arm, block, region or probe. ID is unique in its
// file and stable while the file does not change.
type Unit struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`               // arc|block|region|branch|probe
	Line      int    `json:"line"`               // 1-based line the tool locates it at (an arc: its from line)
	Column    int    `json:"col,omitempty"`      // 1-based, 0 when the tool has none
	EndLine   int    `json:"end_line,omitempty"` // blocks and regions
	EndColumn int    `json:"end_col,omitempty"`
	To        int    `json:"to,omitempty"`  // arc: the target line; negative = leaves the code object starting at -to
	Arm       int    `json:"arm,omitempty"` // typed branches: arm k (1-based) of Of
	Of        int    `json:"of,omitempty"`
	Type      string `json:"type,omitempty"` // typed branches: the tool's branch point type (Istanbul: if, cond-expr, binary-expr, switch, default-arg)
}

// Test is one test's footprint.
type Test struct {
	Covered map[string]*Covered `json:"covered"` // source file -> what the test executed there
	Targets []Target            `json:"targets"` // functions (or files) the test's body calls directly
	// Peak is the test's process at its largest, resident bytes (peak.go),
	// where the collector runs each test in a process of its own; 0 = not
	// measured.
	Peak int64 `json:"peak,omitempty"`
}

// Covered is what one test executed in one file: units by ID.
// SetupLines and SetupUnits are the subsets of Lines and Units only the
// test's fixtures executed (pytest setup/teardown), never its own body;
// omitted when empty (collectors without phases never set them).
type Covered struct {
	Lines      []int    `json:"lines"`
	Units      []string `json:"units"`
	SetupLines []int    `json:"setup_lines,omitempty"`
	SetupUnits []string `json:"setup_units,omitempty"`
}

// Target is a direct target. Line is a line inside the function (Python:
// the code object's first line, which is the decorator line of a decorated
// function); Line 0 names the whole file.
type Target struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
	Name string `json:"name,omitempty"`
}

// GranularityOf is a file's granularity.
func (d *Doc) GranularityOf(file string) string {
	if f := d.Files[file]; f != nil && f.Granularity != "" {
		return f.Granularity
	}
	return d.Granularity
}

// Write writes doc as compact JSON (map keys sorted, so the bytes are
// deterministic), sorting every list first.
func Write(path string, doc *Doc) error {
	doc.Format = Format
	for _, f := range doc.Files {
		f.Lines = nonNil(f.Lines)
		f.Units = nonNil(f.Units)
		sort.Ints(f.Lines)
		sort.SliceStable(f.Units, func(i, j int) bool { return unitLess(f.Units[i], f.Units[j]) })
	}
	for _, t := range doc.Tests {
		t.Targets = nonNil(t.Targets)
		if t.Covered == nil {
			t.Covered = map[string]*Covered{}
		}
		for _, c := range t.Covered {
			c.Lines, c.Units = nonNil(c.Lines), nonNil(c.Units)
			sort.Ints(c.Lines)
			sort.Strings(c.Units)
			sort.Ints(c.SetupLines)
			sort.Strings(c.SetupUnits)
		}
		sort.Slice(t.Targets, func(i, j int) bool {
			a, b := t.Targets[i], t.Targets[j]
			if a.File != b.File {
				return a.File < b.File
			}
			return a.Line < b.Line
		})
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o666)
}

// nonNil makes an empty list encode as [] rather than null.
func nonNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

func unitLess(a, b Unit) bool {
	if a.Line != b.Line {
		return a.Line < b.Line
	}
	if a.Column != b.Column {
		return a.Column < b.Column
	}
	if a.To != b.To {
		return a.To < b.To
	}
	return a.ID < b.ID
}

// Read reads a standard footprints file.
func Read(path string) (*Doc, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc Doc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if doc.Format != Format {
		return nil, fmt.Errorf("%s: footprints format %d, want %d", path, doc.Format, Format)
	}
	if doc.Files == nil {
		doc.Files = map[string]*File{}
	}
	if doc.Tests == nil {
		doc.Tests = map[string]*Test{}
	}
	return &doc, nil
}
