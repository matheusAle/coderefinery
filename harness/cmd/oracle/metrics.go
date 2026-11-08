package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"coderefinery/harness/internal/edn"
)

// The metrics adapter reads the `.metrics/` EDN files that upstream and
// today's coderefinery commands (crap, dry, mutate) both write, and projects
// them onto Values. It is the adapter for upstream in every mode and for
// "ours" until Phase 2 removes the old commands (then -adapter store).

// projectMetrics turns one run's .metrics files into Values. universe is
// only used by mutate cases measured with coverage: see projectMutate.
func projectMetrics(tool string, metrics map[string][]byte, exit int, universe []Mutant) (Values, error) {
	switch tool {
	case "crap":
		return projectCrap(metrics)
	case "dry":
		return projectDry(metrics, exit)
	case "mutate":
		return projectMutate(metrics, universe)
	}
	return Values{}, fmt.Errorf("unknown tool %q", tool)
}

func projectCrap(metrics map[string][]byte) (Values, error) {
	var v Values
	root, err := parseFile(metrics, ".metrics/crap.edn")
	if err != nil {
		return v, err
	}
	entries, ok := get(root, "entries")
	if !ok || entries.Kind != edn.Vector {
		return v, fmt.Errorf(".metrics/crap.edn: no :entries vector")
	}
	v.Crap = []CrapRow{}
	for i, e := range entries.Items {
		ns, ok1 := str(e, "namespace")
		name, ok2 := str(e, "name")
		cc, ok3 := get(e, "complexity")
		if !ok1 || !ok2 || !ok3 || cc.Kind != edn.Int {
			return v, fmt.Errorf(".metrics/crap.edn: entry %d lacks :namespace, :name or an integer :complexity", i)
		}
		cov, err := optFloat(e, "coverage")
		if err != nil {
			return v, fmt.Errorf(".metrics/crap.edn: entry %d: %v", i, err)
		}
		crap, err := optFloat(e, "crap")
		if err != nil {
			return v, fmt.Errorf(".metrics/crap.edn: entry %d: %v", i, err)
		}
		v.Crap = append(v.Crap, CrapRow{NS: ns, Name: name, CC: int(cc.Int), Coverage: cov, Crap: crap})
	}
	return v, nil
}

// projectDry reads .metrics/dry.edn. dryer writes no file when there is no
// source file of its languages (the javascript fixtures), and exits 0: that
// is an empty candidate set, not an error.
func projectDry(metrics map[string][]byte, exit int) (Values, error) {
	v := Values{Dry: []DryPair{}}
	if _, ok := metrics[".metrics/dry.edn"]; !ok && exit == 0 {
		v.Notes = append(v.Notes, "no .metrics/dry.edn and exit 0: no files of a dryer language")
		return v, nil
	}
	root, err := parseFile(metrics, ".metrics/dry.edn")
	if err != nil {
		return v, err
	}
	cands, ok := get(root, "candidates")
	if !ok || cands.Kind != edn.Vector {
		return v, fmt.Errorf(".metrics/dry.edn: no :candidates vector")
	}
	for i, c := range cands.Items {
		score, err := optFloat(c, "score")
		if err != nil || score == nil {
			return v, fmt.Errorf(".metrics/dry.edn: candidate %d: no numeric :score", i)
		}
		l, errL := span(c, "left")
		r, errR := span(c, "right")
		if errL != nil || errR != nil {
			return v, fmt.Errorf(".metrics/dry.edn: candidate %d: bad :left/:right", i)
		}
		v.Dry = append(v.Dry, NewDryPair(l, r, *score))
	}
	return v, nil
}

func span(c edn.Value, key string) (Span, error) {
	m, ok := get(c, key)
	if !ok || m.Kind != edn.Map {
		return Span{}, fmt.Errorf("no :%s map", key)
	}
	file, ok := str(m, "file")
	s, ok1 := get(m, "start-line")
	e, ok2 := get(m, "end-line")
	if !ok || !ok1 || !ok2 || s.Kind != edn.Int || e.Kind != edn.Int {
		return Span{}, fmt.Errorf("bad :%s", key)
	}
	return Span{File: file, Start: int(s.Int), End: int(e.Int)}, nil
}

// formRef identifies a mutator form: one function key in one file.
type formRef struct{ file, ns, form string }

// mutateSnapshot is everything the .metrics/mutate/**.edn snapshots of one
// run say: the outcome of every site that ran, and per form how many of its
// sites were uncovered.
type mutateSnapshot struct {
	outcomes  map[string]Mutant // siteKey → site with outcome killed/survived
	uncovered map[formRef]int
}

func readMutateSnapshots(metrics map[string][]byte) (mutateSnapshot, error) {
	snap := mutateSnapshot{outcomes: map[string]Mutant{}, uncovered: map[formRef]int{}}
	for _, name := range sortedKeys(metrics) {
		if !strings.HasPrefix(name, ".metrics/mutate/") || !strings.HasSuffix(name, ".edn") {
			continue
		}
		root, err := parseFile(metrics, name)
		if err != nil {
			return snap, err
		}
		outcomes, ok := get(root, "outcomes")
		if !ok || outcomes.Kind != edn.Map {
			return snap, fmt.Errorf("%s: no :outcomes map", name)
		}
		for i, k := range outcomes.Keys {
			m, err := parseMutationID(k.Text)
			if k.Kind != edn.String || err != nil {
				return snap, fmt.Errorf("%s: outcome key %s is not a mutation id: %v", name, k, err)
			}
			val := outcomes.Vals[i]
			m.Outcome = strings.TrimPrefix(val.Text, ":")
			if (val.Kind != edn.Keyword && val.Kind != edn.String) || (m.Outcome != Killed && m.Outcome != Survived) {
				return snap, fmt.Errorf("%s: outcome %s of %s is neither killed nor survived", name, val, k.Text)
			}
			snap.outcomes[m.siteKey()] = m
		}
		ns, _ := str(root, "namespace")
		forms, _ := get(root, "forms")
		for _, f := range forms.Items {
			id, _ := str(f, "id")
			file, _ := str(f, "file")
			u, ok := get(f, "uncovered")
			if ok && u.Kind == edn.Int && u.Int > 0 {
				snap.uncovered[formRef{file, ns, id}] += int(u.Int)
			}
		}
	}
	return snap, nil
}

