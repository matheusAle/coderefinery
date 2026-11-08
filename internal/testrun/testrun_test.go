package testrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
)

func write(t *testing.T, path, content string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// fakeTools puts executables first on PATH (script bodies are /bin/sh).
func fakeTools(t *testing.T, tools map[string]string) {
	t.Helper()
	bin := filepath.Join(discover.Resolve(t.TempDir()), "bin")
	for name, body := range tools {
		write(t, filepath.Join(bin, name), "#!/bin/sh\n"+body+"\n", 0o755)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestModuleRelIsRepoRelative(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	if ModuleRel(root, filepath.Join(root, "svc", "api")) != "svc/api" || ModuleRel(root, root) != "." {
		t.Error("ModuleRel")
	}
}

// buildPlan is buildPlanAt with the outputs where measure puts them.
func buildPlan(root string, m module, opts Options) *plan {
	return buildPlanAt(root, m, opts, rawDir(root, m.language, ModuleRel(root, m.dir)))
}

// rawDir is the module's .coderefinery/work/raw/<lang>[/<slug>].
func rawDir(root, lang, rel string) string {
	base := filepath.Join(root, ".coderefinery", "work", "raw", lang)
	if rel == "." {
		return base
	}
	return filepath.Join(base, strings.ReplaceAll(rel, "/", "__"))
}
