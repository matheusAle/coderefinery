package mutate

// The schemata engine's cargo side (schemata.go): cargo test and cargo
// nextest calls. Cargo has no overlay, so the engine never builds from the
// project's own files nor writes them: a rustc wrapper (rustWrapper, a
// shell script in the run dir given as RUSTC_WRAPPER) compiles every crate
// whose root dir holds an instrumented file from a sparse copy of the
// project, <run>/tree: the dirs down to each instrumented file are real
// dirs holding symlinks to every other entry of the original and the
// instrumented file itself (schemata_rustsrc.go). rustc resolves modules
// and include_str! relative to the root it is given, so the crate sees the
// instrumented files and the project's own everything else;
// --remap-path-prefix maps the copy's paths back to the ones cargo gave,
// so file!(), panics and #[track_caller] name the original files (the
// switched lines are the original lines). Cargo never sees the copy: its
// fingerprints follow rustc's dep-info, which names the copy's files, so a
// rewritten copy is rebuilt.
//
// One target dir, <scratch>/target (the run's scratch, outside the
// project: rundir.go), holds the one instrumented build
// (cargo nextest run --no-run, with cargo's JSON messages); each mutant run
// is the call's own command narrowed as the mirrors narrow it, against
// that target dir, with CODEREFINERY_MUTANT set: cargo finds nothing to
// rebuild and nextest runs the binaries. Compile errors come back as
// rustc's JSON diagnostics: each one's byte span is mapped to the innermost
// switch holding it, that switch is demoted to the fallback and the build
// runs again; an error no switch holds is bisected over the switches. A
// fallback site runs in a fallback slot: its own sparse copy holding the
// one textual mutant and its own target dir, one mutant at a time per
// slot (a few slots when many sites fall back), never a mirror of the
// project.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/coderefinery-dev/coderefinery/internal/testplan"
)

// The rustc wrapper's inputs, and the marker of the copy's real dirs.
const (
	rustTreeEnv    = "CODEREFINERY_RUSTC_TREE"    // the sparse copy a crate is compiled from ("" = none)
	rustRootEnv    = "CODEREFINERY_RUSTC_ROOT"    // the project root the copy mirrors
	rustWrapperEnv = "CODEREFINERY_RUSTC_WRAPPER" // the user's own RUSTC_WRAPPER, run by ours
	rustTreeMarker = ".coderefinery-schemata"     // in each real dir of a copy
	// rustMaxBuilds bounds the instrumented builds of a group (compile
	// rounds and bisection): past it every site falls back.
	rustMaxBuilds = 20
)

// rustReusedBuild are nextest's flags that run a build made elsewhere:
// there is nothing for the engine to instrument.
var rustReusedBuild = []string{"--archive-file", "--binaries-metadata", "--cargo-metadata", "--workspace-remap", "--target-dir-remap"}

// rustCoverageVars may carry -C instrument-coverage.
var rustCoverageVars = []string{"RUSTFLAGS", "CARGO_ENCODED_RUSTFLAGS", "CARGO_BUILD_RUSTFLAGS"}

// rustMirrorsOnly is why a cargo call must run on mirrors ("" = it can
// take the schemata engine): it instruments coverage (its test processes
// would write their profiles into the project: the runs start in the
// project's dirs, not in a mirror) or runs a build made elsewhere.
func rustMirrorsOnly(c *testplan.Call) string {
	head := (&rustSchemata{argv: c.Argv}).callArgv()
	for _, f := range rustReusedBuild {
		if hasArg(head, f) {
			return "the call runs a build made elsewhere (" + f + "), which the schemata engine cannot instrument"
		}
	}
	cover := os.Getenv("CARGO_LLVM_COV") != ""
	for _, k := range rustCoverageVars {
		cover = cover || strings.Contains(os.Getenv(k), "instrument-coverage")
	}
	for _, kv := range c.Env {
		k, v, _ := strings.Cut(kv, "=")
		cover = cover || slices.Contains(rustCoverageVars, k) && strings.Contains(v, "instrument-coverage") || k == "CARGO_LLVM_COV" && v != ""
	}
	for _, a := range head {
		cover = cover || strings.Contains(a, "instrument-coverage")
	}
	if cover {
		return "the call instruments coverage (-C instrument-coverage): its test processes would write their profiles into the project"
	}
	return ""
}

