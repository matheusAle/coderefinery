package crap

import (
	"sort"
	"strconv"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/model"
	"github.com/coderefinery-dev/coderefinery/internal/source"
)

// Options select the files crapper reads.
type Options struct {
	ProjectRoot string
	SourceRoots []string
	Positionals []string
	Changed     bool
}

// SelectFiles is cli.select_files.
func SelectFiles(opts Options) ([]string, error) {
	return discover.Select(discover.Selection{
		ProjectRoot: opts.ProjectRoot,
		SourceRoots: opts.SourceRoots,
		Positionals: opts.Positionals,
		Changed:     opts.Changed,
		Walk:        discover.IterSourceFiles,
		KeepChanged: func(p, _ string) bool { return discover.IsSource(p) },
		KeepFile:    func(p string) bool { return discover.LanguageOf(p) != "" },
	})
}

func itoa(n int) string { return strconv.Itoa(n) }

func sourcePath(file, root string) string { return discover.RelativeOrSelf(file, root) }

// AnalyzeFiles is analyze.analyze_files, crapper's whole run over files
// (a nil bundle: no coverage). assay scores from the store; this stays as
// the reference its e2e test compares with on a runner's own report.
func AnalyzeFiles(files []string, projectRoot string, bundle *coverage.Bundle) ([]model.Entry, error) {
	root := discover.Resolve(projectRoot)
	if bundle != nil {
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = sourcePath(discover.Resolve(f), root)
		}
		bundle.BindSources(paths)
	}
	var entries []model.Entry
	for _, f := range files {
		f = discover.Resolve(f)
		language := discover.LanguageOf(f)
		if language == "" {
			continue
		}
		text, err := source.Read(f)
		if err != nil {
			return nil, err
		}
		fns, err := FunctionsInFile(language, text, sourcePath(f, root), root)
		if err != nil {
			// Upstream tree-sitter always yields a tree; a hand parser that
			// cannot handle the file contributes no functions (DEVIATIONS.md).
			continue
		}
		for _, fn := range fns {
			var cov *float64
			if bundle != nil {
				pct, ok := bundle.PercentFor(fn)
				if !ok {
					pct = 0.0
				}
				cov = &pct
			}
			entries = append(entries, MakeEntry(fn, cov))
		}
	}
	return SortEntries(entries), nil
}

// SortEntries is crap.sort_entries (stable): scored rows by -crap, then
// unscored rows by -complexity; ties by namespace, name, path.
func SortEntries(entries []model.Entry) []model.Entry {
	out := append([]model.Entry(nil), entries...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Crap == nil) != (b.Crap == nil) {
			return a.Crap != nil
		}
		if a.Crap != nil {
			if *a.Crap != *b.Crap {
				return *a.Crap > *b.Crap
			}
		} else if a.Complexity != b.Complexity {
			return a.Complexity > b.Complexity
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Path < b.Path
	})
	return out
}
