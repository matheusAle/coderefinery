package store

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/coderefinery-dev/coderefinery"

// The one third-party dependency (docs/design-cli.md §3.1) and what it
// pulls in. Changing either list is a design decision, not a refactor.
var (
	allowedDirect   = []string{"modernc.org/sqlite"}
	allowedIndirect = []string{
		"github.com/dustin/go-humanize", "github.com/google/uuid", "github.com/mattn/go-isatty",
		"github.com/ncruces/go-strftime", "github.com/remyoudompheng/bigfft", "golang.org/x/sys",
		"modernc.org/libc", "modernc.org/mathutil", "modernc.org/memory",
	}
	// Only internal/store may import these.
	storeOnly = map[string]bool{"database/sql": true, "database/sql/driver": true}
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("repo root: %v", err)
	}
	return dir
}

// requires is a go.mod's require lines: path -> indirect.
func requires(t *testing.T, gomod string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(gomod)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	block := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "require (":
			block = true
			continue
		case block && line == ")":
			block = false
			continue
		case strings.HasPrefix(line, "require "):
			line = strings.TrimPrefix(line, "require ")
		case !block:
			continue
		}
		if f := strings.Fields(line); len(f) >= 2 {
			out[f[0]] = strings.Contains(line, "// indirect")
		}
	}
	return out
}

// TestOnlyStoreImportsSQLite fails when a package other than internal/store
// imports database/sql or any third-party module, when go.mod requires a
// module beyond modernc.org/sqlite and its dependencies, or when harness/
// or bench/ (stdlib-only modules) require anything.
func TestOnlyStoreImportsSQLite(t *testing.T) {
	root := repoRoot(t)
	store := filepath.Join(root, "internal", "store")
	var violations []string
	nested := []string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir // ignored by the go tool too
			}
			if path != root {
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					nested = append(nested, path)
					return filepath.SkipDir // another module
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		inStore := filepath.Dir(path) == store
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(p, "/")
			thirdParty := strings.Contains(first, ".") && p != modulePath && !strings.HasPrefix(p, modulePath+"/")
			if (thirdParty || storeOnly[p]) && !inStore {
				rel, _ := filepath.Rel(root, path)
				violations = append(violations, rel+" imports "+p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Fatalf("only internal/store may import database/sql or third-party modules:\n%s", strings.Join(violations, "\n"))
	}

	var direct, indirect []string
	for p, ind := range requires(t, filepath.Join(root, "go.mod")) {
		if ind {
			indirect = append(indirect, p)
		} else {
			direct = append(direct, p)
		}
	}
	sort.Strings(direct)
	sort.Strings(indirect)
	if !reflect.DeepEqual(direct, allowedDirect) || !reflect.DeepEqual(indirect, allowedIndirect) {
		t.Fatalf("go.mod requires\n direct   %v\n indirect %v\nallowed\n direct   %v\n indirect %v", direct, indirect, allowedDirect, allowedIndirect)
	}

	for _, dir := range []string{"harness", "bench"} {
		if reqs := requires(t, filepath.Join(root, dir, "go.mod")); len(reqs) > 0 {
			t.Errorf("%s/go.mod must stay stdlib-only, requires %v", dir, reqs)
		}
	}
	if len(nested) == 0 {
		t.Fatal("walk found no nested module: is the root right?")
	}
}
