package footprint

// The Rust collector (docs/design-footprints.md §6e): `cargo nextest run`
// under `cargo llvm-cov show-env --branch` (RUSTC_BOOTSTRAP=1 on a stable
// toolchain) with a generated cargo target runner that gives every test
// process its own profile (rust_exec.go). BuildRust turns the merged report
// (the universe) and each test's export into the standard file.
// Granularity "region": a unit is an llvm-cov code region `l1:c1-l2:c2`;
// with branch records a file also has `l1:c1-l2:c2#t` / `#f` units, one
// per outcome of an if/while condition or a && / || operand (its file's
// granularity is then "branch"). match arms and `?` stay regions.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/coderefinery-dev/coderefinery/internal/branch"
	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/lang"
	"github.com/coderefinery-dev/coderefinery/internal/source"
	"github.com/coderefinery-dev/coderefinery/internal/syntax"
	"github.com/coderefinery-dev/coderefinery/internal/testcode"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

// Unit kinds and types of the Rust collector.
const (
	KindRegion    = "region"    // an llvm-cov code region
	TypeCondition = "condition" // a "branch" unit: an llvm-cov --branch condition, arm 1 true, 2 false
)

func regionID(s coverage.LlvmSpan) string {
	return fmt.Sprintf("%d:%d-%d:%d", s[0], s[1], s[2], s[3])
}

// rustUniverse is the measured units of one file.
type rustUniverse struct {
	file  *File
	ids   map[string]bool
	lines map[int]bool
}

// rustModule is a Cargo module's place in the repo.
type rustModule struct {
	dir, rel, prefix string // absolute; "." at the root; rel + "/" or ""
	root             string // absolute: the repo, whose crates the coverage names (§5.3)
}

func newRustModule(root, dir string) rustModule {
	m := rustModule{dir: discover.Resolve(dir), rel: ".", root: discover.Resolve(root)}
	if rel, ok := discover.RelativeTo(m.dir, discover.Resolve(root)); ok && rel != "" && rel != "." {
		m.rel, m.prefix = rel, rel+"/"
	}
	return m
}

// fileOf is the repo-relative path of a source file of the repo (not a test
// file): the report names every workspace crate the test binaries ran, the
// module's own and the crates it depends on alike. Registry crates are not
// under the root; build output and dot dirs are skipped.
func (m rustModule) fileOf(abs string) (string, bool) {
	rel, ok := discover.RelativeTo(discover.Resolve(abs), m.root)
	if !ok || discover.IsTestFile(rel) {
		return "", false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "target" || strings.HasPrefix(seg, ".") {
			return "", false
		}
	}
	return rel, true
}

// testID is the canonical id of nextest's binary::name: an integration test
// is named by its file (tests/<x>.rs), as internal/testresult names it.
func (m rustModule) testID(binary, name string) string {
	if file := testresult.RustTestFile(m.dir, binary); file != "" {
		return testresult.MakeID(m.prefix+file, nil, name)
	}
	return testresult.MakeID(binary, nil, name)
}

