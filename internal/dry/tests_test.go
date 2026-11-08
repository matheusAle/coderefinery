package dry

import (
	"path/filepath"
	"testing"
)

func TestChangedTestFilesAreTrackedUnderTests(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for path, want := range map[string]bool{
		"tests/test_a.py": true, "src/a.py": true, "src/a_test.go": true, "target/a.py": false, "README.md": false,
	} {
		if got := trackedSource(filepath.Join(root, path), root, hasLanguage); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}
