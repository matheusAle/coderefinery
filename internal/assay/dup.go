package assay

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/crap"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/dry"
	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/react"
	"github.com/coderefinery-dev/coderefinery/internal/source"
)

// PairSummary is the dry or jsx section's numbers.
type PairSummary struct {
	Pairs     int     `json:"pairs"`
	Threshold float64 `json:"threshold"`
	MinLines  int     `json:"min_lines,omitempty"`    // dry
	MinNodes  int     `json:"min_nodes"`              // dry, jsx
	MinElems  int     `json:"min_elements,omitempty"` // jsx
}

// SideDetail is one side of a dup or jsx finding. file, start_line and
// end_line are what the value oracle reads.
type SideDetail struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Ref       string `json:"ref"`                // the side in the key
	Tag       string `json:"tag,omitempty"`      // jsx: the element's tag ("" a fragment)
	Elements  int    `json:"elements,omitempty"` // jsx
	Nodes     int    `json:"nodes"`
}

// PairDetail is a dup or jsx finding's detail.
type PairDetail struct {
	A        SideDetail `json:"a"`
	B        SideDetail `json:"b"`
	Language string     `json:"language,omitempty"` // dry
}

func (w *work) dry(res *Result) (sectionOut, error) {
	var out sectionOut
	cfg := w.opts.Config
	abs, rel, err := w.selected(func(positionals []string) ([]string, error) {
		return dry.SelectFiles(dry.Options{ProjectRoot: w.root, Positionals: positionals})
	})
	if err != nil {
		return out, err
	}
	out.files = rel
	entries, _, err := dry.ScanFiles(abs, w.root, cfg.Dry.MinLines, cfg.Dry.MinNodes)
	if err != nil {
		return out, err
	}
	dups := dry.FindDuplicates(entries, cfg.Thresholds.Dry)
	refs, err := DupRefs(w.root, dups)
	if err != nil {
		return out, err
	}
	seen := map[findings.Key]bool{}
	for _, d := range dups {
		if dry.IsTestFile(d.Left.File) && dry.IsTestFile(d.Right.File) {
			continue // both sides tests: refine's dup-test
		}
		a := SideDetail{File: d.Left.File, StartLine: d.Left.StartLine, EndLine: d.Left.EndLine, Nodes: d.LeftNodes,
			Ref: refs[d.Left]}
		b := SideDetail{File: d.Right.File, StartLine: d.Right.StartLine, EndLine: d.Right.EndLine, Nodes: d.RightNodes,
			Ref: refs[d.Right]}
		key := findings.PairKey(findings.Dup, a.Ref, b.Ref)
		if seen[key] {
			continue
		}
		seen[key] = true
		detail, err := json.Marshal(PairDetail{A: a, B: b, Language: d.Language})
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, findings.Finding{Key: key, File: a.File, Line: a.StartLine, Value: d.Score,
			Threshold: cfg.Thresholds.Dry, Over: true, Detail: detail})
	}
	res.Dry = PairSummary{Pairs: len(out.findings), Threshold: cfg.Thresholds.Dry, MinLines: cfg.Dry.MinLines, MinNodes: cfg.Dry.MinNodes}
	return out, nil
}

// DupRefs names every side of dups (dryer pairs under root, repo-relative
// files): per file, SpanRefs over all of the file's dryer candidates and
// crapper's functions. assay's dup keys use it.
func DupRefs(root string, dups []dry.Duplicate) (map[dry.Span]string, error) {
	return dupRefs(root, dups, dry.Candidates, nil)
}

// TestDupRefs is DupRefs over the files' test candidates
// (dry.TestCandidates): refine's dup-test keys. A TypeScript/JavaScript
// case, an anonymous function, is named by its describe and test titles
// (`<file>#<describe>::<describe>/<title>`, "#k" from its second
// occurrence on).
func TestDupRefs(root string, dups []dry.Duplicate) (map[dry.Span]string, error) {
	return dupRefs(root, dups, dry.TestCandidates, dry.TestTitles)
}

