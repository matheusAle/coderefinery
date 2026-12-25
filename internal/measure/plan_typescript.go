package measure

// The JS/TS pieces the Vitest, Jest, Mocha and node --test families use
// (wrap_javascript.go): the jest-junit wrapper, the toolchain line, the
// lockfiles above a project, node --test's reporters and its LCOV reader.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/coverage"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
	"github.com/coderefinery-dev/coderefinery/internal/testrun"
)

// jsIgnore is the glob of coderefinery's own dir for the runners' discovery.
const jsIgnore = ".coderefinery/**"

// jestReporterArgs points --reporters=jest-junit at the wrapper.
func jestReporterArgs(argv []string, wrapper string) []string {
	out := append([]string(nil), argv...)
	for i, a := range out {
		if a == "--reporters=jest-junit" {
			out[i] = "--reporters=" + wrapper
		}
	}
	return out
}

func writeJestWrapper(path, junit string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(testrun.JestJUnitWrapper(junit)), 0o666)
}

// nodeToolchain is node's version and the runner's.
func nodeToolchain(dir, root, runner string) string {
	parts := []string{}
	if out, err := exec.Command("node", "--version").Output(); err == nil {
		parts = append(parts, "node "+strings.TrimSpace(string(out)))
	}
	if pkg := testrun.NodeModule(dir, root, runner); pkg != "" {
		parts = append(parts, runner+" "+packageVersion(pkg))
	}
	return strings.Join(parts, "; ")
}

func packageVersion(pkgDir string) string {
	raw, err := os.ReadFile(filepath.Join(pkgDir, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct{ Version string }
	_ = json.Unmarshal(raw, &pkg)
	return pkg.Version
}

// lockfiles are the package-manager lockfiles and workspace manifests
// between the module dir and the root (a workspace root's lockfile pins the
// module's dependencies).
func lockfiles(root, dir string) []string {
	var out []string
	for cur := filepath.Dir(dir); len(cur) >= len(root); cur = filepath.Dir(cur) {
		for _, name := range []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb", "pnpm-workspace.yaml", "package.json"} {
			if p := filepath.Join(cur, name); fileExists(p) {
				out = append(out, p)
			}
		}
		if cur == root || filepath.Dir(cur) == cur {
			break
		}
	}
	return out
}

// nodeTestArgs are node's options (they go before the test files) for
// node --test: the junit reporter writing results, the spec reporter on
// stderr and, with lcov (not ""), V8 coverage of the repo at root's
// source files through the lcov reporter.
func nodeTestArgs(results, lcov, root string) []string {
	args := []string{"--test-reporter=junit", "--test-reporter-destination=" + results,
		"--test-reporter=spec", "--test-reporter-destination=stderr"}
	if lcov != "" {
		args = append(args, "--experimental-test-coverage", "--test-reporter=lcov", "--test-reporter-destination="+lcov)
		args = append(args, testrun.NodeTestRepoCoverage(root)...)
	}
	return args
}

// loadNodeLcov reads node's lcov report: lines and its BRDA branch counts
// per line (V8 ranges, not named arms; lcovFile), every file of the repo
// at root by its repo-relative path (a relative key is the run's dir's),
// test files left out.
func loadNodeLcov(path, dir, root string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lcov := coverage.ParseLcov(string(raw))
	cov := &Coverage{Tool: "node --experimental-test-coverage", Granularity: footprint.GranLine, Files: map[string]*CoverageFile{},
		Note: "node:test reports V8 ranges, not branch arms: branch counts per line"}
	for _, key := range lcov.Keys {
		abs := key
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(dir, abs)
		}
		rel, ok := discover.RelativeTo(discover.Resolve(abs), discover.Resolve(root))
		if !ok {
			continue
		}
		if discover.IsTestFile(rel) || strings.Contains("/"+rel, "/node_modules/") {
			continue
		}
		cov.Files[rel] = lcovFile(lcov.Records[key])
	}
	return cov, nil
}
