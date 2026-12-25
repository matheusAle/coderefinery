package assay

// "Not run by any suite" (docs/design-monorepo.md §13.3 G1): measure
// discovers no suite, so a test file no call runs (an integration suite
// left out of CI, a build tag, a deselected marker) is invisible. The
// list is the test files of the tree that no results run of the snapshot
// names. Advice only: it never gates and never changes an exit code
// (assay, refine and store merge print it).

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// NotRunSection is the section name (and --json key) of the list.
const NotRunSection = "not_run"

// NotRunBySuite is the repo-relative test files (discover.IsTestFile, of
// a known language, not a tool config or a conftest.py) under root that no
// results run of the snapshot names, sorted; paths.exclude and
// .coderefinery/ are left out. nil when the snapshot holds no results run
// (nothing measured: nothing to compare with).
func NotRunBySuite(ctx context.Context, s *store.Store, root string, snapshotID int64, exclude []string) ([]string, error) {
	runs, err := s.Runs(ctx, snapshotID)
	if err != nil {
		return nil, err
	}
	named := map[string]bool{}
	results := false
	for _, r := range runs {
		if r.Key.Layer != store.Results {
			continue
		}
		results = true
		tests, err := s.Tests(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range tests {
			named[t.File] = true
		}
	}
	if !results {
		return nil, nil
	}
	root = discover.Resolve(root)
	keep := func(p string) bool {
		return discover.LanguageOf(p) != "" && discover.IsTestFile(p) && !discover.IsToolConfig(p) && filepath.Base(p) != "conftest.py"
	}
	var out []string
	for _, f := range discover.IterFilesWith([]string{root}, keep, true) {
		rel, ok := discover.RelativeTo(f, root)
		if !ok || named[rel] || strings.HasPrefix(rel, store.DirName+"/") || measure.Excluded(rel, exclude) {
			continue
		}
		out = append(out, rel)
	}
	return out, nil
}

// NotRunText is the text section of the list (Lines: the files, then the
// hint); a section with no file prints nothing.
func NotRunText(files []string) report.Section {
	s := report.Section{Name: NotRunSection, Title: "Not run by any suite"}
	if len(files) == 0 {
		return s
	}
	s.Summary = fmt.Sprintf("%d test %s no stored suite's results name (advice: never gates)", len(files), plural(len(files), "file", "files"))
	s.Lines = append(append(s.Lines, files...), "add the measure call of the suite that runs them: "+
		"coderefinery measure --project DIR --suite NAME -- <command>")
	return s
}
