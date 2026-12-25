package footprint

// The Java collector (docs/design-footprints.md §6d), Maven + JUnit Platform:
// the normal JaCoCo run plus a JUnit Platform listener (embedded Java source,
// compiled on demand with the project's javac against stubs, so it needs no
// jar) that dumps and resets the agent around every test into the agent's
// own exec file, one session per test. After the run, a probe-map helper
// (embedded, compiled against the org.jacoco.core the report goal resolved)
// maps every probe of target/classes to its control-flow edge and to the
// lines JaCoCo credits for it alone. BuildJava reads the exec (encoding/
// binary) and the map into the standard file. Granularity "probe": a unit is
// a JaCoCo probe `<class id>:<probe>`.

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/coderefinery-dev/coderefinery/internal/branch"
	"github.com/coderefinery-dev/coderefinery/internal/discover"
	"github.com/coderefinery-dev/coderefinery/internal/testresult"
)

//go:embed java/coderefinery/footprints/PerTestListener.java java/coderefinery/footprints/ProbeMap.java java/stubs
var javaAssets embed.FS

// KindProbe is a JaCoCo probe: the control-flow edge Line -> To (To 0: the
// edge leaves the method).
const KindProbe = "probe"

// JaCoCo pinned by the Maven plan, and the ASM its core is built on.
const (
	JacocoVersion = "0.8.12"
	asmVersion    = "9.7"
)

// javaOutside is the session of what runs outside every test.
const javaOutside = "coderefinery-outside"

// JavaFiles are the collector's files under a module's output dir.
type JavaFiles struct {
	Dir     string // sources (with the stubs) and their classes
	Classes string // the compiled listener and helper: the test classpath entry
	Cov     string // coderefinery.footprints.dir: the exec and runtime.txt
	Exec    string // the agent's destfile, the listener's sessions appended
	Runtime string // the test JVM's localRepository and java.home
	Map     string // the probe-map helper's output
}

// JavaFilesAt lays the listener out under dir and the agent's outputs
// under cov (a wrapped command's coverage dir, design-monorepo §5.2).
func JavaFilesAt(dir, cov string) JavaFiles {
	return JavaFiles{Dir: dir, Classes: filepath.Join(dir, "classes"), Cov: cov, Exec: filepath.Join(cov, "jacoco.exec"),
		Runtime: filepath.Join(cov, "runtime.txt"), Map: filepath.Join(cov, "probes.txt")}
}

// Stale is the collector's previous outputs, removed before a run (the
// agent appends to its exec file).
func (f JavaFiles) Stale() []string { return []string{f.Exec, f.Runtime, f.Map} }

// JavaCompiler is the javac of JAVA_HOME, else the one on PATH.
func JavaCompiler() string {
	if home := os.Getenv("JAVA_HOME"); home != "" {
		if c := filepath.Join(home, "bin", "javac"); discover.IsFile(c) {
			return c
		}
	}
	return "javac"
}

// Install writes the sources and compiles the listener with javac
// (--release 8 when the JDK still has it), against the stubs: -implicit:none
// keeps the stubs out of the classes. Unchanged sources are not compiled
// again.
func (f JavaFiles) Install(javac string) error {
	if err := f.writeSources(); err != nil {
		return err
	}
	if err := f.compile(javac, "PerTestListener", "-implicit:none", "-sourcepath", filepath.Join(f.Dir, "stubs")); err != nil {
		return err
	}
	services := filepath.Join(f.Classes, "META-INF", "services", "org.junit.platform.launcher.TestExecutionListener")
	if err := os.MkdirAll(filepath.Dir(services), 0o777); err != nil {
		return err
	}
	return os.WriteFile(services, []byte("coderefinery.footprints.PerTestListener\n"), 0o666)
}

func (f JavaFiles) writeSources() error {
	return fs.WalkDir(javaAssets, "java", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := javaAssets.ReadFile(path)
		if err != nil {
			return err
		}
		dst := filepath.Join(f.Dir, filepath.FromSlash(strings.TrimPrefix(path, "java/")))
		if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, data) {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
			return err
		}
		_ = os.Remove(f.classFile(strings.TrimSuffix(filepath.Base(dst), ".java")))
		return os.WriteFile(dst, data, 0o666)
	})
}

func (f JavaFiles) classFile(name string) string {
	return filepath.Join(f.Classes, "coderefinery", "footprints", name+".class")
}

