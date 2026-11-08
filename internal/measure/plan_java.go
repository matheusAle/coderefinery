package measure

// The Java plan: Maven with Surefire's JUnit files and JaCoCo (the
// project's own prepare-agent reused when it binds one: bug 3 of
// docs/design-cli.md §6), and with --per-test the JUnit Platform listener
// of docs/design-footprints.md §6d on the same run. Gradle runs `gradle test
// jacocoTestReport` at level 0; it has no per-test collector yet.

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/matheusAle/coderefinery/internal/discover"
	"github.com/matheusAle/coderefinery/internal/footprint"
	"github.com/matheusAle/coderefinery/internal/testplan"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

func init() { Register(java{}) }

type java struct{}

func (java) Name() string { return "java" }

func (java) Markers() []string { return []string{"pom.xml", "build.gradle", "build.gradle.kts"} }

func (java) Plan(env Env) (*Plan, error) {
	dir := env.Module.Dir
	mp := testrun.PlanModule(env.Root, "java", dir, env.Module.Files, env.Out, env.Level.Coverage, env.Level.PerTest)
	p := fromTestrun(env, mp)
	if p.Hint != "" {
		return p, nil
	}
	p.Toolchain = javaToolchain()
	p.Inputs = parentPOMs(env.Root, dir)
	if p.Tool == "surefire" {
		// narrowed to the covering tests' classes (-Dtest), as the impact run is
		p.Mutate = &MutateCommand{Tool: "surefire", ReportDir: filepath.Join("target", "surefire-reports"), Selects: true,
			Command: func(_, _ string, tests []string) testplan.Command {
				argv := []string{"mvn", "-q", "test", "-Dsurefire.skipAfterFailureCount=0", "-Djacoco.skip=true"}
				return testplan.Command{Argv: append(argv, testplan.JavaTestArgs(tests)...)}
			}}
	} else {
		gradle := "gradle"
		if fileExists(filepath.Join(dir, "gradlew")) {
			gradle = "./gradlew"
		}
		// cleanTest: the test task runs even when Gradle thinks it is up to date
		p.Mutate = &MutateCommand{Tool: "gradle", ReportDir: filepath.Join("build", "test-results", "test"),
			Command: func(string, string, []string) testplan.Command {
				return testplan.Command{Argv: []string{gradle, "cleanTest", "test", "--continue"}}
			}}
		if env.Level.PerTest {
			p.Footprints = nil
			p.Note = joinNotes(p.Note, "Gradle has no per-test collector yet (Maven has one): level 0 data only")
		}
	}
	if env.Level.Coverage && mp.Coverage != "" {
		report, files := mp.Coverage, env.Module.Files
		p.Coverage = func() (*Coverage, error) { return LoadJacocoXML(report, env.Root, files) }
	}
	if p.Footprints != nil && p.Tool == "surefire" {
		p.Select = func(keys, files []string) { javaSelect(p, keys, files) }
	}
	return p, nil
}

// javaToolchain is `java -version`'s first line.
func javaToolchain() string {
	out, err := exec.Command("java", "-version").CombinedOutput()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return line
}

// parentPOMs are the pom.xml files between the module and the root (a
// reactor's parent and aggregator POMs shape the module's build).
func parentPOMs(root, dir string) []string {
	var out []string
	for cur := filepath.Dir(dir); len(cur) >= len(root); cur = filepath.Dir(cur) {
		if p := filepath.Join(cur, "pom.xml"); fileExists(p) {
			out = append(out, p)
		}
		if cur == root || filepath.Dir(cur) == cur {
			break
		}
	}
	return out
}

type jacocoCounter struct {
	Type    string `xml:"type,attr"`
	Missed  int    `xml:"missed,attr"`
	Covered int    `xml:"covered,attr"`
}

type jacocoReport struct {
	Packages []struct {
		Name    string `xml:"name,attr"`
		Classes []struct {
			Name       string `xml:"name,attr"`
			SourceFile string `xml:"sourcefilename,attr"`
			Methods    []struct {
				Name     string          `xml:"name,attr"`
				Line     int             `xml:"line,attr"`
				Counters []jacocoCounter `xml:"counter"`
			} `xml:"method"`
		} `xml:"class"`
		SourceFiles []struct {
			Name  string `xml:"name,attr"`
			Lines []struct {
				Nr int `xml:"nr,attr"`
				MI int `xml:"mi,attr"`
				CI int `xml:"ci,attr"`
				MB int `xml:"mb,attr"`
				CB int `xml:"cb,attr"`
			} `xml:"line"`
		} `xml:"sourcefile"`
	} `xml:"package"`
}

// LoadJacocoXML reads a JaCoCo XML report: per source file its lines with
// instructions (hit when one ran) and, per line with branches, one unit per
// branch (kind branch-count, id "<line>/<k>"; the first cb of mb+cb taken:
// JaCoCo counts a line's branches, it does not name them), plus every
// method's instruction counters (CRAP's coverage for Java). Report keys
// (package path + file name) resolve to the module's selected source files.
func LoadJacocoXML(path, root string, files []string) (*Coverage, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var report jacocoReport
	if err := dec.Decode(&report); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	bySuffix := map[string]string{}
	rootAbs := discover.Resolve(root)
	for _, f := range files {
		rel, ok := discover.RelativeTo(discover.Resolve(f), rootAbs)
		if !ok || discover.IsTestFile(rel) {
			continue
		}
		bySuffix[rel] = rel
	}
	resolve := func(key string) string {
		for rel := range bySuffix {
			if rel == key || strings.HasSuffix(rel, "/"+key) {
				return rel
			}
		}
		return ""
	}
	cov := &Coverage{Tool: "jacoco", Granularity: footprint.GranBranchCount, Files: map[string]*CoverageFile{}}
	unresolved := 0
	for _, pkg := range report.Packages {
		for _, sf := range pkg.SourceFiles {
			rel := resolve(strings.TrimPrefix(pkg.Name+"/"+sf.Name, "/"))
			if rel == "" {
				unresolved++
				continue
			}
			f := &CoverageFile{}
			for _, l := range sf.Lines {
				if l.MI+l.CI > 0 {
					f.Lines = append(f.Lines, l.Nr)
					if l.CI > 0 {
						f.Hit = append(f.Hit, l.Nr)
					}
				}
				for k := 0; k < l.MB+l.CB; k++ {
					id := strconv.Itoa(l.Nr) + "/" + strconv.Itoa(k)
					f.Units = append(f.Units, footprint.Unit{ID: id, Kind: footprint.GranBranchCount, Line: l.Nr, Arm: k + 1, Of: l.MB + l.CB})
					if k < l.CB {
						f.Taken = append(f.Taken, id)
					}
				}
			}
			sort.Strings(f.Taken)
			cov.Files[rel] = f
		}
		for _, cls := range pkg.Classes {
			rel := resolve(strings.TrimPrefix(pkg.Name+"/"+cls.SourceFile, "/"))
			if rel == "" {
				continue
			}
			for _, m := range cls.Methods {
				for _, c := range m.Counters {
					if c.Type == "INSTRUCTION" {
						cov.Methods = append(cov.Methods, MethodCount{File: rel, Name: m.Name, Line: m.Line, Covered: c.Covered, Missed: c.Missed})
					}
				}
			}
		}
	}
	if unresolved > 0 {
		cov.Note = fmt.Sprintf("%d source files of the JaCoCo report are not among the module's sources", unresolved)
	}
	return cov, nil
}
