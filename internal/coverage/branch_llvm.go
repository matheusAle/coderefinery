package coverage

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
)

type llvmExport struct {
	Data []struct {
		Files []struct {
			Filename string  `json:"filename"`
			Branches [][]int `json:"branches"`
		} `json:"files"`
		Functions []llvmFunction `json:"functions"`
	} `json:"data"`
}

// llvmFunction is one function record (one instantiation) of an export.
// Its branches are read from the file (a record of a function the profile
// does not hold lists none, though the file's list has them).
type llvmFunction struct {
	Name      string   `json:"name"`
	Count     int      `json:"count"`
	Filenames []string `json:"filenames"`
	Regions   [][]int  `json:"regions"` // line, col, end line, end col, count, file id, expanded file id, kind
}

// llvm RegionKind values (llvm/ProfileData/Coverage/CoverageMapping.h).
const (
	llvmCodeRegion    = 0
	llvmSkippedRegion = 2
	llvmGapRegion     = 3
)

// LlvmSpan is the position of a region or branch condition: line, column,
// end line, end column (1-based, end exclusive).
type LlvmSpan [4]int

// LlvmUnits is one file's code regions, branch conditions and lines in an
// llvm-cov export, each summed over the function instantiations sharing it.
type LlvmUnits struct {
	Regions  map[LlvmSpan]int    // span -> execution count
	Branches map[LlvmSpan][2]int // span -> true count, false count
	// Lines are the lines llvm-cov itself reports, with their counts: the
	// `DA` records of `llvm-cov export -format=lcov` (and `llvm-cov
	// report`'s line counts), read off the file's segments (llvmLines). A
	// line inside a multi-line region is not one by itself.
	Lines map[int]int
}

// LlvmStarts is where the current source of a file (the export's
// filename) can hold a function record's entry, (line, column) 1-based:
// each fn item's start and each closure's (and async block's) body; nil
// when the file cannot be read or parsed.
type LlvmStarts func(file string) map[[2]int]bool

// ReadLlvmUnits decodes `llvm-cov export -format=text` keeping both kinds of
// units in every file, and its lines as llvm-cov counts them. A file's
// branch records do not replace its regions: a footprint needs both,
// because match arms and `?` have regions only
// (docs/research/coverage-rust.md §2.2).
//
// Records of another version of the source are left out (llvmCurrent):
// `cargo llvm-cov report` maps every instrumented binary of the workspace
// left in the target dir, and one built from an older version of a file
// (an earlier tree, another feature set) brings that version's regions, at
// that version's lines, with no count. starts may be nil.
func ReadLlvmUnits(r io.Reader, starts LlvmStarts) (map[string]*LlvmUnits, error) {
	var doc llvmExport
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("llvm-cov JSON: %v", err)
	}
	var fns []llvmFunction
	for _, d := range doc.Data {
		fns = append(fns, d.Functions...)
	}
	current := llvmCurrent(fns, starts)
	out := map[string]*LlvmUnits{}
	file := func(name string) *LlvmUnits {
		if out[name] == nil {
			out[name] = &LlvmUnits{Regions: map[LlvmSpan]int{}, Branches: map[LlvmSpan][2]int{}}
		}
		return out[name]
	}
	regions := map[string][]llvmRegion{}
	dropped := map[string]bool{} // files some record of another version maps
	for _, fn := range fns {
		for _, r := range fn.Regions {
			if len(r) < 8 || r[5] < 0 || r[5] >= len(fn.Filenames) {
				continue
			}
			name := fn.Filenames[r[5]]
			if !current(fn, name) {
				dropped[name] = true
				continue
			}
			regions[name] = append(regions[name], llvmRegion{start: [2]int{r[0], r[1]}, end: [2]int{r[2], r[3]}, count: r[4], kind: r[7]})
			if r[7] == llvmCodeRegion {
				file(name).Regions[LlvmSpan{r[0], r[1], r[2], r[3]}] += r[4]
			}
		}
	}
	for _, d := range doc.Data {
		for _, f := range d.Files {
			for _, b := range f.Branches {
				// a file another version's records map keeps the branches
				// inside the current version's regions
				if len(b) < 6 || dropped[f.Filename] && !insideAny(regions[f.Filename], [2]int{b[0], b[1]}) {
					continue
				}
				u := file(f.Filename)
				span := LlvmSpan{b[0], b[1], b[2], b[3]}
				prev := u.Branches[span]
				u.Branches[span] = [2]int{prev[0] + b[4], prev[1] + b[5]}
			}
		}
	}
	for name, rs := range regions {
		file(name).Lines = llvmLines(llvmSegments(rs))
	}
	return out, nil
}