// hasArg reports whether args hold flag, alone or as flag=value.
func hasArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// rustSchemata is one cargo call's schemata run.
type rustSchemata struct {
	schBase
	root    string   // the project root the copies mirror
	argv    []string // the call's argv, from cargo on
	env     []string // the call's leading K=V assignments
	user    string   // the user's RUSTC_WRAPPER, run by ours ("" = none)
	wrapper string   // <run>/rustc-wrapper
	tree    string   // <run>/tree: the instrumented copy
	target  string   // <run>/target: the instrumented build
	tmp     string   // <run>/cargotmp: TMPDIR of the engine's cargo commands
	meta    cargoMeta
	files   map[int]*rustFile // the instrumented files, by file index
	slots   chan *rustSlot    // the fallback slots
	nslots  int
}

// rustFile is one file of the instrumented build.
type rustFile struct {
	f        *fileSites
	parsed   *rustTyped
	switches []rustSwitch // every switch tried, by id
	spans    []rustSpan   // of the last render
	helper   int          // where the helper module starts in it (-1 = not rendered)
}

// rustSlot is a fallback slot: a sparse copy holding one textual mutant
// and its own target dir.
type rustSlot struct {
	dir, tree, target string
	dirty             *fileSites // the file holding the slot's last mutant
}

// cargoMeta is what the engine reads from cargo metadata --no-deps.
type cargoMeta struct {
	WorkspaceRoot string `json:"workspace_root"`
	Packages      []struct {
		ManifestPath string `json:"manifest_path"`
		Targets      []struct {
			Kind    []string `json:"kind"`
			SrcPath string   `json:"src_path"`
		} `json:"targets"`
	} `json:"packages"`
}

// newRustSchemata reads the call; its scratch goes in the run's dir.
func newRustSchemata(e *engine) (*rustSchemata, error) {
	run := e.run.scratch
	s := &rustSchemata{schBase: newSchBase(e), root: e.root, argv: e.req.Command.Call.Argv, env: e.req.Command.Call.Env, wrapper: filepath.Join(run, "rustc-wrapper"),
		tree: filepath.Join(run, "tree"), target: filepath.Join(run, "target"), tmp: filepath.Join(run, "cargotmp"),
		files: map[int]*rustFile{}}
	s.user = os.Getenv("RUSTC_WRAPPER")
	for _, kv := range s.env {
		if v, ok := strings.CutPrefix(kv, "RUSTC_WRAPPER="); ok {
			s.user = v
		}
	}
	for _, dir := range []string{s.tree, s.target, s.tmp} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(s.wrapper, []byte(rustWrapper), 0o777); err != nil {
		return nil, err
	}
	return s, nil
}

// rustWrapper is the RUSTC_WRAPPER of the engine's cargo commands. With
// CODEREFINERY_RUSTC_TREE set, a crate root (a .rs argument) whose dir is a
// real dir of that copy (it holds the marker: a dir reached through one of
// the copy's symlinks does not) is compiled from the copy, with the copy's
// paths remapped to the original ones as cargo wrote them; every other
// rustc invocation runs as it is. The user's own RUSTC_WRAPPER runs it.
const rustWrapper = `#!/bin/sh
# Generated by coderefinery (mutant schemata, docs/design-mutants-engine.md):
# compiles the crates holding instrumented files from the run's sparse copy.
rustc=$1
shift
tree=$` + rustTreeEnv + `
root=$` + rustRootEnv + `
if [ -n "$tree" ] && [ -n "$root" ]; then
	cwd=$(pwd -P)
	for a do
		shift
		case $a in
		-*) ;;
		*.rs)
			case $a in /*) abs=$a ;; *) abs=$cwd/$a ;; esac
			case $abs in "$root"/*)
				rel=${abs#"$root"/}
				d=${rel%/*}
				[ "$d" = "$rel" ] && d=
				td=$tree${d:+/$d}
				if [ -f "$td/` + rustTreeMarker + `" ]; then
					wd=${a%/*}
					[ "$wd" = "$a" ] && wd=.
					set -- "$@" "$tree/$rel" "--remap-path-prefix=$tree=$root" "--remap-path-prefix=$td=$wd"
					continue
				fi
			esac
		esac
		set -- "$@" "$a"
	done
fi
if [ -n "$` + rustWrapperEnv + `" ]; then
	exec "$` + rustWrapperEnv + `" "$rustc" "$@"
fi
exec "$rustc" "$@"
`

