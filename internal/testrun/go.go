package testrun

// The `go test` pieces measure's Go plan and the wrapping of a user's `go
// test` command (internal/measure/wrap_go-clojure.go) share.

import (
	"sort"
	"strings"
)

// GoTestFlags are the flags measure adds to a `go test` run: -json and
// -count=1 always; with a profile the count coverprofile over every package
// of the module (-coverpkg at every level: a package is covered by every
// package's tests, E2) and, with exec, the per-test footprint wrapper.
func GoTestFlags(profile, exec string) []string {
	flags := []string{"-json", "-count=1"}
	if profile == "" {
		return flags
	}
	flags = append(flags, "-covermode=count", "-coverpkg=./...", "-coverprofile="+profile)
	if exec != "" {
		flags = append(flags, "-exec", exec)
	}
	return flags
}

// GoPackages are the packages (import paths) the canonical go test ids
// (import path::TestX[/sub]) name, sorted.
func GoPackages(tests []string) []string {
	set := map[string]bool{}
	for _, t := range tests {
		if pkg, _, ok := strings.Cut(t, "::"); ok {
			set[pkg] = true
		}
	}
	out := make([]string, 0, len(set))
	for pkg := range set {
		out = append(out, pkg)
	}
	sort.Strings(out)
	return out
}
