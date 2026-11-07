package footprint

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/matheusAle/coderefinery/internal/edn"
)

// ArmsFile is the inverse index arm -> tests, written by `test --footprints`.
const ArmsFile = "arms.edn"

// GeneratedAt stamps arms.edn (swappable in tests).
var GeneratedAt = func() string { return time.Now().Format("2006-01-02T15:04:05-07:00") }

// Arm is one unit of the universe with the tests that execute it.
type Arm struct {
	File, Unit, Granularity string
	Line                    int
	Function                string // namespace/name, "" outside any function
	Decision                string // the decision's header, "" when the unit is not located on one
	Arm                     string // the arm's label ("true", "body", "case 2", ...)
	Tests                   []string
}

// Arms is the inverse index of the docs: every unit of every file, in file
// and unit order, with the sorted ids of the tests that execute it.
func Arms(root string, docs []*Doc) []Arm {
	ix := newIndex(root)
	var out []Arm
	for _, d := range docs {
		hits := map[string][]string{}
		for id, t := range d.Tests {
			for path, cov := range t.Covered {
				for _, u := range cov.Units {
					hits[key(path, u)] = append(hits[key(path, u)], id)
				}
			}
		}
		paths := make([]string, 0, len(d.Files))
		for p := range d.Files {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			sf := ix.file(p)
			for _, u := range d.Files[p].Units {
				a := Arm{File: p, Unit: u.ID, Granularity: d.GranularityOf(p), Line: u.Line, Tests: hits[key(p, u.ID)]}
				if u.Kind == KindRegion { // a Rust file with branch records keeps its match and ? regions
					a.Granularity = GranRegion
				}
				sort.Strings(a.Tests)
				if sf != nil {
					if fn := sf.at(u.Line, false); fn != nil {
						a.Function = fn.Label()
					}
					a.Decision, a.Arm = sf.locate(u)
				}
				out = append(out, a)
			}
		}
	}
	return out
}

func optString(s string) string {
	if s == "" {
		return "nil"
	}
	return edn.String(s)
}

// RenderArms is .metrics/tests/arms.edn: one map per unit.
func RenderArms(arms []Arm) string {
	var b strings.Builder
	b.WriteString("{:version 1 :generated-at " + edn.String(GeneratedAt()) + " :arms [")
	for _, a := range arms {
		fmt.Fprintf(&b, "\n  {:file %s :unit %s :line %d :granularity %s :function %s :decision %s :arm %s :tests %s}",
			edn.String(a.File), edn.String(a.Unit), a.Line, edn.String(a.Granularity), optString(a.Function),
			optString(a.Decision), optString(a.Arm), ednStrings(a.Tests))
	}
	b.WriteString("\n]}\n")
	return b.String()
}

// WriteArms writes the index under .metrics/tests and returns its path.
func WriteArms(root string, docs []*Doc) (string, error) {
	path := filepath.Join(root, ".metrics", "tests", ArmsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, []byte(RenderArms(Arms(root, docs))), 0o666)
}
