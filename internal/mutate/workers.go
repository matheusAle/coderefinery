package mutate

// Run mutants in symlink overlays (upstream mutator/workers.py). Each worker
// is a directory under target/mutation-workers with the project linked in
// and a private copy of the file under test.

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/matheusAle/coderefinery/internal/discover"
)

// skipLink: build output and the worker tree itself are never shared.
var skipLink = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".idea": true, ".venv": true, "venv": true, "target": true,
	"dist": true, "build": true, "out": true, "coverage": true, ".metrics": true, "__pycache__": true,
	".pytest_cache": true, ".mypy_cache": true, ".clj-kondo": true, ".gradle": true,
}

// workerCount is workers.worker_count. requested 0 = None.
func workerCount(siteCount, requested int) int {
	processors := runtime.NumCPU()
	limit := processors
	if requested != 0 {
		limit = requested
	}
	return max(1, min(siteCount, processors, limit))
}

// packageDirNames are the skipLink names that are also ordinary package
// names (Go internal/coverage, a Python build package, a Java ...build
// package). Upstream hides them at every depth of the overlay, so a mutant
// in a sibling package fails to build and counts as killed (self-audit C1).
var packageDirNames = map[string]bool{"target": true, "dist": true, "build": true, "out": true, "coverage": true}

// packageDirs is --fix-overlay (DEVIATIONS.md M8): it keeps a skip-listed
// directory in the overlay when it directly holds a source file of the
// mutated file's language, which build output and coverage reports do not
// (Maven target/, Cargo target/, Gradle build/ hold only subdirectories and
// artifacts). root/target is never linked: the worker tree lives in it.
// typescript (TS and JS) is left alone: dist/ and coverage/ HTML reports
// hold .js files there. nil = upstream behaviour.
func packageDirs(root, language string) func(dir, name string) bool {
	if language == "" || language == "typescript" {
		return nil
	}
	workerHome := filepath.Join(root, "target")
	return func(dir, name string) bool {
		p := filepath.Join(dir, name)
		if !packageDirNames[name] || p == workerHome {
			return false
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return false
		}
		for _, e := range entries {
			if e.Type().IsRegular() && discover.LanguageOf(e.Name()) == language {
				return true
			}
		}
		return false
	}
}

// mappedCwd is workers.mapped_cwd.
func mappedCwd(worker, root, cwd string) string {
	rel, ok := discover.RelativeTo(discover.Resolve(cwd), discover.Resolve(root))
	if !ok {
		return worker
	}
	return discover.Resolve(filepath.Join(worker, rel))
}