// BuildRust is the standard file of one Cargo module: the universe from
// the run's merged report (every region and branch outcome of the module's
// source files; test files and test code left out), each test's executed
// units from its own export, and its direct targets from its body
// (rust_targets.go). The profiles are deleted once read.
func BuildRust(root string, r *RustRun, report string) (*Doc, error) {
	defer clearTree(r.Files.Prof)
	m := newRustModule(root, r.Dir)
	in, err := os.Open(report)
	if err != nil {
		return nil, err
	}
	starts := rustStarts()
	all, err := coverage.ReadLlvmUnits(in, starts)
	in.Close()
	if err != nil {
		return nil, err
	}
	tool := "cargo nextest + llvm-cov (a profile per test)"
	if r.PerBinary != "" {
		tool = "cargo nextest + llvm-cov (a profile per test binary: " + r.PerBinary + ")"
	}
	doc := &Doc{Format: Format, Language: "rust", Module: m.rel, Tool: tool, Granularity: GranRegion, Targets: TargetFunction,
		Files: map[string]*File{}, Tests: map[string]*Test{}}
	ix := newIndex(root)
	universe := map[string]*rustUniverse{}
	inModule := false // a reported file under the module dir, a test file or not
	for abs, units := range all {
		_, under := discover.RelativeTo(discover.Resolve(abs), m.dir)
		inModule = inModule || under
		rel, ok := m.fileOf(abs)
		if !ok {
			continue
		}
		if u := rustFileUniverse(root, rel, units); u != nil {
			universe[abs] = u
			doc.Files[rel] = u.file
		}
	}
	// only test files ran (a crate of tests alone): an empty universe;
	// nothing under the module: binaries of another copy
	if !inModule && len(all) > 0 {
		return nil, fmt.Errorf("the coverage report maps no source file under %s (were the test binaries built from another copy of the crate?)", m.dir)
	}
	profiles, err := r.profiles()
	if err != nil {
		return nil, err
	}
	byCrate := map[string]*rustTargets{}
	targetsOf := func(binary, name string) []Target {
		rel := rustCrateRel(root, m.rel, binary)
		t := byCrate[rel]
		if t == nil {
			t = newRustTargets(ix, root, rel)
			byCrate[rel] = t
		}
		return t.of(binary, name)
	}
	var mu sync.Mutex
	err = eachProfile(profiles, func(p *rustProfile) error {
		units, err := r.Tools.units(p, r.bins, starts)
		if err != nil {
			return err
		}
		covered := rustCovered(m, universe, units)
		names := []string{p.name}
		if p.name == "" {
			names = p.tests
		}
		mu.Lock()
		defer mu.Unlock()
		for _, name := range names {
			doc.Tests[m.testID(p.binary, name)] = &Test{Covered: covered, Targets: targetsOf(p.binary, name), Peak: p.peak}
		}
		return nil
	})
	return doc, err
}

// rustCrateRel is the dir (repo-relative) of the crate a nextest binary id
// names: the member package of the module's workspace, else of the repo (a
// call from one project can run another project's crates).
func rustCrateRel(root, moduleRel, binary string) string {
	pkg, _, _ := strings.Cut(binary, "::")
	modDir := filepath.Join(root, filepath.FromSlash(moduleRel))
	if member := testresult.RustPackageDirs(modDir)[pkg]; member != "" {
		return path.Join(moduleRel, member)
	}
	if rel, ok := testresult.RustPackageDirs(discover.Resolve(root))[pkg]; ok {
		return rel
	}
	return moduleRel
}

// RustCoverage reads a module's merged llvm-cov JSON export as the coverage
// layer: per repo-relative source file its regions and branch outcomes (the
// footprint collector's units and ids, the lines llvm-cov reports; test
// files and test code left out) and what ran. The module may be a cargo workspace.
func RustCoverage(root, moduleDir, report string) (map[string]*File, map[string]*Covered, error) {
	m := newRustModule(root, moduleDir)
	in, err := os.Open(report)
	if err != nil {
		return nil, nil, err
	}
	all, err := coverage.ReadLlvmUnits(in, rustStarts())
	in.Close()
	if err != nil {
		return nil, nil, err
	}
	universe := map[string]*rustUniverse{}
	files := map[string]*File{}
	for abs, units := range all {
		rel, ok := m.fileOf(abs)
		if !ok {
			continue
		}
		if u := rustFileUniverse(root, rel, units); u != nil {
			universe[abs] = u
			files[rel] = u.file
		}
	}
	return files, rustCovered(m, universe, all), nil
}

