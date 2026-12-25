package testrun

// The Maven reactor a wrapped command builds (docs/design-monorepo.md
// §5.3): its root (the -f POM's dir) and the dir-named JaCoCo report of
// each of its modules.

import (
	"net/url"
	"path/filepath"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// mavenReactor is the dir of the reactor argv builds from dir: its -f /
// --file POM's dir (a dir names its own pom.xml), else dir. A POM outside
// root leaves dir.
func mavenReactor(root, dir string, argv []string) string {
	for i := 1; i < len(argv); i++ {
		v, ok := "", false
		switch a := argv[i]; {
		case (a == "-f" || a == "--file") && i+1 < len(argv):
			v, ok = argv[i+1], true
		case strings.HasPrefix(a, "--file="):
			v, ok = strings.TrimPrefix(a, "--file="), true
		}
		if !ok {
			continue
		}
		if !filepath.IsAbs(v) {
			v = filepath.Join(dir, v)
		}
		if !discover.IsDir(v) {
			v = filepath.Dir(v)
		}
		v = filepath.Clean(v)
		if !discover.IsRelativeTo(discover.Resolve(v), discover.Resolve(root)) {
			return dir
		}
		return v
	}
	return dir
}

// rootReportName is the report of a module at the repo root: "." never
// comes out of url.PathEscape, so no module dir collides with it.
const rootReportName = "%2E"

// JacocoReportName is the file name a module's JaCoCo XML report is
// collected under: its dir relative to root, path-escaped (one segment),
// so JacocoReportModule reads the module back.
func JacocoReportName(root, module string) string {
	rel, ok := discover.RelativeTo(discover.Resolve(module), discover.Resolve(root))
	if !ok || rel == "." {
		return rootReportName + ".xml"
	}
	return url.PathEscape(rel) + ".xml"
}

// JacocoReportModule is the module dir (repo-relative, "." at the root) a
// collected report names, "" when its name is not one JacocoReportName
// gives (a Gradle project's report).
func JacocoReportModule(name string) string {
	base := strings.TrimSuffix(filepath.Base(name), ".xml")
	if base == rootReportName {
		return "."
	}
	rel, err := url.PathUnescape(base)
	if err != nil || rel == "" || strings.HasPrefix(rel, "/") || strings.Contains("/"+rel+"/", "/../") {
		return ""
	}
	return rel
}
