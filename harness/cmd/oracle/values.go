package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
)

// Values is what one case measured, reduced to the numbers the oracle
// compares (docs/design-cli.md §7). Formats, stdout, exit codes and file
// layouts are gone; only these rows are judged. The same struct is the
// golden file (harness/values/<tool>/<fixture>/<variant>.json).
type Values struct {
	Schema  int       `json:"schema"`
	Tool    string    `json:"tool"`
	Fixture string    `json:"fixture"`
	Variant string    `json:"variant"`
	Argv    []string  `json:"argv,omitempty"` // the upstream argv a golden was recorded with (informational)
	Crap    []CrapRow `json:"crap,omitempty"`
	Dry     []DryPair `json:"dry,omitempty"`
	Mutants []Mutant  `json:"mutants,omitempty"`
	Notes   []string  `json:"notes,omitempty"` // how the rows were derived (e.g. uncovered sites from the universe case)
}

// CrapRow is one crapper entry: a function and its complexity, coverage
// percent and CRAP. Coverage and CRAP are nil when coverage was not
// measured (crapper --no-coverage prints nil).
type CrapRow struct {
	NS       string   `json:"ns"`
	Name     string   `json:"name"`
	CC       int      `json:"cc"`
	Coverage *float64 `json:"coverage"`
	Crap     *float64 `json:"crap"`
}

// Span is one side of a dryer candidate pair.
type Span struct {
	File  string `json:"file"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

func (s Span) String() string {
	return s.File + ":" + strconv.Itoa(s.Start) + "-" + strconv.Itoa(s.End)
}

func (s Span) less(o Span) bool {
	if s.File != o.File {
		return s.File < o.File
	}
	if s.Start != o.Start {
		return s.Start < o.Start
	}
	return s.End < o.End
}

// DryPair is one dryer candidate: two spans (A ≤ B, so the order a tool
// reports them in never matters) and their similarity score.
type DryPair struct {
	A     Span    `json:"a"`
	B     Span    `json:"b"`
	Score float64 `json:"score"`
}

// NewDryPair orders the spans.
func NewDryPair(a, b Span, score float64) DryPair {
	if b.less(a) {
		a, b = b, a
	}
	return DryPair{A: a, B: b, Score: score}
}

// Mutant is one mutation site and its outcome: killed, survived or
// uncovered. Timeout is set only by an adapter that knows a kill was a
// timeout (the store's sentinel '<timeout>'); it is never compared, it only
// lets -timeout-flakes excuse a killed/survived disagreement.
type Mutant struct {
	File        string `json:"file"`
	NS          string `json:"ns"`
	Form        string `json:"form"`
	Start       int    `json:"start"`
	End         int    `json:"end"`
	Original    string `json:"original"`
	Replacement string `json:"replacement"`
	Outcome     string `json:"outcome"`
	Timeout     bool   `json:"timeout,omitempty"`
}

// Outcomes.
const (
	Killed    = "killed"
	Survived  = "survived"
	Uncovered = "uncovered"
)

// siteKey is the site's identity (design-cli §7): file, form, byte span and
// the text replaced. The namespace is part of upstream's id too and is kept
// in the key so two namespaces sharing a file never collide.
func (m Mutant) siteKey() string {
	b, _ := json.Marshal([]any{m.File, m.NS, m.Form, m.Start, m.End, m.Original, m.Replacement})
	return string(b)
}

// sortValues puts every row list in a canonical order so golden files are
// stable and diffs read top to bottom.
func (v *Values) sortValues() {
	sort.SliceStable(v.Crap, func(i, j int) bool {
		a, b := v.Crap[i], v.Crap[j]
		if a.NS != b.NS {
			return a.NS < b.NS
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.CC < b.CC
	})
	sort.SliceStable(v.Dry, func(i, j int) bool {
		a, b := v.Dry[i], v.Dry[j]
		if a.A != b.A {
			return a.A.less(b.A)
		}
		return a.B.less(b.B)
	})
	sort.SliceStable(v.Mutants, func(i, j int) bool {
		a, b := v.Mutants[i], v.Mutants[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Start != b.Start {
			return a.Start < b.Start
		}
		if a.End != b.End {
			return a.End < b.End
		}
		return a.siteKey() < b.siteKey()
	})
}

// Rows is the number of rows of the case's tool.
func (v Values) Rows() int {
	switch v.Tool {
	case "crap":
		return len(v.Crap)
	case "dry":
		return len(v.Dry)
	}
	return len(v.Mutants)
}

func valuesPath(dir, tool, fixture, variant string) string {
	return filepath.Join(dir, tool, fixture, variant+".json")
}

// writeValues writes a golden file: JSON with one row per line, rows sorted,
// so a re-record shows up in git as the rows that changed.
func writeValues(path string, v Values) error {
	v.Schema = 1
	v.sortValues()
	var b bytes.Buffer
	header := struct {
		Schema  int      `json:"schema"`
		Tool    string   `json:"tool"`
		Fixture string   `json:"fixture"`
		Variant string   `json:"variant"`
		Argv    []string `json:"argv,omitempty"`
		Notes   []string `json:"notes,omitempty"`
	}{v.Schema, v.Tool, v.Fixture, v.Variant, v.Argv, v.Notes}
	h, err := marshal(header)
	if err != nil {
		return err
	}
	b.Write(h[:len(h)-1]) // reopen the object to append the row list
	var list any
	name := map[string]string{"crap": "crap", "dry": "dry", "mutate": "mutants"}[v.Tool]
	switch v.Tool {
	case "crap":
		list = v.Crap
	case "dry":
		list = v.Dry
	case "mutate":
		list = v.Mutants
	default:
		return fmt.Errorf("unknown tool %q", v.Tool)
	}
	fmt.Fprintf(&b, ",\n%q: [", name)
	rv := reflect.ValueOf(list)
	for i := 0; i < rv.Len(); i++ {
		row, err := marshal(rv.Index(i).Interface())
		if err != nil {
			return err
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("\n  ")
		b.Write(row)
	}
	if rv.Len() > 0 {
		b.WriteString("\n")
	}
	b.WriteString("]}\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// marshal is json.Marshal without HTML escaping ("<REPO_ROOT>", "->").
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// readValues reads a golden file.
func readValues(path string) (Values, error) {
	var v Values
	b, err := os.ReadFile(path)
	if err != nil {
		return v, fmt.Errorf("no golden values at %s (run `harness/run.sh oracle record` first): %w", path, err)
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return v, fmt.Errorf("%s: %w", path, err)
	}
	if v.Schema != 1 {
		return v, fmt.Errorf("%s: schema %d, want 1", path, v.Schema)
	}
	return v, nil
}
