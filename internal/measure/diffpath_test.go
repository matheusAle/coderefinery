package measure

// diff's module path (R3: deleted with diff): modules by marker files,
// each with the command measure ran before calls were required.

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/matheusAle/coderefinery/internal/discover"
)

func TestDiffModulesGroupByMarkerAndNameTheDefaultCommand(t *testing.T) {
	root := discover.Resolve(t.TempDir())
	var files []string
	for name, text := range map[string]string{
		"go.mod": "module example.com/m\n", "calc.go": "package m\n", "svc/go.mod": "module example.com/svc\n", "svc/api/h.go": "package api\n",
		"py/pyproject.toml": "", "py/.venv/bin/python": "", "py/src/b.py": "B = 1\n", "tool.py": "T = 1\n",
		"web/package.json": "{}", "web/node_modules/.bin/jest": "", "web/src/a.js": "export const a = 1\n",
		"site/stray.js": "export const s = 1\n",
		"jvm/pom.xml":   "<project/>", "jvm/src/main/java/A.java": "class A {}\n",
		"gr/build.gradle": "", "gr/gradlew": "", "gr/src/main/java/G.java": "class G {}\n",
		"Cargo.toml": "[workspace]\nmembers = [\"crates/*\"]\n", "crates/core/Cargo.toml": "[package]\nname = \"core\"\n",
		"crates/core/src/lib.rs": "pub fn f() {}\n", "notes.txt": "x\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		testutilWrite(t, path, text)
		if discover.LanguageOf(path) != "" && !strings.Contains(name, "/.venv/") && !strings.Contains(name, "node_modules") {
			files = append(files, path)
		}
	}
	var got []string
	for _, m := range diffModules(root, files) {
		var rels []string
		for _, f := range m.Files {
			rels = append(rels, rel(root, f))
		}
		got = append(got, m.Lang+" "+m.Rel+" ["+strings.Join(rels, " ")+"]: "+strings.Join(diffCommand(root, m.Lang, m.Dir), " "))
	}
	eq(t, "modules and their default commands", got, []string{
		"python . [tool.py]: python3 -m pytest",
		"python py [py/src/b.py]: " + filepath.Join(root, "py", ".venv", "bin", "python") + " -m pytest",
		"go . [calc.go]: go test ./...",
		"go svc [svc/api/h.go]: go test ./...",
		"typescript web [web/src/a.js]: npx jest", // site/stray.js has no package.json above it: left out
		"java gr [gr/src/main/java/G.java]: ./gradlew test",
		"java jvm [jvm/src/main/java/A.java]: mvn -q test",
		"rust . [crates/core/src/lib.rs]: cargo nextest run --workspace", // the crate's cargo workspace
	})
}
