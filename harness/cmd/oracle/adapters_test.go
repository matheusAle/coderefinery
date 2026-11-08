package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func canned(t *testing.T, set, tool, variant string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	base := "testdata/repo/outputs/" + set + "/" + tool + "/" + variant
	for _, rel := range map[string][]string{
		"crap": {"crap.edn"}, "dry": {"dry.edn"}, "mutate": {"mutate/mini.edn"},
	}[tool] {
		b, err := os.ReadFile(base + "/" + rel)
		if err != nil {
			t.Fatal(err)
		}
		out[".metrics/"+rel] = b
	}
	return out
}

func TestMetricsCrapRowsKeepNilCoverage(t *testing.T) {
	v, err := projectCrap(map[string][]byte{".metrics/crap.edn": []byte(`{:entries [
  {:name "_grade", :namespace "shop.reports", :complexity 6, :coverage nil, :crap nil}
  {:name "GET /users#2", :namespace "routes", :complexity 2, :coverage 20.0, :crap 4.048}]}`)})
	if err != nil {
		t.Fatal(err)
	}
	want := []CrapRow{{NS: "shop.reports", Name: "_grade", CC: 6}, {NS: "routes", Name: "GET /users#2", CC: 2, Coverage: f(20), Crap: f(4.048)}}
	if !reflect.DeepEqual(v.Crap, want) {
		t.Fatalf("rows %+v, want %+v", v.Crap, want)
	}
}

func TestMetricsCrapRefusesAMissingOrMalformedFile(t *testing.T) {
	for name, files := range map[string]map[string][]byte{
		"no file":         {},
		"no entries":      {".metrics/crap.edn": []byte(`{:candidates []}`)},
		"string coverage": {".metrics/crap.edn": []byte(`{:entries [{:name "f", :namespace "n", :complexity 1, :coverage "x", :crap nil}]}`)},
	} {
		if _, err := projectCrap(files); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMetricsDryNoFileIsEmptyOnlyAfterACleanExit(t *testing.T) {
	v, err := projectDry(map[string][]byte{}, 0)
	if err != nil || v.Dry == nil || len(v.Dry) != 0 {
		t.Fatalf("exit 0 without dry.edn: %+v, %v; want an empty set", v.Dry, err)
	}
	if _, err := projectDry(map[string][]byte{}, 1); err == nil {
		t.Fatal("exit 1 without dry.edn: want an error, not an empty set")
	}
	v, err = projectDry(canned(t, "clean", "dry", "default"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []DryPair{{A: Span{"mini.py", 1, 11}, B: Span{"mini.py", 13, 23}, Score: 0.821428571429}}; !reflect.DeepEqual(v.Dry, want) {
		t.Fatalf("pairs %+v, want %+v", v.Dry, want)
	}
}

func TestMetricsMutateUniverseNamesTheUncoveredSites(t *testing.T) {
	universe, err := projectMutate(canned(t, "clean", "mutate", "include-uncovered"), nil)
	if err != nil {
		t.Fatal(err)
	}
	full, err := projectMutate(canned(t, "clean", "mutate", "full"), universe.Mutants)
	if err != nil {
		t.Fatal(err)
	}
	full.sortValues()
	site := func(form string, s, e int, o, r, outcome string) Mutant {
		return Mutant{File: "mini.py", NS: "mini", Form: form, Start: s, End: e, Original: o, Replacement: r, Outcome: outcome}
	}
	want := []Mutant{
		site("defn/grade", 10, 11, ">", ">=", Killed),
		site("defn/grade", 20, 21, "0", "1", Survived),
		site("defn/add", 40, 41, "+", "-", Uncovered),
	}
	if !reflect.DeepEqual(full.Mutants, want) {
		t.Fatalf("sites:\n  got  %+v\n  want %+v", full.Mutants, want)
	}
}

func TestMetricsMutateRefusesUncoveredSitesThatDoNotAddUp(t *testing.T) {
	universe, err := projectMutate(canned(t, "clean", "mutate", "include-uncovered"), nil)
	if err != nil {
		t.Fatal(err)
	}
	full := canned(t, "clean", "mutate", "full")
	var withoutARunSite []Mutant
	for _, m := range universe.Mutants {
		if m.Start != 10 {
			withoutARunSite = append(withoutARunSite, m)
		}
	}
	cases := map[string]struct {
		metrics  map[string][]byte
		universe []Mutant
		want     string
	}{
		"no universe":                     {full, nil, "has no universe"},
		"universe misses a site that ran": {full, withoutARunSite, "is not in the universe"},
		"count differs": {map[string][]byte{".metrics/mutate/mini.edn": []byte(strings.Replace(string(full[".metrics/mutate/mini.edn"]), ":uncovered 1", ":uncovered 2", 1))}, universe.Mutants,
			"mini.py mini defn/add: snapshot says 2 uncovered, universe minus outcomes gives 1"},
		"bad outcome": {map[string][]byte{".metrics/mutate/mini.edn": []byte(`{:namespace "mini" :outcomes {"[\"a\",\"b\",\"c\",1,2,\"<\",\">\"]" :timeout} :forms []}`)}, nil, "neither killed nor survived"},
		"bad id":      {map[string][]byte{".metrics/mutate/mini.edn": []byte(`{:namespace "mini" :outcomes {"[1,2]" :killed} :forms []}`)}, nil, "is not a mutation id"},
	}
	for name, c := range cases {
		_, err := projectMutate(c.metrics, c.universe)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want one containing %q", name, err, c.want)
		}
	}
}