// compile compiles footprints/<name>.java into Classes unless its class is
// there (writeSources removes it when the source changed).
func (f JavaFiles) compile(javac, name string, args ...string) error {
	if discover.IsFile(f.classFile(name)) {
		return nil
	}
	src := filepath.Join(f.Dir, "coderefinery", "footprints", name+".java")
	base := append([]string{"-nowarn", "-Xlint:-options", "-d", f.Classes}, args...)
	var out []byte
	var err error
	for _, release := range [][]string{{"--release", "8"}, nil} {
		cmd := exec.Command(javac, append(append(append([]string(nil), release...), base...), src)...)
		if out, err = cmd.CombinedOutput(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%s %s: %v: %s", javac, filepath.Base(src), err, strings.TrimSpace(string(out)))
}

// MavenArgsFor are the run's extra Maven properties: prepare-agent writes the
// agent into its own property, which a composed argLine extends with the
// project's packages (includes), the listener's dir and Jupiter's
// parallelism off; the agent file is ours, and the report reads it.
//
// property is the property a project's own prepare-agent execution writes
// the agent line to when it names one explicitly; "" when the agent takes
// ours from -Djacoco.propertyName.
func (f JavaFiles) MavenArgsFor(includes, property string) []string {
	if property == "" {
		property = "coderefineryAgent"
	}
	agent := "@{" + property + "}"
	if includes != "" {
		agent += ",includes=" + includes
	}
	return []string{
		"-Djacoco.propertyName=coderefineryAgent",
		"-DargLine=" + agent + ` "-Dcoderefinery.footprints.dir=` + f.Cov + `" -Djunit.jupiter.execution.parallel.enabled=false`,
		"-Dmaven.test.additionalClasspath=" + f.Classes,
		"-Djacoco.destFile=" + f.Exec,
		"-Djacoco.dataFile=" + f.Exec,
	}
}

var javaPackageLine = regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)\s*;`)

// javaSources is every main source file of the module (test files and
// build output left out) by "<package path>/<file name>", the key JaCoCo
// gives a class (package + SourceFile).
func javaSources(moduleDir string) map[string][]string {
	out := map[string][]string{}
	_ = filepath.WalkDir(moduleDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != moduleDir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "target" || d.Name() == "build" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, ok := discover.RelativeTo(path, moduleDir)
		if !strings.HasSuffix(path, ".java") || !ok || discover.IsTestFile(rel) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		pkg := ""
		if m := javaPackageLine.FindSubmatch(raw); m != nil {
			pkg = strings.ReplaceAll(string(m[1]), ".", "/") + "/"
		}
		out[pkg+d.Name()] = append(out[pkg+d.Name()], path)
		return nil
	})
	return out
}

// JavaIncludes is the agent's includes for the packages of every main
// source under dir, a reactor's root, so a dependent's tests record the
// classes of every module they run (`a.b.*:c.*`, no package nested in
// another); "" when a source file has no package (every class is then
// instrumented and filtered afterwards).
func JavaIncludes(moduleDir string) string {
	var pkgs []string
	for key := range javaSources(moduleDir) {
		dir := filepath.ToSlash(filepath.Dir(key))
		if dir == "." {
			return ""
		}
		pkgs = append(pkgs, strings.ReplaceAll(dir, "/", "."))
	}
	sort.Strings(pkgs)
	var keep []string
	for _, p := range pkgs {
		if n := len(keep); n > 0 && (p == keep[n-1] || strings.HasPrefix(p, keep[n-1]+".")) {
			continue
		}
		keep = append(keep, p)
	}
	for i := range keep {
		keep[i] += ".*"
	}
	return strings.Join(keep, ":")
}

// execSession is one session of a JaCoCo exec file: its id and the probes
// of every class it dumped, by class id.
type execSession struct {
	id     string
	probes map[uint64][]bool
}

// readExec parses a JaCoCo exec file (format 0x1007): blocks of a header
// (0x01 c0c0 1007, repeated by appended dumps), a session info (0x10: id,
// start, dump) and the execution data of the session's classes (0x11: id,
// VM name, probes as a varint count and bits, LSB first).
func readExec(path string) ([]execSession, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(bytes.NewReader(raw))
	var out []execSession
	for {
		kind, err := r.ReadByte()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch kind {
		case 0x01:
			var head struct{ Magic, Version uint16 }
			if err := binary.Read(r, binary.BigEndian, &head); err != nil {
				return nil, err
			}
			if head.Magic != 0xC0C0 || head.Version != 0x1007 {
				return nil, fmt.Errorf("%s: not a JaCoCo 0x1007 exec file", path)
			}
		case 0x10:
			id, err := readUTF(r)
			if err != nil {
				return nil, err
			}
			if _, err := r.Discard(16); err != nil {
				return nil, err
			}
			out = append(out, execSession{id: id, probes: map[uint64][]bool{}})
		case 0x11:
			var class uint64
			if err := binary.Read(r, binary.BigEndian, &class); err != nil {
				return nil, err
			}
			if _, err := readUTF(r); err != nil {
				return nil, err
			}
			probes, err := readBools(r)
			if err != nil {
				return nil, err
			}
			if len(out) == 0 {
				return nil, fmt.Errorf("%s: execution data before any session", path)
			}
			out[len(out)-1].probes[class] = probes
		default:
			return nil, fmt.Errorf("%s: unknown block 0x%02x", path, kind)
		}
	}
}

// readUTF reads a DataOutput.writeUTF string (modified UTF-8).
func readUTF(r *bufio.Reader) (string, error) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return "", err
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	var units []uint16
	for i := 0; i < len(b); {
		switch c := b[i]; {
		case c < 0x80:
			units, i = append(units, uint16(c)), i+1
		case c&0xE0 == 0xC0 && i+1 < len(b):
			units, i = append(units, uint16(c&0x1F)<<6|uint16(b[i+1]&0x3F)), i+2
		case c&0xF0 == 0xE0 && i+2 < len(b):
			units, i = append(units, uint16(c&0x0F)<<12|uint16(b[i+1]&0x3F)<<6|uint16(b[i+2]&0x3F)), i+3
		default:
			return "", errors.New("malformed modified UTF-8")
		}
	}
	return string(utf16.Decode(units)), nil
}

// readBools reads a JaCoCo boolean array: a varint length, then bits.
func readBools(r *bufio.Reader) ([]bool, error) {
	n, shift := 0, 0
	for {
		c, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		n |= int(c&0x7F) << shift
		if c&0x80 == 0 {
			break
		}
		shift += 7
	}
	out := make([]bool, n)
	for i := 0; i < n; i += 8 {
		c, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		for k := 0; k < 8 && i+k < n; k++ {
			out[i+k] = c&(1<<k) != 0
		}
	}
	return out, nil
}

// probeClass is one class of the probe map.
type probeClass struct {
	id                uint64
	name, pkg, source string
	lines             []int
	probes            []probeEdge
}

// probeEdge is one probe: the edge it sits on and the lines it credits alone.
type probeEdge struct {
	index, from, to int
	lines           []int
}

// readProbeMap parses the helper's output (ProbeMap.java).
func readProbeMap(path string) ([]*probeClass, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []*probeClass
	for n, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		f := strings.Split(line, "\t")
		bad := fmt.Errorf("%s:%d: malformed probe map line %q", path, n+1, line)
		switch {
		case line == "":
		case f[0] == "C" && len(f) == 5:
			id, err := strconv.ParseUint(f[1], 16, 64)
			if err != nil {
				return nil, bad
			}
			out = append(out, &probeClass{id: id, name: f[2], pkg: f[3], source: f[4]})
		case f[0] == "L" && len(f) == 2 && len(out) > 0:
			out[len(out)-1].lines = splitInts(f[1])
		case f[0] == "P" && len(f) == 5 && len(out) > 0:
			k, err1 := strconv.Atoi(f[1])
			from, err2 := strconv.Atoi(f[2])
			to, err3 := strconv.Atoi(f[3])
			if err1 != nil || err2 != nil || err3 != nil {
				return nil, bad
			}
			c := out[len(out)-1]
			c.probes = append(c.probes, probeEdge{index: k, from: from, to: to, lines: splitInts(f[4])})
		default:
			return nil, bad
		}
	}
	return out, nil
}

func splitInts(s string) []int {
	var out []int
	for _, part := range strings.Split(s, ",") {
		if n, err := strconv.Atoi(part); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// javaRuntime is what the listener recorded about the test JVM.
type javaRuntime struct{ repo, home string }

func readJavaRuntime(path string) (javaRuntime, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return javaRuntime{}, errors.New("no per-test sessions: the JaCoCo agent or the listener did not run (a pom <argLine> without @{argLine}, or a provider other than the JUnit Platform)")
	}
	var rt javaRuntime
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "localRepository":
			rt.repo = v
		case "java.home":
			rt.home = v
		}
	}
	return rt, nil
}

// tool is a JDK command of the test JVM's java.home, else from PATH.
func (rt javaRuntime) tool(name string) string {
	if c := filepath.Join(rt.home, "bin", name); rt.home != "" && discover.IsFile(c) {
		return c
	}
	if name == "javac" {
		return JavaCompiler()
	}
	return name
}

// jacocoClasspath is org.jacoco.core and its ASM in the local repository.
func (rt javaRuntime) jacocoClasspath() (string, error) {
	jars := []string{
		filepath.Join(rt.repo, "org", "jacoco", "org.jacoco.core", JacocoVersion, "org.jacoco.core-"+JacocoVersion+".jar"),
		filepath.Join(rt.repo, "org", "ow2", "asm", "asm", asmVersion, "asm-"+asmVersion+".jar"),
		filepath.Join(rt.repo, "org", "ow2", "asm", "asm-commons", asmVersion, "asm-commons-"+asmVersion+".jar"),
		filepath.Join(rt.repo, "org", "ow2", "asm", "asm-tree", asmVersion, "asm-tree-"+asmVersion+".jar"),
	}
	for _, j := range jars {
		if rt.repo == "" || !discover.IsFile(j) {
			return "", fmt.Errorf("no %s in the Maven local repository %q", filepath.Base(j), rt.repo)
		}
	}
	return strings.Join(jars, string(os.PathListSeparator)), nil
}

// classDirs is every target/classes under dir (each module of a reactor).
func classDirs(moduleDir string) []string {
	var out []string
	_ = filepath.WalkDir(moduleDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if path != moduleDir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "src") {
			return filepath.SkipDir
		}
		if d.Name() == "classes" && filepath.Base(filepath.Dir(path)) == "target" {
			out = append(out, path)
			return filepath.SkipDir
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// probeMap compiles (once) and runs the helper over the classes of every
// module under dir.
func (f JavaFiles) probeMap(moduleDir string) ([]*probeClass, error) {
	rt, err := readJavaRuntime(f.Runtime)
	if err != nil {
		return nil, err
	}
	cp, err := rt.jacocoClasspath()
	if err != nil {
		return nil, err
	}
	if err := f.writeSources(); err != nil {
		return nil, err
	}
	if err := f.compile(rt.tool("javac"), "ProbeMap", "-cp", cp); err != nil {
		return nil, err
	}
	dirs := classDirs(moduleDir)
	if len(dirs) == 0 {
		return nil, errors.New("no target/classes")
	}
	args := append([]string{"-cp", f.Classes + string(os.PathListSeparator) + cp, "coderefinery.footprints.ProbeMap", f.Map}, dirs...)
	if out, err := exec.Command(rt.tool("java"), args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("probe map: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return readProbeMap(f.Map)
}

// javaTest is the Surefire classname and name of a test session
// ("class TAB legacy name TAB unique id"; the class from the unique id's
// [class:]/[nested-class:] segments when the source had none).
func javaTest(session string) (classname, name string, ok bool) {
	parts := strings.SplitN(session, "\t", 3)
	if len(parts) != 3 {
		return "", "", false
	}
	classname, name = parts[0], parts[1]
	if classname == "" {
		for _, seg := range strings.Split(parts[2], "/") {
			kind, value, _ := strings.Cut(strings.Trim(seg, "[]"), ":")
			switch kind {
			case "class", "runner":
				classname = value
			case "nested-class":
				classname += "$" + value
			}
		}
	}
	return classname, name, classname != "" && name != ""
}

// javaIDs maps Surefire (classname, name) pairs to the results' test cases
// by parsing them as a Surefire report would be, rebased like the results.
type javaIDs struct {
	moduleDir, moduleRel string
	cache                map[string]Case
}

func (j *javaIDs) test(classname, name string) Case {
	k := classname + "\x00" + name
	if c, ok := j.cache[k]; ok {
		return c
	}
	var b strings.Builder
	b.WriteString(`<testsuite xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:noNamespaceSchemaLocation="https://maven.apache.org/surefire/maven-surefire-plugin/xsd/surefire-test-report-3.0.xsd" name="s" tests="1"><testcase name="`)
	xmlEscape(&b, name)
	b.WriteString(`" classname="`)
	xmlEscape(&b, classname)
	b.WriteString(`"/></testsuite>`)
	var c Case
	if run, err := testresult.ParseJUnit(strings.NewReader(b.String()), j.moduleDir, "surefire"); err == nil && len(run.Cases) == 1 {
		run.Rebase(j.moduleRel)
		r := run.Cases[0]
		c = Case{ID: r.ID, Base: r.Base, File: r.File, Suite: r.Suite, Name: r.Name}
	}
	j.cache[k] = c
	return c
}

