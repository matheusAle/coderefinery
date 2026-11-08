package mutate

// Keeping real-tree runs from collecting worker copies (docs/design-cli.md
// §3.7): measure's suite, per-test and render runs happen before workers
// exist, but a crashed run can leave copies behind until the next
// store.ClearWork, and every copy holds the project's tests. Go's ./...
// skips dot dirs, Cargo and Maven list their members and source roots, and
// pytest's default norecursedirs has ".*", so only the JS runners need
// arguments (and pytest when a project replaces norecursedirs).

import "regexp"

// WorkerExclusions is what a real-tree run of runner appends so it never
// collects .coderefinery/: Vitest --exclude (appended to the config's), Jest
// its resolved testPathIgnorePatterns (`jest --showConfig`; nil = Jest's
// default) plus the project's .coderefinery anchored at <rootDir> (Jest
// matches absolute paths, so an unanchored pattern would also hide every
// test inside a worker, which lives under .coderefinery), Mocha --ignore,
// pytest --ignore. Each is one --flag=value argument, so no array option
// swallows a later positional. Other runners need none.
func WorkerExclusions(runner string, jestIgnore []string) []string {
	switch runner {
	case "vitest":
		return []string{"--exclude=" + workersGlob}
	case "jest":
		if jestIgnore == nil {
			jestIgnore = []string{"/node_modules/"}
		}
		out := make([]string, 0, len(jestIgnore)+1)
		for _, p := range jestIgnore {
			out = append(out, "--testPathIgnorePatterns="+p)
		}
		return append(out, "--testPathIgnorePatterns=<rootDir>/"+regexp.QuoteMeta(".coderefinery")+"/")
	case "mocha":
		return []string{"--ignore=" + workersGlob}
	case "pytest":
		return []string{"--ignore=.coderefinery"}
	}
	return nil
}

const workersGlob = ".coderefinery/**"
