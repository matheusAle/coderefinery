package main

import (
	"encoding/json"
	"fmt"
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
// cannot silently compare different things.
func storeSteps(tool string, args []string, minTimeout string) ([][]string, error) {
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
				measure = append(measure, "--no-coverage")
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
	if measure != nil {
		steps = append(steps, append(measure, sets...))
	}
	if assay != nil {
		steps = append(steps, append(assay, sets...))
	}
	return append(steps, []string{"export", "--json", "-"}), nil
}

func stepString(step []string) string { return strings.Join(step, " ") }