// cargoEnv is the env of every cargo command of the run against target,
// compiling the instrumented crates from tree.
func (s *rustSchemata) cargoEnv(target, tree string) []string {
	env := []string{"CARGO_TARGET_DIR=" + target, "RUSTC_WRAPPER=" + s.wrapper, rustTreeEnv + "=" + tree, rustRootEnv + "=" + s.root}
	if s.user != "" {
		env = append(env, rustWrapperEnv+"="+s.user)
	}
	return env
}

// withTargetDir is a cargo argv whose own --target-dir (it beats
// CARGO_TARGET_DIR) is dir: the run never builds in the user's target dir.
func withTargetDir(argv []string, dir string) []string {
	out := append([]string(nil), argv...)
	for i := 0; i < len(out); i++ {
		switch {
		case out[i] == "--":
			return out
		case out[i] == "--target-dir" && i+1 < len(out):
			out[i+1] = dir
			i++
		case strings.HasPrefix(out[i], "--target-dir="):
			out[i] = "--target-dir=" + dir
		}
	}
	return out
}

// buildArgv is the call's nextest run building only, with cargo's JSON
// messages on stdout.
func buildArgv(argv []string) []string {
	for i, a := range argv {
		if a == "run" && i > 0 && argv[i-1] == "nextest" {
			out := append(append([]string(nil), argv[:i+1]...), "--no-run", "--cargo-message-format", "json")
			return append(out, argv[i+1:]...)
		}
	}
	return argv
}

// prepare builds the group's instrumented tests once: the sites of refs
// are switched where they can be, every other one falls back. Only an
// interrupted run is an error: a failure of the engine's own steps sends
// sites to the fallback, with the reason in the run's note.
func (s *rustSchemata) prepare(ctx context.Context, e *engine, g *groupPlan, refs []siteRef) error {
	if s.prepared {
		return nil
	}
	s.prepared = true
	defer s.openSlots()
	err := s.instrumentAndBuild(ctx, e, g, refs)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		e.note("schemata: %v; every site runs by fallback", err)
		s.fallBack(refs, "the schemata build failed")
		s.ids = map[siteRef]int{}
		for _, rf := range s.files {
			if err := s.place(s.tree, rf.f.abs, rf.f.data); err != nil {
				return err
			}
		}
	}
	return nil
}

// openSlots makes the fallback slots: one, or one per 8 fallback sites up
// to the workers (each slot is a target dir of its own: disk and a first
// build). Their dirs are made on first use.
func (s *rustSchemata) openSlots() {
	s.nslots = max(1, min(s.limit, len(s.fell)/8))
	s.slots = make(chan *rustSlot, s.nslots)
	for i := range s.nslots {
		dir := filepath.Join(s.run.scratch, fmt.Sprintf("fb%d", i))
		s.slots <- &rustSlot{dir: dir, tree: filepath.Join(dir, "tree"), target: filepath.Join(dir, "target")}
	}
}

