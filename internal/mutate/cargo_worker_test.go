package mutate

// design-monorepo §9.3: Cargo's relative `path =` dependencies are already
// correct once the root is mirrored, since the worker's copy of the
// dependency is the one the dependent builds.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

func cargoNextest(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a Rust workspace")
	}
	path, err := exec.LookPath("cargo")
	if err != nil {
		t.Skip("no cargo on PATH")
	}
	if err := exec.Command(path, "nextest", "--version").Run(); err != nil {
		t.Skip("no cargo-nextest")
	}
}

func TestWorkerSeesTheMutatedInternalPackageThroughCargoPathDependencies(t *testing.T) {
	cargoNextest(t)
	fixture, err := filepath.Abs(filepath.Join("..", "..", "fixtures", "monorepo-rust"))
	if err != nil {
		t.Fatal(err)
	}
	root := discover.Resolve(t.TempDir())
	if err := mirror(root, fixture, nil); err != nil { // the repo, as the user has it
		t.Fatal(err)
	}
	worker := filepath.Join(workersHome(root), "0")
	if err := mirror(worker, root, nil); err != nil {
		t.Fatal(err)
	}
	// app's unit tests, from the worker's app dir, each worker with its own target dir
	run := func() (string, error) {
		cmd := exec.Command("cargo", "nextest", "run", "-p", "app", "-E", "binary(price)")
		cmd.Dir = filepath.Join(worker, "app")
		cmd.Env = append(os.Environ(), "CARGO_TARGET_DIR="+filepath.Join(worker, "target"))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err != nil {
		t.Fatalf("the unmutated worker fails:\n%s", out)
	}
	// to_cents: * 100.0 becomes * 10.0, in the worker's core_lib only
	lib := filepath.Join(worker, "core_lib", "src", "lib.rs")
	src, err := os.ReadFile(lib)
	if err != nil {
		t.Fatal(err)
	}
	mutant := strings.Replace(string(src), "(n * 100.0).round() as i64", "(n * 10.0).round() as i64", 1)
	if mutant == string(src) {
		t.Fatal("no to_cents site")
	}
	if err := os.WriteFile(lib, []byte(mutant), 0o666); err != nil {
		t.Fatal(err)
	}
	out, err := run()
	if err == nil || !strings.Contains(out, "price_in_cents_converts_the_price") || strings.Contains(out, "error[") {
		t.Fatalf("app's test did not run the worker's mutated core_lib (err %v):\n%s", err, out)
	}
	if real, _ := os.ReadFile(filepath.Join(root, "core_lib", "src", "lib.rs")); string(real) != string(src) {
		t.Errorf("the real tree's core_lib changed")
	}
	if info, err := os.Lstat(filepath.Join(worker, "core_lib", "Cargo.toml")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("core_lib is a real copy in the worker: %v %v", info, err)
	}
}
