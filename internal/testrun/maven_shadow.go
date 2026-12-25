package testrun

// The repo's own Maven modules a wrapped command resolves from the local
// repository instead of the working tree (docs/design-monorepo.md §9.3):
// their coverage is not the working tree's, and a mutation worker never
// sees them mutated. measure warns once, in the plan's note.

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// pomModel is what a POM says of its artifact and its direct dependencies
// (dependencyManagement's are not dependencies).
type pomModel struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Parent     struct {
		GroupID string `xml:"groupId"`
		Version string `xml:"version"`
	} `xml:"parent"`
	Dependencies []pomDependency `xml:"dependencies>dependency"`
}

type pomDependency struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
}

// mavenModule is one module of the repo.
type mavenModule struct {
	dir                      string
	group, artifact, version string
	deps                     []pomDependency
}

// mavenModules is every module below root whose POM reads (target, src
// and hidden dirs left out).
func mavenModules(root string) []mavenModule {
	var out []mavenModule
	for _, dir := range buildDirs(root, isMavenModule) {
		raw, err := os.ReadFile(filepath.Join(dir, "pom.xml"))
		if err != nil {
			continue
		}
		var m pomModel
		if xml.Unmarshal(raw, &m) != nil || m.ArtifactID == "" {
			continue
		}
		mod := mavenModule{dir: dir, group: m.GroupID, artifact: m.ArtifactID, version: m.Version, deps: m.Dependencies}
		if mod.group == "" {
			mod.group = m.Parent.GroupID
		}
		if mod.version == "" {
			mod.version = m.Parent.Version
		}
		out = append(out, mod)
	}
	return out
}

// names is whether the dependency d (or a -pl [group]:artifact) is m.
func (m mavenModule) names(group, artifact string) bool {
	return artifact == m.artifact && (group == "" || strings.Contains(group, "${") || group == m.group)
}

// mavenBuilt are the modules the command builds: those of the reactor
// (below its root), narrowed by -pl (dirs or [group]:artifact, `!x`
// excluded) and widened by -am to the reactor modules they depend on.
func mavenBuilt(reactor string, argv []string, modules []mavenModule) map[string]bool {
	var inReactor []mavenModule
	for _, m := range modules {
		if discover.IsRelativeTo(m.dir, reactor) {
			inReactor = append(inReactor, m)
		}
	}
	var selected []string
	alsoMake := false
	for i := 1; i < len(argv); i++ {
		switch a := argv[i]; {
		case (a == "-pl" || a == "--projects") && i+1 < len(argv):
			selected = append(selected, strings.Split(argv[i+1], ",")...)
			i++
		case strings.HasPrefix(a, "--projects="):
			selected = append(selected, strings.Split(strings.TrimPrefix(a, "--projects="), ",")...)
		case a == "-am" || a == "--also-make":
			alsoMake = true
		}
	}
	built := map[string]bool{}
	if len(selected) == 0 {
		for _, m := range inReactor {
			built[m.dir] = true
		}
		return built
	}
	for _, sel := range selected {
		sel = strings.TrimPrefix(sel, "?")
		if sel == "" || strings.HasPrefix(sel, "!") || strings.HasPrefix(sel, "-") {
			continue
		}
		for _, m := range inReactor {
			if group, artifact, isID := strings.Cut(sel, ":"); isID && m.names(group, artifact) ||
				!isID && filepath.Clean(filepath.Join(reactor, sel)) == m.dir {
				built[m.dir] = true
			}
		}
	}
	for grew := alsoMake; grew; {
		grew = false
		for _, m := range inReactor {
			if !built[m.dir] {
				continue
			}
			for _, d := range m.deps {
				for _, dep := range inReactor {
					if !built[dep.dir] && dep.names(d.GroupID, d.ArtifactID) {
						built[dep.dir], grew = true, true
					}
				}
			}
		}
	}
	return built
}

// mavenShadowed are the repo's own modules a module the command builds
// depends on, that the command does not build, and that sit in the local
// repository: Maven resolves them from there, not from the working tree,
// so their coverage is not the working tree's and a mutation worker never
// sees them mutated (design-monorepo §9.3). Repo-relative dirs, sorted.
func mavenShadowed(root, reactor string, argv []string) []string {
	root, reactor = discover.Resolve(root), discover.Resolve(reactor)
	modules := mavenModules(root)
	built := mavenBuilt(reactor, argv, modules)
	repo := mavenLocalRepository(reactor, argv)
	seen := map[string]bool{}
	var out []string
	for _, b := range modules {
		if !built[b.dir] {
			continue
		}
		for _, d := range b.deps {
			for _, m := range modules {
				if built[m.dir] || seen[m.dir] || !m.names(d.GroupID, d.ArtifactID) || !installed(repo, m) {
					continue
				}
				seen[m.dir] = true
				rel, _ := discover.RelativeTo(m.dir, root)
				out = append(out, rel)
			}
		}
	}
	sort.Strings(out)
	return out
}

// installed is whether the module's artifact (at its version when the POM
// names a literal one) is in the local repository.
func installed(repo string, m mavenModule) bool {
	if m.group == "" || strings.Contains(m.group, "${") {
		return false
	}
	dir := filepath.Join(repo, filepath.FromSlash(strings.ReplaceAll(m.group, ".", "/")), m.artifact)
	if m.version != "" && !strings.Contains(m.version, "${") {
		dir = filepath.Join(dir, m.version)
	}
	return discover.IsDir(dir)
}

// mavenLocalRepository is the run's local repository: -Dmaven.repo.local
// on the command line, else in the reactor's .mvn/maven.config, else
// localRepository (MAVEN_ARGS, MAVEN_OPTS, ~/.m2/repository).
func mavenLocalRepository(reactor string, argv []string) string {
	words := append([]string(nil), argv...)
	if raw, err := os.ReadFile(filepath.Join(reactor, ".mvn", "maven.config")); err == nil {
		words = append(words, strings.Fields(string(raw))...)
	}
	for i, w := range words {
		if w == "-D" && i+1 < len(words) {
			w = "-D" + words[i+1]
		}
		if v, ok := strings.CutPrefix(w, "-Dmaven.repo.local="); ok {
			if !filepath.IsAbs(v) {
				v = filepath.Join(reactor, v)
			}
			return v
		}
	}
	return localRepository()
}

// mavenShadowNote is the plan's warning when a module the command depends
// on comes from the local repository, "" when none does.
func mavenShadowNote(root, reactor string, argv []string) string {
	shadowed := mavenShadowed(root, reactor, argv)
	if len(shadowed) == 0 {
		return ""
	}
	verb := "is"
	if len(shadowed) > 1 {
		verb = "are"
	}
	repo := mavenLocalRepository(reactor, argv)
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, ok := discover.RelativeTo(repo, home); ok && rel != "." {
			repo = "~/" + rel
		}
	}
	return strings.Join(shadowed, ", ") + " " + verb + " resolved from " + repo +
		", not the working tree: run the reactor from its root (-f <root>/pom.xml -pl <project> -am)"
}

// joinNote joins two notes with "; ", either may be empty.
func joinNote(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}