// instrumentAndBuild switches what it can and builds the instrumented
// tests, demoting the switches rustc rejects.
func (s *rustSchemata) instrumentAndBuild(ctx context.Context, e *engine, g *groupPlan, refs []siteRef) error {
	if err := s.readMeta(ctx); err != nil {
		return err
	}
	byFile := map[int][]rustSwitch{}
	var order []int
	for _, ref := range refs {
		f := e.files[ref.file]
		s.next++ // unique over the group, in its order
		s.ids[ref] = s.next
		if _, ok := byFile[ref.file]; !ok {
			order = append(order, ref.file)
		}
		byFile[ref.file] = append(byFile[ref.file], rustSwitch{ref: ref, id: s.next, site: f.sites[ref.site]})
	}
	for _, fi := range order {
		f := e.files[fi]
		sw := byFile[fi]
		refsOf := make([]siteRef, len(sw))
		for i, x := range sw {
			refsOf[i] = x.ref
		}
		if why := s.crateFallback(f.abs); why != "" {
			s.fallBack(refsOf, why)
			continue
		}
		parsed := parseRust(f.data)
		if parsed == nil {
			s.fallBack(refsOf, "the file does not parse")
			continue
		}
		s.files[fi] = &rustFile{f: f, parsed: parsed, switches: sw, helper: -1}
	}
	if len(s.ids) == 0 {
		return nil // nothing switched: every site runs by fallback
	}
	argv, env, err := s.buildCommand(g)
	if err != nil {
		return err
	}
	started := time.Now()
	defer func() { s.buildSeconds = time.Since(started).Seconds() }()
	off := map[siteRef]bool{}
	for {
		res, err := s.build(ctx, argv, env, off)
		if err != nil {
			return err
		}
		switch {
		case res.ok:
			return nil
		case s.builds >= rustMaxBuilds:
			return fmt.Errorf("the instrumented build still fails after %d builds", s.builds)
		case len(res.mapped) > 0 || len(res.helper) > 0:
			s.demote(res)
		case res.unmapped != nil:
			culprit, found, err := s.bisect(ctx, argv, env, res.unmapped)
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("the instrumented build fails outside every switch:\n%s", lastLines(res.output, 20))
			}
			s.fallBack([]siteRef{culprit}, "the switch does not compile (found by bisection)")
		default:
			return fmt.Errorf("the instrumented build failed:\n%s", lastLines(res.output, 20))
		}
	}
}

// demote sends the switches rustc rejected to the fallback, and every
// switch of a file whose helper module does not compile (a no_std crate).
func (s *rustSchemata) demote(res rustBuild) {
	for ref := range res.mapped {
		s.fallBack([]siteRef{ref}, "the switch does not compile")
	}
	for fi := range res.helper {
		for _, x := range s.files[fi].switches {
			s.fallBack([]siteRef{x.ref}, "the switch helper does not compile in the crate")
		}
	}
}

// buildCommand is the instrumented build: the call's own command at level
// 0 building only, from the module dir, against the run's target dir.
func (s *rustSchemata) buildCommand(g *groupPlan) ([]string, []string, error) {
	cmd := g.tc.Command(s.cwd, filepath.Join(s.run.scratch, "build", "results.xml"), nil)
	if cmd.Prepare != nil {
		if err := cmd.Prepare(); err != nil {
			return nil, nil, fmt.Errorf("preparing the build: %v", err)
		}
	}
	env := append(append(append([]string(nil), cmd.Env...), s.cargoEnv(s.target, s.tree)...), "TMPDIR="+s.tmp)
	return buildArgv(withTargetDir(cmd.Argv, s.target)), env, nil
}

// readMeta reads cargo metadata --no-deps of the call's workspace.
func (s *rustSchemata) readMeta(ctx context.Context) error {
	argv := []string{"cargo", "metadata", "--format-version", "1", "--no-deps"}
	if v, ok := argValue(s.callArgv(), "--manifest-path"); ok {
		argv = append(argv, "--manifest-path", v)
	}
	out, stderr, err := s.session(ctx, argv, s.env)
	if err != nil {
		return fmt.Errorf("cargo metadata: %v\n%s", err, lastLines(string(stderr), 20))
	}
	if err := json.Unmarshal(out, &s.meta); err != nil {
		return fmt.Errorf("reading cargo metadata: %v", err)
	}
	return nil
}