func dupRefs(root string, dups []dry.Duplicate, candidates func(language, text, path string) ([]dry.Candidate, string, error),
	titles func(language, text, path string) map[[2]int][]string) (map[dry.Span]string, error) {
	byFile := map[string]bool{}
	for _, d := range dups {
		byFile[d.Left.File], byFile[d.Right.File] = true, true
	}
	out := map[dry.Span]string{}
	for file := range byFile {
		path := discover.JoinRoot(root, file)
		text, err := source.Read(path)
		if err != nil {
			return nil, err
		}
		language := dry.LanguageOf(path)
		cands, _, _ := candidates(language, text, path)
		spans := make([]Span, len(cands))
		for i, c := range cands {
			spans[i] = Span{c.StartLine, c.EndLine}
		}
		fns, _ := crap.FunctionsInFile(discover.LanguageOf(path), text, file, root)
		for span, ref := range SpanRefs(file, fns, spans) {
			out[dry.Span{File: file, StartLine: span.Start, EndLine: span.End}] = ref
		}
		if titles != nil {
			titledRefs(file, titles(language, text, path), out)
		}
	}
	return out, nil
}

func (w *work) jsx(res *Result) (sectionOut, error) {
	var out sectionOut
	cfg := w.opts.Config
	abs, rel, err := w.selected(func(positionals []string) ([]string, error) {
		return dry.SelectFiles(dry.Options{ProjectRoot: w.root, Positionals: positionals, JSX: dry.DefaultJSXOptions()})
	})
	if err != nil {
		return out, err
	}
	out.files = rel
	opts := dry.JSXOptions{Enabled: true, Threshold: cfg.Thresholds.JSX, MinElements: cfg.JSX.MinElements, MinNodes: cfg.JSX.MinNodes}
	dups, err := dry.JSXInFiles(abs, w.root, opts)
	if err != nil {
		return out, err
	}
	units := map[string][]model.Function{}
	if len(dups) > 0 {
		ts, err := w.typescript()
		if err != nil {
			return out, err
		}
		for file, entries := range ts.entries {
			for _, e := range entries {
				if e.Kind == react.KindComponent || e.Kind == react.KindHook {
					units[file] = append(units[file], model.Function{Name: e.Name, Namespace: e.Namespace, StartLine: e.StartLine, EndLine: e.EndLine})
				}
			}
		}
	}
	side := func(s dry.JSXSide) SideDetail {
		unit := TopName
		if fn, ok := innermost(units[s.File], Span{s.StartLine, s.EndLine}); ok {
			unit = fn.Name
		}
		return SideDetail{File: s.File, StartLine: s.StartLine, EndLine: s.EndLine, Tag: s.Tag, Elements: s.Elements, Nodes: s.Nodes,
			Ref: s.File + "#" + unit + ">" + s.TagPath}
	}
	seen := map[findings.Key]bool{}
	for _, d := range dups {
		if dry.IsTestFile(d.Left.File) && dry.IsTestFile(d.Right.File) {
			continue
		}
		a, b := side(d.Left), side(d.Right)
		key := findings.PairKey(findings.JSX, a.Ref, b.Ref)
		if seen[key] {
			continue
		}
		seen[key] = true
		detail, err := json.Marshal(PairDetail{A: a, B: b})
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, findings.Finding{Key: key, File: a.File, Line: a.StartLine, Value: d.Score,
			Threshold: cfg.Thresholds.JSX, Over: true, Detail: detail})
	}
	res.JSX = PairSummary{Pairs: len(out.findings), Threshold: cfg.Thresholds.JSX, MinNodes: cfg.JSX.MinNodes, MinElems: cfg.JSX.MinElements}
	return out, nil
}

// titledRefs renames the spans of file that have test titles.
func titledRefs(file string, titles map[[2]int][]string, out map[dry.Span]string) {
	spans := make([][2]int, 0, len(titles))
	for s := range titles {
		spans = append(spans, s)
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	seen := map[string]int{}
	for _, s := range spans {
		path := titles[s]
		ref := findings.Ref(file, strings.Join(path[:len(path)-1], "::"), path[len(path)-1])
		if seen[ref]++; seen[ref] > 1 {
			ref += "#" + strconv.Itoa(seen[ref])
		}
		out[dry.Span{File: file, StartLine: s[0], EndLine: s[1]}] = ref
	}
}
