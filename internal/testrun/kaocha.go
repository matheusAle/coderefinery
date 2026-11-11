package testrun

// The Kaocha pieces measure's Clojure plan and the wrapping of a user's
// kaocha command share. The options follow the plugins' documented CLI
// (kaocha-junit-xml; kaocha-cloverage: --cov-output, --[no-]lcov,
// --[no-]cov-html, --[no-]cov-summary).

import "strings"

// KaochaJUnitArgs is the kaocha-junit-xml plugin args writing to results.
func KaochaJUnitArgs(results string) []string {
	return []string{"--plugin", "kaocha.plugin/junit-xml", "--junit-xml-file", results}
}

// KaochaCoverageArgs is the kaocha-cloverage plugin args: LCOV into dir,
// no HTML, no summary.
func KaochaCoverageArgs(dir string) []string {
	return []string{"--plugin", "cloverage", "--cov-output", dir, "--lcov", "--no-cov-html", "--no-cov-summary"}
}

// KaochaFocus is the --focus args for canonical test ids (file::var, or
// ns::var when the id has no file): one `ns/var` per id, the namespace read
// from the file under the usual Clojure test roots (a dash for an
// underscore, a dot for a slash).
func KaochaFocus(tests []string) []string {
	var args []string
	for _, id := range tests {
		parts := strings.Split(id, "::")
		loc, name := parts[0], ""
		if len(parts) > 1 {
			name = parts[len(parts)-1]
		}
		ns := kaochaNamespace(loc)
		if name != "" {
			ns += "/" + name
		}
		args = append(args, "--focus", ns)
	}
	return args
}

// kaochaNamespace is a test file's namespace; loc itself when it is not a
// Clojure file (a namespace already).
func kaochaNamespace(loc string) string {
	base := loc
	for _, ext := range []string{".cljc", ".cljs", ".clj"} {
		if strings.HasSuffix(loc, ext) {
			base = strings.TrimSuffix(loc, ext)
			break
		}
	}
	if base == loc {
		return loc
	}
	for _, root := range []string{"src/test/clojure/", "test/", "spec/", "src/"} {
		if strings.HasPrefix(base, root) {
			base = strings.TrimPrefix(base, root)
			break
		}
	}
	return strings.ReplaceAll(strings.ReplaceAll(base, "/", "."), "_", "-")
}
