package main

// Helpers of the end-to-end tests: the binary's TestMain, scratch copies of
// the fixtures, and the asdf node pin.

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/selfupdate"
)

// TestMain lets this test binary stand in for coderefinery when it is run
// as a command: the Go footprint wrapper calls os.Executable() back
// (`<exe> __go-exec ...`). Test flags start with -test.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		os.Exit(run(os.Args[1:], selfupdate.Binary{Version: "(devel)", Build: selfupdate.Dev}, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// copyFixture copies fixtures/<name> (symlinks kept as links) to a temp dir.
// Top-level entries named in linked (e.g. node_modules) are symlinked instead;
// the test skips when one is missing (fixtures/setup-tests.sh installs them).
func copyFixture(t *testing.T, name string, linked ...string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range linked {
		if _, err := os.Stat(filepath.Join(src, l)); err != nil {
			t.Skipf("fixtures/%s/%s missing: run fixtures/setup-tests.sh", name, l)
		}
	}
	dst := filepath.Join(discover.Resolve(t.TempDir()), name)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		for _, l := range linked {
			if rel == l {
				if err := os.Symlink(p, target); err != nil {
					return err
				}
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.IsDir():
			if d.Name() == ".metrics" || d.Name() == ".coderefinery" || d.Name() == "__pycache__" || d.Name() == ".pytest_cache" || d.Name() == "target" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o777)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// pinAsdfNode: an asdf node shim resolves its version from .tool-versions
// files above the cwd (and ~ — under the repo's go wrapper HOME points into
// .local). Outside the repo it may find none: pin the newest installed
// nodejs by env when node does not start there.
func pinAsdfNode(t *testing.T) {
	probe := exec.Command("node", "--version")
	probe.Dir = t.TempDir() // outside the repo, like the scratch copy
	if probe.Run() == nil || os.Getenv("ASDF_NODEJS_VERSION") != "" {
		return
	}
	shim, err := exec.LookPath("node")
	if err != nil {
		return
	}
	versions, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(shim)), "installs", "nodejs", "*"))
	sort.Strings(versions)
	if len(versions) > 0 {
		t.Setenv("ASDF_NODEJS_VERSION", filepath.Base(versions[len(versions)-1]))
	}
}