// rustFileUniverse is a file's units and lines: its regions, both outcomes
// of each branch record, and the lines llvm-cov reports (LlvmUnits.Lines),
// minus its test code (testcode.RustTestCode: `#[cfg(test)]` items, test
// functions and `mod tests`, which crap does not score either). nil when
// nothing is left.
func rustFileUniverse(root, rel string, units *coverage.LlvmUnits) *rustUniverse {
	tests := rustTestCode(root, rel)
	u := &rustUniverse{file: &File{}, ids: map[string]bool{}, lines: map[int]bool{}}
	for span := range units.Regions {
		if testcode.In(tests, span[0]) {
			continue
		}
		id := regionID(span)
		u.ids[id] = true
		u.file.Units = append(u.file.Units, Unit{ID: id, Kind: KindRegion, Line: span[0], Column: span[1], EndLine: span[2], EndColumn: span[3]})
	}
	for span := range units.Branches {
		if testcode.In(tests, span[0]) {
			continue
		}
		for k, outcome := range []string{"t", "f"} {
			id := regionID(span) + "#" + outcome
			u.ids[id] = true
			u.file.Units = append(u.file.Units, Unit{ID: id, Kind: "branch", Type: TypeCondition, Arm: k + 1, Of: 2,
				Line: span[0], Column: span[1], EndLine: span[2], EndColumn: span[3]})
		}
		u.file.Granularity = GranBranch
	}
	for l := range units.Lines {
		if !testcode.In(tests, l) {
			u.lines[l] = true
			u.file.Lines = append(u.file.Lines, l)
		}
	}
	if len(u.file.Units) == 0 && len(u.file.Lines) == 0 {
		return nil
	}
	sort.Ints(u.file.Lines)
	sort.Slice(u.file.Units, func(i, j int) bool { return unitLess(u.file.Units[i], u.file.Units[j]) })
	return u
}

// rustStarts is coverage.LlvmStarts over the files on disk, each parsed
// once (safe for concurrent use): where the current source can hold a
// function record's entry, so a stale binary's records are told apart.
func rustStarts() coverage.LlvmStarts {
	var mu sync.Mutex
	cache := map[string]map[[2]int]bool{}
	return func(file string) map[[2]int]bool {
		mu.Lock()
		defer mu.Unlock()
		if got, ok := cache[file]; ok {
			return got
		}
		var out map[[2]int]bool
		if text, err := source.Read(file); err == nil {
			if tree, err := lang.ParseText("rust", text); err == nil {
				out = map[[2]int]bool{}
				syntax.Walk(tree.Root, func(n *syntax.Node) bool {
					switch n.Type {
					case "function_item":
						out[[2]int{n.StartPoint.Row + 1, n.StartPoint.Column + 1}] = true
					case "closure_expression", "async_block":
						for _, at := range []*syntax.Node{n, n.ChildByFieldName("body"), n.ChildOfType("block")} {
							if at != nil {
								out[[2]int{at.StartPoint.Row + 1, at.StartPoint.Column + 1}] = true
							}
						}
					}
					return true
				})
			}
		}
		cache[file] = out
		return out
	}
}

// rustTestCode is the test code of a file of the repo (nil when it cannot
// be read).
func rustTestCode(root, rel string) [][2]int {
	text, err := source.Read(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil
	}
	return testcode.RustTestCode(text)
}

// rustCovered is what one export executed in the universe: the regions with
// a count, the branch outcomes taken, and the universe's lines llvm-cov
// counts executed.
func rustCovered(m rustModule, universe map[string]*rustUniverse, units map[string]*coverage.LlvmUnits) map[string]*Covered {
	out := map[string]*Covered{}
	for abs, file := range units {
		u := universe[abs]
		if u == nil {
			continue
		}
		rel, _ := m.fileOf(abs)
		c := &Covered{}
		for span, n := range file.Regions {
			if id := regionID(span); n > 0 && u.ids[id] {
				c.Units = append(c.Units, id)
			}
		}
		for span, n := range file.Branches {
			for k, outcome := range []string{"t", "f"} {
				if id := regionID(span) + "#" + outcome; n[k] > 0 && u.ids[id] {
					c.Units = append(c.Units, id)
				}
			}
		}
		for l, n := range file.Lines {
			if n > 0 && u.lines[l] {
				c.Lines = append(c.Lines, l)
			}
		}
		sort.Ints(c.Lines)
		sort.Strings(c.Units)
		if len(c.Units) > 0 || len(c.Lines) > 0 {
			out[rel] = c
		}
	}
	return out
}

