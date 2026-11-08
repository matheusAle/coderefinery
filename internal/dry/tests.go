package dry

import "github.com/matheusAle/coderefinery/internal/discover"

// Test files too (refine --only dups, docs/design-tests.md §7): the selection walk keeps test
// directories and test files. Pairing and threshold are dryer's; test
// spans just appear as path:start-end.

func hasLanguage(path string) bool { return LanguageOf(path) != "" }

func iterWithTests(roots []string) []string { return discover.IterFilesWith(roots, hasLanguage, true) }
