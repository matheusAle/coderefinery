package main

// Helpers of the end-to-end tests: the binary's TestMain, scratch copies of
// the fixtures, and the asdf node pin.

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/config"
	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/export"
	"github.com/matheusAle/coderefinery/internal/measure"
	"github.com/matheusAle/coderefinery/internal/selfupdate"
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
// Top-level entries named in linked (e.g. node_modules) are symlinked instead.
func copyFixture(t *testing.T, name string, linked ...string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "fixtures", name))
	if err != nil {
		t.Fatal(err)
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

// legacyMeasure runs measure's module path in process (measure.Options.Call
// nil): the path diff still measures with until R1 and R3, which the CLI no
// longer reaches (every CLI measure is a call). The tests of what only that
// path does (module grouping, --changed, config measure.test-command,
// impact selection) and of diff's base use it. args are the old flags:
// --per-test, --mutants[=MODE], --lines N,..., --min-timeout S,
// --max-workers N, --base REF, --base-bundle FILE, --changed, --fresh,
// --no-coverage, --include-uncovered, --keep-raw, --plan, --renders,
// --verbose, --set K=V, --config FILE, and positionals.
func legacyMeasure(t *testing.T, root string, args ...string) measured {
	t.Helper()
	opts := measure.Options{Root: root, Repeat: 1, TimeoutFactor: 10, MinTimeout: 2, Tool: "v0.0.0-test",
		Mutator: mutantsEngine, Sites: mutantSites}
	configFile, given := config.Path(root), false
	var sets []string
	next := func(i *int) string {
		*i++
		if *i >= len(args) {
			t.Fatalf("legacyMeasure: %s needs a value", args[*i-1])
		}
		return args[*i]
	}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--per-test":
			opts.PerTest = true
		case a == "--mutants":
			opts.Mutants = measure.MutantsChanged
		case strings.HasPrefix(a, "--mutants="):
			opts.Mutants = strings.TrimPrefix(a, "--mutants=")
		case a == "--lines":
			for _, n := range strings.Split(next(&i), ",") {
				v, err := strconv.Atoi(n)
				if err != nil {
					t.Fatal(err)
				}
				opts.Lines = append(opts.Lines, v)
			}
			if opts.Mutants == "" {
				opts.Mutants = measure.MutantsChanged
			}
		case a == "--min-timeout":
			v, err := strconv.ParseFloat(next(&i), 64)
			if err != nil {
				t.Fatal(err)
			}
			opts.MinTimeout = v
		case a == "--max-workers":
			v, err := strconv.Atoi(next(&i))
			if err != nil {
				t.Fatal(err)
			}
			opts.MaxWorkers = v
		case a == "--base":
			opts.Base = next(&i)
		case a == "--base-bundle":
			bundle := next(&i)
			opts.BaseBundle = bundle
			opts.FetchBundle = func(ctx context.Context, dst string) error { return export.ReadBundle(ctx, bundle, dst, nil) }
		case a == "--changed":
			opts.Changed = true
		case a == "--fresh":
			opts.Fresh = true
		case a == "--no-coverage":
			opts.NoCoverage = true
		case a == "--include-uncovered":
			opts.IncludeUncovered = true
		case a == "--keep-raw":
			opts.KeepRaw = true
		case a == "--plan":
			opts.PlanOnly = true
		case a == "--renders":
			opts.Renders = true
		case a == "--verbose":
			opts.Verbose = true
		case a == "--set":
			sets = append(sets, next(&i))
		case a == "--config":
			configFile, given = next(&i), true
		case strings.HasPrefix(a, "-"):
			t.Fatalf("legacyMeasure: flag %s", a)
		default:
			opts.Positionals = append(opts.Positionals, a)
		}
	}
	cfg, err := config.Load(configFile, given, sets)
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	opts.Config, opts.Stderr = cfg, &stderr
	rep, err := measure.Run(context.Background(), opts)
	m := measured{stderr: stderr.String()}
	if err != nil {
		m.code, m.stderr = 1, m.stderr+"coderefinery: "+err.Error()+"\n"
		return m
	}
	var out bytes.Buffer
	if err := rep.Doc().Write(&out); err != nil {
		t.Fatal(err)
	}
	m.code, m.stdout = rep.Exit, out.String()
	if err := json.Unmarshal(out.Bytes(), &m.doc); err != nil {
		t.Fatalf("the measure document: %v", err)
	}
	return m
}

// legacyOK is legacyMeasure that must exit 0.
func legacyOK(t *testing.T, root string, args ...string) measured {
	t.Helper()
	m := legacyMeasure(t, root, args...)
	if m.code != 0 {
		t.Fatalf("legacy measure %v: exit %d\n%s\n%s", args, m.code, m.stdout, m.stderr)
	}
	return m
}
