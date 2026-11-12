package measure

// measure --renders (docs/design-cli.md §2.2, docs/design-react.md §11):
// one extra Vitest or Jest run per React module, without coverage, with the
// React DevTools-hook profiler as the first setup file. The generated setup
// and config files and the profiler's output live under the module's
// .coderefinery/work/raw/<slug>/renders/ (cleared with the raw reports);
// the project is never edited. The renders layer holds each runtime
// component name's counts; assay joins them to the component units.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/matheusAle/coderefinery/internal/react"
	"github.com/matheusAle/coderefinery/internal/store"
	"github.com/matheusAle/coderefinery/internal/testrun"
)

// ProducerRenders is the renders layer's producer version (§3.3).
const ProducerRenders = 1

// rendersOptions is the canonical options of a renders run key.
const rendersOptions = "{}"

// rendersRunners are the runners the profiler hook supports.
var rendersRunners = map[string]bool{"vitest": true, "jest": true}

// usesReact is whether the module's package.json depends on react.
func usesReact(moduleDir string) bool {
	raw, err := os.ReadFile(filepath.Join(moduleDir, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Dependencies, DevDependencies, PeerDependencies map[string]string
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return false
	}
	for _, deps := range []map[string]string{pkg.Dependencies, pkg.DevDependencies, pkg.PeerDependencies} {
		if _, ok := deps["react"]; ok {
			return true
		}
	}
	return false
}

// profiled is whether --renders applies to the job: a JS/TS module that
// depends on react and was measured (ran or reused) in this snapshot.
func profiled(j *job, action string) bool {
	return j.env.Module.Lang == "typescript" && (action == ActionRan || action == ActionReused) && usesReact(j.env.Module.Dir)
}

// renders measures (or carries) the renders layer of every React module.
func renders(ctx context.Context, s *store.Store, tree *Tree, opts Options, rep *Report, jobs []*job, stderr io.Writer) error {
	for i, j := range jobs {
		mr := &rep.Modules[i]
		if !profiled(j, mr.Action) {
			continue
		}
		layer, err := rendersModule(ctx, s, tree, opts, j, stderr)
		if err != nil {
			return fmt.Errorf("%s: renders: %w", j.label(), err)
		}
		replaced := false
		for k := range mr.Layers { // describe lists the snapshot's renders run of a reused module
			if mr.Layers[k].Layer == store.Renders {
				mr.Layers[k], replaced = layer, true
			}
		}
		if !replaced {
			mr.Layers = append(mr.Layers, layer)
		}
	}
	return nil
}

func rendersModule(ctx context.Context, s *store.Store, tree *Tree, opts Options, j *job, stderr io.Writer) (LayerReport, error) {
	key := func(module int64) store.RunKey {
		k := store.RunKey{Module: module, Layer: store.Renders, InputHash: j.hash, Producer: ProducerRenders, Options: rendersOptions}
		if j.call != nil { // a call's renders run is its suite's (suite name and command in the options)
			k.Suite, k.Options = j.call.suite, j.opts.footprints
		}
		return k
	}
	mod, _, err := s.FindModule(ctx, j.env.Module.Rel, j.env.Module.Lang)
	if err != nil {
		return LayerReport{}, err
	}
	if !opts.Fresh || !j.changed {
		run, ok, err := s.FindRun(ctx, key(mod.ID))
		if err != nil {
			return LayerReport{}, err
		}
		if ok && run.Status != store.RunError {
			err := carry(ctx, s, tree, j, []store.Run{run})
			return LayerReport{Layer: store.Renders, Run: run.ID, Status: run.Status, Carried: true, Seconds: run.Seconds, Note: run.Note}, err
		}
	}
	out := stderr
	if opts.Quiet {
		out = io.Discard
	}
	if !opts.Quiet {
		fmt.Fprintf(stderr, "%s: profiling renders (%s)\n", j.label(), j.plan.Tool)
	}
	start := time.Now()
	status, note, rows := profileModule(j, opts.Verbose, out, stderr)
	seconds := time.Since(start).Seconds()
	var id int64
	err = s.Update(ctx, func(tx *store.Tx) error {
		snap, err := tx.Snapshot(tree.Commit, tree.Hash, tree.Dirty)
		if err != nil {
			return err
		}
		m, err := tx.Module(j.env.Module.Rel, j.env.Module.Lang, j.plan.Tool)
		if err != nil {
			return err
		}
		rw, err := tx.NewRun(snap.ID, key(m.ID))
		if err != nil {
			return err
		}
		if err := rw.Renders(rows); err != nil {
			return err
		}
		id = rw.ID()
		return rw.Finish(status, note, seconds)
	})
	return LayerReport{Layer: store.Renders, Run: id, Status: status, Seconds: seconds, Note: note}, err
}

// profileModule runs the module's tests under the profiler hook and reads
// what it wrote: the run's status, a one-line note and the rows.
func profileModule(j *job, verbose bool, out, progress io.Writer) (store.RunStatus, string, []store.Render) {
	dir, rel, tool := j.env.Module.Dir, j.env.Module.Rel, j.plan.Tool
	if !rendersRunners[tool] {
		return store.RunError, fmt.Sprintf("renders need Vitest or Jest (the module runs %s)", tool), nil
	}
	work := filepath.Join(j.env.Out, "renders")
	old, _ := filepath.Glob(filepath.Join(work, "profile-*.json")) // a --keep-raw run's profiles
	for _, f := range old {
		_ = os.Remove(f)
	}
	extra := []string{"--exclude=" + jsIgnore}
	if tool == "jest" {
		ignore, err := testrun.JestIgnorePatterns(dir, j.env.Root)
		if err != nil {
			return store.RunError, err.Error(), nil
		}
		extra = nil
		for _, pat := range ignore {
			extra = append(extra, "--testPathIgnorePatterns="+pat)
		}
	}
	argv, err := react.ProfileCommand(tool, dir, j.env.Root, work, extra)
	if err != nil {
		return store.RunError, err.Error(), nil
	}
	step := Step{Argv: argv}
	if verbose {
		fmt.Fprintf(progress, "+ (%s) %s\n", dir, step.Display())
	}
	if code := runStep(step, dir, out); code != 0 {
		return store.RunFailed, fmt.Sprintf("the profiled test run failed (exit %d)", code), nil
	}
	var p react.Profile
	if err := p.ReadProfiles(work); err != nil {
		return store.RunError, err.Error(), nil
	}
	if problem := p.Problem(); problem != "" {
		return store.RunError, problem, nil
	}
	rows := make([]store.Render, 0, len(p.Components))
	for name, st := range p.Components {
		rows = append(rows, store.Render{Path: rel, Component: name, Renders: st.Renders, Mounts: st.Mounts, Updates: st.Updates(),
			TotalMs: st.TotalMs, MaxMs: st.MaxMs})
	}
	return store.RunOK, fmt.Sprintf("%d components rendered", len(rows)), rows
}