func xmlEscape(b *strings.Builder, s string) {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	b.WriteString(r.Replace(s))
}

// javaClass is a probe-map class resolved onto its repo-relative source.
type javaClass struct {
	*probeClass
	file  string
	edges map[int]probeEdge // kept probes by index
}

// BuildJava is the standard file of one call's Maven run (design-monorepo
// §8.1): the universe and the probe edges from the probe map of every
// classes dir of the reactor (classes whose source is a main file under
// reactorDir, whichever project holds it), each test's probes from its exec
// session, its lines the union of what those probes credit alone, and its
// direct targets in any main source of the repo (java_targets.go, §8.3).
// Test ids are the results', read from the project dir moduleDir.
func BuildJava(root, moduleDir, reactorDir string, f JavaFiles) (*Doc, error) {
	root, moduleDir, reactorDir = discover.Resolve(root), discover.Resolve(moduleDir), discover.Resolve(reactorDir)
	classes, err := f.probeMap(reactorDir)
	if err != nil {
		return nil, err
	}
	sessions, err := readExec(f.Exec)
	if err != nil {
		return nil, err
	}
	doc := buildJava(root, moduleDir, reactorDir, classes, sessions)
	if len(doc.Tests) == 0 {
		return nil, errors.New("no per-test sessions in " + f.Exec)
	}
	return doc, nil
}

