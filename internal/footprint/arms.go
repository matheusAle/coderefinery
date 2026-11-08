package footprint

import (
	"sort"
)

// Arm is one unit of the universe with the tests that execute it.
type Arm struct {
	File, Unit, Granularity string
	Line                    int
	Function                string // namespace/name, "" outside any function
	BranchPoint             string // the branch point's header, "" when the unit is not located on one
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
					a.BranchPoint, a.Arm = sf.locate(u)
				}
				out = append(out, a)
			}
		}
	}
	return out
}
