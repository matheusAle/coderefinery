package testplan

// Test selectors: the runner arguments that narrow a run to some tests: the
// tests whose footprint covers a mutant (docs/design-cli.md §2.2: "mutants
// then run only the tests whose footprint covers the site, survivors are
// confirmed with the full module suite"), and the tests impact selection
// picked (§4.4, measure --base). Each takes canonical test ids (internal/testresult
// §1.1: Locator::Suite...::Name) and may select a superset (a whole file or
// class): a superset only adds tests that do not execute the site, and the
// survivor confirmation keeps killed/survived equal to a full run. nil or
// empty ids select nothing (the full suite). pytest takes the ids as node
// ids as they are (attribute.go).

import (
	"path"
	"regexp"
	"sort"
	"strings"
)

func idParts(id string) []string { return strings.Split(id, "::") }

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// GoRunArgs is `-run ^(TestA|TestB)$`: the top-level test of each id
// (import/path::TestA/sub -> TestA; a subtest runs with its parent).
func GoRunArgs(ids []string) []string {
	names := map[string]bool{}
	for _, id := range ids {
		parts := idParts(id)
		top, _, _ := strings.Cut(parts[len(parts)-1], "/")
		if top != "" {
			names[regexp.QuoteMeta(top)] = true
		}
	}
	if len(names) == 0 {
		return nil
	}
	return []string{"-run", "^(" + strings.Join(sortedSet(names), "|") + ")$"}
}

// NodeTestFiles is the test files of the ids, relative to the module (the
// npm test cwd): Vitest filters by path substring, Jest by a path regexp
// (escaped, so the file matches itself). Mocha adds positional files to its
// configured spec (script globs or .mocharc) instead of replacing it, so it
// is never narrowed (measure's plan_typescript.go does the same).
func NodeTestFiles(runner, moduleRel string, ids []string) []string {
	if runner != "vitest" && runner != "jest" {
		return nil
	}
	files := map[string]bool{}
	for _, id := range ids {
		file := idParts(id)[0]
		if moduleRel != "." {
			file = strings.TrimPrefix(file, moduleRel+"/")
		}
		if file == "" {
			continue
		}
		if runner == "jest" {
			file = regexp.QuoteMeta(file)
		}
		files[file] = true
	}
	return sortedSet(files)
}

// JavaTestArgs is Surefire's `-Dtest=FooTest,BarTest` (class level: the
// simple name of the test file or of the class locator), with
// failIfNoSpecifiedTests off so a reactor module without them still passes.
func JavaTestArgs(ids []string) []string {
	classes := map[string]bool{}
	for _, id := range ids {
		locator := idParts(id)[0]
		name := path.Base(locator)
		if strings.HasSuffix(name, ".java") {
			name = strings.TrimSuffix(name, ".java")
		} else if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name = name[i+1:]
		}
		if name != "" {
			classes[name] = true
		}
	}
	if len(classes) == 0 {
		return nil
	}
	return SurefireArgs(sortedSet(classes))
}

// SurefireArgs runs only the specs (`-Dtest=A,B#m`), with
// failIfNoSpecifiedTests off so a reactor module without them still passes.
func SurefireArgs(specs []string) []string {
	return []string{"-Dtest=" + strings.Join(specs, ","), "-Dsurefire.failIfNoSpecifiedTests=false"}
}

// FailsafeArgs is SurefireArgs for Failsafe's integration tests (`-Dit.test`).
func FailsafeArgs(specs []string) []string {
	return []string{"-Dit.test=" + strings.Join(specs, ","), "-Dfailsafe.failIfNoSpecifiedTests=false"}
}

// JavaTestSpecs are the Surefire / Failsafe `-Dtest` specs of the ids and
// test files (sorted): Class#m1+m2 for the selected methods of a plain id
// (<file>::<Class>::<method>), the whole class for a test file and for an
// id it cannot name a method of (nested classes, parameters). Gradle's
// --tests takes the same specs as Class.m1 (gradle.go).
func JavaTestSpecs(ids, files []string) []string {
	whole := map[string]bool{}
	methods := map[string][]string{}
	for _, f := range files {
		whole[strings.TrimSuffix(path.Base(f), ".java")] = true
	}
	for _, id := range ids {
		parts := idParts(id)
		class := strings.TrimSuffix(path.Base(parts[0]), ".java")
		if len(parts) != 3 || strings.ContainsAny(parts[1]+parts[2], "$([ ") || parts[1] != class {
			if args := JavaTestArgs([]string{id}); args != nil {
				whole[strings.TrimPrefix(args[0], "-Dtest=")] = true
			}
			continue
		}
		methods[class] = append(methods[class], parts[2])
	}
	specs := sortedSet(whole)
	for class, ms := range methods {
		if !whole[class] {
			sort.Strings(ms)
			specs = append(specs, class+"#"+strings.Join(ms, "+"))
		}
	}
	sort.Strings(specs)
	return specs
}

// RustTestNames are the exact test names a nextest filter offers for ids.
// A nextest id is <file or binary id>::<test path>, and both halves may hold
// "::", so every suffix of the id is a name: a superset.
func RustTestNames(ids []string) []string {
	names := map[string]bool{}
	for _, id := range ids {
		parts := idParts(id)
		for i := 1; i < len(parts); i++ {
			names[strings.Join(parts[i:], "::")] = true
		}
	}
	return sortedSet(names)
}

// RustFilterArgs is a nextest filterset of exact test names.
func RustFilterArgs(ids []string) []string {
	var terms []string
	for _, name := range RustTestNames(ids) {
		terms = append(terms, "test(="+name+")")
	}
	if len(terms) == 0 {
		return nil
	}
	return []string{"-E", strings.Join(terms, " | ")}
}
