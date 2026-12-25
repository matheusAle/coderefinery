package assay

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/react"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// CrapSummary is the crap section's numbers (what is not a finding).
type CrapSummary struct {
	Functions    int     `json:"functions"`     // rows scored (React entries count one each)
	Over         int     `json:"over"`          // at or over the threshold: the findings
	WithCoverage int     `json:"with_coverage"` // rows whose coverage was judged
	Threshold    float64 `json:"threshold"`
	Split        bool    `json:"react_split"`
	// Suites are the suites whose coverage the union holds ("project
	// suite"), E2E the e2e suites shown apart (design-monorepo §11.5).
	Suites []string `json:"suites,omitempty"`
	E2E    []string `json:"e2e,omitempty"`
	// Notes say where the union is approximate (JaCoCo branch counts and
	// method counters across suites, design-monorepo §8.2).
	Notes []string `json:"notes,omitempty"`
}

// CrapDetail is a crap finding's detail: crapper's row (ns, name, cc,
// coverage %, CRAP; coverage and crap null when not judged) plus where it
// is and, for a React entry, its kind (component, hook, callback, handler).
type CrapDetail struct {
	NS        string   `json:"ns"`
	Name      string   `json:"name"`
	CC        int      `json:"cc"`
	Coverage  *float64 `json:"coverage"`
	Crap      *float64 `json:"crap"`
	Language  string   `json:"language"`
	StartLine int      `json:"start_line"`
	EndLine   int      `json:"end_line"`
	Kind      string   `json:"kind,omitempty"`
	// Approx: the coverage is the counters of one of several suites that
	// cover the method (Java method counters do not union).
	Approx bool `json:"approx,omitempty"`
}

// tsAnalysis is the React analysis of the selected TS/JS files, by path.
type tsAnalysis struct {
	units   map[string][]react.Unit
	entries map[string][]react.Entry
}

// typescript is the React analysis of the crap selection's TS/JS files
// (computed once: crap's split, jsx unit names and the react section share it).
func (w *work) typescript() (tsAnalysis, error) {
	if w.tsDone {
		return w.ts, nil
	}
	abs, _, err := w.selected(crapSelection(w.root))
	if err != nil {
		return w.ts, err
	}
	var files []string
	for _, f := range abs {
		if discover.LanguageOf(f) == "typescript" {
			files = append(files, f)
		}
	}
	units, entries, err := react.Analyze(files, w.root)
	if err != nil {
		return w.ts, err
	}
	w.ts = tsAnalysis{units: map[string][]react.Unit{}, entries: map[string][]react.Entry{}}
	for _, u := range units {
		w.ts.units[u.Path] = append(w.ts.units[u.Path], u)
	}
	for _, e := range entries {
		w.ts.entries[e.Path] = append(w.ts.entries[e.Path], e)
	}
	w.tsDone = true
	return w.ts, nil
}

func crapSelection(root string) func([]string) ([]string, error) {
	return func(positionals []string) ([]string, error) {
		return crap.SelectFiles(crap.Options{ProjectRoot: root, Positionals: positionals})
	}
}

// crapRow is one scored row: a crapper function or a React entry.
type crapRow struct {
	fn   model.Function
	kind string // React entry kind, "" for a crapper row
}

// rowsOf is a file's rows: crapper's functions, with React units replaced
// by their entries when split (design-react §3).
func rowsOf(fns []model.Function, entries []react.Entry, split bool) []crapRow {
	var rows []crapRow
	var units [][2]int
	if split {
		for _, e := range entries {
			if e.Kind == react.KindComponent || e.Kind == react.KindHook {
				units = append(units, [2]int{e.StartLine, e.EndLine})
			}
		}
	}
	for _, fn := range fns {
		inUnit := false
		for _, u := range units {
			inUnit = inUnit || fn.StartLine >= u[0] && fn.EndLine <= u[1]
		}
		if !inUnit {
			rows = append(rows, crapRow{fn: fn})
		}
	}
	if split {
		for _, e := range entries {
			rows = append(rows, crapRow{kind: e.Kind, fn: model.Function{Name: e.Name, Namespace: e.Namespace,
				Complexity: e.Complexity, StartLine: e.StartLine, EndLine: e.EndLine, Path: e.Path, Language: "typescript"}})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].fn.StartLine < rows[j].fn.StartLine })
	return rows
}

