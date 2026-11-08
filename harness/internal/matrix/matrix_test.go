package matrix

import (
	"reflect"
	"testing"
)

func TestTemplatesNameTheUpstreamProgramOfEachTool(t *testing.T) {
	for tool, want := range map[string]string{"crap": "/r/upstream/crapper/crapper", "dry": "/r/upstream/dryer/dryer", "mutate": "/r/upstream/mutator/mutator"} {
		argv, err := ExpandTemplate("{upstream}/{upstream_tool}/{upstream_tool} {args}", Case{Tool: tool, Args: []string{"-x"}}, "/r")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(argv, []string{want, "-x"}) {
			t.Errorf("%s: argv %q, want [%q -x]", tool, argv, want)
		}
	}
}

func TestMutateArgsReachOnlyMutateCasesAndLeaveTheMatrixRowAlone(t *testing.T) {
	row := Case{Tool: "mutate", Fixture: "go", Variant: "no-coverage", Args: []string{"--no-coverage"}}
	argv, err := ExpandTemplate("bin/coderefinery {tool} {args}", row.WithMutateArgs([]string{"--min-timeout", "300"}), "/r")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bin/coderefinery", "mutate", "--no-coverage", "--min-timeout", "300"}; !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %q, want %q", argv, want)
	}
	if !reflect.DeepEqual(row.Args, []string{"--no-coverage"}) {
		t.Fatalf("the matrix row was modified: %q", row.Args)
	}
	crap := Case{Tool: "crap", Fixture: "go", Variant: "default"}
	if got := crap.WithMutateArgs([]string{"--min-timeout", "300"}); len(got.Args) != 0 {
		t.Fatalf("crap got mutate args: %q", got.Args)
	}
	if got := row.WithMutateArgs(nil); !reflect.DeepEqual(got.Args, row.Args) {
		t.Fatalf("no extra args: %q", got.Args)
	}
}

func TestLoadExpandsStarAndCommaListsInRowOrder(t *testing.T) {
	cases, err := Load("testdata/lists.txt")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cases {
		names = append(names, c.Name())
	}
	want := []string{"crap/python/default", "crap/go/default", "dry/rust/loose", "dry/java/loose", "mutate/go/full"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("cases %q, want %q", names, want)
	}
	if got := cases[3].Args; !reflect.DeepEqual(got, []string{"--min-lines", "3", "--min-nodes", "5"}) {
		t.Fatalf("dry/java/loose args %q", got)
	}
	if got := Filter(cases, "crap,mutate", "go", "all"); len(got) != 2 || got[0].Name() != "crap/go/default" || got[1].Name() != "mutate/go/full" {
		t.Fatalf("filter crap,mutate on go: %v", got)
	}
}