// buildJava crosses the probe map with the exec sessions. Sessions outside
// every test and tests the results cannot name are left out.
func buildJava(root, moduleDir, reactorDir string, classes []*probeClass, sessions []execSession) *Doc {
	doc := &Doc{Language: "java", Module: moduleRelOf(root, moduleDir), Tool: "JaCoCo " + JacocoVersion + " (per-test sessions)",
		Granularity: GranProbe, Targets: TargetFunction, Files: map[string]*File{}, Tests: map[string]*Test{}}
	ix := newIndex(root)
	byID := javaUniverse(root, reactorDir, classes, ix, doc)
	ids := &javaIDs{moduleDir: moduleDir, moduleRel: doc.Module, cache: map[string]Case{}}
	targets := newJavaTargets(ix, root)
	for _, s := range sessions {
		classname, name, ok := javaTest(s.id)
		if !ok {
			continue // outside every test
		}
		c := ids.test(classname, name)
		if c.ID == "" {
			continue
		}
		t := doc.Tests[c.ID]
		if t == nil {
			t = &Test{Covered: map[string]*Covered{}, Targets: targets.of(c)}
			doc.Tests[c.ID] = t
		}
		addSession(t, s, byID)
	}
	return doc
}

func moduleRelOf(root, moduleDir string) string {
	if rel, ok := discover.RelativeTo(moduleDir, root); ok && rel != "" {
		return rel
	}
	return "."
}

