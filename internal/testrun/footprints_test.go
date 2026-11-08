package testrun

import (
	"os"
	"path/filepath"
	"testing"
)

// preparedPlan is buildPlan followed by its setup writes, as execute runs
// them before the steps.
func preparedPlan(t *testing.T, root string, m module, opts Options) *plan {
	t.Helper()
	p := buildPlan(root, m, opts)
	for _, fn := range p.prepare {
		if err := fn(); err != nil {
			t.Fatalf("prepare: %v", err)
		}
	}
	return p
}

// Building a plan only probes: measure --plan prints it without writing.
func TestBuildPlanWritesNothingUntilPrepare(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "calc.go")
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/calc\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	p := buildPlan(root, module{language: "go", dir: root, files: []string{src}}, Options{Footprints: true})
	if _, err := os.Stat(filepath.Join(root, ".coderefinery")); !os.IsNotExist(err) || len(p.prepare) == 0 {
		t.Fatalf("buildPlan wrote %v (prepare %d)", err, len(p.prepare))
	}
	preparedPlan(t, root, module{language: "go", dir: root, files: []string{src}}, Options{Footprints: true})
	if _, err := os.Stat(filepath.Join(root, ".coderefinery", "work", "raw", "go", "footprints", "go-exec.sh")); err != nil {
		t.Fatalf("prepare writes the wrapper: %v", err)
	}
}
