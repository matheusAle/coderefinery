package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The store adapter runs the new surface (docs/design-cli.md §2: measure,
// assay, export) and reads `coderefinery export --json -`, the snapshot of
// .coderefinery/coderefinery.db as one document. It is selected with
// -adapter store; Phase 2 flips the default once the old commands are cut.
//
// The export document it reads is the shared --json envelope
// (internal/report.Doc; harness/README.md "Store adapter" has the same
// contract, internal/export the producer):
//
//	{"schema": 1, "command": "export", "snapshot": {...},
//	 "findings": [                       // findings.Finding (internal/findings), every kind
//	   {"kind": "crap", "key": "crap:<file>#<ns>/<name>", "value": <crap>, ...,
//	    "detail": {"ns": "...", "name": "...", "cc": 6, "coverage": 10.0|null, "crap": 32.244|null}},
//	   {"kind": "dup", "key": "dup:<a>|<b>", "value": <score>, ...,
//	    "detail": {"a": {"file": "...", "start_line": 4, "end_line": 12},
//	               "b": {"file": "...", "start_line": 15, "end_line": 23}}}],
//	 "sections": {"runs": [...], "layers": {
//	   "mutants": [                      // one row per mutant of the snapshot's mutants runs
//	     {"file": "...", "ns": "...", "form": "defn/add", "start_byte": 223, "end_byte": 224,
//	      "op": "...", "original": "1", "replacement": "0", "label": "",
//	      "outcome": "killed|survived|uncovered", "sentinel": ""|"<timeout>"|"<build>"}]}},
//	 "not_judged": [...]}
//
// Every other key (snapshot, runs, not_judged, the other layers) is
// ignored. CRAP rows come from crap findings, so the oracle sets
// thresholds.crap=1 (config requires > 0; CRAP and CC are never below 1):
// every function is then at or over the threshold and is reported; rows
// are read whatever their "over". React operators (a non-empty label) are
// filtered out: upstream has none.

type exportDoc struct {
	Schema   int             `json:"schema"`
	Findings []exportFinding `json:"findings"`
	Sections struct {
		Layers struct {
			Mutants []exportMutant `json:"mutants"`
		} `json:"layers"`
	} `json:"sections"`
}

type exportFinding struct {
	Kind   string          `json:"kind"`
	Key    string          `json:"key"`
	Value  float64         `json:"value"`
	Detail json.RawMessage `json:"detail"`
}

type exportCrapDetail struct {
	NS       *string  `json:"ns"`
	Name     *string  `json:"name"`
	CC       *int     `json:"cc"`
	Coverage *float64 `json:"coverage"`
	Crap     *float64 `json:"crap"`
}

type exportSpan struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type exportDupDetail struct {
	A *exportSpan `json:"a"`
	B *exportSpan `json:"b"`
}

type exportMutant struct {
	File        string `json:"file"`
	NS          string `json:"ns"`
	Form        string `json:"form"`
	StartByte   *int   `json:"start_byte"`
	EndByte     *int   `json:"end_byte"`
	Original    string `json:"original"`
	Replacement string `json:"replacement"`
	Label       string `json:"label"`
	Outcome     string `json:"outcome"`
	Sentinel    string `json:"sentinel"`
}

// projectExport reads an export document and keeps the rows of tool.
func projectExport(tool string, doc []byte) (Values, error) {
	var d exportDoc
	if err := json.Unmarshal(doc, &d); err != nil {
		return Values{}, fmt.Errorf("export --json: %v", err)
	}
	if d.Schema != 1 {
		return Values{}, fmt.Errorf("export --json: schema %d, want 1", d.Schema)
	}
	switch tool {
	case "crap":
		return exportCrap(d)
	case "dry":
		return exportDry(d)
	case "mutate":
		return exportMutants(d)
	}
	return Values{}, fmt.Errorf("unknown tool %q", tool)
}

func exportCrap(d exportDoc) (Values, error) {
	v := Values{Crap: []CrapRow{}}
	for _, f := range d.Findings {
		if f.Kind != "crap" {
			continue
		}
		var det exportCrapDetail
		if err := json.Unmarshal(f.Detail, &det); err != nil || det.NS == nil || det.Name == nil || det.CC == nil {
			return v, fmt.Errorf("crap finding %s: detail needs ns, name and cc", f.Key)
		}
		v.Crap = append(v.Crap, CrapRow{NS: *det.NS, Name: *det.Name, CC: *det.CC, Coverage: det.Coverage, Crap: det.Crap})
	}
	return v, nil
}

func exportDry(d exportDoc) (Values, error) {
	v := Values{Dry: []DryPair{}}
	for _, f := range d.Findings {
		if f.Kind != "dup" {
			continue
		}
		var det exportDupDetail
		if err := json.Unmarshal(f.Detail, &det); err != nil || det.A == nil || det.B == nil {
			return v, fmt.Errorf("dup finding %s: detail needs a and b spans", f.Key)
		}
		v.Dry = append(v.Dry, NewDryPair(
			Span{File: det.A.File, Start: det.A.StartLine, End: det.A.EndLine},
			Span{File: det.B.File, Start: det.B.StartLine, End: det.B.EndLine}, f.Value))
	}
	return v, nil
}

func exportMutants(d exportDoc) (Values, error) {
	v := Values{Mutants: []Mutant{}}
	react := 0
	for i, m := range d.Sections.Layers.Mutants {
		if m.Label != "" {
			react++
			continue
		}
		if m.StartByte == nil || m.EndByte == nil {
			return v, fmt.Errorf("sections.layers.mutants[%d]: no start_byte/end_byte", i)
		}
		switch m.Outcome {
		case Killed, Survived, Uncovered:
		default:
			return v, fmt.Errorf("sections.layers.mutants[%d]: outcome %q", i, m.Outcome)
		}
		v.Mutants = append(v.Mutants, Mutant{
			File: m.File, NS: m.NS, Form: m.Form, Start: *m.StartByte, End: *m.EndByte,
			Original: m.Original, Replacement: m.Replacement, Outcome: m.Outcome,
			Timeout: m.Outcome == Killed && m.Sentinel == "<timeout>",
		})
	}
	if react > 0 {
		v.Notes = append(v.Notes, fmt.Sprintf("%d React-operator mutant(s) left out (upstream has none)", react))
	}
	return v, nil
}

// storeSteps translates a case's upstream arguments into the new commands
// that measure the same values, ending with the export the adapter reads.
// Every step is run as `<coderefinery> <step...>` in the fixture copy.
// An upstream flag with no translation is an error, so a new matrix row
// cannot silently compare different things. crap --no-coverage runs no
// measure: assay without coverage scores CC only, as crapper does, and
// needs no test toolchain. call is the fixture's measure call
// (harness/suites.txt, callOf); a call with no command runs no measure
// (crap is then judged without coverage), and mutate needs one.
func storeSteps(tool string, args []string, minTimeout string, call suiteCall) ([][]string, error) {
	sets := []string{"--set", "react.split=false"}
	var measure []string
	var assay []string
	switch tool {
	case "crap":
		measure = []string{"measure"}
		sets = append(sets, "--set", "thresholds.crap=1")
		for _, a := range args {
			switch a {
			case "--no-coverage":
				measure = nil
			default:
				return nil, fmt.Errorf("crap flag %q has no store translation", a)
			}
		}
		assay = []string{"assay", "--only", "crap", "--report-only"}
	case "dry":
		for i := 0; i < len(args); i++ {
			key := map[string]string{"--min-lines": "dry.min-lines", "--min-nodes": "dry.min-nodes", "--threshold": "thresholds.dry"}[args[i]]
			switch {
			case args[i] == "--edn":
			case key != "" && i+1 < len(args):
				sets = append(sets, "--set", key+"="+args[i+1])
				i++
			default:
				return nil, fmt.Errorf("dry flag %q has no store translation", args[i])
			}
		}
		assay = []string{"assay", "--only", "dry", "--report-only"}
	case "mutate":
		measure = []string{"measure", "--mutants=all"}
		for _, a := range args {
			switch a {
			case "--no-coverage":
				measure = append(measure, "--include-uncovered")
			default:
				return nil, fmt.Errorf("mutate flag %q has no store translation", a)
			}
		}
		if minTimeout != "" {
			measure = append(measure, "--min-timeout", minTimeout)
		}
	default:
		return nil, fmt.Errorf("unknown tool %q", tool)
	}
	var steps [][]string
	switch {
	case measure != nil && call.Command == nil && tool == "mutate":
		return nil, fmt.Errorf("mutate needs a measure call: the fixture has none in harness/suites.txt")
	case measure != nil && call.Command != nil:
		steps = append(steps, append(append(measure, sets...), call.args()...))
	}
	if assay != nil {
		steps = append(steps, append(assay, sets...))
	}
	return append(steps, []string{"export", "--json", "-"}), nil
}

func stepString(step []string) string { return strings.Join(step, " ") }

// upstreamCoverageVariant is the crap variant that proves the CRAP formula
// on JS/TS fixtures, where measure collects coverage differently from
// crapper on purpose (a listed deviation of the coverage variant): its
// measure step runs crapper's own coverage command as an opaque command
// after -- (the env contract), so assay scores upstream's coverage report
// and must reproduce upstream's rows exactly. Upstream runs it like the coverage variant (no args).
const upstreamCoverageVariant = "upstream-coverage"

// junitStub is the JUnit document the upstream-coverage command writes
// after crapper's coverage command (which writes none): measure needs
// results, CRAP does not read them.
const junitStub = `<testsuite name="upstream-coverage" tests="1"><testcase name="crapper coverage command"/></testsuite>`

// upstreamCoverageCommand is crapper's JS/TS coverage command for the
// fixture copy at root (upstream crapper/runners.py: vitest with lcov and
// one --coverage.include per source file when the project uses vitest,
// else c8 around npm test), writing lcov.info to
// $CODEREFINERY_COVERAGE_DIR and a JUnit stub to $CODEREFINERY_RESULTS.
func upstreamCoverageCommand(root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return "", fmt.Errorf("%s: crapper's JS coverage needs a package.json: %v", upstreamCoverageVariant, err)
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return "", fmt.Errorf("%s: package.json: %v", upstreamCoverageVariant, err)
	}
	if _, ok := pkg.Scripts["coverage"]; ok {
		return "", fmt.Errorf("%s: a coverage script (npm run coverage) has no lcov location to read", upstreamCoverageVariant)
	}
	stub := " && printf '%s' '" + junitStub + `' > "$CODEREFINERY_RESULTS"`
	if !usesVitest(root, pkg.Scripts["test"]) {
		return `npx --yes c8 --reporter=lcov --reports-dir "$CODEREFINERY_COVERAGE_DIR" npm test` + stub, nil
	}
	cmd := `node_modules/.bin/vitest run --coverage --coverage.reporter=lcov --coverage.reportsDirectory="$CODEREFINERY_COVERAGE_DIR" --coverage.reportOnFailure=true`
	files, err := jsSources(root)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		cmd += " '--coverage.include=" + f + "'"
	}
	return cmd + stub, nil
}

func usesVitest(root, testScript string) bool {
	if strings.Contains(testScript, "vitest") {
		return true
	}
	for _, ext := range []string{"ts", "mts", "cts", "js", "mjs", "cjs"} {
		if _, err := os.Stat(filepath.Join(root, "vitest.config."+ext)); err == nil {
			return true
		}
	}
	return false
}

// jsSources is the fixture's JS/TS source files crapper selects (not test
// files, not .d.ts, outside node_modules and dot directories), relative to
// root, sorted.
func jsSources(root string) ([]string, error) {
	exts := map[string]bool{".ts": true, ".tsx": true, ".mts": true, ".cts": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true}
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (name == "node_modules" || strings.HasPrefix(name, ".") || name == "coverage" || name == "target") {
				return filepath.SkipDir
			}
			return nil
		}
		if !exts[filepath.Ext(name)] || strings.HasSuffix(name, ".d.ts") || isJSTest(name) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	})
	sort.Strings(out)
	return out, err
}

func isJSTest(name string) bool {
	for _, kind := range []string{".test.", ".spec."} {
		if strings.Contains(name, kind) {
			return true
		}
	}
	return false
}