// javaUniverse fills doc.Files from the probe map and returns the classes
// it kept, by class id: those whose source is a main file under
// reactorDir. A probe that credits no line (code JaCoCo filters) or has no
// line is left out.
func javaUniverse(root, reactorDir string, classes []*probeClass, ix *index, doc *Doc) map[uint64]*javaClass {
	sources := javaSources(reactorDir)
	byID := map[uint64]*javaClass{}
	for _, c := range classes {
		key := c.source
		if c.pkg != "" {
			key = c.pkg + "/" + c.source
		}
		paths := sources[key]
		if len(paths) != 1 {
			continue // a test class, generated code, or an ambiguous source
		}
		rel, ok := discover.RelativeTo(paths[0], root)
		if !ok {
			continue
		}
		jc := &javaClass{probeClass: c, file: rel, edges: map[int]probeEdge{}}
		byID[c.id] = jc
		file := doc.Files[rel]
		if file == nil {
			file = &File{}
			doc.Files[rel] = file
		}
		file.Lines = mergeInts(file.Lines, c.lines)
		sf := ix.file(rel)
		for _, p := range c.probes {
			if p.from <= 0 || len(p.lines) == 0 {
				continue
			}
			jc.edges[p.index] = p
			line, to := sf.anchorProbe(p.from, p.to, p.lines)
			file.Units = append(file.Units, Unit{ID: fmt.Sprintf("%016x:%d", c.id, p.index), Kind: KindProbe, Line: line, To: to})
		}
	}
	return byID
}

