package coverage

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The samples under testdata/branches: llvm-cov-*.json are written by hand
// in cargo-llvm-cov's export format.

func sample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "branches", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReadLlvmUnitsKeepsRegionsBesideBranches(t *testing.T) {
	files, err := ReadLlvmUnits(bytes.NewReader(sample(t, "llvm-cov-branches.json")), nil)
	if err != nil {
		t.Fatal(err)
	}
	u := files["/build/ub-demo/src/lib.rs"]
	wantBranches := map[LlvmSpan][2]int{{4, 8, 4, 13}: {1, 0}, {4, 17, 4, 23}: {0, 1}, {19, 12, 19, 19}: {2, 0}}
	wantRegions := map[LlvmSpan]int{{3, 30, 11, 2}: 1, {4, 24, 6, 6}: 0}
	if len(files) != 1 || !reflect.DeepEqual(u.Branches, wantBranches) || !reflect.DeepEqual(u.Regions, wantRegions) {
		t.Fatalf("units %+v", u)
	}
	// instantiations sharing a span add up; gap regions (kind 3) are dropped
	regions, _ := ReadLlvmUnits(bytes.NewReader(sample(t, "llvm-cov-regions.json")), nil)
	if r := regions["/build/ub-demo/src/lib.rs"].Regions; len(r) != 10 || r[LlvmSpan{19, 20, 19, 25}] != 3 {
		t.Fatalf("regions %+v", r)
	}
	if _, err := ReadLlvmUnits(strings.NewReader("{"), nil); err == nil || !strings.HasPrefix(err.Error(), "llvm-cov JSON: ") {
		t.Errorf("bad JSON: %v", err)
	}
}