// parseMutationID reads mutator's site id, the JSON array
// [file, namespace, form, start, end, original, replacement].
func parseMutationID(s string) (Mutant, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return Mutant{}, err
	}
	if len(raw) != 7 {
		return Mutant{}, fmt.Errorf("want 7 elements, got %d", len(raw))
	}
	var m Mutant
	for i, dst := range []any{&m.File, &m.NS, &m.Form, &m.Start, &m.End, &m.Original, &m.Replacement} {
		if err := json.Unmarshal(raw[i], dst); err != nil {
			return Mutant{}, fmt.Errorf("element %d: %v", i, err)
		}
	}
	return m, nil
}

// projectMutate turns mutate snapshots into per-site outcomes.
//
// mutator's snapshots record killed and survived per site but only a
// per-form count of uncovered sites. With universe == nil (a --no-coverage
// run, where every site runs) the snapshot outcomes are the whole answer and
// no form may report an uncovered site. With a universe (every site of the
// fixture, from the same side's --no-coverage case), the sites of the
// universe that have no outcome are this run's uncovered sites; their count
// per form must equal the snapshot's :uncovered, and every site that ran
// must be in the universe, or the projection is refused.
func projectMutate(metrics map[string][]byte, universe []Mutant) (Values, error) {
	v := Values{Mutants: []Mutant{}}
	snap, err := readMutateSnapshots(metrics)
	if err != nil {
		return v, err
	}
	for _, k := range sortedKeys(snap.outcomes) {
		v.Mutants = append(v.Mutants, snap.outcomes[k])
	}
	if universe == nil {
		if len(snap.uncovered) > 0 {
			return v, fmt.Errorf("the snapshots report %d form(s) with uncovered sites, but this case has no universe to name them (it needs a --no-coverage case of the same fixture)", len(snap.uncovered))
		}
		return v, nil
	}
	inUniverse := map[string]bool{}
	derived := map[formRef]int{}
	for _, u := range universe {
		k := u.siteKey()
		inUniverse[k] = true
		if _, ran := snap.outcomes[k]; ran {
			continue
		}
		u.Outcome, u.Timeout = Uncovered, false
		v.Mutants = append(v.Mutants, u)
		derived[formRef{u.File, u.NS, u.Form}]++
	}
	for k := range snap.outcomes {
		if !inUniverse[k] {
			return v, fmt.Errorf("site %s ran but is not in the universe (the --no-coverage case found other sites)", k)
		}
	}
	refs := map[formRef]bool{}
	for r := range derived {
		refs[r] = true
	}
	for r := range snap.uncovered {
		refs[r] = true
	}
	var bad []string
	for r := range refs {
		if derived[r] != snap.uncovered[r] {
			bad = append(bad, fmt.Sprintf("%s %s %s: snapshot says %d uncovered, universe minus outcomes gives %d", r.file, r.ns, r.form, snap.uncovered[r], derived[r]))
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		return v, fmt.Errorf("uncovered sites do not add up: %s", strings.Join(bad, "; "))
	}
	v.Notes = append(v.Notes, "uncovered sites = universe (the fixture's --no-coverage case) minus the sites that ran; checked against each form's :uncovered")
	return v, nil
}

// EDN helpers.

func parseFile(metrics map[string][]byte, name string) (edn.Value, error) {
	b, ok := metrics[name]
	if !ok {
		return edn.Value{}, fmt.Errorf("no %s", name)
	}
	v, err := edn.Parse(string(b))
	if err != nil {
		return v, fmt.Errorf("%s: %v", name, err)
	}
	if v.Kind != edn.Map {
		return v, fmt.Errorf("%s: top level is %s, not a map", name, v.Kind)
	}
	return v, nil
}

// get looks up a keyword key in an EDN map.
func get(m edn.Value, key string) (edn.Value, bool) {
	if m.Kind != edn.Map {
		return edn.Value{}, false
	}
	for i, k := range m.Keys {
		if k.Kind == edn.Keyword && k.Text == key {
			return m.Vals[i], true
		}
	}
	return edn.Value{}, false
}

func str(m edn.Value, key string) (string, bool) {
	v, ok := get(m, key)
	if !ok || v.Kind != edn.String {
		return "", false
	}
	return v.Text, true
}

// optFloat reads a number that may be nil. An int is accepted (crapper
// writes floats, but a value is a value).
func optFloat(m edn.Value, key string) (*float64, error) {
	v, ok := get(m, key)
	if !ok {
		return nil, fmt.Errorf("no :%s", key)
	}
	switch v.Kind {
	case edn.Nil:
		return nil, nil
	case edn.Float:
		f := v.Float
		return &f, nil
	case edn.Int:
		f := float64(v.Int)
		return &f, nil
	}
	return nil, fmt.Errorf(":%s is %s, not a number or nil", key, v.Kind)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