// callArgv is the call's argv before any --.
func (s *rustSchemata) callArgv() []string {
	if i := slices.Index(s.argv, "--"); i >= 0 {
		return s.argv[:i]
	}
	return s.argv
}

// argValue is the value of a long flag (--name value or --name=value).
func argValue(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(a, flag+"="); ok {
			return v, true
		}
	}
	return "", false
}

// crateFallback is why every site of the file at abs falls back for the
// crate it is in ("" = none): code that runs while cargo builds, which one
// build cannot switch at run time. A build script, or a proc-macro crate
// (it runs inside rustc expanding its dependents).
func (s *rustSchemata) crateFallback(abs string) string {
	pkg := ""
	for dir := filepath.Dir(abs); strings.HasPrefix(dir+string(filepath.Separator), s.root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "Cargo.toml")); err == nil {
			pkg = dir
			break
		}
		if dir == s.root {
			break
		}
	}
	if pkg == "" {
		return "the file is in no Cargo package"
	}
	if abs == filepath.Join(pkg, "build.rs") {
		return "build script"
	}
	for _, p := range s.meta.Packages {
		if filepath.Dir(resolvePath(p.ManifestPath)) != pkg {
			continue
		}
		for _, t := range p.Targets {
			switch {
			case slices.Contains(t.Kind, "custom-build") && resolvePath(t.SrcPath) == abs:
				return "build script"
			case slices.Contains(t.Kind, "proc-macro"):
				return "proc-macro crate"
			}
		}
		return ""
	}
	if manifest, err := os.ReadFile(filepath.Join(pkg, "Cargo.toml")); err == nil &&
		(bytes.Contains(manifest, []byte("proc-macro")) || bytes.Contains(manifest, []byte("proc_macro"))) {
		return "proc-macro crate" // a package outside the workspace: its manifest says so
	}
	return ""
}

// resolvePath is path with its symlinks resolved (as the root is), or
// path itself when it does not exist.
func resolvePath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

// rustBuild is one instrumented build's outcome.
type rustBuild struct {
	ok       bool
	mapped   map[siteRef]bool // switches an error's span falls in
	helper   map[int]bool     // files whose helper module an error falls in
	unmapped map[int]bool     // errors no switch holds: their instrumented files (-1: no instrumented file)
	output   string           // stderr
}

