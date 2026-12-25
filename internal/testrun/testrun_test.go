package testrun

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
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