func (w *work) crap(ctx context.Context, res *Result) (sectionOut, error) {
	var out sectionOut
	abs, rel, err := w.selected(crapSelection(w.root))
	if err != nil {
		return out, err
	}
	split := w.opts.Config.React.Split
	var ts tsAnalysis
	if split {
		if ts, err = w.typescript(); err != nil {
			return out, err
		}
	}
	threshold := w.opts.Config.Thresholds.Crap
	sum := CrapSummary{Threshold: threshold, Split: split}
	missing, stale := 0, 0
	anyApprox := false
	var why []string       // per file without coverage: why its module has none
	var uncovered []string // files no stored suite covers
	for i, path := range abs {
		language := discover.LanguageOf(path)
		text, err := source.Read(path)
		if err != nil {
			return out, err
		}
		fns, err := crap.FunctionsInFile(language, text, rel[i], w.root)
		if err != nil {
			continue // a file the reader rejects contributes nothing (DEVIATIONS A2)
		}
		out.files = append(out.files, rel[i])
		rows := rowsOf(fns, ts.entries[rel[i]], split && language == "typescript")
		state, u, m, err := w.cov.file(ctx, rel[i], language)
		if err != nil {
			return out, err
		}
		var pcts []float64
		var approx []bool
		switch state {
		case covJudged:
			raw, err := readSource(w.root, rel[i])
			if err != nil {
				return out, err
			}
			scored := make([]model.Function, len(rows))
			for j, r := range rows {
				scored[j] = r.fn
			}
			if pcts, approx, err = w.cov.percents(ctx, rel[i], language, raw, u, scored); err != nil {
				return out, err
			}
			if u != nil && u.note != "" && !slices.Contains(sum.Notes, u.note) {
				sum.Notes = append(sum.Notes, u.note)
			}
		case covStale:
			stale++
		default:
			missing++
			if m == nil && w.cov.snap != nil { // coverage is stored, but no suite's holds the file
				uncovered = append(uncovered, rel[i])
			} else {
				why = append(why, whyNone(m))
			}
		}
		names := map[string]int{}
		for j, r := range rows {
			sum.Functions++
			var cov *float64
			if pcts != nil {
				cov = &pcts[j]
				sum.WithCoverage++
				anyApprox = anyApprox || approx[j]
			}
			e := crap.MakeEntry(r.fn, cov)
			value := float64(e.Complexity)
			if e.Crap != nil {
				value = *e.Crap
			}
			name, same := r.fn.Name, r.fn.Namespace+"\x00"+r.fn.Name
			if names[same]++; names[same] > 1 { // a second function of one name (Go init, Java overloads) in source order
				name += "#" + strconv.Itoa(names[same])
			}
			out.crap = append(out.crap, store.CrapRow{Path: rel[i], NS: r.fn.Namespace, Name: name, StartLine: r.fn.StartLine,
				EndLine: r.fn.EndLine, CC: e.Complexity, Coverage: e.Coverage, Crap: e.Crap, Kind: r.kind})
			if value < threshold {
				continue
			}
			sum.Over++
			detail, err := json.Marshal(CrapDetail{NS: e.Namespace, Name: e.Name, CC: e.Complexity, Coverage: e.Coverage, Crap: e.Crap,
				Language: language, StartLine: r.fn.StartLine, EndLine: r.fn.EndLine, Kind: r.kind, Approx: approx != nil && approx[j]})
			if err != nil {
				return out, err
			}
			out.findings = append(out.findings, findings.Finding{Key: findings.CrapKey(rel[i], r.fn.Namespace, name),
				File: rel[i], Line: r.fn.StartLine, Value: value, Threshold: threshold, Over: true, Detail: detail})
		}
	}
	layers := []store.Layer{store.Coverage}
	if !w.cov.results {
		layers = []store.Layer{store.Results, store.Coverage}
	}
	why = append(why, notMeasured(uncovered)...)
	if missing > 0 || stale > 0 {
		call, err := w.call(ctx)
		if err != nil {
			return out, err
		}
		switch {
		case missing > 0:
			out.notJudged = append(out.notJudged, report.MissingWhy(findings.Assay, SectionCrap, call,
				map[store.Layer]string{store.Coverage: joinWhy(why)}, layers...))
		case stale > 0:
			out.notJudged = append(out.notJudged, report.Stale(findings.Assay, SectionCrap,
				fmt.Sprintf("%d %s changed since measure", stale, plural(stale, "file", "files")), call, store.Coverage))
		}
	}
	sum.Suites, sum.E2E = w.cov.suites()
	if anyApprox {
		sum.Notes = append(sum.Notes, ApproxNote)
	}
	res.Crap = sum
	return out, nil
}

// ApproxNote is the note of CRAP rows marked approx.
const ApproxNote = "approx: Java method counters do not union across suites; the suite with the most covered instructions is used"

// whyNone is why a project has no coverage ("python .: <its error run's
// note>"), "" when unknown (no coverage run, or one without a note).
func whyNone(m *CoverageRun) string {
	if m == nil || m.Note == "" {
		return ""
	}
	return m.Lang + " " + m.Project + ": " + m.Note
}

// NoSuiteHint is the call that measures a file no stored suite covers
// (design-monorepo §4.1): measure discovers nothing, so a project without a
// call is never measured.
const NoSuiteHint = "add a measure call for it: coderefinery measure --project DIR --suite NAME -- <command>"

// notMeasured is the reason of the files no stored suite covers, naming
// them (the first three and how many more) and the call that measures
// them; nil when there are none.
func notMeasured(files []string) []string {
	if len(files) == 0 {
		return nil
	}
	if n := len(files); n > 3 {
		files = append(files[:3:3], fmt.Sprintf("and %d more", n-3))
	}
	return []string{fmt.Sprintf("not measured (no suite covers it): %s; %s", strings.Join(files, ", "), NoSuiteHint)}
}

// joinWhy is the distinct reasons joined by "; ", "" when one is unknown
// (the reason then names the measure command instead).
func joinWhy(why []string) string {
	var out []string
	for _, w := range why {
		if w == "" {
			return ""
		}
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return strings.Join(out, "; ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return fmt.Errorf("no detail")
	}
	return json.Unmarshal(raw, v)
}
