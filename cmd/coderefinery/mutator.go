package main

// The wiring of `measure --mutants` (docs/design-cli.md §2.2 level 2):
// measure.Options.Mutator calls internal/mutate's store-backed engine.
// measure does not import mutate; this adapter is the only place the two
// request shapes meet.

import (
	"context"

	"github.com/coderefinery-dev/coderefinery/internal/measure"
	"github.com/coderefinery-dev/coderefinery/internal/mutate"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// mutantsOptions are the options that change a mutants run's values: its
// run key holds them, so a run with other lines or an override is not
// reused. --mutants=changed|all is not one: both store the same verdicts.
type mutantsOptions struct {
	Suite            string `json:"suite,omitempty"`   // a call's suite name and command sha256 (design-monorepo §11.1)
	Command          string `json:"command,omitempty"` // (never the command itself)
	Lines            []int  `json:"lines,omitempty"`
	IncludeUncovered bool   `json:"include_uncovered,omitempty"`
	NoReact          bool   `json:"no_react,omitempty"`
	NoConfirm        bool   `json:"no_confirm_survivors,omitempty"`
	NoConfirmKills   bool   `json:"no_confirm_kills,omitempty"`
	Attribution      string `json:"attribution,omitempty"` // own-project-first (complete: none)
	Scope            string `json:"scope,omitempty"`       // project (covered: none, as every run before the scope)
}

// mutantSites is measure.SiteLister: the sites internal/mutate would
// mutate, for measure --mutants --plan.
func mutantSites(root string, paths []string, noReact bool) ([]measure.PlannedSite, error) {
	sites, err := mutate.PlanSites(root, paths, noReact)
	if err != nil {
		return nil, err
	}
	out := make([]measure.PlannedSite, len(sites))
	for i, s := range sites {
		fn := s.Name
		if s.Namespace != "" {
			fn = s.Namespace + "/" + s.Name
		}
		out[i] = measure.PlannedSite{File: s.File, Function: fn, Line: s.Line, Start: s.Start, End: s.End, Op: s.Category,
			Original: s.Original, Replacement: s.Mutant, Mutation: s.Description()}
	}
	return out, nil
}

// mutantsEngine is measure.Mutator. A changed-mode run whose key (module
// input hash, options, producer) is already stored complete is carried: the
// inputs did not change, so neither did a mutant. --mutants=all re-runs.
func mutantsEngine(ctx context.Context, s *store.Store, r measure.MutantsRequest) (measure.MutantsResult, error) {
	opts, err := store.CanonicalJSON(mutantsOptions{Suite: r.SuiteName, Command: r.CommandSHA, Lines: r.Lines, IncludeUncovered: r.IncludeUncovered,
		NoReact: r.NoReact, NoConfirm: r.NoConfirmSurvivors, NoConfirmKills: r.NoConfirmKills, Attribution: r.Attribution, Scope: r.Scope})
	if err != nil {
		return measure.MutantsResult{}, err
	}
	key := store.RunKey{Module: r.Module.ID, Suite: r.Suite, Layer: store.Mutants, InputHash: r.InputHash, Producer: mutate.Producer, Options: opts}
	if r.Mode != measure.MutantsAll {
		run, ok, err := s.FindRun(ctx, key)
		if err != nil {
			return measure.MutantsResult{}, err
		}
		if ok {
			err := s.Update(ctx, func(tx *store.Tx) error { return tx.CarryRun(r.Snapshot, run.ID) })
			return measure.MutantsResult{RunID: run.ID, Status: run.Status, Note: run.Note, Carried: true}, err
		}
	}
	req := mutate.Request{Root: r.Root, Snapshot: r.Snapshot, Key: key, Lang: r.Module.Lang, ModuleDir: r.ModuleDir,
		Mode: mutate.Mode(r.Mode), IncludeUncovered: r.IncludeUncovered, NoReact: r.NoReact, NoConfirmSurvivors: r.NoConfirmSurvivors, NoConfirmKills: r.NoConfirmKills, CanaryRepeats: r.CanaryRepeats, Coverage: r.Coverage, Footprints: r.Footprints,
		Results: r.Results, MaxWorkers: r.MaxWorkers, TimeoutFactor: r.TimeoutFactor,
		MinTimeout: r.MinTimeout, MemoryFactor: r.MemoryFactor, MinMemoryMB: r.MinMemoryMB, Limits: r.Limits, TimeoutOverhead: r.TimeoutOverhead,
		MemoryOverheadMB: r.MemoryOverheadMB, WorkMaxMB: r.WorkMaxMB, Stderr: r.Stderr, Verbose: r.Verbose,
		Changed: r.Changed, BaseMutants: r.BaseMutants, Renames: r.Renames, Changes: r.ChangedTests, Engine: r.Engine}
	for _, o := range r.Owners {
		req.Owners = append(req.Owners, mutate.Owner{Run: o.Run, Project: o.Project})
	}
	if len(r.Lines) > 0 {
		req.Lines = map[int]bool{}
		for _, l := range r.Lines {
			req.Lines[l] = true
		}
	}
	for _, f := range r.Files {
		req.Files = append(req.Files, mutate.File{Path: f.Path, Blob: f.Blob})
	}
	if c := r.Command; c != nil {
		req.Command = &mutate.TestCommand{Tool: c.Tool, Command: c.Command, GoJSON: c.GoJSON, ReportFile: c.ReportFile,
			ReportDir: c.ReportDir, Selects: c.Selects, Call: c.Call}
	}
	rep, err := mutate.Measure(ctx, s, req)
	if err != nil {
		return measure.MutantsResult{}, err
	}
	return measure.MutantsResult{RunID: rep.Run, Status: rep.Status, Note: rep.Note}, nil
}
