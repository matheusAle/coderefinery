package testrun

// The `go test` pieces measure's Go plan and the wrapping of a user's `go
// test` command (internal/measure/wrap_go-clojure.go) share.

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
