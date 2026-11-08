package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Deviation is a case whose values differ from upstream on purpose: an
// upstream bug coderefinery fixes (docs/DEVIATIONS.md, oracle deviations).
// It is listed per adapter in harness/oracle-deviations.txt:
//
//	<adapter> <case> <rule> <reason ...>
//
// A listed case is DEVIATION (it does not fail the run) when it has at least
// one diff and every diff is one its rule allows. A diff the rule does not
// allow fails the case as usual, and so does a listed case with no diff at
// all: the fix it records has stopped working (or the entry is stale).
type Deviation struct {
	Adapter, Case, Rule, Reason string
}

// deviationRules say which diffs a deviation allows.
var deviationRules = map[string]func(Diff) bool{
	// want-uncovered: upstream left the site uncovered (it found no
	// coverage), ours ran it. Every other difference still fails.
	"want-uncovered": func(d Diff) bool {
		return d.Kind == "value" && d.Field == "outcome" && d.Want == Uncovered && (d.Got == Killed || d.Got == Survived)
	},
	// coverage-values: a CRAP row differs only in coverage and CRAP (the
	// row set and complexity still match): ours measured coverage with
	// another instrumentation, or did not measure the file at all.
	"coverage-values": func(d Diff) bool {
		return d.Kind == "value" && (d.Field == "coverage" || d.Field == "crap")
	},
	// want-survived: upstream let the mutant survive, ours killed it (a
	// test upstream does not run for that file noticed it).
	"want-survived": func(d Diff) bool {
		return d.Kind == "value" && d.Field == "outcome" && d.Want == Survived && d.Got == Killed
	},
}

// Allows reports whether the deviation's rule excuses d.
func (dv Deviation) Allows(d Diff) bool { return deviationRules[dv.Rule](d) }

// loadDeviations reads the deviations of adapter from path (a missing file
// means none), keyed by case name.
func loadDeviations(path, adapter string) (map[string]Deviation, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Deviation{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]Deviation{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 4 {
			return nil, fmt.Errorf("%s:%d: want <adapter> <case> <rule> <reason>", path, n)
		}
		dv := Deviation{Adapter: parts[0], Case: parts[1], Rule: parts[2], Reason: strings.Join(parts[3:], " ")}
		if dv.Adapter != "metrics" && dv.Adapter != "store" {
			return nil, fmt.Errorf("%s:%d: adapter %q: want metrics or store", path, n, dv.Adapter)
		}
		if deviationRules[dv.Rule] == nil {
			return nil, fmt.Errorf("%s:%d: unknown rule %q", path, n, dv.Rule)
		}
		if dv.Adapter == adapter {
			out[dv.Case] = dv
		}
	}
	return out, sc.Err()
}
