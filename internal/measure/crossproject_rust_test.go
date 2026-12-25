package measure

// Cross-project facts of fixtures/monorepo-rust (design-monorepo §8, §9.3):
// a mutant of core_lib is judged by the suite of whichever project runs it.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// mutantExit runs the call (project, argv) as a mutation worker would, from
// the worker copy of the fixture, and says whether the mutant was killed
// (the suite failed).
func mutantExit(t *testing.T, worker, project string, argv []string) (killed bool, out string) {
	t.Helper()
	inv := callInvocation(worker, &Call{Project: project, Suite: "mutant", Command: argv})
	cmd := callMutate(inv).Command(inv.Dir, filepath.Join(worker, ".coderefinery", "w", "results.xml"), nil)
	if cmd.Prepare != nil {
		if err := cmd.Prepare(); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command(cmd.Argv[0], cmd.Argv[1:]...)
	c.Dir = inv.Dir
	c.Env = append(os.Environ(), cmd.Env...)
	b, err := c.CombinedOutput()
	return err != nil, string(b)
}

// README table of fixtures/monorepo-rust: the clamp high-arm and to_cents
// mutants of core_lib are killed only by app's unit suite (the dependent's
// tests), the percent_of mutant (on a line no suite runs) by none.
func TestCoreMutantIsKilledByTheDependentsTestOnMonorepoRust(t *testing.T) {
	requireTools(t, "cargo", "cargo-nextest")
	suites := []struct {
		name, project string
		argv          []string
	}{
		{"core_lib/unit", "core_lib", []string{"cargo", "nextest", "run", "-p", "core_lib"}},
		{"app/unit", "app", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(price)"}},
		{"app/integration", "app", []string{"cargo", "nextest", "run", "-p", "app", "-E", "binary(checkout)"}},
	}
	for _, m := range []struct {
		name, from, to string
		killedBy       []bool // per suites
	}{
		{"clamp: return hi becomes return lo", "        return hi;", "        return lo;", []bool{false, true, false}},
		{"to_cents: * 100.0 becomes * 10.0", "(n * 100.0).round() as i64", "(n * 10.0).round() as i64", []bool{false, true, false}},
		{"percent_of: * 100.0 becomes * 10.0", "part / total * 100.0", "part / total * 10.0", []bool{false, false, false}},
	} {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			worker := discover.Resolve(t.TempDir())
			copyProject(t, fixturePath(t, "monorepo-rust"), worker)
			lib := filepath.Join(worker, "core_lib", "src", "lib.rs")
			src, err := os.ReadFile(lib)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(src), m.from) {
				t.Fatalf("the mutant site %q is not in core_lib", m.from)
			}
			if err := os.WriteFile(lib, []byte(strings.Replace(string(src), m.from, m.to, 1)), 0o666); err != nil {
				t.Fatal(err)
			}
			var got []bool
			for _, s := range suites {
				killed, out := mutantExit(t, worker, s.project, s.argv)
				if strings.Contains(out, "error[") || strings.Contains(out, "could not compile") {
					t.Fatalf("%s did not build the mutant:\n%s", s.name, out)
				}
				got = append(got, killed)
			}
			eqKilled(t, m.name, got, m.killedBy)
		})
	}
}

func eqKilled(t *testing.T, what string, got, want []bool) {
	t.Helper()
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: killed by [core_lib/unit app/unit app/integration] = %v, want %v", what, got, want)
			return
		}
	}
}
