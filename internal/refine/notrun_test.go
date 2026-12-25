package refine

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/assay"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// design-monorepo §13.3 G1: refine lists the test files no stored suite's
// results name, as advice that never changes the exit.
func TestRefineListsTestFilesNoSuiteRan(t *testing.T) {
	w := monoWorld(t)
	write(t, w.root, "api/tests/test_slow.py", "def test_z():\n    pass\n")
	write(t, w.root, "api/tests/conftest.py", "")
	seed(t, w,
		suiteRun{project: "core", name: "unit", tests: []store.Test{pyTest("core/tests/test_core.py", "test_x")}},
		suiteRun{project: "api", name: "unit", tests: []store.Test{pyTest("api/tests/test_price.py", "test_y")}})
	res := run(t, w, nil)
	if !reflect.DeepEqual(res.NotRun, []string{"api/tests/test_slow.py"}) || !reflect.DeepEqual(res.Sections[assay.NotRunSection], res.NotRun) {
		t.Fatalf("not run %q, section %v", res.NotRun, res.Sections[assay.NotRunSection])
	}
	exit := res.Exit
	if err := os.Remove(filepath.Join(w.root, "api", "tests", "test_slow.py")); err != nil {
		t.Fatal(err)
	}
	if again := run(t, w, nil); again.NotRun != nil || again.Exit != exit {
		t.Fatalf("without the file: not run %q, exit %d (was %d)", again.NotRun, again.Exit, exit)
	}
}