// llvmCurrent tells whether a record's regions in a file belong to the
// file's current version. A crate instance the run executed (llvmRan) was
// built by the run, from the current source. Another instance (a binary the
// run did not run: current, or built from another version) is current in a
// file when each of its records' entry there is one a run instance's record
// has, or a start the current source holds (starts): a stale binary's
// functions sit at the old version's lines.
func llvmCurrent(fns []llvmFunction, starts LlvmStarts) func(llvmFunction, string) bool {
	ran := llvmRan(fns)
	type key struct{ instance, file string }
	ranEntries := map[string]map[[2]int]bool{}
	entries := map[key][][2]int{}
	for _, fn := range fns {
		inst := llvmInstance(fn.Name)
		for file, at := range llvmEntries(fn) {
			if ran[inst] {
				if ranEntries[file] == nil {
					ranEntries[file] = map[[2]int]bool{}
				}
				ranEntries[file][at] = true
			} else {
				entries[key{inst, file}] = append(entries[key{inst, file}], at)
			}
		}
	}
	srcStarts := map[string]map[[2]int]bool{}
	ok := map[key]bool{}
	for k, ats := range entries {
		src, read := srcStarts[k.file]
		if !read && starts != nil {
			src = starts(k.file)
			srcStarts[k.file] = src
		}
		if ranEntries[k.file] == nil && src == nil {
			ok[k] = true // nothing to tell it by: kept
			continue
		}
		ok[k] = true
		for _, at := range ats {
			if !ranEntries[k.file][at] && !src[at] {
				ok[k] = false
				break
			}
		}
	}
	return func(fn llvmFunction, file string) bool {
		inst := llvmInstance(fn.Name)
		return ran[inst] || ok[key{inst, file}]
	}
}

// llvmEntries is, per file, where a record's code regions there start
// first: its entry (a fn's signature, a closure's body).
func llvmEntries(fn llvmFunction) map[string][2]int {
	out := map[string][2]int{}
	for _, r := range fn.Regions {
		if len(r) < 8 || r[7] != llvmCodeRegion || r[5] < 0 || r[5] >= len(fn.Filenames) {
			continue
		}
		file, at := fn.Filenames[r[5]], [2]int{r[0], r[1]}
		if prev, seen := out[file]; !seen || locLess(at, prev) {
			out[file] = at
		}
	}
	return out
}

// insideAny reports whether at lies inside one of the code regions.
func insideAny(rs []llvmRegion, at [2]int) bool {
	for _, r := range rs {
		if r.kind == llvmCodeRegion && !locLess(at, r.start) && locLess(at, r.end) {
			return true
		}
	}
	return false
}

// llvmCrate is the crate root of a v0 mangled name (_R...): `C`, an
// optional `s<base-62>_` disambiguator, then the crate's length-prefixed
// name. Every crate a binary links has its own disambiguator, and so does
// each build of one crate (a feature set, a profile).
var llvmCrate = regexp.MustCompile(`C(s[0-9A-Za-z]*_)?([0-9]+)`)

// llvmInstance is the crate instance a function record belongs to: its
// path's crate root with its disambiguator ("" for a name that is not v0
// mangled: legacy mangling has none, so all such records are one).
func llvmInstance(name string) string {
	if len(name) < 2 || name[:2] != "_R" {
		return ""
	}
	m := llvmCrate.FindStringSubmatchIndex(name)
	if m == nil {
		return ""
	}
	n := 0
	fmt.Sscan(name[m[4]:m[5]], &n)
	end := min(m[1]+n, len(name))
	return name[m[0]:end]
}

// llvmRan is the crate instances the run executed: some function of theirs
// has a count. A binary the run did not run adds records with none: the
// same code as the run's, or code at the lines of another version of its
// source.
func llvmRan(fns []llvmFunction) map[string]bool {
	ran := map[string]bool{}
	for _, fn := range fns {
		if fn.Count > 0 {
			ran[llvmInstance(fn.Name)] = true
			continue
		}
		for _, r := range fn.Regions {
			if len(r) >= 8 && r[4] > 0 {
				ran[llvmInstance(fn.Name)] = true
				break
			}
		}
	}
	return ran
}
