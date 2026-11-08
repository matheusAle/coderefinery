package mutate

// Test selectors: the runner arguments that narrow a run to the tests whose
// footprint covers a mutant (docs/design-cli.md §2.2: "mutants then run only
// the tests whose footprint covers the site, survivors are confirmed with the
// full module suite"). Each takes canonical test ids (internal/testresult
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

// maxSelected: more covering tests than this run the full suite (an argv
// that long would be slower than the suite, and may pass ARG_MAX).
const maxSelected = 200

func idParts(id string) []string { return strings.Split(id, "::") }

func sortedSet(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// goRunArgs is `-run ^(TestA|TestB)$`: the top-level test of each id
// (import/path::TestA/sub -> TestA; a subtest runs with its parent).
func goRunArgs(ids []string) []string {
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

// nodeTestFiles is the test files of the ids, relative to the module (the
// npm test cwd): Vitest filters by path substring, Jest by a path regexp
// (escaped, so the file matches itself). Mocha adds positional files to its
// configured spec (script globs or .mocharc) instead of replacing it, so it
// is never narrowed (measure's plan_typescript.go does the same).
func nodeTestFiles(runner, moduleRel string, ids []string) []string {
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

// javaTestArgs is Surefire's `-Dtest=FooTest,BarTest` (class level: the
// simple name of the test file or of the class locator), with
// failIfNoSpecifiedTests off so a reactor module without them still passes.
func javaTestArgs(ids []string) []string {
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
	return []string{"-Dtest=" + strings.Join(sortedSet(classes), ","), "-Dsurefire.failIfNoSpecifiedTests=false"}
}

// rustFilterArgs is a nextest filterset of exact test names. A nextest id
// is <file or binary id>::<test path>, and both halves may hold "::", so
// every suffix of the id is offered as a name: a superset.
func rustFilterArgs(ids []string) []string {
	names := map[string]bool{}
	for _, id := range ids {
		parts := idParts(id)
		for i := 1; i < len(parts); i++ {
			names["test(="+strings.Join(parts[i:], "::")+")"] = true
		}
	}
	if len(names) == 0 {
		return nil
	}
	return []string{"-E", strings.Join(sortedSet(names), " | ")}
}
