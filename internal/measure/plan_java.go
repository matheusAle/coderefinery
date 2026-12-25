package measure

// The JVM pieces the mvn and gradle families use (wrap_jvm.go): the
// toolchain line, the parent POMs a module's runs depend on, and the
// JaCoCo XML reader (lines, branch counts, method counters).

import (
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/footprint"
)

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

// jacocoSources resolves the key JaCoCo gives a source file (package path
// + file name) to a repo-relative main source: the sources ending with the
// key, by file name. A key several sources end with (one package in two
// modules) is the one under the report's module, else the first in path
// order.
type jacocoSources map[string][]string

// newJacocoSources indexes files (absolute) by file name; test files and
// files outside root are left out.
func newJacocoSources(root string, files []string) jacocoSources {
	out := jacocoSources{}
	rootAbs := discover.Resolve(root)
	for _, f := range files {
		rel, ok := discover.RelativeTo(discover.Resolve(f), rootAbs)
		if !ok || discover.IsTestFile(rel) {
			continue
		}
		out[path.Base(rel)] = append(out[path.Base(rel)], rel)
	}
	for _, rels := range out {
		sort.Strings(rels)
	}
	return out
}

// resolve is the source the key names, "" when none does; module is the
// report's module dir (repo-relative), "" when unknown.
func (s jacocoSources) resolve(key, module string) string {
	var match []string
	for _, rel := range s[path.Base(key)] {
		if rel == key || strings.HasSuffix(rel, "/"+key) {
			match = append(match, rel)
		}
	}
	if len(match) == 0 {
		return ""
	}
	if module != "" {
		for _, rel := range match {
			if module == "." || strings.HasPrefix(rel, module+"/") {
				return rel
			}
		}
	}
	return match[0]
}

// loadJacocoXML reads a JaCoCo XML report: per source file its lines with
// instructions (hit when one ran) and, per line with branches, one unit per
// branch (kind branch-count, id "<line>/<k>"; the first cb of mb+cb taken:
// JaCoCo counts a line's branches, it does not name them), plus every
// method's instruction counters (CRAP's coverage for Java). Report keys
// (package path + file name) resolve to the repo's main sources, those of
// the report's module first.
func loadJacocoXML(file string, sources jacocoSources, module string) (*Coverage, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	var report jacocoReport
	if err := dec.Decode(&report); err != nil {
		return nil, fmt.Errorf("%s: %v", file, err)
	}
	resolve := func(key string) string { return sources.resolve(key, module) }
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
		cov.Note = fmt.Sprintf("%d source files of the JaCoCo report are not among the repo's main sources", unresolved)
	}
	return cov, nil
}
