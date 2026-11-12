package testrun

import "strings"

// The `go test` pieces measure's Go plan and the wrapping of a user's `go
// test` command (internal/measure/wrap_go-clojure.go) share.

// GoTestFlags are the flags measure adds to a `go test` run: -json and
// -count=1 always; with a profile the count coverprofile over the packages
// of coverpkg (-coverpkg at every level: a package is covered by every
// package's tests, E2; "./..." when empty) and, with exec, the per-test
// footprint wrapper.
func GoTestFlags(profile, exec string, coverpkg []string) []string {
	flags := []string{"-json", "-count=1"}
	if profile == "" {
		return flags
	}
	if len(coverpkg) == 0 {
		coverpkg = []string{"./..."}
	}
	flags = append(flags, "-covermode=count", "-coverpkg="+strings.Join(coverpkg, ","), "-coverprofile="+profile)
	if exec != "" {
		flags = append(flags, "-exec", exec)
	}
	return flags
}
