package assay

import (
	"context"
	"encoding/json"
	"slices"
	"sort"

	"github.com/coderefinery-dev/coderefinery/internal/findings"
	"github.com/coderefinery-dev/coderefinery/internal/react"
	"github.com/coderefinery-dev/coderefinery/internal/report"
	"github.com/coderefinery-dev/coderefinery/internal/store"
)

// ReactSummary is the react section's numbers: every unit's metrics (the
// components table) and, when measure stored a render profile, the
// runtime renders.
type ReactSummary struct {
	Units       []ReactUnit `json:"units"`
	Violations  int         `json:"violations"`
	Renders     []RenderRow `json:"renders,omitempty"`
	NotRendered []string    `json:"not_rendered,omitempty"`
	Profiled    bool        `json:"profiled"` // a renders layer was found
}

// ReactUnit is one component or hook and its metrics (design-react §4).
type ReactUnit struct {
	Name, Namespace, Kind, Path string
	Line                        int
	Metrics                     map[string]int `json:"metrics"`
	OpenProps                   bool           `json:"open_props,omitempty"`
}

// RenderRow is one profiled component (design-react §11).
type RenderRow struct {
	Name, Namespace, Path string
	Renders, Mounts       int
	Updates               int
	UpdatesPerMount       float64 `json:"updates_per_mount"`
	TotalMs               float64 `json:"total_ms"`
	MaxMs                 float64 `json:"max_ms"`
	Inline                int     `json:"inline_props"`
	Ambiguous             int     `json:"ambiguous,omitempty"`
	Flagged               bool    `json:"flagged"`
}

// ReactDetail is a react finding's detail.
type ReactDetail struct {
	Unit      string  `json:"unit"`
	NS        string  `json:"ns"`
	Metric    string  `json:"metric"`
	Value     float64 `json:"value"`
	Limit     float64 `json:"limit"`
	StartLine int     `json:"start_line"`
}

// limits is config's react.<metric> as react.Limits (null: off).
func limits(cfg map[string]*int) react.Limits {
	l := react.DefaultLimits()
	for k := range l.Max {
		l.Max[k] = -1
		if v := cfg[k]; v != nil {
			l.Max[k] = *v
		}
	}
	return l
}

func metrics(u react.Unit) map[string]int {
	return map[string]int{"render": u.Render, "logic": u.Logic, "props": u.Props.Count, "bool-props": u.Props.Boolean,
		"optional-props": u.Props.Optional, "callback-props": u.Props.Callback, "pass-through": len(u.Props.PassThrough),
		"state": u.Hooks.State, "effects": u.Hooks.Effects, "deps": u.Hooks.MaxDeps, "setter-effects": u.Hooks.SetterEffects,
		"jsx-depth": u.Cost.Depth, "elements": u.Cost.Elements, "inline-functions": u.Cost.InlineFunctions,
		"inline-objects": u.Cost.InlineObjects, "nested": u.Cost.Nested}
}

func (w *work) react(ctx context.Context, res *Result) (sectionOut, error) {
	var out sectionOut
	ts, err := w.typescript()
	if err != nil {
		return out, err
	}
	var units []react.Unit
	for file, us := range ts.units {
		out.files = append(out.files, file)
		units = append(units, us...)
	}
	sort.Strings(out.files)
	sort.SliceStable(units, func(i, j int) bool {
		if units[i].Path != units[j].Path {
			return units[i].Path < units[j].Path
		}
		return units[i].Line < units[j].Line
	})
	violations := react.Check(units, nil, limits(w.opts.Config.React.Limits()))
	sum := ReactSummary{Units: []ReactUnit{}, Violations: len(violations)}
	for _, u := range react.SortUnits(units, violations) {
		sum.Units = append(sum.Units, ReactUnit{Name: u.Name, Namespace: u.Namespace, Kind: u.Kind, Path: u.Path, Line: u.Line,
			Metrics: metrics(u), OpenProps: u.Props.Open})
	}
	for _, v := range violations {
		detail, err := json.Marshal(ReactDetail{Unit: v.Name, NS: v.Namespace, Metric: v.Metric, Value: v.Value, Limit: v.Limit, StartLine: v.Line})
		if err != nil {
			return out, err
		}
		out.findings = append(out.findings, findings.Finding{Key: findings.ReactKey(v.Path, v.Name, v.Metric), File: v.Path, Line: v.Line,
			Value: v.Value, Threshold: v.Limit, Over: true, Detail: detail})
	}
	profile, ok, err := w.renders(ctx)
	if err != nil {
		return out, err
	}
	if ok {
		sum.Profiled = true
		rows, notRendered := react.JoinRenders(units, profile)
		for _, r := range rows {
			sum.Renders = append(sum.Renders, RenderRow{Name: r.Name, Namespace: r.Namespace, Path: r.Path, Renders: r.Stats.Renders,
				Mounts: r.Stats.Mounts, Updates: r.Stats.Updates(), UpdatesPerMount: r.UpdatesPerMount(), TotalMs: r.Stats.TotalMs,
				MaxMs: r.Stats.MaxMs, Inline: r.Inline, Ambiguous: r.Ambiguous, Flagged: r.Flagged})
		}
		sum.NotRendered = notRendered
	} else if slices.Contains(w.opts.Config.Gates.Require, string(store.Renders)) {
		call, err := w.call(ctx)
		if err != nil {
			return out, err
		}
		out.notJudged = append(out.notJudged, report.Missing(findings.Assay, SectionReact, call, store.Renders))
	}
	res.React = sum
	return out, nil
}

// renders is the render profile measure stored: the working tree's
// snapshot's renders runs, else the newest complete snapshot's.
func (w *work) renders(ctx context.Context) (react.Profile, bool, error) {
	p := react.Profile{Components: map[string]react.RenderStats{}}
	candidates, err := readable(ctx, w.s, w.tree)
	if err != nil {
		return p, false, err
	}
	for _, snap := range candidates {
		runs, err := w.s.Runs(ctx, snap.ID)
		if err != nil {
			return p, false, err
		}
		found := false
		for _, r := range runs {
			if r.Key.Layer != store.Renders || r.Status != store.RunOK {
				continue
			}
			found = true
			p.Runners = append(p.Runners, r.Module.Tool)
			rows, err := w.s.Renders(ctx, r.ID)
			if err != nil {
				return p, false, err
			}
			for _, row := range rows {
				st := p.Components[row.Component]
				st.Renders += row.Renders
				st.Mounts += row.Mounts
				st.TotalMs += row.TotalMs
				st.MaxMs = max(st.MaxMs, row.MaxMs)
				p.Components[row.Component] = st
			}
		}
		if found {
			return p, true, nil
		}
	}
	return p, false, nil
}