// build renders every instrumented file with its switches (those of off
// left out), writes them into the copy and runs the build.
func (s *rustSchemata) build(ctx context.Context, argv, env []string, off map[siteRef]bool) (rustBuild, error) {
	byAbs := map[string]int{}
	for fi, rf := range s.files {
		var keep []rustSwitch
		for _, x := range rf.switches {
			if _, on := s.ids[x.ref]; on && !off[x.ref] {
				keep = append(keep, x)
			}
		}
		src, spans, skipped := instrumentRust(rf.parsed, keep)
		for ref, why := range skipped {
			s.fallBack([]siteRef{ref}, why)
		}
		rf.spans, rf.helper = spans, -1
		if src == nil {
			src = rf.f.data
		} else {
			rf.helper = len(src) - len(rustHelper)
		}
		if err := s.place(s.tree, rf.f.abs, src); err != nil {
			return rustBuild{}, err
		}
		byAbs[rf.f.abs] = fi
	}
	s.mu.Lock()
	s.builds++
	s.mu.Unlock()
	stdout, stderr, err := s.session(ctx, argv, env)
	if ctx.Err() != nil {
		return rustBuild{}, ctx.Err()
	}
	res := rustBuild{ok: err == nil, mapped: map[siteRef]bool{}, helper: map[int]bool{}, output: string(stderr)}
	if res.ok {
		return res, nil
	}
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m struct {
			Reason  string    `json:"reason"`
			Message *rustDiag `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.Reason != "compiler-message" || m.Message == nil || m.Message.Level != "error" {
			continue
		}
		s.mapDiag(*m.Message, byAbs, &res)
	}
	return res, nil
}

// rustDiag is a rustc JSON diagnostic, the fields the engine reads.
type rustDiag struct {
	Level   string      `json:"level"`
	Message string      `json:"message"`
	Spans   []rustDSpan `json:"spans"`
}

// rustDSpan is a diagnostic's span; Expansion is the macro call it came
// from.
type rustDSpan struct {
	FileName  string `json:"file_name"`
	ByteStart int    `json:"byte_start"`
	Expansion *struct {
		Span rustDSpan `json:"span"`
	} `json:"expansion"`
}

// mapDiag files one error under the switch its spans fall in (the
// innermost one, primary spans first), the helper of a file, or as
// unmapped.
func (s *rustSchemata) mapDiag(d rustDiag, byAbs map[string]int, res *rustBuild) {
	if strings.HasPrefix(d.Message, "aborting due to") {
		return
	}
	file := -1
	for _, sp := range d.Spans {
		for cur := &sp; cur != nil; {
			path := cur.FileName
			if !filepath.IsAbs(path) {
				path = filepath.Join(s.meta.WorkspaceRoot, path)
			}
			if fi, ok := byAbs[resolvePath(filepath.Clean(path))]; ok {
				rf := s.files[fi]
				if ref, ok := innermost(rf.spans, cur.ByteStart); ok {
					res.mapped[ref] = true
					return
				}
				if rf.helper >= 0 && cur.ByteStart >= rf.helper {
					res.helper[fi] = true
					return
				}
				file = fi
			}
			if cur.Expansion == nil {
				break
			}
			cur = &cur.Expansion.Span
		}
	}
	if res.unmapped == nil {
		res.unmapped = map[int]bool{}
	}
	res.unmapped[file] = true
}

// innermost is the smallest switch span holding offset.
func innermost(spans []rustSpan, offset int) (siteRef, bool) {
	best, found := rustSpan{}, false
	for _, sp := range spans {
		if sp.lo <= offset && offset < sp.hi && (!found || sp.hi-sp.lo < best.hi-best.lo) {
			best, found = sp, true
		}
	}
	return best.ref, found
}

// bisect finds a switch the build fails with when rustc's errors fall in
// no switch: the candidates (the switches of the files the errors name,
// every switch when they name none) are halved, building with only the
// first half switched, until one is left. A build of a half whose errors
// do map demotes those switches and ends the search (the caller builds
// again).
func (s *rustSchemata) bisect(ctx context.Context, argv, env []string, files map[int]bool) (siteRef, bool, error) {
	var cands []siteRef
	for fi, rf := range s.files {
		if !files[fi] && !files[-1] {
			continue
		}
		for _, x := range rf.switches {
			if _, on := s.ids[x.ref]; on {
				cands = append(cands, x.ref)
			}
		}
	}
	sort.Slice(cands, func(i, j int) bool { return s.ids[cands[i]] < s.ids[cands[j]] })
	if len(cands) == 0 {
		return siteRef{}, false, nil
	}
	for len(cands) > 1 {
		if s.builds >= rustMaxBuilds {
			return siteRef{}, false, nil
		}
		half := len(cands) / 2
		off := map[siteRef]bool{}
		for _, ref := range cands[half:] {
			off[ref] = true
		}
		res, err := s.build(ctx, argv, env, off)
		if err != nil {
			return siteRef{}, false, err
		}
		switch {
		case len(res.mapped) > 0 || len(res.helper) > 0:
			s.demote(res)
			return siteRef{}, true, nil
		case !res.ok && res.unmapped != nil:
			cands = cands[:half]
		case !res.ok:
			return siteRef{}, false, nil
		default:
			cands = cands[half:]
		}
	}
	return cands[0], true, nil
}

// place writes data at abs's place in the sparse copy tree: every dir
// from the copy's top down to it is a real dir (with the marker) holding a
// symlink to each other entry of the original dir. The write gives the
// file a new modification time, so cargo rebuilds what reads it.
func (s *rustSchemata) place(tree, abs string, data []byte) error {
	rel, err := filepath.Rel(s.root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%s is outside the project", abs)
	}
	dir, orig := tree, s.root
	if err := s.realDir(dir, orig); err != nil {
		return err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for _, p := range parts[:len(parts)-1] {
		dir, orig = filepath.Join(dir, p), filepath.Join(orig, p)
		if err := s.realDir(dir, orig); err != nil {
			return err
		}
	}
	dst := filepath.Join(dir, parts[len(parts)-1])
	if info, err := os.Lstat(dst); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	if err := os.WriteFile(dst, data, 0o666); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(dst, now, now)
}

// realDir makes dir a real dir of a copy mirroring orig: a symlink to each
// entry of orig, and the marker the rustc wrapper looks for. A dir that is
// already real is left as it is; a symlink in its place is replaced.
func (s *rustSchemata) realDir(dir, orig string) error {
	info, err := os.Lstat(dir)
	switch {
	case err == nil && info.IsDir():
		if _, err := os.Stat(filepath.Join(dir, rustTreeMarker)); err == nil {
			return nil
		}
	case err == nil:
		if err := os.Remove(dir); err != nil {
			return err
		}
		fallthrough
	default:
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(orig)
	if err != nil {
		return err
	}
	for _, e := range entries {
		link := filepath.Join(dir, e.Name())
		if _, err := os.Lstat(link); err == nil || e.Name() == rustTreeMarker {
			continue
		}
		if err := os.Symlink(filepath.Join(orig, e.Name()), link); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, rustTreeMarker), nil, 0o666)
}

// mutated calls fn with the site active in the worker: its switch id, or
// (a fallback site) a fallback slot holding the textual mutant, taken for
// the time fn runs.
func (s *rustSchemata) mutated(worker string, ref siteRef, f *fileSites, fn func()) error {
	w := s.get(worker)
	if id, ok := s.ids[ref]; ok {
		w.mutant = id
		defer func() { w.mutant = 0 }()
		fn()
		return nil
	}
	slot := <-s.slots
	defer func() { s.slots <- slot }()
	if slot.dirty != nil && slot.dirty != f {
		if err := s.place(slot.tree, slot.dirty.abs, slot.dirty.data); err != nil { // the original, rebuilt
			return err
		}
	}
	site := f.sites[ref.site]
	if err := s.place(slot.tree, f.abs, applySite(f.data, site.Start, site.End, site.Mutant)); err != nil {
		return err
	}
	slot.dirty = f
	w.fallback = slot.dir
	defer func() { w.fallback = "" }()
	s.countFallbackRun()
	fn()
	return nil
}

// slotAt is the fallback slot whose dir is dir (a worker holds it).
func (s *rustSchemata) slotAt(dir string) (tree, target string) {
	return filepath.Join(dir, "tree"), filepath.Join(dir, "target")
}

// command is a run of tests (nil = all) in the worker: the call's own
// command narrowed as on mirrors, from the module dir, against the
// instrumented build with the active switch, or against the worker's
// fallback slot (which rebuilds the mutant: the timeout grows by the
// instrumented build's time and the memory limit is Limits.Build, as the
// canary measured a run that built nothing). It returns the report path and
// the limits to use.
func (s *rustSchemata) command(g *groupPlan, worker string, tests []string, lim Limits) (Command, string, Limits) {
	w := s.get(worker)
	results := filepath.Join(w.dir, "results.xml")
	_ = os.Remove(results) // a run that builds nothing writes none: never read the last one
	cmd := g.tc.Command(s.cwd, results, tests)
	target, tree := s.target, s.tree
	if w.fallback != "" {
		tree, target = s.slotAt(w.fallback)
		lim.Timeout += time.Duration(s.factor * s.buildSeconds * float64(time.Second))
		lim.Memory = max(lim.Memory, lim.Build)
	}
	cmd.Argv = withTargetDir(cmd.Argv, target)
	cmd.Env = append(append(append([]string(nil), cmd.Env...), s.cargoEnv(target, tree)...), s.tempEnv(w)...)
	return cmd, results, lim
}

// stats is the run's engine summary for the run's note.
func (s *rustSchemata) stats() string {
	return s.summary(fmt.Sprintf("%d fallback slot(s)", s.nslots))
}