// addSession adds one exec session's hit probes (and the lines they credit)
// to a test's footprint.
func addSession(t *Test, s execSession, byID map[uint64]*javaClass) {
	for class, probes := range s.probes {
		jc := byID[class]
		if jc == nil {
			continue
		}
		for k, hit := range probes {
			p, ok := jc.edges[k]
			if !hit || !ok {
				continue
			}
			c := t.Covered[jc.file]
			if c == nil {
				c = &Covered{}
				t.Covered[jc.file] = c
			}
			c.Units = append(c.Units, fmt.Sprintf("%016x:%d", class, k))
			c.Lines = mergeInts(c.Lines, p.lines)
		}
	}
}

// mergeInts is the sorted union of two int lists.
func mergeInts(a, b []int) []int {
	seen := map[int]bool{}
	var out []int
	for _, n := range append(append([]int(nil), a...), b...) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

// anchorProbe is where a probe unit sits: its edge (from -> to) when it
// leaves a branch point's line for another line. A probe that stays on a
// branch point's line (a for loop's update and back jump) but credits lines
// below it is the edge into the deepest of them, the arm it ran. Else, when
// the lines it credits alone pass a branch point of its function above it
// (JaCoCo credits the jump that led there), it is the edge from the nearest
// such branch point into the probe's line, so locate finds the arm the chain
// took. Else it is its edge.
func (sf *sourceFile) anchorProbe(from, to int, credited []int) (line, target int) {
	if sf == nil {
		return from, to
	}
	onBranchPoint := len(sf.branchPointsAt(from)) > 0
	if onBranchPoint && to > 0 && to != from {
		return from, to
	}
	fn := sf.at(from, false)
	if fn == nil {
		return from, to
	}
	if onBranchPoint && to == from && len(credited) > 0 {
		if deepest := credited[len(credited)-1]; deepest > from && deepest <= fn.EndLine {
			return from, deepest
		}
	}
	best := 0
	for _, l := range credited {
		if l > best && l < from && l >= fn.StartLine && len(sf.branchPointsAt(l)) > 0 {
			best = l
		}
	}
	if best == 0 {
		return from, to
	}
	return best, from
}

// branchPointsAt is the branch points on a line, and the cases of a switch on it,
// by column.
func (sf *sourceFile) branchPointsAt(line int) []branch.Point {
	var out []branch.Point
	for _, d := range sf.decs {
		if d.Line == line || d.ReachLine == line {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Column < out[j].Column })
	return out
}

// locateProbe maps a probe unit (an edge Line -> To) onto the branch point and
// arm crap counts. An edge from a branch point's line to another line takes the
// arm holding To (the latest starting), else the first spanless arm (false,
// exit) of a branch point on the line; any other edge lies in the innermost arm
// holding its line, except that an edge staying on a branch point's line (a
// loop's entry) is in none of that branch point's arms. Lines only: two arms on
// one line are not told apart.
func (sf *sourceFile) locateProbe(u Unit) (branchPoint, arm string) {
	on := sf.branchPointsAt(u.Line)
	if len(on) > 0 && u.To > 0 && u.To != u.Line {
		if d, a, ok := innermostArm(on, u.To); ok {
			return d.Header, a.Label
		}
		for _, d := range on {
			for _, a := range d.Arms {
				if a.StartLine == 0 {
					return d.Header, a.Label
				}
			}
		}
		return "", ""
	}
	decs := sf.decs
	if u.To == u.Line {
		decs = nil
		for _, d := range sf.decs {
			if d.Line != u.Line && d.ReachLine != u.Line {
				decs = append(decs, d)
			}
		}
	}
	if d, a, ok := innermostArm(decs, u.Line); ok {
		return d.Header, a.Label
	}
	return "", ""
}

// innermostArm is the spanned arm holding line that starts last.
func innermostArm(decs []branch.Point, line int) (branch.Point, branch.Arm, bool) {
	var owner branch.Point
	var best *branch.Arm
	for _, d := range decs {
		for k := range d.Arms {
			a := &d.Arms[k]
			if a.StartLine == 0 || line < a.StartLine || line > a.EndLine {
				continue
			}
			if best == nil || a.StartLine > best.StartLine || a.StartLine == best.StartLine && a.StartColumn > best.StartColumn {
				owner, best = d, a
			}
		}
	}
	if best == nil {
		return branch.Point{}, branch.Arm{}, false
	}
	return owner, *best, true
}
