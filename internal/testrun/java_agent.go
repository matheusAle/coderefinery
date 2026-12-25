package testrun

// A project's own JaCoCo agent (bug 3 of docs/design-cli.md §6): commons-cli
// inherits a `prepare-agent` execution (commons-parent's jacoco profile).
// Adding ours from the command line put two agents of different versions on
// the test JVM (`duplicate class definition for java.lang.$JaCoCo`, no
// results); the benchmark needed MAVEN_ARGS='-P!jacoco'. When the
// effective POM binds prepare-agent, the plan reuses that agent: our user
// properties (destFile, propertyName) configure it, and the report goal
// runs at its version.

import (
	"bytes"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
)

// jacocoAgent is the project's own prepare-agent binding.
type jacocoAgent struct {
	Version      string // the plugin version ("" = whatever the project resolves)
	PropertyName string // set explicitly in the execution: the property the agent line goes to
}

// reportGoal is the report goal at the agent's version.
func (a jacocoAgent) reportGoal() string {
	if a.Version == "" {
		return "org.jacoco:jacoco-maven-plugin:report"
	}
	return "org.jacoco:jacoco-maven-plugin:" + a.Version + ":report"
}

// javaOwnAgent finds a prepare-agent execution bound in the module's
// effective POM, asked of mvn (the executable and the options of the run,
// so -o, -s, -P and -pl apply to the probe too). A POM chain (the module,
// its local parents, parents in the local repository) that never names
// jacoco-maven-plugin skips the probe.
func javaOwnAgent(dir string, mvn []string) (jacocoAgent, bool) {
	if !mentionsJacoco(dir) {
		return jacocoAgent{}, false
	}
	args := append([]string(nil), mvn[1:]...)
	if !slices.Contains(args, "-q") && !slices.Contains(args, "--quiet") {
		args = append(args, "-q")
	}
	cmd := exec.Command(mvn[0], append(args, "help:effective-pom", "-Doutput=/dev/stdout")...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return jacocoAgent{}, false
	}
	return ownAgentIn(out)
}

type effPlugin struct {
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Executions []struct {
		Goals  []string `xml:"goals>goal"`
		Config struct {
			PropertyName string `xml:"propertyName"`
			Skip         string `xml:"skip"`
		} `xml:"configuration"`
	} `xml:"executions>execution"`
	Config struct {
		PropertyName string `xml:"propertyName"`
		Skip         string `xml:"skip"`
	} `xml:"configuration"`
}

type effProject struct {
	Plugins []effPlugin `xml:"build>plugins>plugin"`
}

// ownAgentIn reads `mvn help:effective-pom` output: one <project> or a
// reactor's <projects>.
func ownAgentIn(out []byte) (jacocoAgent, bool) {
	start := bytes.IndexByte(out, '<')
	if start < 0 {
		return jacocoAgent{}, false
	}
	var projects []effProject
	var many struct {
		Projects []effProject `xml:"project"`
	}
	var one effProject
	if bytes.Contains(out, []byte("<projects")) {
		if xml.Unmarshal(out[start:], &many) != nil {
			return jacocoAgent{}, false
		}
		projects = many.Projects
	} else {
		if xml.Unmarshal(out[start:], &one) != nil {
			return jacocoAgent{}, false
		}
		projects = []effProject{one}
	}
	for _, p := range projects {
		for _, pl := range p.Plugins {
			if pl.ArtifactID != "jacoco-maven-plugin" || pl.Config.Skip == "true" {
				continue
			}
			for _, ex := range pl.Executions {
				for _, g := range ex.Goals {
					if g == "prepare-agent" && ex.Config.Skip != "true" {
						prop := ex.Config.PropertyName
						if prop == "" {
							prop = pl.Config.PropertyName
						}
						return jacocoAgent{Version: strings.TrimSpace(pl.Version), PropertyName: strings.TrimSpace(prop)}, true
					}
				}
			}
		}
	}
	return jacocoAgent{}, false
}

var (
	pomParent = regexp.MustCompile(`(?s)<parent>(.*?)</parent>`)
	pomField  = func(tag string) *regexp.Regexp {
		return regexp.MustCompile(`<` + tag + `>\s*([^<\s]+)\s*</` + tag + `>`)
	}
	pomGroup   = pomField("groupId")
	pomArtifct = pomField("artifactId")
	pomVersion = pomField("version")
	pomRelPath = regexp.MustCompile(`<relativePath\s*/>|<relativePath>\s*([^<]*?)\s*</relativePath>`)
	repoLocal  = regexp.MustCompile(`-Dmaven\.repo\.local=(\S+)`)
)

// mentionsJacoco is whether a POM of the module's parent chain names the
// JaCoCo plugin. A parent that cannot be read counts as naming it (the
// probe decides).
func mentionsJacoco(dir string) bool {
	pom := filepath.Join(dir, "pom.xml")
	for i := 0; i < 16; i++ {
		raw, err := os.ReadFile(pom)
		if err != nil {
			return i > 0
		}
		text := string(raw)
		if strings.Contains(text, "jacoco-maven-plugin") {
			return true
		}
		m := pomParent.FindStringSubmatch(text)
		if m == nil {
			return false
		}
		next := parentPOM(filepath.Dir(pom), m[1])
		if next == "" {
			return true
		}
		pom = next
	}
	return true
}

// parentPOM is the parent's pom.xml: its relativePath (default ../pom.xml)
// when that POM is the parent, else its copy in the local repository.
func parentPOM(dir, parent string) string {
	group, artifact, version := firstGroup(pomGroup, parent), firstGroup(pomArtifct, parent), firstGroup(pomVersion, parent)
	rel := "../pom.xml"
	if m := pomRelPath.FindStringSubmatch(parent); m != nil {
		rel = m[1]
	}
	if rel != "" {
		cand := filepath.Join(dir, rel)
		if discover.IsDir(cand) {
			cand = filepath.Join(cand, "pom.xml")
		}
		if raw, err := os.ReadFile(cand); err == nil && strings.Contains(string(raw), "<artifactId>"+artifact+"</artifactId>") {
			return cand
		}
	}
	if group == "" || artifact == "" || version == "" {
		return ""
	}
	cand := filepath.Join(localRepository(), filepath.FromSlash(strings.ReplaceAll(group, ".", "/")), artifact, version, artifact+"-"+version+".pom")
	if discover.IsFile(cand) {
		return cand
	}
	return ""
}

func firstGroup(re *regexp.Regexp, text string) string {
	if m := re.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// localRepository is -Dmaven.repo.local from MAVEN_OPTS or MAVEN_ARGS, else
// ~/.m2/repository.
func localRepository() string {
	for _, env := range []string{"MAVEN_ARGS", "MAVEN_OPTS"} {
		if m := repoLocal.FindStringSubmatch(os.Getenv(env)); m != nil {
			return m[1]
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".m2", "repository")
}