// locateRust maps an llvm unit onto the branch point and arm crap counts: a
// region by the arm holding its start (internal/branch), except the
// one-column region on the closing brace of an if without else, which llvm
// counts when the condition is false; a branch outcome by LlvmArm (an
// operand's arm label gets the outcome).
func (sf *sourceFile) locateRust(u Unit) (branchPoint, arm string) {
	if u.Kind == KindRegion {
		d, a, ok := branch.BlockArm(sf.decs, u.Line, u.Column)
		if !ok {
			return "", ""
		}
		if d.Kind == "if_expression" && len(d.Arms) == 2 && d.Arms[1].StartLine == 0 && a.Label == d.Arms[0].Label &&
			u.Line == u.EndLine && u.EndColumn == u.Column+1 && u.Line == a.EndLine && u.EndColumn == a.EndColumn {
			return d.Header, d.Arms[1].Label
		}
		return d.Header, a.Label
	}
	d, a, ok := branch.LlvmArm(sf.decs, u.Line, u.Column, u.Arm-1)
	if !ok {
		return "", ""
	}
	if strings.HasPrefix(a.Label, "operand ") {
		return d.Header, a.Label + " " + branch.LlvmOutcome(u.Arm-1)
	}
	return d.Header, a.Label
}

// RustRunnerEnv is the cargo variable that sets the target runner of host.
func RustRunnerEnv(host string) string {
	return "CARGO_TARGET_" + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(host)) + "_RUNNER"
}

var (
	cargoTable  = regexp.MustCompile(`^\s*\[\s*([^\]]*?)\s*\]\s*(#.*)?$`)
	cargoRunner = regexp.MustCompile(`^\s*runner\s*=\s*(.+?)\s*(#[^"']*)?$`)
	tomlString  = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"|'([^']*)'`)
)

// RustRunner is the project's own cargo target runner for host: the
// CARGO_TARGET_<HOST>_RUNNER variable, else `runner` of a [target.<host>]
// table in the cargo config files (dir and its parents, deepest first,
// then $CARGO_HOME). cfg is the header of a [target.'cfg(...)'] table that
// sets one when no host table does: cargo may apply it to the host, and
// coderefinery does not evaluate cfg expressions.
func RustRunner(dir, host string, getenv func(string) string) (chain []string, cfg string) {
	if v := strings.TrimSpace(getenv(RustRunnerEnv(host))); v != "" {
		return strings.Fields(v), ""
	}
	var files []string
	for cur := discover.Resolve(dir); ; cur = filepath.Dir(cur) {
		files = append(files, filepath.Join(cur, ".cargo", "config.toml"), filepath.Join(cur, ".cargo", "config"))
		if filepath.Dir(cur) == cur {
			break
		}
	}
	home := getenv("CARGO_HOME")
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = filepath.Join(h, ".cargo")
		}
	}
	if home != "" {
		files = append(files, filepath.Join(home, "config.toml"), filepath.Join(home, "config"))
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		table := ""
		for _, line := range strings.Split(string(raw), "\n") {
			if m := cargoTable.FindStringSubmatch(line); m != nil {
				table = m[1]
				continue
			}
			m := cargoRunner.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			target, ok := strings.CutPrefix(table, "target.")
			target = strings.Trim(strings.TrimSpace(target), `"'`)
			switch {
			case !ok:
			case target == host:
				return tomlRunner(m[1]), ""
			case strings.HasPrefix(target, "cfg(") && cfg == "":
				cfg = "[" + table + "]"
			}
		}
	}
	return nil, cfg
}

// tomlRunner reads a runner value: a string split on whitespace, or an
// array of strings.
func tomlRunner(value string) []string {
	var parts []string
	for _, m := range tomlString.FindAllStringSubmatch(value, -1) {
		parts = append(parts, m[1]+m[2])
	}
	if strings.HasPrefix(value, "[") {
		return parts
	}
	if len(parts) > 0 {
		return strings.Fields(parts[0])
	}
	return strings.Fields(value)
}
